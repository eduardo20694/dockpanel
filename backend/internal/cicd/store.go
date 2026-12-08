package cicd

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"dockerpilot/internal/envx"
)

// Sealer encrypts values at rest (the vault implements it).
type Sealer interface {
	Seal(aad string, plain []byte) (string, error)
	Unseal(aad, sealed string) ([]byte, error)
}

var (
	ErrNotFound    = errors.New("app não encontrada")
	ErrRunNotFound = errors.New("execução não encontrada")
)

const maxRunsPerApp = 50

var (
	appIDRE = regexp.MustCompile(`^app_[0-9a-f]{16}$`)
	runIDRE = regexp.MustCompile(`^run_[0-9a-f]{16}$`)
)

// ValidAppID and ValidRunID check ids that arrive in URLs.
func ValidAppID(id string) bool { return appIDRE.MatchString(id) }
func ValidRunID(id string) bool { return runIDRE.MatchString(id) }

// Store keeps apps in <dir>/apps.json and runs in <dir>/runs.
type Store struct {
	mu   sync.Mutex
	dir  string
	seal Sealer
	apps map[string]*App
	runs map[string]*Run
	// deliveries caches <dir>/deliveries/<app>.json, loaded on first use.
	deliveries map[string][]Delivery
	// jobRuns caches <dir>/jobs/<app>.json the same way.
	jobRuns map[string][]JobRun
}

type appsDoc struct {
	Apps []*App `json:"apps"`
}

// Open loads the store and marks runs that were cut by a restart as failed.
func Open(dir string, seal Sealer) (*Store, error) {
	return open(dir, seal, true)
}

// OpenSnapshot loads the store for reading (the MCP process). It never
// changes run state, since the server may be running them right now. With
// the vault (seal may be nil) it opens the app variables as the panel does.
func OpenSnapshot(dir string, seal Sealer) (*Store, error) {
	return open(dir, seal, false)
}

func open(dir string, seal Sealer, recover bool) (*Store, error) {
	if dir == "" {
		dir = filepath.Join(envx.DataDir(), "cicd")
	}
	s := &Store{dir: dir, seal: seal, apps: map[string]*App{}, runs: map[string]*Run{}, deliveries: map[string][]Delivery{},
		jobRuns: map[string][]JobRun{}}
	if recover {
		for _, d := range []string{dir, s.runsDir(), filepath.Join(dir, "work"), s.SrcDir(), s.InboxDir(), s.deliveriesDir(),
			s.jobsDir()} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				return nil, err
			}
		}
	}
	raw, err := readFileShared(filepath.Join(dir, "apps.json"))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if len(raw) > 0 {
		var doc appsDoc
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, err
		}
		for _, a := range doc.Apps {
			if a != nil && ValidAppID(a.ID) {
				s.openEnv(a)
				s.apps[a.ID] = a
			}
		}
	}
	entries, _ := os.ReadDir(s.runsDir())
	now := time.Now().UTC()
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".json") || !ValidRunID(strings.TrimSuffix(name, ".json")) {
			continue
		}
		raw, err := readFileShared(filepath.Join(s.runsDir(), name))
		if err != nil {
			continue
		}
		var r Run
		if json.Unmarshal(raw, &r) != nil || !ValidRunID(r.ID) {
			continue
		}
		if recover && !r.Status.Done() {
			r.Status = StatusFailed
			r.Error = "interrompido: o servidor reiniciou durante a execução"
			r.EndedAt = &now
			for i := range r.Steps {
				switch r.Steps[i].Status {
				case StatusRunning:
					r.Steps[i].Status = StatusFailed
					r.Steps[i].EndedAt = &now
				case StatusPending:
					r.Steps[i].Status = StatusSkipped
				}
			}
			_ = s.writeRun(&r)
		}
		rr := r
		s.runs[r.ID] = &rr
	}
	if recover {
		s.recoverJobRuns()
		// Work folders of interrupted runs and jobs.
		if entries, err := os.ReadDir(filepath.Join(dir, "work")); err == nil {
			for _, e := range entries {
				_ = os.RemoveAll(filepath.Join(dir, "work", e.Name()))
			}
		}
	}
	return s, nil
}

func (s *Store) runsDir() string { return filepath.Join(s.dir, "runs") }

// Dir is the store folder.
func (s *Store) Dir() string { return s.dir }

// InboxDir receives requests from the MCP process.
func (s *Store) InboxDir() string { return filepath.Join(s.dir, "inbox") }

var srcDirRE = regexp.MustCompile(`^/[A-Za-z0-9._/-]{1,200}$`)

// SrcDir keeps the checkouts of compose apps. Their bind mounts point inside
// it, so the Docker daemon has to see it at the same path. With the panel in
// a container, DOCKERPILOT_CICD_SRC_DIR names a folder mounted at the same
// path on the host and in the container.
func (s *Store) SrcDir() string {
	if v := strings.TrimSpace(envx.Get("CICD_SRC_DIR")); srcDirRE.MatchString(v) && !strings.Contains(v, "..") && path.Clean(v) != "/" {
		return path.Clean(v)
	}
	return filepath.Join(s.dir, "src")
}

// LogPath is the log file of a run.
func (s *Store) LogPath(runID string) string {
	if !ValidRunID(runID) {
		return ""
	}
	return filepath.Join(s.runsDir(), runID+".log")
}

func newID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func randomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// ---------------------------------------------------------------------------
// Sealed values

func credAAD(id string) string    { return "cicd|" + id + "|credential" }
func webhookAAD(id string) string { return "cicd|" + id + "|webhook" }
func envAAD(id string) string     { return "cicd|" + id + "|env" }

// openEnv loads variables kept sealed on disk. With a missing or different
// key they stay sealed: deploys stop with a clear error instead of running
// without them, and the next save writes the sealed copy back untouched.
func (s *Store) openEnv(a *App) {
	if a.EnvSealed == "" {
		return
	}
	raw, err := s.openValue(envAAD(a.ID), a.EnvSealed)
	if err != nil {
		return
	}
	var env map[string]string
	if json.Unmarshal([]byte(raw), &env) != nil {
		return
	}
	a.Env, a.EnvSealed = env, ""
}

// ErrEnvLocked: the app's variables are sealed with another vault key.
var ErrEnvLocked = errors.New("as variáveis da app estão cifradas com outra chave: suba o painel com a mesma DOCKERPILOT_SECRETS_KEY (ou regrave as variáveis)")

func (s *Store) sealValue(aad, v string) string {
	if v == "" {
		return ""
	}
	if s.seal != nil {
		if box, err := s.seal.Seal(aad, []byte(v)); err == nil {
			return "sealed:" + box
		}
	}
	// No vault key: the file is 0600 inside the data folder, like gitops.
	return "plain:" + v
}

func (s *Store) openValue(aad, stored string) (string, error) {
	switch {
	case stored == "":
		return "", nil
	case strings.HasPrefix(stored, "sealed:"):
		if s.seal == nil {
			return "", errors.New("valor cifrado: defina DOCKERPILOT_SECRETS_KEY")
		}
		b, err := s.seal.Unseal(aad, strings.TrimPrefix(stored, "sealed:"))
		if err != nil {
			return "", err
		}
		return string(b), nil
	case strings.HasPrefix(stored, "plain:"):
		return strings.TrimPrefix(stored, "plain:"), nil
	default:
		return stored, nil
	}
}

// Credential returns the repository credential in clear.
func (s *Store) Credential(a *App) (string, error) {
	return s.openValue(credAAD(a.ID), a.Repo.Credential)
}

// WebhookSecret returns the webhook secret in clear.
func (s *Store) WebhookSecret(a *App) (string, error) {
	return s.openValue(webhookAAD(a.ID), a.WebhookSecret)
}

// ---------------------------------------------------------------------------
// Apps

func copyApp(a *App) *App {
	c := *a
	if a.Env != nil {
		c.Env = make(map[string]string, len(a.Env))
		for k, v := range a.Env {
			c.Env[k] = v
		}
	}
	if a.Build.Args != nil {
		c.Build.Args = make(map[string]string, len(a.Build.Args))
		for k, v := range a.Build.Args {
			c.Build.Args[k] = v
		}
	}
	c.Deploy.Domains = append([]string(nil), a.Deploy.Domains...)
	c.Deploy.Volumes = append([]Volume(nil), a.Deploy.Volumes...)
	c.Repo.WatchPaths = append([]string(nil), a.Repo.WatchPaths...)
	c.Access.AllowIPs = append([]string(nil), a.Access.AllowIPs...)
	c.Jobs = append([]Job(nil), a.Jobs...)
	if a.ConfigAt != nil {
		at := *a.ConfigAt
		c.ConfigAt = &at
	}
	if a.Current != nil {
		cur := *a.Current
		c.Current = &cur
	}
	if a.Previews != nil {
		c.Previews = make(map[string]*Release, len(a.Previews))
		for k, v := range a.Previews {
			if v != nil {
				p := *v
				c.Previews[k] = &p
			}
		}
	}
	if a.PRComments != nil {
		c.PRComments = make(map[string]string, len(a.PRComments))
		for k, v := range a.PRComments {
			c.PRComments[k] = v
		}
	}
	return &c
}

// View strips secrets and adds the last run.
func (s *Store) View(a *App) AppView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.viewLocked(a)
}

func (s *Store) viewLocked(a *App) AppView {
	c := copyApp(a)
	v := AppView{
		HasCredential:     c.Repo.Credential != "",
		HasWebhookSecret:  c.WebhookSecret != "",
		HasDeployToken:    c.DeployTokenHash != "",
		HasAccessPassword: c.AccessSecret != "",
		EnvLocked:         c.EnvSealed != "",
	}
	c.Repo.Credential = ""
	c.WebhookSecret = ""
	c.DeployTokenHash = ""
	c.EnvSealed = ""
	c.AccessSecret, c.AccessHash = "", ""
	c.PRComments = nil // bookkeeping for the Git host
	v.App = *c
	var last *Run
	for _, r := range s.runs {
		if r.AppID == a.ID && r.Preview == 0 && (last == nil || r.Number > last.Number) {
			last = r
		}
	}
	if last != nil {
		v.LastRun = copyRun(last)
	}
	return v
}

// List returns the apps of org ("" = every org), by name.
func (s *Store) List(org string) []AppView {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []AppView{}
	for _, a := range s.apps {
		if org != "" && a.OrgID != org {
			continue
		}
		out = append(out, s.viewLocked(a))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Get returns a copy of app id in org ("" = any org).
func (s *Store) Get(org, id string) (*App, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.apps[id]
	if !ok || (org != "" && a.OrgID != org) {
		return nil, ErrNotFound
	}
	return copyApp(a), nil
}

// RepoInput changes where the source comes from.
type RepoInput struct {
	URL          *string   `json:"url"`
	Branch       *string   `json:"branch"`
	Path         *string   `json:"path"`
	Credential   *string   `json:"credential"` // "" removes it
	Provider     *string   `json:"provider"`
	ReportStatus *bool     `json:"reportStatus"`
	WatchPaths   *[]string `json:"watchPaths"`
}

// AppInput creates or changes an app; nil fields stay as they are.
type AppInput struct {
	Name        *string            `json:"name"`
	Description *string            `json:"description"`
	HostID      *string            `json:"hostId"`
	Repo        *RepoInput         `json:"repo"`
	Build       *BuildSpec         `json:"build"`
	Deploy      *DeploySpec        `json:"deploy"`
	Preview     *PreviewSpec       `json:"preview"`
	Access      *AccessSpec        `json:"access"`
	Env         *map[string]string `json:"env"`
	AutoDeploy  *bool              `json:"autoDeploy"`
	Jobs        *[]Job             `json:"jobs"`
}

func applyInput(a *App, in AppInput) (cred *string) {
	if in.Name != nil {
		a.Name = *in.Name
	}
	if in.Description != nil {
		a.Description = *in.Description
	}
	if in.HostID != nil {
		a.HostID = strings.TrimSpace(*in.HostID)
	}
	if in.Repo != nil {
		if in.Repo.URL != nil {
			a.Repo.URL = *in.Repo.URL
		}
		if in.Repo.Branch != nil {
			a.Repo.Branch = *in.Repo.Branch
		}
		if in.Repo.Path != nil {
			a.Repo.Path = *in.Repo.Path
		}
		if in.Repo.Provider != nil {
			a.Repo.Provider = *in.Repo.Provider
		}
		if in.Repo.ReportStatus != nil {
			a.Repo.ReportStatus = *in.Repo.ReportStatus
		}
		if in.Repo.WatchPaths != nil {
			a.Repo.WatchPaths = append([]string(nil), (*in.Repo.WatchPaths)...)
		}
		cred = in.Repo.Credential
	}
	if in.Build != nil {
		a.Build = *in.Build
	}
	if in.Deploy != nil {
		a.Deploy = *in.Deploy
	}
	if in.Preview != nil {
		a.Preview = *in.Preview
	}
	if in.Access != nil {
		a.Access = *in.Access
		a.Access.AllowIPs = append([]string(nil), in.Access.AllowIPs...)
	}
	if in.Env != nil {
		a.Env = map[string]string{}
		for k, v := range *in.Env {
			a.Env[strings.TrimSpace(k)] = v
		}
		a.EnvSealed = "" // new variables replace any copy the key could not open
	}
	if in.AutoDeploy != nil {
		a.AutoDeploy = *in.AutoDeploy
	}
	if in.Jobs != nil {
		a.Jobs = append([]Job(nil), (*in.Jobs)...)
	}
	return cred
}

func checkCredential(c string) error {
	if len(c) > 16<<10 {
		return errors.New("credencial muito grande")
	}
	if strings.Contains(c, "BEGIN") {
		return nil // SSH deploy key
	}
	if strings.ContainsAny(c, "\x00\r\n") {
		return errors.New("credencial inválida")
	}
	return nil
}

// panelHost is the panel's own host name, which no app may claim.
func panelHost() string {
	raw := envx.Get("PUBLIC_URL")
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// checkUniqueLocked keeps names and domains unique across every org: they
// share containers, images and the proxy on the host.
func (s *Store) checkUniqueLocked(a *App) error {
	ph := panelHost()
	for _, d := range a.Deploy.Domains {
		if d == ph {
			return errors.New("esse domínio é o do próprio painel")
		}
	}
	for _, o := range s.apps {
		if o.ID == a.ID {
			continue
		}
		if o.Name == a.Name {
			return errors.New("já existe uma app com esse nome")
		}
		for _, d := range a.Deploy.Domains {
			for _, od := range o.Deploy.Domains {
				if d == od {
					return errors.New("o domínio " + d + " já está em uso por outra app")
				}
			}
			if o.Preview.Domain != "" && strings.HasSuffix(d, "."+o.Preview.Domain) {
				return errors.New("o domínio " + d + " fica dentro do domínio de preview de outra app")
			}
		}
		if a.Preview.Domain != "" && a.Preview.Domain == o.Preview.Domain {
			return errors.New("domínio de preview já usado por outra app")
		}
	}
	return nil
}

// Create adds an app and returns it with its webhook secret in clear (shown once).
func (s *Store) Create(org, actor string, in AppInput) (*App, string, error) {
	a := &App{}
	cred := applyInput(a, in)
	if err := Normalize(a); err != nil {
		return nil, "", err
	}
	if org == "" {
		org = "default"
	}
	a.ID = newID("app_")
	a.OrgID = org
	a.CreatedBy = actor
	a.CreatedAt = time.Now().UTC()
	a.UpdatedAt = a.CreatedAt
	a.NextRun = 1
	if cred != nil && *cred != "" {
		if err := checkCredential(*cred); err != nil {
			return nil, "", err
		}
		a.Repo.Credential = s.sealValue(credAAD(a.ID), strings.TrimSpace(*cred)+credSuffix(*cred))
	}
	secret := "whsec_" + randomToken(24)
	a.WebhookSecret = s.sealValue(webhookAAD(a.ID), secret)
	if err := s.ensureAccessSecret(a); err != nil {
		return nil, "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.checkUniqueLocked(a); err != nil {
		return nil, "", err
	}
	s.apps[a.ID] = a
	if err := s.flushLocked(); err != nil {
		delete(s.apps, a.ID)
		return nil, "", err
	}
	return copyApp(a), secret, nil
}

// credSuffix keeps the final newline an SSH key needs.
func credSuffix(c string) string {
	if strings.Contains(c, "BEGIN") {
		return "\n"
	}
	return ""
}

// Update changes an app.
func (s *Store) Update(org, id string, in AppInput) (*App, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.apps[id]
	if !ok || (org != "" && cur.OrgID != org) {
		return nil, ErrNotFound
	}
	next := copyApp(cur)
	cred := applyInput(next, in)
	if next.Name != cur.Name {
		return nil, errors.New("o nome não muda depois de criado: ele nomeia containers, imagens e segredos")
	}
	if err := Normalize(next); err != nil {
		return nil, err
	}
	if cur.Current != nil {
		if next.HostID != cur.HostID {
			return nil, errors.New("para mudar de host, remova a app e crie de novo no outro host")
		}
		if (next.Build.Type == BuildCompose) != (cur.Build.Type == BuildCompose) {
			return nil, errors.New("para trocar entre compose e container, remova a app e crie de novo")
		}
	}
	if cred != nil {
		if *cred == "" {
			next.Repo.Credential = ""
		} else {
			if err := checkCredential(*cred); err != nil {
				return nil, err
			}
			next.Repo.Credential = s.sealValue(credAAD(id), strings.TrimSpace(*cred)+credSuffix(*cred))
		}
	}
	if err := s.checkUniqueLocked(next); err != nil {
		return nil, err
	}
	if err := s.ensureAccessSecret(next); err != nil {
		return nil, err
	}
	next.UpdatedAt = time.Now().UTC()
	if runtimeConfig(next) != runtimeConfig(cur) {
		at := next.UpdatedAt
		next.ConfigAt = &at
	}
	s.apps[id] = next
	if err := s.flushLocked(); err != nil {
		s.apps[id] = cur
		return nil, err
	}
	return copyApp(next), nil
}

// runtimeConfig is what a container takes from the app when it is created:
// changing it needs a new container, not a new build. Settings that only
// steer the pipeline (images kept, the guard, the pre-deploy command) are out.
func runtimeConfig(a *App) string {
	d := a.Deploy
	d.KeepImages, d.WatchSeconds, d.PreDeployCmd, d.Strategy, d.UptimeOff = 0, 0, "", "", false
	raw, _ := json.Marshal(struct {
		Env        map[string]string
		Sealed     string
		Deploy     DeploySpec
		Preview    string
		Access     AccessSpec
		AccessHash string
	}{a.Env, a.EnvSealed, d, a.Preview.Domain, a.Access, a.AccessHash})
	return string(raw)
}

// Delete removes an app and its runs, and returns what was removed.
func (s *Store) Delete(org, id string) (*App, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.apps[id]
	if !ok || (org != "" && a.OrgID != org) {
		return nil, ErrNotFound
	}
	delete(s.apps, id)
	if err := s.flushLocked(); err != nil {
		s.apps[id] = a
		return nil, err
	}
	for rid, r := range s.runs {
		if r.AppID == id {
			delete(s.runs, rid)
			_ = os.Remove(filepath.Join(s.runsDir(), rid+".json"))
			_ = os.Remove(filepath.Join(s.runsDir(), rid+".log"))
		}
	}
	delete(s.deliveries, id)
	_ = os.Remove(s.deliveryPath(id))
	_ = os.Remove(s.uptimePath(id))
	s.deleteJobRunsLocked(id)
	return a, nil
}

// RotateWebhookSecret makes a new webhook secret and returns it in clear.
func (s *Store) RotateWebhookSecret(org, id string) (string, error) {
	secret := "whsec_" + randomToken(24)
	err := s.mutate(org, id, func(a *App) error {
		a.WebhookSecret = s.sealValue(webhookAAD(a.ID), secret)
		return nil
	})
	return secret, err
}

// RotateDeployToken makes a new deploy-hook token; only its hash is kept.
func (s *Store) RotateDeployToken(org, id string) (string, error) {
	token := "dph_" + randomToken(32)
	sum := sha256.Sum256([]byte(token))
	err := s.mutate(org, id, func(a *App) error {
		a.DeployTokenHash = hex.EncodeToString(sum[:])
		return nil
	})
	return token, err
}

// RevokeDeployToken turns the deploy hook off.
func (s *Store) RevokeDeployToken(org, id string) error {
	return s.mutate(org, id, func(a *App) error {
		a.DeployTokenHash = ""
		return nil
	})
}

// CheckDeployToken returns the app when token is its deploy-hook token.
func (s *Store) CheckDeployToken(id, token string) (*App, bool) {
	token = strings.TrimSpace(token)
	if !strings.HasPrefix(token, "dph_") || len(token) > 200 {
		return nil, false
	}
	sum := sha256.Sum256([]byte(token))
	got := hex.EncodeToString(sum[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.apps[id]
	if !ok || a.DeployTokenHash == "" {
		return nil, false
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(a.DeployTokenHash)) != 1 {
		return nil, false
	}
	return copyApp(a), true
}

func (s *Store) mutate(org, id string, fn func(a *App) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.apps[id]
	if !ok || (org != "" && a.OrgID != org) {
		return ErrNotFound
	}
	prev := copyApp(a)
	if err := fn(a); err != nil {
		s.apps[id] = prev
		return err
	}
	if err := s.flushLocked(); err != nil {
		s.apps[id] = prev
		return err
	}
	return nil
}

// SetRelease records what runs in a slot; nil removes a preview.
func (s *Store) SetRelease(appID string, preview int, rel *Release) error {
	return s.mutate("", appID, func(a *App) error {
		if preview == 0 {
			a.Current = rel
			a.Stopped = false
			return nil
		}
		key := itoa(preview)
		if rel == nil {
			delete(a.Previews, key)
			return nil
		}
		if a.Previews == nil {
			a.Previews = map[string]*Release{}
		}
		a.Previews[key] = rel
		return nil
	})
}

// SetStopped records that the app was stopped or started by hand.
func (s *Store) SetStopped(appID string, stopped bool) error {
	return s.mutate("", appID, func(a *App) error {
		a.Stopped = stopped
		return nil
	})
}

// SetDetectedPort saves the port found by detection when none was set.
func (s *Store) SetDetectedPort(appID string, port int) {
	_ = s.mutate("", appID, func(a *App) error {
		if a.Deploy.Port == 0 && port > 0 {
			a.Deploy.Port = port
		}
		return nil
	})
}

// LearnProvider remembers which Git host sent a verified webhook, when the
// repository address alone does not say it (a self-hosted Gitea, say).
func (s *Store) LearnProvider(appID, provider string) {
	if !validProvider(provider) {
		return
	}
	s.mu.Lock()
	a, ok := s.apps[appID]
	need := ok && a.Repo.Provider == "" && guessProvider(a.Repo.URL) == ""
	s.mu.Unlock()
	if !need {
		return
	}
	_ = s.mutate("", appID, func(a *App) error {
		if a.Repo.Provider == "" {
			a.Repo.Provider = provider
		}
		return nil
	})
}

// SetPRComment records the comment kept up to date on a pull request; ""
// forgets it.
func (s *Store) SetPRComment(appID string, pr int, id string) {
	_ = s.mutate("", appID, func(a *App) error {
		key := itoa(pr)
		if id == "" {
			delete(a.PRComments, key)
			return nil
		}
		if a.PRComments == nil {
			a.PRComments = map[string]string{}
		}
		a.PRComments[key] = id
		return nil
	})
}

// ---------------------------------------------------------------------------
// Deliveries

const (
	maxDeliveries = 30
	// maxRejected bounds the calls that failed the signature check: whoever
	// finds the webhook address must not push real deliveries out.
	maxRejected = 5
)

func (s *Store) deliveriesDir() string { return filepath.Join(s.dir, "deliveries") }
func (s *Store) deliveryPath(appID string) string {
	return filepath.Join(s.deliveriesDir(), appID+".json")
}

func (s *Store) deliveriesLocked(appID string) []Delivery {
	if list, ok := s.deliveries[appID]; ok {
		return list
	}
	var list []Delivery
	if raw, err := readFileShared(s.deliveryPath(appID)); err == nil {
		_ = json.Unmarshal(raw, &list)
	}
	if len(list) > maxDeliveries {
		list = list[:maxDeliveries]
	}
	s.deliveries[appID] = list
	return list
}

// AddDelivery records a call to an app's webhook or deploy hook.
func (s *Store) AddDelivery(appID string, d Delivery) {
	if !ValidAppID(appID) {
		return
	}
	d = cleanDelivery(d)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.apps[appID]; !ok {
		return
	}
	out := make([]Delivery, 0, maxDeliveries)
	out = append(out, d)
	rejected := 0
	if d.Action == "rejected" {
		rejected = 1
	}
	for _, o := range s.deliveriesLocked(appID) {
		if len(out) == maxDeliveries {
			break
		}
		if o.Action == "rejected" {
			if rejected == maxRejected {
				continue
			}
			rejected++
		}
		out = append(out, o)
	}
	s.deliveries[appID] = out
	raw, err := json.Marshal(out)
	if err != nil {
		return
	}
	if os.MkdirAll(s.deliveriesDir(), 0o700) == nil {
		_ = writeFileAtomic(s.deliveryPath(appID), raw)
	}
}

// Deliveries lists the recent calls to app id's webhook and deploy hook,
// newest first.
func (s *Store) Deliveries(org, appID string) ([]Delivery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.apps[appID]
	if !ok || (org != "" && a.OrgID != org) {
		return nil, ErrNotFound
	}
	return append([]Delivery{}, s.deliveriesLocked(appID)...), nil
}

// cleanDelivery keeps what the history shows short and printable: part of it
// comes from the webhook body.
func cleanDelivery(d Delivery) Delivery {
	if d.At.IsZero() {
		d.At = time.Now().UTC()
	}
	d.Source = printable(d.Source, 20)
	d.Event = printable(d.Event, 20)
	d.Ref = printable(d.Ref, 120)
	d.Action = printable(d.Action, 20)
	d.Reason = printable(d.Reason, 300)
	d.Commit = strings.ToLower(d.Commit)
	if !ValidCommit(d.Commit) {
		d.Commit = ""
	}
	if !ValidRunID(d.RunID) {
		d.RunID, d.Number = "", 0
	}
	return d
}

func printable(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	return truncateRunes(s, n)
}

func (s *Store) flushLocked() error {
	doc := appsDoc{Apps: make([]*App, 0, len(s.apps))}
	for _, a := range s.apps {
		c := *a
		// Variables often carry database passwords: with a vault key they
		// are sealed like the repository credential. Without one (the vault
		// answers ErrNoKey) they stay in clear in this 0600 file, as the
		// credential does in sealValue.
		if len(a.Env) > 0 && s.seal != nil {
			raw, err := json.Marshal(a.Env)
			if err != nil {
				return err
			}
			if box, err := s.seal.Seal(envAAD(a.ID), raw); err == nil {
				c.Env, c.EnvSealed = nil, "sealed:"+box
			}
		}
		doc.Apps = append(doc.Apps, &c)
	}
	sort.Slice(doc.Apps, func(i, j int) bool { return doc.Apps[i].ID < doc.Apps[j].ID })
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(s.dir, "apps.json"), raw)
}

// readFileShared reads a file the panel may be replacing right now. On
// Windows the open fails for a moment while the rename runs: retry.
func readFileShared(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	for i := 1; err != nil && !os.IsNotExist(err) && runtime.GOOS == "windows" && i <= 10; i++ {
		time.Sleep(time.Duration(i) * 5 * time.Millisecond)
		raw, err = os.ReadFile(path)
	}
	return raw, err
}

func writeFileAtomic(path string, raw []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	err := os.Rename(tmp, path)
	// On Windows the rename fails while another process reads the target (the
	// MCP reads these files), and a lost save would leave a finished run
	// "running" on disk. The reader lets go within milliseconds: retry.
	for i := 1; err != nil && runtime.GOOS == "windows" && i <= 20; i++ {
		time.Sleep(time.Duration(i) * 5 * time.Millisecond)
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// ---------------------------------------------------------------------------
// Runs

func copyRun(r *Run) *Run {
	c := *r
	c.Steps = append([]Step(nil), r.Steps...)
	if r.Scan != nil {
		sc := *r.Scan
		c.Scan = &sc
	}
	if r.Promoted != nil {
		pr := *r.Promoted
		c.Promoted = &pr
	}
	return &c
}

// NewRun creates a queued run with its planned steps.
func (s *Store) NewRun(appID string, t Trigger, steps []string) (*Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.apps[appID]
	if !ok {
		return nil, ErrNotFound
	}
	if a.NextRun < 1 {
		a.NextRun = 1
	}
	r := &Run{
		ID: newID("run_"), AppID: a.ID, App: a.Name, OrgID: a.OrgID, HostID: a.HostID,
		Number: a.NextRun, Trigger: t.Kind, Actor: t.Actor, Branch: a.Repo.Branch,
		Commit: t.Commit, PinCommit: t.Commit != "", Message: t.Message, Author: t.Author,
		Image: t.Image, Preview: t.Preview, PreviewRef: t.PreviewRef, Title: t.Title,
		RollbackOf: t.RollbackOf, Promoted: t.promoted, Status: StatusQueued, CreatedAt: time.Now().UTC(),
	}
	if t.Branch != "" {
		r.Branch = t.Branch
	}
	for _, name := range steps {
		r.Steps = append(r.Steps, Step{Name: name, Status: StatusPending})
	}
	a.NextRun++
	if err := s.flushLocked(); err != nil {
		a.NextRun--
		return nil, err
	}
	s.runs[r.ID] = r
	if err := s.writeRun(r); err != nil {
		delete(s.runs, r.ID)
		return nil, err
	}
	s.pruneLocked(a.ID)
	return copyRun(r), nil
}

// SaveRun stores the run's new state.
func (s *Store) SaveRun(r *Run) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.runs[r.ID]; !ok {
		return ErrRunNotFound // app deleted meanwhile
	}
	c := copyRun(r)
	s.runs[r.ID] = c
	return s.writeRun(c)
}

func (s *Store) writeRun(r *Run) error {
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(s.runsDir(), r.ID+".json"), raw)
}

// Run returns run id in org ("" = any org).
func (s *Store) Run(org, id string) (*Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.runs[id]
	if !ok || (org != "" && r.OrgID != org) {
		return nil, ErrRunNotFound
	}
	return copyRun(r), nil
}

// Runs lists runs of org, newest first; appID "" lists every app.
func (s *Store) Runs(org, appID string, limit int) []Run {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Run{}
	for _, r := range s.runs {
		if (org != "" && r.OrgID != org) || (appID != "" && r.AppID != appID) {
			continue
		}
		out = append(out, *copyRun(r))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].Number > out[j].Number
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (s *Store) pruneLocked(appID string) {
	var list []*Run
	for _, r := range s.runs {
		if r.AppID == appID {
			list = append(list, r)
		}
	}
	if len(list) <= maxRunsPerApp {
		return
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Number > list[j].Number })
	keep := map[string]bool{}
	if a := s.apps[appID]; a != nil {
		if a.Current != nil {
			keep[a.Current.RunID] = true
		}
		for _, p := range a.Previews {
			if p != nil {
				keep[p.RunID] = true
			}
		}
	}
	for _, r := range list[maxRunsPerApp:] {
		if !r.Status.Done() || keep[r.ID] {
			continue
		}
		delete(s.runs, r.ID)
		_ = os.Remove(filepath.Join(s.runsDir(), r.ID+".json"))
		_ = os.Remove(filepath.Join(s.runsDir(), r.ID+".log"))
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
