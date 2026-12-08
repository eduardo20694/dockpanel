package cicd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"dockerpilot/internal/audit"
	"dockerpilot/internal/deploy"
	"dockerpilot/internal/envx"
	"dockerpilot/internal/scan"
)

const (
	appNetwork      = "dockpilot"
	socketNetwork   = "dockpilot-socket"
	proxyName       = "dockpilot-proxy"
	socketProxyName = "dockpilot-socket-proxy"
)

// HostResolver returns the DOCKER_HOST of a host id ("" = the default host).
type HostResolver func(id string) (dockerHost string, ok bool)

// SecretSource hands out an app's vault secrets.
type SecretSource interface {
	Materialize(orgID, stack string) (map[string]string, map[string][]byte, error)
}

// Engine runs pipelines: one at a time per app, Workers at a time overall.
type Engine struct {
	Store       *Store
	Exec        Exec
	ResolveHost HostResolver
	Secrets     SecretSource
	Audit       func(audit.Event)
	Notify      func(severity, title, body string)
	Workers     int
	Timeout     time.Duration
	PublicURL   string
	// ProbeImage runs the HTTP health probe on the app network.
	ProbeImage string
	// HTTP calls the Git hosts' APIs (commit statuses, PR comments); nil
	// uses a client that never follows redirects.
	HTTP *http.Client
	// GuardTick is how often the post-deploy guard looks at a new release.
	GuardTick time.Duration
	// Now is the clock of the job scheduler; nil is time.Now.
	Now func() time.Time
	// JobWorkers caps the scheduled jobs running at once, across apps.
	JobWorkers int
	// MonitorEvery is how often the uptime monitor probes each app's public
	// address: 0 = every minute, < 0 = off.
	MonitorEvery time.Duration
	// MonitorHTTP makes the probes; nil uses a client that does not follow
	// redirects.
	MonitorHTTP *http.Client
	// Enabled says whether the Apps are on (the panel's delivery mode). Off,
	// nothing new starts: no deploy, job or probe; the containers keep
	// running and a run under way finishes. nil is on.
	Enabled func() bool

	mu     sync.Mutex
	queues map[string]*appQueue
	active map[string]*activeRun
	sem    chan struct{}
	base   context.Context
	start  sync.Once
	// shared remembers the hosts whose daemon sees SrcDir at the same path.
	shared sync.Map
	// life ends the background work, post-deploy guards and jobs (Close, or
	// the base context); bg waits for it.
	life context.Context
	stop context.CancelFunc
	bg   sync.WaitGroup
	// Scheduled jobs (jobs.go), under mu.
	jobs     map[string]*jobHandle
	jobSem   chan struct{}
	lastTick time.Time
	// Uptime monitor (monitor.go), under upMu.
	upMu     sync.Mutex
	uptime   map[string]*Uptime
	probing  map[string]bool
	probeSem chan struct{}
	fired    map[string]string
}

type appQueue struct {
	pending []string
	working bool
}

type activeRun struct {
	cancel    context.CancelFunc
	cancelled bool
	by        string
	log       *runLog
}

// NewEngine builds an engine with settings from the environment.
func NewEngine(store *Store, resolve HostResolver, sec SecretSource) *Engine {
	workers, _ := strconv.Atoi(envx.Get("CICD_WORKERS"))
	if workers < 1 {
		workers = 2
	}
	if workers > 16 {
		workers = 16
	}
	timeout := 30 * time.Minute
	if v := envx.Get("CICD_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d >= time.Minute && d <= 6*time.Hour {
			timeout = d
		} else if m, err := strconv.Atoi(v); err == nil && m >= 1 && m <= 360 {
			timeout = time.Duration(m) * time.Minute
		}
	}
	probe := envx.Get("PROBE_IMAGE")
	if probe == "" || !scan.ValidImageRef(probe) {
		probe = "busybox:1.36"
	}
	jobWorkers, _ := strconv.Atoi(envx.Get("CICD_JOB_WORKERS"))
	return &Engine{
		Store: store, Exec: OSExec{}, ResolveHost: resolve, Secrets: sec,
		Workers: workers, Timeout: timeout, PublicURL: strings.TrimRight(envx.Get("PUBLIC_URL"), "/"),
		ProbeImage: probe, JobWorkers: jobWorkers, MonitorEvery: monitorEveryFromEnv(envx.Get("CICD_MONITOR_SECONDS")),
	}
}

// monitorEveryFromEnv reads DOCKERPILOT_CICD_MONITOR_SECONDS: off (or 0)
// turns the monitor off; 15 to 3600 seconds; anything else is a minute.
func monitorEveryFromEnv(v string) time.Duration {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "off" || v == "0" {
		return -1
	}
	if n, err := strconv.Atoi(v); err == nil && n >= 15 && n <= 3600 {
		return time.Duration(n) * time.Second
	}
	return 0
}

func (e *Engine) init() {
	e.start.Do(func() {
		if e.base == nil {
			e.base = context.Background()
		}
		if e.Workers < 1 {
			e.Workers = 1
		}
		if e.Timeout <= 0 {
			e.Timeout = 30 * time.Minute
		}
		if e.Exec == nil {
			e.Exec = OSExec{}
		}
		if e.ProbeImage == "" {
			e.ProbeImage = "busybox:1.36"
		}
		if e.GuardTick <= 0 {
			e.GuardTick = 5 * time.Second
		}
		switch {
		case e.JobWorkers < 1:
			e.JobWorkers = 4
		case e.JobWorkers > 32:
			e.JobWorkers = 32
		}
		e.jobs = map[string]*jobHandle{}
		e.jobSem = make(chan struct{}, e.JobWorkers)
		e.uptime = map[string]*Uptime{}
		e.probing = map[string]bool{}
		e.probeSem = make(chan struct{}, monitorParallel)
		e.fired = map[string]string{}
		e.queues = map[string]*appQueue{}
		e.active = map[string]*activeRun{}
		e.sem = make(chan struct{}, e.Workers)
		e.life, e.stop = context.WithCancel(e.base)
	})
}

// Close stops the post-deploy guards and the running jobs, and waits for
// them to return.
func (e *Engine) Close() {
	e.init()
	e.mu.Lock()
	e.stop() // under mu: nothing is added to bg once Wait may be running
	e.mu.Unlock()
	e.bg.Wait()
}

// runLink is the panel page of a run, when the panel knows its own address.
func (e *Engine) runLink(appID, runID string) string {
	if e.PublicURL == "" {
		return ""
	}
	return e.PublicURL + "/apps/" + appID + "?run=" + runID
}

// Start ties runs to ctx, starts reading the MCP inbox and starts the job
// scheduler.
func (e *Engine) Start(ctx context.Context) {
	e.base = ctx
	e.init()
	go e.watchInbox(ctx)
	go e.scheduleJobs(e.life)
	go e.monitorLoop(e.life)
}

func (e *Engine) audit(ev audit.Event) {
	if e.Audit != nil {
		ev.At = time.Now().UTC()
		e.Audit(ev)
	}
}

func (e *Engine) notify(severity, title, body string) {
	if e.Notify != nil {
		go e.Notify(severity, title, body)
	}
}

// plannedSteps lists the steps a run will go through.
func plannedSteps(a *App, t Trigger) []string {
	switch {
	case a.Build.Type == BuildCompose:
		return []string{"checkout", "guard", "deploy", "healthcheck", "cleanup"}
	case t.RollbackOf != "":
		return []string{"release", "deploy", "healthcheck"}
	}
	var steps []string
	switch {
	case a.Build.Type == BuildImage:
		steps = []string{"pull"}
	case t.Kind == "promote":
		steps = []string{"promote"}
	default:
		steps = []string{"checkout", "build"}
		if a.Build.TestCmd != "" {
			steps = append(steps, "test")
		}
		if a.Build.Scan != "" {
			steps = append(steps, "scan")
		}
	}
	if a.Deploy.PreDeployCmd != "" && t.Preview == 0 {
		steps = append(steps, "predeploy")
	}
	return append(steps, "deploy", "healthcheck", "cleanup")
}

// imageRepo strips the tag and digest from an image reference.
func imageRepo(ref string) string {
	if i := strings.Index(ref, "@"); i >= 0 {
		ref = ref[:i]
	}
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		ref = ref[:i]
	}
	return strings.ToLower(ref)
}

// ErrOff is returned while the Apps are turned off.
var ErrOff = errors.New("as apps estão desligadas: um admin liga em Organização → Entrega")

func (e *Engine) on() bool { return e.Enabled == nil || e.Enabled() }

// Trigger queues a run for app id.
func (e *Engine) Trigger(appID string, t Trigger) (*Run, error) {
	e.init()
	if !e.on() {
		return nil, ErrOff
	}
	a, err := e.Store.Get("", appID)
	if err != nil {
		return nil, err
	}
	t.Commit = strings.ToLower(strings.TrimSpace(t.Commit))
	if t.Commit != "" && !ValidCommit(t.Commit) {
		return nil, errors.New("commit inválido")
	}
	if len(t.Message) > 300 {
		t.Message = t.Message[:300]
	}
	switch t.Kind {
	case "promote":
		src, from, err := e.promotionSource(a, t.PromoteOf)
		if err != nil {
			return nil, err
		}
		t.promoted = &Promotion{AppID: from.ID, App: from.Name, RunID: src.ID, Number: src.Number}
		t.Image, t.Commit, t.Branch, t.RollbackOf, t.Preview = src.Image, src.Commit, src.Branch, "", 0
		if t.Message == "" {
			t.Message = fmt.Sprintf("promoção de %s #%d", from.Name, src.Number)
			if src.Message != "" {
				t.Message = truncate(t.Message+": "+src.Message, 280)
			}
		}
	case "config":
		if a.Build.Type == BuildCompose {
			return nil, errors.New("apps compose aplicam a configuração no próximo deploy")
		}
		rel := a.Current
		if t.Preview > 0 {
			rel = a.Previews[itoa(t.Preview)]
		}
		if rel == nil || rel.RunID == "" {
			return nil, errors.New("nada publicado ainda: faça um deploy")
		}
		// The pipeline takes the release in the slot when it runs, so a deploy
		// queued before this one is not undone; this one plans the steps.
		t.RollbackOf, t.Image, t.Commit = rel.RunID, "", ""
		if t.Preview > 0 {
			t.Branch, t.Title = rel.Branch, rel.Title
		}
		if t.Message == "" {
			t.Message = "configuração aplicada"
		}
	}
	if t.Image != "" && t.Kind != "promote" {
		if a.Build.Type != BuildImage {
			return nil, errors.New("imagem só pode ser trocada em apps do tipo imagem")
		}
		if !scan.ValidImageRef(t.Image) || !sameImageRepo(t.Image, a.Build.Image) {
			return nil, fmt.Errorf("a imagem precisa ser do repositório %s", imageRepo(a.Build.Image))
		}
	}
	if t.Commit != "" && a.Build.Type == BuildImage && t.Kind != "promote" {
		return nil, errors.New("apps do tipo imagem não usam commit: envie a imagem")
	}
	if t.RollbackOf != "" {
		target, err := e.Store.Run(a.OrgID, t.RollbackOf)
		if err != nil || target.AppID != a.ID {
			return nil, errors.New("release de destino não encontrada")
		}
		if target.Status != StatusSuccess || target.Preview != t.Preview {
			return nil, errors.New("só dá para voltar a uma release publicada com sucesso")
		}
		if target.Image == "" && target.Commit == "" {
			return nil, errors.New("essa release não guardou imagem nem commit")
		}
		if t.Kind != "config" {
			t.Image, t.Commit = target.Image, target.Commit
			if t.Message == "" {
				t.Message = fmt.Sprintf("rollback para #%d", target.Number)
			}
			t.Kind = "rollback"
		}
	}
	if t.Preview > 0 {
		if !a.Preview.Enabled {
			return nil, errors.New("previews desligados nesta app")
		}
		if _, exists := a.Previews[itoa(t.Preview)]; !exists && len(a.Previews) >= maxPreviews {
			return nil, fmt.Errorf("limite de %d previews ativos nesta app", maxPreviews)
		}
	}
	steps := plannedSteps(a, t)
	run, err := e.Store.NewRun(a.ID, t, steps)
	if err != nil {
		return nil, err
	}
	e.enqueue(run)
	e.audit(audit.Event{Actor: t.Actor, OrgID: a.OrgID, Action: "cicd run " + run.Trigger, Status: 202, Host: a.HostID,
		Detail: fmt.Sprintf("%s #%d %s", a.Name, run.Number, run.Slot())})
	return run, nil
}

func pushLike(kind string) bool { return kind == "webhook" || kind == "hook" }

func (e *Engine) enqueue(run *Run) {
	e.mu.Lock()
	q := e.queues[run.AppID]
	if q == nil {
		q = &appQueue{}
		e.queues[run.AppID] = q
	}
	if pushLike(run.Trigger) {
		// A newer push makes the queued ones for the same slot pointless.
		kept := q.pending[:0]
		for _, id := range q.pending {
			old, err := e.Store.Run("", id)
			if err == nil && old.Preview == run.Preview && pushLike(old.Trigger) {
				e.finishQueued(old, StatusSkipped, fmt.Sprintf("substituída pela #%d", run.Number))
				continue
			}
			kept = append(kept, id)
		}
		q.pending = kept
	}
	q.pending = append(q.pending, run.ID)
	start := !q.working
	q.working = true
	e.mu.Unlock()
	if start {
		go e.worker(run.AppID)
	}
}

func (e *Engine) finishQueued(r *Run, st Status, msg string) {
	now := time.Now().UTC()
	r.Status = st
	r.Error = msg
	r.EndedAt = &now
	for i := range r.Steps {
		if r.Steps[i].Status == StatusPending {
			r.Steps[i].Status = StatusSkipped
		}
	}
	_ = e.Store.SaveRun(r)
}

func (e *Engine) worker(appID string) {
	for {
		e.mu.Lock()
		q := e.queues[appID]
		if q == nil || len(q.pending) == 0 {
			if q != nil {
				q.working = false
				delete(e.queues, appID)
			}
			e.mu.Unlock()
			return
		}
		id := q.pending[0]
		q.pending = q.pending[1:]
		ctx, cancel := context.WithTimeout(e.base, e.Timeout)
		h := &activeRun{cancel: cancel}
		e.active[id] = h
		e.mu.Unlock()

		acquired := false
		select {
		case e.sem <- struct{}{}:
			acquired = true
		case <-ctx.Done():
		}
		e.execute(ctx, id, h)
		if acquired {
			<-e.sem
		}
		cancel()
		e.mu.Lock()
		delete(e.active, id)
		e.mu.Unlock()
	}
}

// Cancel stops a queued or running run.
func (e *Engine) Cancel(runID, actor string) error {
	e.init()
	r, err := e.Store.Run("", runID)
	if err != nil {
		return err
	}
	e.mu.Lock()
	found := false
	if q := e.queues[r.AppID]; q != nil {
		for i, id := range q.pending {
			if id == runID {
				q.pending = append(q.pending[:i:i], q.pending[i+1:]...)
				found = true
				break
			}
		}
	}
	h := e.active[runID]
	if h != nil {
		h.cancelled = true
		h.by = actor
		h.cancel()
	}
	e.mu.Unlock()
	switch {
	case found:
		e.finishQueued(r, StatusCancelled, "cancelada por "+orDash(actor))
	case h == nil && r.Status.Done():
		return errors.New("a execução já terminou")
	case h == nil:
		// Not in this process (left over); close it.
		e.finishQueued(r, StatusCancelled, "cancelada por "+orDash(actor))
	}
	e.audit(audit.Event{Actor: actor, OrgID: r.OrgID, Action: "cicd cancel", Status: 200, Host: r.HostID, Detail: fmt.Sprintf("%s #%d", r.App, r.Number)})
	return nil
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// Subscribe attaches to the live log of a running run.
func (e *Engine) Subscribe(runID string) (int64, <-chan []byte, func(), bool) {
	e.init()
	e.mu.Lock()
	h := e.active[runID]
	var l *runLog
	if h != nil {
		l = h.log
	}
	e.mu.Unlock()
	if l == nil {
		return 0, nil, func() {}, false
	}
	off, ch, stop := l.Subscribe()
	return off, ch, stop, true
}

// Active reports whether the run is queued or running in this process.
func (e *Engine) Active(runID string) bool {
	e.init()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.active[runID] != nil {
		return true
	}
	for _, q := range e.queues {
		for _, id := range q.pending {
			if id == runID {
				return true
			}
		}
	}
	return false
}

func (e *Engine) execute(ctx context.Context, id string, h *activeRun) {
	run, err := e.Store.Run("", id)
	if err != nil || run.Status.Done() {
		return
	}
	app, err := e.Store.Get("", run.AppID)
	if err != nil {
		e.finishQueued(run, StatusFailed, "a app foi removida")
		return
	}
	log, err := openRunLog(e.Store.LogPath(id))
	if err != nil {
		e.finishQueued(run, StatusFailed, "não foi possível abrir o log: "+err.Error())
		return
	}
	e.mu.Lock()
	h.log = log
	e.mu.Unlock()
	now := time.Now().UTC()
	run.Status = StatusRunning
	run.StartedAt = &now
	_ = e.Store.SaveRun(run)

	p := &pipeline{e: e, app: app, run: run, log: log}
	log.Printf("Dockpilot · %s #%d · %s · gatilho: %s · por %s", app.Name, run.Number, run.Slot(), run.Trigger, orDash(run.Actor))
	if ctx.Err() != nil {
		err = ctx.Err()
	} else {
		err = p.execute(ctx)
	}
	p.cleanupWork()
	e.mu.Lock()
	cancelled, by := h.cancelled, h.by
	e.mu.Unlock()
	e.finish(ctx, p, err, cancelled, by)
	_ = log.Close()
	e.watchRelease(p)
}

func (e *Engine) finish(ctx context.Context, p *pipeline, err error, cancelled bool, by string) {
	run, app := p.run, p.app
	now := time.Now().UTC()
	run.EndedAt = &now
	stepStatus := StatusFailed
	switch {
	case err == nil:
		run.Status = StatusSuccess
	case cancelled:
		run.Status = StatusCancelled
		run.Error = "cancelada por " + orDash(by)
		stepStatus = StatusCancelled
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		run.Status = StatusFailed
		run.Error = fmt.Sprintf("tempo esgotado (%s)", e.Timeout)
	default:
		run.Status = StatusFailed
		run.Error = p.log.redact(err.Error())
	}
	for i := range run.Steps {
		switch run.Steps[i].Status {
		case StatusRunning:
			run.Steps[i].Status = stepStatus
			run.Steps[i].EndedAt = &now
		case StatusPending:
			run.Steps[i].Status = StatusSkipped
		}
	}
	dur := ""
	if run.StartedAt != nil {
		dur = now.Sub(*run.StartedAt).Round(time.Second).String()
	}
	switch run.Status {
	case StatusSuccess:
		p.log.Printf("\n✔ publicado em %s%s", dur, suffixURL(run.URL))
	case StatusCancelled:
		p.log.Printf("\n■ %s", run.Error)
	default:
		p.log.Printf("\n✖ falhou: %s", run.Error)
	}
	_ = e.Store.SaveRun(run)
	e.audit(audit.Event{Actor: orDash(run.Actor), OrgID: run.OrgID, Action: "cicd deploy " + string(run.Status), Status: statusCode(run.Status),
		Host: run.HostID, Detail: fmt.Sprintf("%s #%d %s %s", app.Name, run.Number, run.Slot(), short(run.Commit))})
	link := ""
	if l := e.runLink(app.ID, run.ID); l != "" {
		link = "\n" + l
	}
	what := app.Name
	if run.Preview > 0 {
		what += fmt.Sprintf(" (preview PR #%d)", run.Preview)
	}
	switch run.Status {
	case StatusSuccess:
		switch {
		case run.Preview > 0:
		case run.Trigger == "config":
			e.notify("info", fmt.Sprintf("⚙️ %s #%d: configuração aplicada", what, run.Number),
				fmt.Sprintf("mesma versão, container novo · %s%s%s", dur, suffixURL(run.URL), link))
		case run.Promoted != nil:
			e.notify("info", fmt.Sprintf("✅ %s #%d publicado", what, run.Number),
				fmt.Sprintf("promoção de %s #%d · commit %s · %s%s%s", run.Promoted.App, run.Promoted.Number,
					orDash(short(run.Commit)), dur, suffixURL(run.URL), link))
		default:
			e.notify("info", fmt.Sprintf("✅ %s #%d publicado", what, run.Number),
				fmt.Sprintf("commit %s · %s%s%s", orDash(short(run.Commit)), dur, suffixURL(run.URL), link))
		}
	case StatusFailed:
		e.notify("critical", fmt.Sprintf("❌ %s #%d falhou", what, run.Number), run.Error+link)
	}
	p.forgeFinish()
}

func suffixURL(u string) string {
	if u == "" {
		return ""
	}
	return " → " + u
}

func statusCode(s Status) int {
	switch s {
	case StatusSuccess:
		return 200
	case StatusCancelled:
		return 499
	default:
		return 500
	}
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// hostFor resolves an app's Docker host.
func (e *Engine) hostFor(a *App) (string, error) {
	h, ok := e.resolve(a.HostID)
	if !ok {
		return "", fmt.Errorf("host %q não existe (ou não é Docker)", a.HostID)
	}
	if !deploy.SafeDockerHost(h) {
		return "", errors.New("DOCKER_HOST inválido")
	}
	return h, nil
}

func (e *Engine) resolve(id string) (string, bool) {
	if e.ResolveHost == nil {
		return "", true
	}
	return e.ResolveHost(id)
}

// checkoutVisible tells whether the Docker daemon sees the app's checkout at
// the path the panel uses. It does when the panel runs on the host, or in a
// container with DOCKERPILOT_CICD_SRC_DIR mounted at the same path. It does
// not when the data folder is a volume: bind mounts into the repository would
// then point at empty folders the daemon creates on the host. A throwaway
// container reads a marker file to find out; --mount (unlike -v) never
// creates a missing source. Only a yes is remembered: a transient failure
// (the probe image could not be pulled, say) is tried again on the next deploy.
func (e *Engine) checkoutVisible(ctx context.Context, p *pipeline) bool {
	if _, ok := e.shared.Load(p.host); ok {
		return true
	}
	base := filepath.Dir(p.src)
	name := ".dockpilot-visible-" + p.run.ID
	token := randomToken(12)
	marker := filepath.Join(base, name)
	if err := os.WriteFile(marker, []byte(token), 0o644); err != nil {
		return false
	}
	defer os.Remove(marker)
	out, err := p.dockerOut(ctx, "run", "--rm", "--network", "none", "--label", "dockpilot.probe=true",
		"--mount", "type=bind,source="+base+",target=/probe,readonly", e.ProbeImage, "cat", "/probe/"+name)
	if err != nil || strings.TrimSpace(out) != token {
		// The real cause may be another one (the probe image could not be
		// pulled, SELinux): it goes to the run log.
		if err != nil {
			p.log.Printf("• o Docker não leu %s: %v", base, err)
		} else {
			p.log.Printf("• o Docker vê outra pasta em %s", base)
		}
		return false
	}
	e.shared.Store(p.host, true)
	return true
}

// isLocalHost: the Docker daemon shares this filesystem.
func isLocalHost(h string) bool {
	if h == "" {
		h = os.Getenv("DOCKER_HOST")
	}
	return h == "" || strings.HasPrefix(h, "unix://") || strings.HasPrefix(h, "npipe://")
}

func dockerEnvFor(host string) []string {
	env := []string{"DOCKER_CLI_HINTS=false", "DOCKER_BUILDKIT=1", "BUILDKIT_PROGRESS=plain"}
	if host == "" {
		host = os.Getenv("DOCKER_HOST")
	}
	if host != "" {
		env = append(env, "DOCKER_HOST="+host)
	}
	return env
}
