package pipelines

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"dockerpilot/internal/envx"
	"dockerpilot/internal/secrets"
)

// ErrNotFound is returned for an unknown repository, pipeline or run.
var ErrNotFound = errors.New("não encontrado")

type config struct {
	Repos     []Repo         `json:"repos"`
	Pipelines []Pipeline     `json:"pipelines"`
	Seq       map[string]int `json:"seq"`
	Previews  []Preview      `json:"previews,omitempty"`
}

type store struct {
	dir string
	mu  sync.Mutex
	key []byte
	hub *hub
}

func openStore(dataDir string) (*store, error) {
	if dataDir == "" {
		dataDir = envx.DataDir()
	}
	dir := filepath.Join(dataDir, "pipelines")
	for _, sub := range []string{"", "runs", "mirrors", "deploy"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return nil, err
		}
	}
	st := &store{dir: dir, hub: newHub()}
	if k, err := secrets.DeriveKey(envx.GetRaw("SECRETS_KEY")); err == nil && len(k) == 32 {
		st.key = k
	}
	return st, nil
}

func (s *store) configPath() string { return filepath.Join(s.dir, "config.json") }
func (s *store) runsDir() string    { return filepath.Join(s.dir, "runs") }
func (s *store) runPath(id string) string {
	return filepath.Join(s.runsDir(), id+".json")
}
func (s *store) logPath(id string) string { return filepath.Join(s.runsDir(), id+".log") }

// lockFile serializes writers across processes with an O_EXCL lock file. A
// lock older than 30 seconds is left over from a crash and is taken over.
func lockFile(path string, wait time.Duration) (func(), error) {
	deadline := time.Now().Add(wait)
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintf(f, "%d", os.Getpid())
			_ = f.Close()
			return func() { _ = os.Remove(path) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if info, statErr := os.Stat(path); statErr == nil && time.Since(info.ModTime()) > 30*time.Second {
			_ = os.Remove(path)
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("arquivo em uso: %s", filepath.Base(path))
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func writeJSONAtomic(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, time.Now().UnixNano())
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *store) load() (config, error) {
	var c config
	raw, err := os.ReadFile(s.configPath())
	if err != nil {
		if os.IsNotExist(err) {
			return config{Seq: map[string]int{}}, nil
		}
		return c, err
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &c); err != nil {
			return c, err
		}
	}
	if c.Seq == nil {
		c.Seq = map[string]int{}
	}
	return c, nil
}

// update runs fn on the config under the cross-process lock and saves it.
func (s *store) update(fn func(c *config) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := lockFile(s.configPath()+".lock", 10*time.Second)
	if err != nil {
		return err
	}
	defer unlock()
	c, err := s.load()
	if err != nil {
		return err
	}
	if err := fn(&c); err != nil {
		return err
	}
	return writeJSONAtomic(s.configPath(), c)
}

func newID(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// --- sealing -------------------------------------------------------------

const sealPrefix = "enc1:"

func (s *store) seal(aad, plain string) (string, error) {
	if plain == "" || len(s.key) != 32 {
		return plain, nil
	}
	block, err := aes.NewCipher(s.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	box := gcm.Seal(nonce, nonce, []byte(plain), []byte(aad))
	return sealPrefix + base64.StdEncoding.EncodeToString(box), nil
}

func (s *store) open(aad, stored string) (string, error) {
	if !strings.HasPrefix(stored, sealPrefix) {
		return stored, nil
	}
	if len(s.key) != 32 {
		return "", secrets.ErrNoKey
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, sealPrefix))
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(s.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("credencial corrompida")
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte(aad))
	if err != nil {
		return "", errors.New("não foi possível abrir a credencial com a chave mestra atual")
	}
	return string(plain), nil
}

// --- repositories --------------------------------------------------------

// RepoInput creates or edits a repository. Empty fields keep their value.
type RepoInput struct {
	Name          string  `json:"name"`
	URL           string  `json:"url"`
	Provider      string  `json:"provider"`
	APIURL        string  `json:"apiUrl"`
	DefaultBranch string  `json:"defaultBranch"`
	Username      string  `json:"username"`
	Credential    *string `json:"credential"`
}

var scpLikeRE = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:[A-Za-z0-9._~/-]+$`)

// ValidRepoURL accepts https, http, ssh and scp-like (git@host:org/repo)
// URLs. file:// only with DOCKERPILOT_CI_ALLOW_FILE=1 (tests, local mirrors).
func ValidRepoURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return errors.New("url do repositório obrigatória")
	}
	if strings.HasPrefix(raw, "-") || strings.ContainsAny(raw, " \t\r\n") {
		return errors.New("url do repositório inválida")
	}
	if scpLikeRE.MatchString(raw) {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("url do repositório inválida")
	}
	switch u.Scheme {
	case "https", "http", "ssh":
		if u.Host == "" || strings.HasPrefix(u.Host, "-") {
			return errors.New("url do repositório sem host")
		}
		if u.User != nil {
			if _, hasPass := u.User.Password(); hasPass {
				return errors.New("não coloque senha ou token na url: use o campo credencial")
			}
		}
		return nil
	case "file":
		if envx.Get("CI_ALLOW_FILE") == "1" {
			return nil
		}
		return errors.New("file:// só com DOCKERPILOT_CI_ALLOW_FILE=1")
	default:
		return errors.New("use https://, ssh:// ou git@host:org/repo")
	}
}

var refNameRE = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._/+-]{0,199}$`)

// ValidRefName accepts a branch or tag name git would also accept.
func ValidRefName(ref string) bool {
	return refNameRE.MatchString(ref) && !strings.Contains(ref, "..") && !strings.HasSuffix(ref, ".lock") &&
		!strings.HasSuffix(ref, "/") && !strings.Contains(ref, "//")
}

var shaRE = regexp.MustCompile(`^[0-9a-f]{7,64}$`)

// ValidCommit accepts a full or abbreviated hex commit id.
func ValidCommit(sha string) bool { return shaRE.MatchString(sha) }

func (s *store) repoView(r Repo) RepoView {
	kind := ""
	if r.Credential != "" {
		kind = "token"
		if plain, err := s.open("repo|"+r.ID, r.Credential); err == nil && strings.Contains(plain, "PRIVATE KEY") {
			kind = "ssh"
		}
	}
	return RepoView{
		ID: r.ID, OrgID: r.OrgID, Name: r.Name, URL: r.URL, Provider: r.Provider, APIURL: r.APIURL,
		DefaultBranch: r.DefaultBranch, Username: r.Username,
		CredentialSet: r.Credential != "", CredentialKind: kind,
		CredentialEncrypted: strings.HasPrefix(r.Credential, sealPrefix),
		WebhookPath:         "/api/cicd/webhook/" + r.ID, WebhookSecretSet: r.WebhookSecret != "",
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, LastFetchAt: r.LastFetchAt, LastError: r.LastError,
	}
}

func randomSecret() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func normalizeProvider(p, rawURL string) string {
	p = strings.ToLower(strings.TrimSpace(p))
	switch p {
	case "github", "gitlab", "gitea", "generic":
		return p
	}
	return DetectProvider(rawURL)
}

// CreateRepo stores a repository and returns it with a fresh webhook secret,
// shown this once.
func (s *store) CreateRepo(orgID string, in RepoInput) (RepoView, string, error) {
	if err := ValidRepoURL(in.URL); err != nil {
		return RepoView{}, "", err
	}
	branch := strings.TrimSpace(in.DefaultBranch)
	if branch == "" {
		branch = "main"
	}
	if !ValidRefName(branch) {
		return RepoView{}, "", errors.New("branch padrão inválida")
	}
	if in.APIURL != "" {
		if u, err := url.Parse(in.APIURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return RepoView{}, "", errors.New("apiUrl inválida")
		}
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = repoNameFromURL(in.URL)
	}
	if len(name) > 100 {
		return RepoView{}, "", errors.New("nome longo demais")
	}
	now := time.Now().UTC()
	r := Repo{
		ID: newID("repo_"), OrgID: orgOr(orgID), Name: name, URL: strings.TrimSpace(in.URL),
		Provider: normalizeProvider(in.Provider, in.URL), APIURL: strings.TrimRight(strings.TrimSpace(in.APIURL), "/"),
		DefaultBranch: branch, Username: strings.TrimSpace(in.Username), CreatedAt: now, UpdatedAt: now,
	}
	if in.Credential != nil && *in.Credential != "" {
		sealed, err := s.seal("repo|"+r.ID, strings.TrimSpace(*in.Credential)+credentialSuffix(*in.Credential))
		if err != nil {
			return RepoView{}, "", err
		}
		r.Credential = sealed
	}
	secret := randomSecret()
	sealedSecret, err := s.seal("hook|"+r.ID, secret)
	if err != nil {
		return RepoView{}, "", err
	}
	r.WebhookSecret = sealedSecret
	err = s.update(func(c *config) error {
		for _, x := range c.Repos {
			if x.OrgID == r.OrgID && sameRepoURL(x.URL, r.URL) {
				return fmt.Errorf("repositório já cadastrado: %s", x.Name)
			}
		}
		c.Repos = append(c.Repos, r)
		return nil
	})
	if err != nil {
		return RepoView{}, "", err
	}
	return s.repoView(r), secret, nil
}

// credentialSuffix keeps the trailing newline an SSH key needs.
func credentialSuffix(raw string) string {
	if strings.Contains(raw, "PRIVATE KEY") {
		return "\n"
	}
	return ""
}

func orgOr(org string) string {
	if strings.TrimSpace(org) == "" {
		return "default"
	}
	return org
}

func repoNameFromURL(raw string) string {
	raw = strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(raw), "/"), ".git")
	if i := strings.LastIndexAny(raw, "/:"); i >= 0 && i < len(raw)-1 {
		return raw[i+1:]
	}
	return raw
}

// UpdateRepo edits a repository.
func (s *store) UpdateRepo(orgID, id string, in RepoInput) (RepoView, error) {
	var out Repo
	err := s.update(func(c *config) error {
		for i := range c.Repos {
			r := &c.Repos[i]
			if r.ID != id || !sameOrg(orgID, r.OrgID) {
				continue
			}
			if in.URL != "" && in.URL != r.URL {
				if err := ValidRepoURL(in.URL); err != nil {
					return err
				}
				r.URL = strings.TrimSpace(in.URL)
			}
			if in.Name != "" {
				r.Name = strings.TrimSpace(in.Name)
			}
			if in.Provider != "" || in.URL != "" {
				r.Provider = normalizeProvider(in.Provider, r.URL)
			}
			if in.APIURL != "" {
				u, err := url.Parse(in.APIURL)
				if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
					return errors.New("apiUrl inválida")
				}
				r.APIURL = strings.TrimRight(strings.TrimSpace(in.APIURL), "/")
			}
			if in.DefaultBranch != "" {
				if !ValidRefName(in.DefaultBranch) {
					return errors.New("branch padrão inválida")
				}
				r.DefaultBranch = in.DefaultBranch
			}
			if in.Username != "" {
				r.Username = strings.TrimSpace(in.Username)
			}
			if in.Credential != nil {
				if *in.Credential == "" {
					r.Credential = ""
				} else {
					sealed, err := s.seal("repo|"+r.ID, strings.TrimSpace(*in.Credential)+credentialSuffix(*in.Credential))
					if err != nil {
						return err
					}
					r.Credential = sealed
				}
			}
			r.UpdatedAt = time.Now().UTC()
			out = *r
			return nil
		}
		return ErrNotFound
	})
	if err != nil {
		return RepoView{}, err
	}
	return s.repoView(out), nil
}

// RotateWebhookSecret makes a new webhook secret and returns it once.
func (s *store) RotateWebhookSecret(orgID, id string) (string, error) {
	secret := randomSecret()
	err := s.update(func(c *config) error {
		for i := range c.Repos {
			if c.Repos[i].ID == id && sameOrg(orgID, c.Repos[i].OrgID) {
				sealed, err := s.seal("hook|"+id, secret)
				if err != nil {
					return err
				}
				c.Repos[i].WebhookSecret = sealed
				c.Repos[i].UpdatedAt = time.Now().UTC()
				return nil
			}
		}
		return ErrNotFound
	})
	return secret, err
}

// DeleteRepo removes a repository that no pipeline uses.
func (s *store) DeleteRepo(orgID, id string) error {
	err := s.update(func(c *config) error {
		for _, p := range c.Pipelines {
			if p.RepoID == id {
				return fmt.Errorf("a pipeline %s usa este repositório", p.Name)
			}
		}
		for i := range c.Repos {
			if c.Repos[i].ID == id && sameOrg(orgID, c.Repos[i].OrgID) {
				c.Repos = append(c.Repos[:i], c.Repos[i+1:]...)
				return nil
			}
		}
		return ErrNotFound
	})
	if err == nil {
		_ = os.RemoveAll(filepath.Join(s.dir, "mirrors", id+".git"))
	}
	return err
}

func sameOrg(caller, owner string) bool {
	return caller == "" || orgOr(caller) == orgOr(owner)
}

func (s *store) Repo(orgID, id string) (Repo, error) {
	c, err := s.load()
	if err != nil {
		return Repo{}, err
	}
	for _, r := range c.Repos {
		if r.ID == id && sameOrg(orgID, r.OrgID) {
			return r, nil
		}
	}
	return Repo{}, ErrNotFound
}

func (s *store) Repos(orgID string) ([]RepoView, error) {
	c, err := s.load()
	if err != nil {
		return nil, err
	}
	out := []RepoView{}
	for _, r := range c.Repos {
		if sameOrg(orgID, r.OrgID) {
			out = append(out, s.repoView(r))
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

func (s *store) noteFetch(id string, fetchErr error) {
	_ = s.update(func(c *config) error {
		for i := range c.Repos {
			if c.Repos[i].ID == id {
				c.Repos[i].LastFetchAt = time.Now().UTC()
				c.Repos[i].LastError = ""
				if fetchErr != nil {
					c.Repos[i].LastError = clip(fetchErr.Error(), 300)
				}
			}
		}
		return nil
	})
}

// --- pipelines -----------------------------------------------------------

// PipelineInput creates or edits a pipeline. Pointers distinguish "keep"
// from "set to false/empty".
type PipelineInput struct {
	Name            string           `json:"name"`
	RepoID          string           `json:"repoId"`
	Enabled         *bool            `json:"enabled"`
	HostID          *string          `json:"hostId"`
	Branches        *[]string        `json:"branches"`
	Tags            *string          `json:"tags"`
	PullRequests    *bool            `json:"pullRequests"`
	PollSeconds     *int             `json:"pollSeconds"`
	ConfigPath      *string          `json:"configPath"`
	SpecYAML        *string          `json:"specYaml"`
	RequireApproval *bool            `json:"requireApproval"`
	Previews        *bool            `json:"previews"`
	PreviewBaseURL  *string          `json:"previewBaseUrl"`
	PreviewTTLHours *int             `json:"previewTtlHours"`
	AutoRollback    *bool            `json:"autoRollback"`
	ReportStatus    *bool            `json:"reportStatus"`
	Notify          *bool            `json:"notify"`
	SecretsFrom     *string          `json:"secretsFrom"`
	Schedules       *[]ScheduleInput `json:"schedules"`
}

func applyPipelineInput(p *Pipeline, in PipelineInput) error {
	if in.Name != "" {
		name := strings.TrimSpace(in.Name)
		if len(name) > 80 {
			return errors.New("nome longo demais")
		}
		p.Name = name
	}
	if in.Enabled != nil {
		p.Enabled = *in.Enabled
	}
	if in.HostID != nil {
		p.HostID = strings.TrimSpace(*in.HostID)
	}
	if in.Branches != nil {
		var list []string
		for _, b := range *in.Branches {
			if b = strings.TrimSpace(b); b != "" {
				list = append(list, b)
			}
		}
		p.Branches = list
	}
	if in.Tags != nil {
		p.Tags = strings.TrimSpace(*in.Tags)
	}
	if in.PullRequests != nil {
		p.PullRequests = *in.PullRequests
	}
	if in.PollSeconds != nil {
		sec := *in.PollSeconds
		if sec != 0 && sec < 30 {
			sec = 30
		}
		if sec > 86400 {
			sec = 86400
		}
		if sec < 0 {
			sec = 0
		}
		p.PollSeconds = sec
	}
	if in.ConfigPath != nil {
		cp := strings.TrimSpace(*in.ConfigPath)
		if cp != "" && !localPath(cp) {
			return errors.New("configPath fora do repositório")
		}
		p.ConfigPath = cp
	}
	if in.SpecYAML != nil {
		sp := strings.TrimSpace(*in.SpecYAML)
		if sp != "" {
			if _, err := ParseSpec([]byte(sp)); err != nil {
				return fmt.Errorf("passos do painel: %w", err)
			}
		}
		p.SpecYAML = sp
	}
	if in.RequireApproval != nil {
		p.RequireApproval = *in.RequireApproval
	}
	if in.Previews != nil {
		p.Previews = *in.Previews
	}
	if in.PreviewBaseURL != nil {
		u := strings.TrimRight(strings.TrimSpace(*in.PreviewBaseURL), "/")
		if u != "" {
			pu, err := url.Parse(u)
			if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" || pu.Path != "" || pu.Port() != "" {
				return errors.New("previewBaseUrl: use só esquema e host, ex.: http://10.0.0.5")
			}
		}
		p.PreviewBaseURL = u
	}
	if in.PreviewTTLHours != nil {
		h := *in.PreviewTTLHours
		if h < 0 || h > 24*90 {
			return errors.New("previewTtlHours entre 1 e 2160 (0 = padrão de 7 dias)")
		}
		p.PreviewTTLHours = h
	}
	if in.AutoRollback != nil {
		p.AutoRollback = *in.AutoRollback
	}
	if in.ReportStatus != nil {
		p.ReportStatus = *in.ReportStatus
	}
	if in.Notify != nil {
		p.Notify = *in.Notify
	}
	if in.SecretsFrom != nil {
		p.SecretsFrom = strings.TrimSpace(*in.SecretsFrom)
	}
	if in.Schedules != nil {
		if err := applySchedules(p, *in.Schedules); err != nil {
			return err
		}
	}
	return nil
}

func (s *store) CreatePipeline(orgID string, in PipelineInput) (Pipeline, error) {
	now := time.Now().UTC()
	p := Pipeline{
		ID: newID("pipe_"), OrgID: orgOr(orgID), Enabled: true, ConfigPath: ".dockpilot.yml",
		AutoRollback: true, ReportStatus: true, Notify: true, CreatedAt: now, UpdatedAt: now,
	}
	if strings.TrimSpace(in.Name) == "" {
		return Pipeline{}, errors.New("nome da pipeline obrigatório")
	}
	if err := applyPipelineInput(&p, in); err != nil {
		return Pipeline{}, err
	}
	if p.ConfigPath == "" {
		p.ConfigPath = ".dockpilot.yml"
	}
	if p.SecretsFrom == "" {
		p.SecretsFrom = "ci-" + slug(p.Name)
	}
	err := s.update(func(c *config) error {
		var repo *Repo
		for i := range c.Repos {
			if c.Repos[i].ID == in.RepoID && sameOrg(orgID, c.Repos[i].OrgID) {
				repo = &c.Repos[i]
			}
		}
		if repo == nil {
			return errors.New("repositório não encontrado")
		}
		p.RepoID = repo.ID
		if len(p.Branches) == 0 {
			p.Branches = []string{repo.DefaultBranch}
		}
		for _, x := range c.Pipelines {
			if x.OrgID == p.OrgID && strings.EqualFold(x.Name, p.Name) {
				return fmt.Errorf("já existe uma pipeline %s", x.Name)
			}
		}
		c.Pipelines = append(c.Pipelines, p)
		return nil
	})
	return p, err
}

func (s *store) UpdatePipeline(orgID, id string, in PipelineInput) (Pipeline, error) {
	var out Pipeline
	err := s.update(func(c *config) error {
		for i := range c.Pipelines {
			p := &c.Pipelines[i]
			if p.ID != id || !sameOrg(orgID, p.OrgID) {
				continue
			}
			if in.RepoID != "" && in.RepoID != p.RepoID {
				found := false
				for _, r := range c.Repos {
					if r.ID == in.RepoID && sameOrg(orgID, r.OrgID) {
						found = true
					}
				}
				if !found {
					return errors.New("repositório não encontrado")
				}
				p.RepoID = in.RepoID
				p.LastSeen = nil
			}
			if err := applyPipelineInput(p, in); err != nil {
				return err
			}
			if p.ConfigPath == "" {
				p.ConfigPath = ".dockpilot.yml"
			}
			p.UpdatedAt = time.Now().UTC()
			out = *p
			return nil
		}
		return ErrNotFound
	})
	return out, err
}

func (s *store) DeletePipeline(orgID, id string) error {
	return s.update(func(c *config) error {
		for i := range c.Pipelines {
			if c.Pipelines[i].ID == id && sameOrg(orgID, c.Pipelines[i].OrgID) {
				c.Pipelines = append(c.Pipelines[:i], c.Pipelines[i+1:]...)
				return nil
			}
		}
		return ErrNotFound
	})
}

func (s *store) Pipeline(orgID, id string) (Pipeline, error) {
	c, err := s.load()
	if err != nil {
		return Pipeline{}, err
	}
	for _, p := range c.Pipelines {
		if p.ID == id && sameOrg(orgID, p.OrgID) {
			return p, nil
		}
	}
	return Pipeline{}, ErrNotFound
}

// --- runs ----------------------------------------------------------------

func (s *store) saveRun(r *Run) error {
	err := writeJSONAtomic(s.runPath(r.ID), r)
	s.hub.publish(r.ID)
	return err
}

func (s *store) Run(id string) (Run, error) {
	if !validRunID(id) {
		return Run{}, ErrNotFound
	}
	raw, err := os.ReadFile(s.runPath(id))
	if err != nil {
		if os.IsNotExist(err) {
			return Run{}, ErrNotFound
		}
		return Run{}, err
	}
	var r Run
	if err := json.Unmarshal(raw, &r); err != nil {
		return Run{}, err
	}
	return r, nil
}

var runIDRE = regexp.MustCompile(`^run_[0-9a-f]{12}$`)

func validRunID(id string) bool { return runIDRE.MatchString(id) }

// allRuns returns every stored run, newest first.
func (s *store) allRuns() []Run {
	entries, err := os.ReadDir(s.runsDir())
	if err != nil {
		return nil
	}
	var out []Run
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		if !validRunID(id) {
			continue
		}
		if r, err := s.Run(id); err == nil {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

const keepRuns = 400

// prune removes the oldest finished runs beyond keepRuns.
func (s *store) prune() {
	runs := s.allRuns()
	if len(runs) <= keepRuns {
		return
	}
	for _, r := range runs[keepRuns:] {
		if !r.Finished() {
			continue
		}
		for _, ext := range []string{".json", ".log", ".claim", ".cancel", ".approve"} {
			_ = os.Remove(filepath.Join(s.runsDir(), r.ID+ext))
		}
	}
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func (s *store) signal(id, kind, actor string) error {
	return os.WriteFile(filepath.Join(s.runsDir(), id+"."+kind), []byte(actor), 0o600)
}

func (s *store) signalled(id, kind string) (string, bool) {
	raw, err := os.ReadFile(filepath.Join(s.runsDir(), id+"."+kind))
	if err != nil {
		return "", false
	}
	return string(raw), true
}
