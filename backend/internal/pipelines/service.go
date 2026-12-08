package pipelines

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"dockerpilot/internal/audit"
	"dockerpilot/internal/dockerclient"
	"dockerpilot/internal/envx"
	"dockerpilot/internal/rbac"
	"dockerpilot/internal/secrets"
)

// Service is the CI/CD engine shared by the API and the MCP server.
type Service struct {
	st      *store
	Pool    *dockerclient.Pool
	Secrets *secrets.Store
	Audit   *audit.Log
	// Notify sends a message to the configured alert channels.
	Notify func(severity, title, body string)
	// PublicURL is the panel's address, for links in commit statuses.
	PublicURL string
	Workers   int
	// Enabled says whether the Pipelines are on (the panel's delivery mode).
	// Off, nothing new starts: no run, push, poll or schedule. nil is on.
	Enabled func() bool

	proc   string
	mu     sync.Mutex
	active map[string]context.CancelFunc
	// lastExpire is when idle previews were last checked (poll loop only).
	lastExpire time.Time
}

// Open prepares DATA_DIR/cicd.
func Open(dataDir string, pool *dockerclient.Pool) (*Service, error) {
	st, err := openStore(dataDir)
	if err != nil {
		return nil, err
	}
	workers := 2
	if n, err := strconv.Atoi(envx.Get("CI_WORKERS")); err == nil && n > 0 && n <= 16 {
		workers = n
	}
	host, _ := os.Hostname()
	return &Service{
		st: st, Pool: pool, Workers: workers, PublicURL: strings.TrimRight(envx.Get("PUBLIC_URL"), "/"),
		proc:   fmt.Sprintf("%s:%d:%s", host, os.Getpid(), newID("")[:6]),
		active: map[string]context.CancelFunc{},
	}, nil
}

// Dir is where the CI/CD files live.
func (s *Service) Dir() string { return s.st.dir }

// --- repositories --------------------------------------------------------

func (s *Service) Repos(orgID string) ([]RepoView, error) { return s.st.Repos(orgID) }

func (s *Service) Repo(orgID, id string) (RepoView, error) {
	r, err := s.st.Repo(orgID, id)
	if err != nil {
		return RepoView{}, err
	}
	return s.st.repoView(r), nil
}

func (s *Service) CreateRepo(orgID, actor string, in RepoInput) (RepoView, string, error) {
	v, secret, err := s.st.CreateRepo(orgID, in)
	if err == nil {
		s.audit(actor, orgID, "cicd repo criado "+v.Name, "")
	}
	return v, secret, err
}

func (s *Service) UpdateRepo(orgID, id string, in RepoInput) (RepoView, error) {
	return s.st.UpdateRepo(orgID, id, in)
}

func (s *Service) DeleteRepo(orgID, id string) error { return s.st.DeleteRepo(orgID, id) }

func (s *Service) RotateWebhookSecret(orgID, id string) (string, error) {
	return s.st.RotateWebhookSecret(orgID, id)
}

// TestRepo checks access with ls-remote and returns the refs.
func (s *Service) TestRepo(ctx context.Context, orgID, id string) ([]RemoteRef, error) {
	r, err := s.st.Repo(orgID, id)
	if err != nil {
		return nil, err
	}
	refs, err := s.st.LsRemote(ctx, r)
	s.st.noteFetch(r.ID, err)
	if refs == nil {
		refs = []RemoteRef{}
	}
	return refs, err
}

// Refs lists branches and tags from a fresh mirror.
func (s *Service) Refs(ctx context.Context, orgID, id string) ([]RemoteRef, error) {
	r, mirror, err := s.mirror(ctx, orgID, id)
	if err != nil {
		return nil, err
	}
	out, err := s.st.runGit(ctx, r, mirror, time.Minute, "for-each-ref", "--format=%(refname)%09%(objectname)%09%(*objectname)", "refs/heads", "refs/tags")
	if err != nil {
		return nil, err
	}
	refs := []RemoteRef{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 2 {
			continue
		}
		sha := f[1]
		if len(f) > 2 && f[2] != "" {
			sha = f[2]
		}
		switch {
		case strings.HasPrefix(f[0], "refs/heads/"):
			refs = append(refs, RemoteRef{Name: strings.TrimPrefix(f[0], "refs/heads/"), Type: "branch", Commit: sha})
		case strings.HasPrefix(f[0], "refs/tags/"):
			refs = append(refs, RemoteRef{Name: strings.TrimPrefix(f[0], "refs/tags/"), Type: "tag", Commit: sha})
		}
	}
	return refs, nil
}

func (s *Service) mirror(ctx context.Context, orgID, id string) (Repo, string, error) {
	r, err := s.st.Repo(orgID, id)
	if err != nil {
		return Repo{}, "", err
	}
	path, err := s.st.Mirror(ctx, r, 30*time.Second)
	return r, path, err
}

func (s *Service) rev(ctx context.Context, r Repo, mirror, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		ref = r.DefaultBranch
	}
	if ValidCommit(ref) {
		if sha, err := s.st.Resolve(ctx, r, mirror, "", "", ref); err == nil {
			return sha, nil
		}
	}
	return s.st.Resolve(ctx, r, mirror, ref, "", "")
}

// Commits lists commits of a ref.
func (s *Service) Commits(ctx context.Context, orgID, id, ref string, limit, skip int) ([]Commit, error) {
	r, mirror, err := s.mirror(ctx, orgID, id)
	if err != nil {
		return nil, err
	}
	sha, err := s.rev(ctx, r, mirror, ref)
	if err != nil {
		return nil, err
	}
	return s.st.Log(ctx, r, mirror, sha, limit, skip)
}

// Tree lists a folder of a ref.
func (s *Service) Tree(ctx context.Context, orgID, id, ref, dir string) ([]TreeEntry, string, error) {
	r, mirror, err := s.mirror(ctx, orgID, id)
	if err != nil {
		return nil, "", err
	}
	sha, err := s.rev(ctx, r, mirror, ref)
	if err != nil {
		return nil, "", err
	}
	list, err := s.st.Tree(ctx, r, mirror, sha, dir)
	return list, sha, err
}

// File reads a file of a ref.
func (s *Service) File(ctx context.Context, orgID, id, ref, path string) ([]byte, bool, string, error) {
	r, mirror, err := s.mirror(ctx, orgID, id)
	if err != nil {
		return nil, false, "", err
	}
	sha, err := s.rev(ctx, r, mirror, ref)
	if err != nil {
		return nil, false, "", err
	}
	body, truncated, err := s.st.File(ctx, r, mirror, sha, path)
	return body, truncated, sha, err
}

// Compare shows what changed between two refs.
func (s *Service) Compare(ctx context.Context, orgID, id, base, head string) ([]Commit, string, error) {
	r, mirror, err := s.mirror(ctx, orgID, id)
	if err != nil {
		return nil, "", err
	}
	b, err := s.rev(ctx, r, mirror, base)
	if err != nil {
		return nil, "", err
	}
	h, err := s.rev(ctx, r, mirror, head)
	if err != nil {
		return nil, "", err
	}
	return s.st.Compare(ctx, r, mirror, b, h)
}

// --- pipelines -----------------------------------------------------------

func (s *Service) Pipelines(orgID string) ([]PipelineView, error) {
	c, err := s.st.load()
	if err != nil {
		return nil, err
	}
	repos := map[string]Repo{}
	for _, r := range c.Repos {
		repos[r.ID] = r
	}
	last := map[string]*RunView{}
	for _, r := range s.st.allRuns() {
		if _, ok := last[r.PipelineID]; !ok {
			rv := r
			last[r.PipelineID] = &rv
		}
	}
	out := []PipelineView{}
	for _, p := range c.Pipelines {
		if !sameOrg(orgID, p.OrgID) {
			continue
		}
		v := PipelineView{Pipeline: p, LastRun: last[p.ID]}
		if r, ok := repos[p.RepoID]; ok {
			v.RepoName, v.RepoURL = r.Name, r.URL
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

func (s *Service) Pipeline(orgID, id string) (PipelineView, error) {
	list, err := s.Pipelines(orgID)
	if err != nil {
		return PipelineView{}, err
	}
	for _, p := range list {
		if p.ID == id {
			return p, nil
		}
	}
	return PipelineView{}, ErrNotFound
}

func (s *Service) CreatePipeline(orgID, actor string, in PipelineInput) (Pipeline, error) {
	if err := s.checkHost(in.HostID); err != nil {
		return Pipeline{}, err
	}
	p, err := s.st.CreatePipeline(orgID, in)
	if err == nil {
		s.audit(actor, orgID, "cicd pipeline criada "+p.Name, "")
	}
	return p, err
}

func (s *Service) UpdatePipeline(orgID, id string, in PipelineInput) (Pipeline, error) {
	if err := s.checkHost(in.HostID); err != nil {
		return Pipeline{}, err
	}
	return s.st.UpdatePipeline(orgID, id, in)
}

func (s *Service) DeletePipeline(orgID, id string) error {
	for _, r := range s.st.allRuns() {
		if r.PipelineID == id && r.Active() {
			return errors.New("a pipeline tem execução em andamento: cancele antes")
		}
	}
	if list, err := s.Previews(orgID); err == nil {
		for _, p := range list {
			if p.PipelineID == id && p.Status != PreviewRemoved {
				if _, err := s.RemovePreview(context.Background(), orgID, p.ID, "dockpilot", "pipeline apagada"); err != nil {
					return fmt.Errorf("preview do PR #%d: %w", p.PR, err)
				}
			}
		}
	}
	return s.st.DeletePipeline(orgID, id)
}

func (s *Service) checkHost(id *string) error {
	if id == nil || strings.TrimSpace(*id) == "" || s.Pool == nil {
		return nil
	}
	for _, h := range s.Pool.List() {
		if h.ID == strings.TrimSpace(*id) {
			return nil
		}
	}
	return fmt.Errorf("host %q não existe", *id)
}

// SpecPreview is the pipeline a ref would run and where it came from.
type SpecPreview struct {
	Source string   `json:"source"`
	Path   string   `json:"path,omitempty"`
	Commit string   `json:"commit,omitempty"`
	YAML   string   `json:"yaml"`
	Spec   *Spec    `json:"spec,omitempty"`
	Errors []string `json:"errors"`
}

// EffectiveSpec reads the pipeline file at ref, falling back to the panel.
func (s *Service) EffectiveSpec(ctx context.Context, orgID, id, ref string) (SpecPreview, error) {
	p, err := s.st.Pipeline(orgID, id)
	if err != nil {
		return SpecPreview{}, err
	}
	out := SpecPreview{Errors: []string{}}
	r, mirror, err := s.mirror(ctx, orgID, p.RepoID)
	if err == nil {
		if sha, err := s.rev(ctx, r, mirror, ref); err == nil {
			out.Commit = sha
			for _, path := range configCandidates(p.ConfigPath) {
				if body, _, err := s.st.File(ctx, r, mirror, sha, path); err == nil {
					out.Source, out.Path, out.YAML = "repo", path, string(body)
					break
				}
			}
		} else {
			out.Errors = append(out.Errors, err.Error())
		}
	} else {
		out.Errors = append(out.Errors, err.Error())
	}
	if out.Source == "" && p.SpecYAML != "" {
		out.Source, out.YAML = "painel", p.SpecYAML
	}
	if out.Source == "" {
		out.Source = "nenhum"
		out.Errors = append(out.Errors, "sem "+p.ConfigPath+" no repositório e sem passos no painel")
		return out, nil
	}
	sp, err := ParseSpec([]byte(out.YAML))
	if err != nil {
		out.Errors = append(out.Errors, err.Error())
	} else {
		out.Spec = sp
	}
	return out, nil
}

func configCandidates(path string) []string {
	if path == "" {
		path = ".dockpilot.yml"
	}
	list := []string{path}
	switch {
	case strings.HasSuffix(path, ".yml"):
		list = append(list, strings.TrimSuffix(path, ".yml")+".yaml")
	case strings.HasSuffix(path, ".yaml"):
		list = append(list, strings.TrimSuffix(path, ".yaml")+".yml")
	}
	return list
}

// --- runs ----------------------------------------------------------------

// Enqueue queues a run. Automatic triggers (webhook, poll) skip a commit
// that already has an active run of the same pipeline.
// ErrOff is returned while the Pipelines are turned off.
var ErrOff = errors.New("as pipelines estão desligadas: um admin liga em Organização → Entrega")

func (s *Service) on() bool { return s.Enabled == nil || s.Enabled() }

func (s *Service) Enqueue(orgID string, t Trigger) (Run, bool, error) {
	if !s.on() {
		return Run{}, false, ErrOff
	}
	if envx.ReadOnly() {
		return Run{}, false, errors.New("modo somente leitura (DOCKERPILOT_READONLY)")
	}
	p, err := s.st.Pipeline(orgID, t.PipelineID)
	if err != nil {
		return Run{}, false, err
	}
	repo, err := s.st.Repo("", p.RepoID)
	if err != nil {
		return Run{}, false, errors.New("repositório da pipeline não existe mais")
	}
	t.Ref = strings.TrimSpace(t.Ref)
	t.Commit = strings.ToLower(strings.TrimSpace(t.Commit))
	if t.Commit != "" && !ValidCommit(t.Commit) {
		return Run{}, false, errors.New("commit inválido")
	}
	if t.RefType == "" {
		t.RefType = "branch"
	}
	switch t.RefType {
	case "branch", "tag":
		if t.Ref == "" {
			if t.RefType == "tag" {
				return Run{}, false, errors.New("informe a tag")
			}
			t.Ref = repo.DefaultBranch
		}
		if !ValidRefName(t.Ref) {
			return Run{}, false, errors.New("ref inválida")
		}
	case "pr":
		if t.PRNumber <= 0 || t.Commit == "" {
			return Run{}, false, errors.New("PR sem número ou commit")
		}
		t.Ref = "pr-" + strconv.Itoa(t.PRNumber)
	default:
		return Run{}, false, errors.New("tipo de ref inválido")
	}
	vars, err := CleanVars(t.Vars)
	if err != nil {
		return Run{}, false, err
	}
	automatic := t.Trigger == "webhook" || t.Trigger == "poll"
	if automatic && t.Commit != "" {
		for _, r := range s.st.allRuns() {
			if r.PipelineID == p.ID && r.Active() && strings.HasPrefix(r.Commit, t.Commit) && !r.DeployOnly {
				return r, false, nil
			}
		}
	}
	var number int
	err = s.st.update(func(c *config) error {
		c.Seq[p.ID]++
		number = c.Seq[p.ID]
		if t.Commit != "" && (t.RefType == "branch" || t.RefType == "tag") {
			for i := range c.Pipelines {
				if c.Pipelines[i].ID == p.ID {
					if c.Pipelines[i].LastSeen == nil {
						c.Pipelines[i].LastSeen = map[string]string{}
					}
					c.Pipelines[i].LastSeen[t.RefType+":"+t.Ref] = t.Commit
				}
			}
		}
		return nil
	})
	if err != nil {
		return Run{}, false, err
	}
	trigger := t.Trigger
	if trigger == "" {
		trigger = "manual"
	}
	run := Run{
		ID: newID("run_"), Number: number, PipelineID: p.ID, PipelineName: p.Name, OrgID: p.OrgID, RepoID: p.RepoID,
		Ref: t.Ref, RefType: t.RefType, Commit: t.Commit, CommitMessage: clip(t.Message, 200), Author: clip(t.Author, 100),
		PRNumber: t.PRNumber, Preview: t.Preview && t.RefType == "pr", BaseRef: t.BaseRef, Trigger: trigger, Actor: t.Actor, Status: StatusQueued,
		DeployOnly: t.DeployOnly, SourceRunID: t.SourceRunID, HostID: p.HostID, Vars: vars,
		Steps:     []StepState{{Name: "checkout", Kind: "checkout", Status: StepPending}},
		CreatedAt: time.Now().UTC(),
	}
	if err := s.st.saveRun(&run); err != nil {
		return Run{}, false, err
	}
	s.st.prune()
	what := run.Ref
	if run.Commit != "" {
		what += "@" + shortSHA(run.Commit)
	}
	s.audit(t.Actor, p.OrgID, fmt.Sprintf("cicd execução #%d de %s na fila", run.Number, p.Name), "trigger:"+trigger+" ref:"+what)
	return run, true, nil
}

// Runs lists runs, newest first.
func (s *Service) Runs(orgID, pipelineID, status string, limit int) []Run {
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	out := []Run{}
	for _, r := range s.st.allRuns() {
		if !sameOrg(orgID, r.OrgID) || (pipelineID != "" && r.PipelineID != pipelineID) {
			continue
		}
		if status != "" && r.Status != status && !(status == "active" && r.Active()) {
			continue
		}
		out = append(out, r)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func (s *Service) Run(orgID, id string) (Run, error) {
	r, err := s.st.Run(id)
	if err != nil {
		return Run{}, err
	}
	if !sameOrg(orgID, r.OrgID) {
		return Run{}, ErrNotFound
	}
	return r, nil
}

// LogChunk is a slice of a run's log.
type LogChunk struct {
	Text   string `json:"text"`
	Offset int64  `json:"offset"`
	Next   int64  `json:"next"`
	Size   int64  `json:"size"`
	Done   bool   `json:"done"`
	Status string `json:"status"`
}

// Log reads up to 256 KB of the log from offset.
func (s *Service) Log(orgID, id string, offset int64) (LogChunk, error) {
	r, err := s.Run(orgID, id)
	if err != nil {
		return LogChunk{}, err
	}
	out := LogChunk{Offset: offset, Next: offset, Done: r.Finished(), Status: r.Status}
	f, err := os.Open(s.st.logPath(id))
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return out, err
	}
	defer f.Close()
	info, _ := f.Stat()
	if info != nil {
		out.Size = info.Size()
	}
	if offset < 0 || offset > out.Size {
		offset = 0
		out.Offset = 0
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return out, err
	}
	buf, _ := io.ReadAll(io.LimitReader(f, 256*1024))
	out.Text = string(buf)
	out.Next = offset + int64(len(buf))
	if out.Next < out.Size {
		out.Done = false
	}
	return out, nil
}

// Cancel stops a queued or running run.
func (s *Service) Cancel(orgID, id, actor string) (Run, error) {
	r, err := s.Run(orgID, id)
	if err != nil {
		return Run{}, err
	}
	if r.Finished() {
		return r, errors.New("a execução já terminou")
	}
	if r.Status == StatusQueued {
		// Take the claim so no executor starts it, then mark it.
		if f, err := os.OpenFile(filepath.Join(s.st.runsDir(), id+".claim"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err == nil {
			_ = f.Close()
			r.Status, r.CancelledBy, r.FinishedAt = StatusCancelled, actor, time.Now().UTC()
			r.Error = "cancelada antes de começar"
			for i := range r.Steps {
				if r.Steps[i].Status == StepPending {
					r.Steps[i].Status = StepCancelled
				}
			}
			_ = s.st.saveRun(&r)
			s.audit(actor, r.OrgID, fmt.Sprintf("cicd execução #%d de %s cancelada", r.Number, r.PipelineName), "")
			return r, nil
		}
	}
	if err := s.st.signal(id, "cancel", actor); err != nil {
		return r, err
	}
	s.mu.Lock()
	cancel := s.active[id]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.audit(actor, r.OrgID, fmt.Sprintf("cicd pedido de cancelamento da execução #%d de %s", r.Number, r.PipelineName), "")
	return r, nil
}

// Approve lets a run waiting for approval go on to deploy. The person who
// started the run cannot approve it unless they are an admin.
func (s *Service) Approve(orgID, id, actor, role string) (Run, error) {
	r, err := s.Run(orgID, id)
	if err != nil {
		return Run{}, err
	}
	if r.Status != StatusWaiting {
		return r, errors.New("a execução não está aguardando aprovação")
	}
	if actor != "" && strings.EqualFold(actor, r.Actor) && role != "" && rbac.Rank(role) < rbac.Rank(rbac.RoleAdmin) {
		return r, errors.New("quem iniciou a execução não pode aprová-la: peça a outra pessoa ou a um admin")
	}
	if err := s.st.signal(id, "approve", actor); err != nil {
		return r, err
	}
	s.audit(actor, r.OrgID, fmt.Sprintf("cicd execução #%d de %s aprovada", r.Number, r.PipelineName), "commit:"+shortSHA(r.Commit))
	return r, nil
}

// Retry queues the same pipeline, ref and commit again.
func (s *Service) Retry(orgID, id, actor string) (Run, error) {
	r, err := s.Run(orgID, id)
	if err != nil {
		return Run{}, err
	}
	run, _, err := s.Enqueue(orgID, Trigger{
		PipelineID: r.PipelineID, Ref: r.Ref, RefType: r.RefType, Commit: r.Commit,
		PRNumber: r.PRNumber, Preview: r.Preview, BaseRef: r.BaseRef, Message: r.CommitMessage, Author: r.Author, Trigger: "retry", Actor: actor,
		DeployOnly: r.DeployOnly, SourceRunID: r.SourceRunID, Vars: r.Vars,
	})
	return run, err
}

// Redeploy ships what an earlier successful run built again: the way back
// to any previous version.
func (s *Service) Redeploy(orgID, id, actor string) (Run, error) {
	return s.redeploy(orgID, id, actor, "redeploy")
}

func (s *Service) redeploy(orgID, id, actor, trigger string) (Run, error) {
	r, err := s.Run(orgID, id)
	if err != nil {
		return Run{}, err
	}
	if r.Status != StatusSuccess || r.Commit == "" {
		return Run{}, errors.New("só uma execução que terminou com sucesso pode ser reimplantada")
	}
	src := r
	if r.DeployOnly && r.SourceRunID != "" {
		if orig, err := s.Run(orgID, r.SourceRunID); err == nil {
			src = orig
		}
	}
	run, _, err := s.Enqueue(orgID, Trigger{
		PipelineID: r.PipelineID, Ref: r.Ref, RefType: r.RefType, Commit: r.Commit,
		PRNumber: r.PRNumber, Preview: r.Preview, BaseRef: r.BaseRef, Message: r.CommitMessage, Author: r.Author, Trigger: trigger, Actor: actor,
		DeployOnly: true, SourceRunID: src.ID, Vars: r.Vars,
	})
	return run, err
}

// Overview sums up the last 24 hours.
func (s *Service) Overview(orgID string) Overview {
	ov := Overview{Recent: []RunView{}}
	if c, err := s.st.load(); err == nil {
		for _, r := range c.Repos {
			if sameOrg(orgID, r.OrgID) {
				ov.Repos++
			}
		}
		for _, p := range c.Pipelines {
			if sameOrg(orgID, p.OrgID) {
				ov.Pipelines++
			}
		}
	}
	since := time.Now().Add(-24 * time.Hour)
	var total float64
	var timed int
	for _, r := range s.st.allRuns() {
		if !sameOrg(orgID, r.OrgID) {
			continue
		}
		switch r.Status {
		case StatusRunning:
			ov.Running++
		case StatusQueued:
			ov.Queued++
		case StatusWaiting:
			ov.Waiting++
		}
		if len(ov.Recent) < 15 {
			ov.Recent = append(ov.Recent, r)
		}
		if r.CreatedAt.Before(since) {
			continue
		}
		ov.Runs24h++
		switch r.Status {
		case StatusSuccess:
			ov.Success24h++
		case StatusFailed, StatusRolledBack:
			ov.Failed24h++
		}
		for _, d := range r.Deploys {
			if d.Healthy {
				ov.Deploys24h++
			}
		}
		if r.DurationSecs > 0 {
			total += r.DurationSecs
			timed++
		}
	}
	if done := ov.Success24h + ov.Failed24h; done > 0 {
		ov.SuccessRate = float64(ov.Success24h) / float64(done)
	}
	if timed > 0 {
		ov.AvgDurationSecs = total / float64(timed)
	}
	return ov
}

// --- webhook -------------------------------------------------------------

// WebhookResult says what a webhook delivery did.
type WebhookResult struct {
	Event   string   `json:"event"`
	Ref     string   `json:"ref,omitempty"`
	Commit  string   `json:"commit,omitempty"`
	Queued  []string `json:"queued"`
	Ignored string   `json:"ignored,omitempty"`
	Warning string   `json:"warning,omitempty"`
}

// Webhook verifies and handles a delivery for one repository.
func (s *Service) Webhook(repoID string, h http.Header, body []byte) (WebhookResult, error) {
	res := WebhookResult{Queued: []string{}}
	if !s.on() {
		return res, ErrOff
	}
	r, err := s.st.Repo("", repoID)
	if err != nil {
		return res, ErrNotFound
	}
	secret, err := s.st.open("hook|"+r.ID, r.WebhookSecret)
	if err != nil {
		return res, err
	}
	if err := VerifyWebhook(h, body, secret); err != nil {
		return res, err
	}
	ev := ParseWebhook(h, body)
	res.Event, res.Ref, res.Commit = ev.Kind, ev.Ref, ev.Commit
	switch ev.Kind {
	case "ping":
		return res, nil
	case "ignored":
		res.Ignored = ev.Reason
		return res, nil
	case "pr_closed":
		n := 0
		if c, err := s.st.load(); err == nil {
			for _, p := range c.Previews {
				if p.RepoID == r.ID && p.PR == ev.PRNumber && p.Status != PreviewRemoved {
					n++
				}
			}
		}
		res.Ignored = ev.Reason
		if n > 0 {
			res.Ignored = fmt.Sprintf("%s: removendo %d preview(s)", ev.Reason, n)
			go s.closePreviews(r.ID, ev.PRNumber, ev.Reason)
		}
		return res, nil
	}
	if len(ev.Repos) > 0 {
		match := false
		for _, u := range ev.Repos {
			if sameRepoURL(u, r.URL) {
				match = true
				break
			}
		}
		if !match {
			res.Warning = "o repositório do evento não bate com a url cadastrada; confira o webhook"
		}
	}
	c, err := s.st.load()
	if err != nil {
		return res, err
	}
	for _, p := range c.Pipelines {
		if p.RepoID != r.ID || !p.Wants(ev) {
			continue
		}
		t := Trigger{
			PipelineID: p.ID, Ref: ev.Ref, RefType: ev.RefType, Commit: ev.Commit, PRNumber: ev.PRNumber,
			BaseRef: ev.BaseRef, Preview: p.WantsPreview(ev),
			Message: ev.Message, Author: ev.Author, Trigger: "webhook", Actor: "webhook:" + r.Provider,
		}
		if ev.RefType == "pr" && p.Previews && ev.Fork {
			res.Warning = strings.TrimSpace(res.Warning + "; " + p.Name + ": PR de fork roda os testes sem preview")
		}
		run, created, err := s.Enqueue("", t)
		if err != nil {
			res.Warning = strings.TrimSpace(res.Warning + "; " + p.Name + ": " + err.Error())
			continue
		}
		if created {
			res.Queued = append(res.Queued, run.ID)
		}
	}
	if len(res.Queued) == 0 && res.Ignored == "" {
		res.Ignored = "nenhuma pipeline deste repositório quer " + ev.RefType + " " + ev.Ref
	}
	return res, nil
}

// --- polling -------------------------------------------------------------

func (s *Service) pollLoop(ctx context.Context) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.pollOnce(ctx)
		}
	}
}

func (s *Service) pollOnce(ctx context.Context) {
	if envx.ReadOnly() || !s.on() {
		return
	}
	c, err := s.st.load()
	if err != nil {
		return
	}
	if time.Since(s.lastExpire) > 10*time.Minute {
		s.lastExpire = time.Now()
		s.expirePreviews(c)
	}
	s.fireSchedules(time.Now())
	repos := map[string]Repo{}
	for _, r := range c.Repos {
		repos[r.ID] = r
	}
	now := time.Now()
	for _, p := range c.Pipelines {
		if !p.Enabled || p.PollSeconds <= 0 || now.Sub(p.LastPollAt) < time.Duration(p.PollSeconds)*time.Second {
			continue
		}
		r, ok := repos[p.RepoID]
		if !ok {
			continue
		}
		refs, err := s.st.LsRemote(ctx, r)
		if err != nil {
			s.st.noteFetch(r.ID, err)
		}
		var fire []Trigger
		_ = s.st.update(func(c *config) error {
			for i := range c.Pipelines {
				cp := &c.Pipelines[i]
				if cp.ID != p.ID {
					continue
				}
				cp.LastPollAt = time.Now().UTC()
				if err != nil {
					return nil
				}
				first := cp.LastSeen == nil
				if first {
					cp.LastSeen = map[string]string{}
				}
				for _, ref := range refs {
					ev := HookEvent{RefType: ref.Type, Ref: ref.Name}
					if !cp.Wants(ev) {
						continue
					}
					key := ref.Type + ":" + ref.Name
					if cp.LastSeen[key] == ref.Commit {
						continue
					}
					cp.LastSeen[key] = ref.Commit
					if !first {
						fire = append(fire, Trigger{PipelineID: cp.ID, Ref: ref.Name, RefType: ref.Type, Commit: ref.Commit, Trigger: "poll", Actor: "polling"})
					}
				}
			}
			return nil
		})
		for _, t := range fire {
			_, _, _ = s.Enqueue("", t)
		}
	}
}

func (s *Service) audit(actor, orgID, action, detail string) {
	if s.Audit == nil {
		return
	}
	_ = s.Audit.Append(audit.Event{At: time.Now().UTC(), Actor: actor, OrgID: orgID, Action: action, Status: 200, Detail: detail})
}
