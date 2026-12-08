package pipelines

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"dockerpilot/internal/envx"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/client"
)

// StartOptions says what this process does in the background.
type StartOptions struct {
	// Execute runs queued runs. The panel does; the MCP server only when
	// DOCKERPILOT_CI_EXECUTOR=1 (no panel running).
	Execute bool
	// Poll checks repositories with polling turned on.
	Poll bool
	// ClaimDelay lets another process claim a run first.
	ClaimDelay time.Duration
}

const staleAfter = 90 * time.Second

// Start launches the executor and the poller until ctx ends.
func (s *Service) Start(ctx context.Context, opt StartOptions) {
	if opt.Execute {
		go func() {
			s.reap(true)
			tick := time.NewTicker(time.Second)
			defer tick.Stop()
			n := 0
			for {
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
					n++
					if n%5 == 0 {
						s.reap(false)
					}
					s.dispatch(ctx, opt.ClaimDelay)
				}
			}
		}()
	}
	if opt.Poll {
		go s.pollLoop(ctx)
	}
}

func (s *Service) activeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.active)
}

func (s *Service) isActiveHere(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.active[id]
	return ok
}

func (s *Service) pipeLockPath(pipelineID string) string {
	return filepath.Join(s.st.runsDir(), "pipe-"+pipelineID+".active")
}

// dispatch claims queued runs, oldest first, one per pipeline at a time.
func (s *Service) dispatch(ctx context.Context, delay time.Duration) {
	// Turned off, queued runs wait; the ones under way finish.
	if !s.on() || s.activeCount() >= s.Workers {
		return
	}
	runs := s.st.allRuns()
	sort.Slice(runs, func(i, j int) bool { return runs[i].CreatedAt.Before(runs[j].CreatedAt) })
	for _, r := range runs {
		if r.Status != StatusQueued || time.Since(r.CreatedAt) < delay {
			continue
		}
		if s.activeCount() >= s.Workers {
			return
		}
		if !s.claimPipeline(r) {
			continue
		}
		claim := filepath.Join(s.st.runsDir(), r.ID+".claim")
		f, err := os.OpenFile(claim, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			s.releasePipeline(r.PipelineID, r.ID)
			continue
		}
		_, _ = f.WriteString(s.proc)
		_ = f.Close()
		fresh, err := s.st.Run(r.ID)
		if err != nil || fresh.Status != StatusQueued {
			s.releasePipeline(r.PipelineID, r.ID)
			continue
		}
		runCtx, cancel := context.WithCancel(ctx)
		s.mu.Lock()
		s.active[r.ID] = cancel
		s.mu.Unlock()
		go s.execute(runCtx, fresh)
	}
}

// claimPipeline takes the pipeline's lock for run r; a lock left by a
// finished or vanished run is taken over.
func (s *Service) claimPipeline(r Run) bool {
	path := s.pipeLockPath(r.PipelineID)
	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = f.WriteString(r.ID + " " + s.proc)
			_ = f.Close()
			return true
		}
		holder, _ := os.ReadFile(path)
		holderRun, _, _ := strings.Cut(strings.TrimSpace(string(holder)), " ")
		other, err := s.st.Run(holderRun)
		if err == nil && !other.Finished() && other.Status != StatusQueued {
			return false
		}
		if err == nil && other.Status == StatusQueued && other.ID != r.ID {
			if info, statErr := os.Stat(path); statErr == nil && time.Since(info.ModTime()) < staleAfter {
				return false
			}
		}
		_ = os.Remove(path)
	}
	return false
}

// releasePipeline drops the pipeline lock if this process holds it for runID.
func (s *Service) releasePipeline(pipelineID, runID string) {
	path := s.pipeLockPath(pipelineID)
	if holder, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(holder)) == runID+" "+s.proc {
		_ = os.Remove(path)
	}
}

// dropStalePipelineLock removes the lock a dead run left behind.
func (s *Service) dropStalePipelineLock(pipelineID, runID string) {
	path := s.pipeLockPath(pipelineID)
	if holder, err := os.ReadFile(path); err == nil {
		if id, _, _ := strings.Cut(strings.TrimSpace(string(holder)), " "); id == runID {
			_ = os.Remove(path)
		}
	}
}

// reap fails runs whose executor stopped (crash, restart). At startup it
// also fails this host's runs left without a heartbeat for a short while.
func (s *Service) reap(_ bool) {
	for _, r := range s.st.allRuns() {
		if s.isActiveHere(r.ID) {
			continue
		}
		claimed := false
		if _, err := os.Stat(filepath.Join(s.st.runsDir(), r.ID+".claim")); err == nil {
			claimed = true
		}
		beat := r.HeartbeatAt
		if beat.IsZero() {
			beat = r.CreatedAt
		}
		stale := time.Since(beat) > staleAfter
		switch {
		case (r.Status == StatusRunning || r.Status == StatusWaiting) && stale:
		case r.Status == StatusQueued && claimed && stale:
		default:
			continue
		}
		r.Status = StatusFailed
		r.Error = "o processo que executava a pipeline parou (reinício do painel?)"
		r.FinishedAt = time.Now().UTC()
		for i := range r.Steps {
			if r.Steps[i].Status == StepRunning || r.Steps[i].Status == StepPending {
				r.Steps[i].Status = StepCancelled
			}
		}
		_ = s.st.saveRun(&r)
		s.dropStalePipelineLock(r.PipelineID, r.ID)
		s.cleanupDocker(r)
	}
}

// cleanupDocker removes a run's step containers and workspace volume.
func (s *Service) cleanupDocker(r Run) {
	if s.Pool == nil {
		return
	}
	c, err := s.Pool.Get(r.HostID)
	if err != nil || c == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	list, err := c.CLI.ContainerList(ctx, container.ListOptions{All: true, Filters: filters.NewArgs(filters.Arg("label", "dockerpilot.ci.run="+r.ID))})
	if err == nil {
		for _, ct := range list {
			_ = c.CLI.ContainerRemove(ctx, ct.ID, container.RemoveOptions{Force: true})
		}
	}
	_ = c.CLI.VolumeRemove(ctx, "dockpilot-ci-"+r.ID, true)
}

// execution is one run in progress.
type execution struct {
	s      *Service
	mu     sync.Mutex
	run    Run
	log    *runLog
	cancel context.CancelFunc

	repo Repo
	pipe Pipeline
	spec *Spec

	ws         string
	volume     string
	populated  bool
	cli        *client.Client
	dockerHost string
	hostLabel  string

	vars       Vars
	baseEnv    map[string]string
	secretEnv  map[string]string
	dockerCfg  string
	loggedIn   map[string]bool
	rolledBack bool
	approved   bool
	cancelBy   string
}

func (x *execution) update(fn func(r *Run)) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if fn != nil {
		fn(&x.run)
	}
	x.run.HeartbeatAt = time.Now().UTC()
	_ = x.s.st.saveRun(&x.run)
}

func (x *execution) snapshot() Run {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.run
}

func (s *Service) execute(ctx context.Context, run Run) {
	defer func() {
		s.mu.Lock()
		if c := s.active[run.ID]; c != nil {
			c()
		}
		delete(s.active, run.ID)
		s.mu.Unlock()
		s.releasePipeline(run.PipelineID, run.ID)
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	lg, err := openRunLog(s.st.logPath(run.ID))
	if err != nil {
		run.Status, run.Error, run.FinishedAt = StatusFailed, "log: "+err.Error(), time.Now().UTC()
		_ = s.st.saveRun(&run)
		return
	}
	runID := run.ID
	lg.notify = func() { s.st.hub.publish(runID) }
	x := &execution{s: s, run: run, log: lg, cancel: cancel, loggedIn: map[string]bool{}}
	defer lg.Close()

	now := time.Now().UTC()
	x.update(func(r *Run) {
		r.Status, r.StartedAt, r.Executor = StatusRunning, now, s.proc
	})
	done := make(chan struct{})
	go x.watch(ctx, done)

	lg.Sys("Dockpilot CI/CD · %s · execução #%d · gatilho %s%s", run.PipelineName, run.Number, run.Trigger, actorSuffix(run.Actor))
	err = x.prepare(ctx)
	if err == nil {
		x.reportStatus()
		err = x.runSteps(ctx)
	}
	close(done)
	x.finish(err)
}

func actorSuffix(actor string) string {
	if actor == "" {
		return ""
	}
	return " por " + actor
}

// watch beats the heartbeat and picks up cancel and approve signals, which
// may come from another process.
func (x *execution) watch(ctx context.Context, done chan struct{}) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			return
		case <-tick.C:
			if who, ok := x.s.st.signalled(x.run.ID, "cancel"); ok {
				x.mu.Lock()
				x.cancelBy = who
				x.mu.Unlock()
				x.cancel()
				return
			}
			x.update(nil)
		}
	}
}

func (x *execution) finish(runErr error) {
	x.log.Flush()
	x.mu.Lock()
	cancelBy := x.cancelBy
	x.mu.Unlock()
	if cancelBy == "" {
		if who, ok := x.s.st.signalled(x.run.ID, "cancel"); ok {
			cancelBy = who
		}
	}
	status := StatusSuccess
	msg := ""
	switch {
	case cancelBy != "" || (runErr != nil && errors.Is(runErr, context.Canceled)):
		status = StatusCancelled
		msg = "cancelada"
		if cancelBy != "" {
			msg += " por " + cancelBy
		}
	case runErr != nil && x.rolledBack:
		status = StatusRolledBack
		msg = runErr.Error()
	case runErr != nil:
		status = StatusFailed
		msg = runErr.Error()
	}
	end := time.Now().UTC()
	x.update(func(r *Run) {
		r.Status = status
		r.Error = clip(msg, 1000)
		r.FinishedAt = end
		r.CancelledBy = cancelBy
		if !r.StartedAt.IsZero() {
			r.DurationSecs = end.Sub(r.StartedAt).Seconds()
		}
		for i := range r.Steps {
			switch r.Steps[i].Status {
			case StepRunning:
				r.Steps[i].Status = StepCancelled
				if status != StatusCancelled {
					r.Steps[i].Status = StepFailed
				}
				r.Steps[i].FinishedAt = end
			case StepPending:
				r.Steps[i].Status = StepSkipped
				if status == StatusCancelled {
					r.Steps[i].Status = StepCancelled
				}
			}
		}
	})
	run := x.snapshot()
	switch status {
	case StatusSuccess:
		x.log.Sys("✔ sucesso em %s", humanDuration(run.DurationSecs))
	case StatusCancelled:
		x.log.Sys("■ %s", msg)
	case StatusRolledBack:
		x.log.Sys("↺ deploy falhou e voltou à versão anterior: %s", msg)
	default:
		x.log.Sys("✖ falhou: %s", msg)
	}
	x.cleanup()
	x.reportStatus()
	x.notify(run)
	x.s.audit(run.Actor, run.OrgID, fmt.Sprintf("cicd execução #%d de %s: %s", run.Number, run.PipelineName, status),
		"ref:"+run.Ref+" commit:"+shortSHA(run.Commit))
}

func humanDuration(sec float64) string {
	d := time.Duration(sec * float64(time.Second)).Round(time.Second)
	return d.String()
}

func (x *execution) cleanup() {
	if x.ws != "" {
		_ = os.RemoveAll(x.ws)
	}
	if x.dockerCfg != "" {
		_ = os.RemoveAll(x.dockerCfg)
	}
	x.s.cleanupDocker(x.snapshot())
}

func (x *execution) reportStatus() {
	if !x.pipe.ReportStatus || x.repo.ID == "" {
		return
	}
	run := x.snapshot()
	if run.Commit == "" || len(run.Commit) < 40 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := x.s.st.ReportStatus(ctx, x.repo, run, x.s.PublicURL); err != nil {
		x.log.Sys("aviso: %v", err)
	}
}

func (x *execution) notify(run Run) {
	if !x.pipe.Notify || x.s.Notify == nil {
		return
	}
	link := ""
	if x.s.PublicURL != "" {
		link = "\n" + x.s.PublicURL + "/cicd/runs/" + run.ID
	}
	head := fmt.Sprintf("%s #%d · %s@%s", run.PipelineName, run.Number, run.Ref, shortSHA(run.Commit))
	switch run.Status {
	case StatusFailed:
		x.s.Notify("critical", "CI/CD falhou: "+head, run.Error+link)
	case StatusRolledBack:
		x.s.Notify("critical", "Deploy voltou atrás: "+head, run.Error+link)
	case StatusSuccess:
		if len(run.Deploys) > 0 {
			x.s.Notify("info", "Deploy concluído: "+head, fmt.Sprintf("%s em %s%s", run.CommitMessage, humanDuration(run.DurationSecs), link))
		}
	}
}

// prepare is the checkout step: fresh mirror, commit, working copy, spec,
// Docker host, variables and secrets.
func (x *execution) prepare(ctx context.Context) error {
	x.stepStart(0)
	err := x.prepareInner(ctx)
	x.stepEnd(0, err, "")
	return err
}

func (x *execution) prepareInner(ctx context.Context) error {
	run := x.snapshot()
	pipe, err := x.s.st.Pipeline("", run.PipelineID)
	if err != nil {
		return errors.New("a pipeline foi apagada")
	}
	x.pipe = pipe
	repo, err := x.s.st.Repo("", pipe.RepoID)
	if err != nil {
		return errors.New("o repositório da pipeline foi apagado")
	}
	x.repo = repo
	if err := x.connectHost(); err != nil {
		return err
	}
	x.log.Sys("repositório %s (%s)", repo.Name, redactURL(repo.URL))
	mirror, err := x.s.st.Mirror(ctx, repo, 0)
	if err != nil {
		return err
	}
	refType := run.RefType
	if refType == "pr" {
		refType = ""
	}
	sha, err := x.s.st.Resolve(ctx, repo, mirror, run.Ref, refType, run.Commit)
	if err != nil {
		return err
	}
	info, err := x.s.st.CommitInfo(ctx, repo, mirror, sha)
	if err != nil {
		return err
	}
	x.update(func(r *Run) {
		r.Commit = sha
		if r.CommitMessage == "" {
			r.CommitMessage = clip(info.Subject, 200)
		}
		if r.Author == "" {
			r.Author = info.Author
		}
		if r.CommitAt.IsZero() {
			r.CommitAt = info.Date.UTC()
		}
	})
	x.log.Sys("commit %s · %s · %s", shortSHA(sha), info.Author, info.Subject)
	ws, err := os.MkdirTemp("", "dockpilot-ci-")
	if err != nil {
		return err
	}
	x.ws = ws
	if err := x.s.st.checkout(ctx, repo, mirror, sha, ws); err != nil {
		return err
	}
	if err := x.loadSpec(); err != nil {
		return err
	}
	if err := x.loadSecrets(); err != nil {
		return err
	}
	x.buildEnv()
	run = x.snapshot()
	if run.DeployOnly {
		src, err := x.s.st.Run(run.SourceRunID)
		if err != nil {
			return errors.New("a execução de origem do redeploy não existe mais")
		}
		if len(src.Images) > 0 {
			x.setImage(src.Images[0])
			x.update(func(r *Run) { r.Images = append([]string{}, src.Images...) })
		}
		x.log.Sys("redeploy do que a execução #%d construiu", src.Number)
	}
	steps := []StepState{x.snapshot().Steps[0]}
	for _, st := range x.spec.Steps {
		steps = append(steps, StepState{Name: st.Name, Kind: st.Kind(), Status: StepPending})
	}
	x.update(func(r *Run) { r.Steps = steps })
	return nil
}

func (x *execution) connectHost() error {
	if x.s.Pool == nil {
		return errors.New("sem hosts Docker configurados")
	}
	id := x.pipe.HostID
	if id == "" {
		id = x.s.Pool.DefaultID()
	}
	c, err := x.s.Pool.Get(id)
	if err != nil {
		return fmt.Errorf("host %s: %w", id, err)
	}
	x.cli = c.CLI
	x.hostLabel = id
	for _, h := range x.s.Pool.List() {
		if h.ID == id {
			x.dockerHost = h.DockerHost
			if h.Label != "" {
				x.hostLabel = h.Label
			}
		}
	}
	x.update(func(r *Run) { r.HostID = id })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := x.cli.Ping(ctx); err != nil {
		return fmt.Errorf("host %s indisponível: %v", x.hostLabel, err)
	}
	x.log.Sys("host Docker: %s", x.hostLabel)
	return nil
}

func (x *execution) loadSpec() error {
	for _, path := range configCandidates(x.pipe.ConfigPath) {
		raw, err := os.ReadFile(filepath.Join(x.ws, filepath.FromSlash(path)))
		if err != nil {
			continue
		}
		sp, err := ParseSpec(raw)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		x.spec = sp
		x.update(func(r *Run) { r.SpecSource = path })
		x.log.Sys("passos de %s (%d)", path, len(sp.Steps))
		return nil
	}
	if strings.TrimSpace(x.pipe.SpecYAML) != "" {
		sp, err := ParseSpec([]byte(x.pipe.SpecYAML))
		if err != nil {
			return fmt.Errorf("passos do painel: %w", err)
		}
		x.spec = sp
		x.update(func(r *Run) { r.SpecSource = "painel" })
		x.log.Sys("passos definidos no painel (%d)", len(sp.Steps))
		return nil
	}
	return fmt.Errorf("sem %s no commit e sem passos no painel", x.pipe.ConfigPath)
}

func (x *execution) loadSecrets() error {
	x.secretEnv = map[string]string{}
	if cred, err := x.s.st.open("repo|"+x.repo.ID, x.repo.Credential); err == nil {
		x.log.mask(cred)
	}
	// A pull request runs code nobody merged yet, maybe from a fork: it
	// never sees the vault, pushes nothing and deploys nothing.
	if x.snapshot().RefType == "pr" {
		if x.pipe.SecretsFrom != "" {
			x.log.Sys("pull request: os segredos do cofre não entram nesta execução")
		}
		return nil
	}
	if x.s.Secrets == nil || x.pipe.SecretsFrom == "" {
		return nil
	}
	env, _, err := x.s.Secrets.Materialize(x.pipe.OrgID, x.pipe.SecretsFrom)
	if err != nil {
		return fmt.Errorf("cofre: %w", err)
	}
	names := make([]string, 0, len(env))
	for k, v := range env {
		if !envNameRE.MatchString(k) {
			continue
		}
		x.secretEnv[k] = v
		names = append(names, k)
		x.log.mask(v)
	}
	if len(names) > 0 {
		sort.Strings(names)
		x.log.Sys("segredos do cofre (%s): %s", x.pipe.SecretsFrom, strings.Join(names, ", "))
		x.s.audit("cicd", x.pipe.OrgID, "cicd leu segredos de "+x.pipe.SecretsFrom, "execução "+x.run.ID)
	}
	return nil
}

func (x *execution) buildEnv() {
	run := x.snapshot()
	tag := safeTag(run.Ref)
	x.vars = Vars{
		"sha": run.Commit, "short": shortSHA(run.Commit), "ref": run.Ref, "tag": tag,
		"run": strconv.Itoa(run.Number), "pipeline": slug(run.PipelineName),
	}
	if run.RefType == "branch" {
		x.vars["branch"] = run.Ref
	}
	x.baseEnv = map[string]string{
		"CI": "true", "DOCKPILOT": "true",
		"DOCKPILOT_COMMIT": run.Commit, "DOCKPILOT_SHORT": shortSHA(run.Commit),
		"DOCKPILOT_REF": run.Ref, "DOCKPILOT_REF_TYPE": run.RefType, "DOCKPILOT_TAG": tag,
		"DOCKPILOT_RUN": strconv.Itoa(run.Number), "DOCKPILOT_RUN_ID": run.ID,
		"DOCKPILOT_PIPELINE": run.PipelineName, "DOCKPILOT_REPO": redactURL(x.repo.URL),
	}
	if run.PRNumber > 0 {
		x.baseEnv["DOCKPILOT_PR"] = strconv.Itoa(run.PRNumber)
	}
	if run.Preview {
		x.baseEnv["DOCKPILOT_PREVIEW"] = "1"
	}
	for k, v := range run.Vars {
		x.vars["var."+k] = v
	}
	for k, v := range x.spec.Env {
		x.baseEnv[k] = x.vars.Expand(v)
	}
	// Run variables win over the spec's env.
	if len(run.Vars) > 0 {
		names := make([]string, 0, len(run.Vars))
		for k, v := range run.Vars {
			x.baseEnv[k] = v
			names = append(names, k)
		}
		sort.Strings(names)
		x.log.Sys("variáveis desta execução: %s", strings.Join(names, ", "))
	}
}

func (x *execution) setImage(ref string) {
	x.vars["image"] = ref
	x.baseEnv["DOCKPILOT_IMAGE"] = ref
}

// stepEnv merges base, secrets and the step's own variables.
func (x *execution) stepEnv(st *Step) map[string]string {
	env := map[string]string{}
	for k, v := range x.baseEnv {
		env[k] = v
	}
	for k, v := range x.secretEnv {
		env[k] = v
	}
	if st != nil {
		for k, v := range st.Env {
			env[k] = x.vars.Expand(v)
		}
	}
	return env
}

func envList(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

func (x *execution) stepStart(i int) {
	x.update(func(r *Run) {
		if i < len(r.Steps) {
			r.Steps[i].Status = StepRunning
			r.Steps[i].StartedAt = time.Now().UTC()
			r.Steps[i].Detail = ""
		}
	})
}

func (x *execution) stepEnd(i int, err error, detail string) {
	x.log.Flush()
	x.update(func(r *Run) {
		if i >= len(r.Steps) {
			return
		}
		st := &r.Steps[i]
		st.FinishedAt = time.Now().UTC()
		switch {
		case err == nil:
			st.Status = StepSuccess
			st.Detail = detail
		case errors.Is(err, context.Canceled):
			st.Status = StepCancelled
		default:
			st.Status = StepFailed
			st.Detail = clip(err.Error(), 300)
		}
	})
}

func (x *execution) stepSkip(i int, why string) {
	x.update(func(r *Run) {
		if i < len(r.Steps) {
			r.Steps[i].Status = StepSkipped
			r.Steps[i].Detail = why
		}
	})
}

// runSteps runs the spec in order; the first failure stops the run.
func (x *execution) runSteps(ctx context.Context) error {
	run := x.snapshot()
	total := len(x.spec.Steps)
	for i := range x.spec.Steps {
		st := x.spec.Steps[i]
		idx := i + 1
		if err := ctx.Err(); err != nil {
			return err
		}
		if run.DeployOnly && st.Kind() != "deploy" {
			x.stepSkip(idx, "redeploy: só os passos de deploy")
			continue
		}
		previewDeploy := false
		if st.Kind() == "deploy" && run.RefType == "pr" {
			why := x.previewSkip(run, st)
			if why != "" {
				x.stepSkip(idx, why)
				x.log.Sys("passo %d/%d %s pulado (%s)", idx, total, st.Name, why)
				continue
			}
			previewDeploy = true
		}
		if !run.DeployOnly && !previewDeploy && !MatchRef(st.Only, run.Ref) {
			x.stepSkip(idx, "only: "+strings.Join(st.Only, ", "))
			x.log.Sys("passo %d/%d %s pulado (only: %s)", idx, total, st.Name, strings.Join(st.Only, ", "))
			continue
		}
		if st.Kind() == "deploy" && x.needsApproval() {
			if err := x.waitApproval(ctx, idx); err != nil {
				return err
			}
		}
		x.stepStart(idx)
		x.log.Sys("━━ passo %d/%d · %s (%s) ━━", idx, total, st.Name, st.Kind())
		stepCtx, cancel := context.WithTimeout(ctx, st.StepTimeout())
		started := time.Now()
		var err error
		var detail string
		switch st.Kind() {
		case "run":
			err = x.runContainer(stepCtx, &st)
		case "build":
			detail, err = x.build(stepCtx, &st)
		case "deploy":
			detail, err = x.deploy(stepCtx, &st)
		}
		if err != nil && stepCtx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
			err = fmt.Errorf("passou do tempo limite de %s", st.StepTimeout())
		}
		cancel()
		x.stepEnd(idx, err, detail)
		if err != nil {
			return fmt.Errorf("passo %s: %w", st.Name, err)
		}
		x.log.Sys("passo %s ok em %s", st.Name, time.Since(started).Round(time.Second))
	}
	return nil
}

// previewSkip says why a deploy step of a pull request does not run, or ""
// when it deploys the PR's preview. A preview runs the deploy steps the
// target branch would run (their only: is matched against it), in an
// environment of its own.
func (x *execution) previewSkip(run Run, st Step) string {
	if !run.Preview {
		return "pull request não faz deploy"
	}
	if strings.ToLower(st.Deploy.Type) == "service" {
		return "preview: deploy de service atualiza produção; use compose ou stack"
	}
	base := run.BaseRef
	if base == "" {
		base = x.repo.DefaultBranch
	}
	if !MatchRef(st.Only, base) {
		return "preview: only " + strings.Join(st.Only, ", ") + " não inclui " + base
	}
	if n := x.s.st.activePreviews(run.PipelineID, run.PRNumber); n >= maxPreviewsPer {
		return fmt.Sprintf("preview: limite de %d ambientes ativos nesta pipeline", maxPreviewsPer)
	}
	return ""
}

func (x *execution) needsApproval() bool {
	if run := x.snapshot(); run.Preview {
		return false
	}
	if x.approved || !x.pipe.RequireApproval {
		return false
	}
	t := x.snapshot().Trigger
	return t != "redeploy" && t != "rollback"
}

// waitApproval parks the run until someone approves or cancels it (24 h).
func (x *execution) waitApproval(ctx context.Context, idx int) error {
	x.update(func(r *Run) {
		r.Status = StatusWaiting
		if idx < len(r.Steps) {
			r.Steps[idx].Detail = "aguardando aprovação"
		}
	})
	x.log.Sys("⏸ aguardando aprovação para o deploy")
	x.reportStatus()
	if x.pipe.Notify && x.s.Notify != nil {
		run := x.snapshot()
		x.s.Notify("warning", fmt.Sprintf("Aprovação pendente: %s #%d", run.PipelineName, run.Number),
			fmt.Sprintf("%s@%s · %s", run.Ref, shortSHA(run.Commit), run.CommitMessage))
	}
	deadline := time.Now().Add(24 * time.Hour)
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		if who, ok := x.s.st.signalled(x.run.ID, "approve"); ok {
			x.approved = true
			x.update(func(r *Run) {
				r.Status = StatusRunning
				r.ApprovedBy = who
				if idx < len(r.Steps) {
					r.Steps[idx].Detail = ""
				}
			})
			x.log.Sys("▶ aprovado por %s", who)
			x.reportStatus()
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("ninguém aprovou o deploy em 24 horas")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

func redactURL(raw string) string {
	if i := strings.Index(raw, "://"); i >= 0 {
		rest := raw[i+3:]
		if at := strings.Index(rest, "@"); at >= 0 && at < strings.IndexAny(rest+"/", "/") {
			return raw[:i+3] + rest[at+1:]
		}
	}
	return raw
}

// readOnly is checked again right before anything changes a host.
func readOnly() error {
	if envx.ReadOnly() {
		return errors.New("modo somente leitura (DOCKERPILOT_READONLY)")
	}
	return nil
}
