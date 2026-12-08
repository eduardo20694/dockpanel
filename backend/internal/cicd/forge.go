package cicd

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Git hosts Dockpilot reports deploys to.
const (
	ProviderGitHub    = "github"
	ProviderGitLab    = "gitlab"
	ProviderGitea     = "gitea" // Gitea, Forgejo, Codeberg
	ProviderBitbucket = "bitbucket"
)

var providerNames = map[string]string{
	ProviderGitHub: "GitHub", ProviderGitLab: "GitLab", ProviderGitea: "Gitea", ProviderBitbucket: "Bitbucket",
}

func validProvider(p string) bool {
	_, ok := providerNames[p]
	return ok
}

// forgeTimeout bounds each call to the Git host: a slow one must not hold
// the deploy queue.
const forgeTimeout = 8 * time.Second

var (
	scpRepoRE   = regexp.MustCompile(`^[A-Za-z0-9._-]+@([A-Za-z0-9.-]+):([A-Za-z0-9._/~-]+)$`)
	repoSegRE   = regexp.MustCompile(`^[A-Za-z0-9._~-]{1,100}$`)
	fullSHARE   = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	commentIDRE = regexp.MustCompile(`^[0-9]{1,20}$`)
)

// noRedirects keeps the token on the host it was meant for: Go forwards
// custom headers such as PRIVATE-TOKEN to wherever a redirect points.
var forgeHTTP = &http.Client{
	Timeout:       forgeTimeout,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (e *Engine) httpClient() *http.Client {
	if e.HTTP != nil {
		return e.HTTP
	}
	return forgeHTTP
}

// repoAddress splits a clone address into the web origin (SSH remotes map to
// https on the same host) and the repository path.
func repoAddress(raw string) (origin, host string, segs []string, err error) {
	raw = strings.TrimSpace(raw)
	var p string
	if m := scpRepoRE.FindStringSubmatch(raw); m != nil {
		host, p = strings.ToLower(m[1]), m[2]
		origin = "https://" + host
	} else {
		u, perr := url.Parse(raw)
		if perr != nil || u.Hostname() == "" {
			return "", "", nil, errors.New("endereço do repositório ilegível")
		}
		host = strings.ToLower(u.Hostname())
		switch u.Scheme {
		case "https", "http":
			origin = u.Scheme + "://" + strings.ToLower(u.Host)
		case "ssh":
			origin = "https://" + host
		default:
			return "", "", nil, errors.New("endereço do repositório ilegível")
		}
		p = u.Path
	}
	p = strings.TrimSuffix(strings.Trim(p, "/"), ".git")
	for _, s := range strings.Split(p, "/") {
		if !repoSegRE.MatchString(s) || s == "." || s == ".." {
			return "", "", nil, errors.New("caminho do repositório inválido")
		}
		segs = append(segs, s)
	}
	if len(segs) < 2 {
		return "", "", nil, errors.New("o endereço do repositório não tem dono e nome")
	}
	return origin, host, segs, nil
}

// guessProvider tells the Git host from the repository address, when the
// name says it.
func guessProvider(raw string) string {
	_, host, _, err := repoAddress(raw)
	if err != nil {
		return ""
	}
	switch {
	case strings.Contains(host, "github"):
		return ProviderGitHub
	case strings.Contains(host, "gitlab"):
		return ProviderGitLab
	case strings.Contains(host, "bitbucket"):
		return ProviderBitbucket
	case strings.Contains(host, "gitea"), strings.Contains(host, "forgejo"), strings.Contains(host, "codeberg"):
		return ProviderGitea
	}
	return ""
}

// forge talks to the API of the app's Git host.
type forge struct {
	provider string
	api      string // API root, no trailing slash
	repo     string // API path of the repository
	web      string // repository page
	auth     func(*http.Request)
	client   *http.Client
}

func (f *forge) label() string { return providerNames[f.provider] }

// forgeFor prepares the API calls for an app. The token is the repository
// credential, and it only goes to the repository's own host (or to the
// official API host of github.com and bitbucket.org).
func (e *Engine) forgeFor(a *App) (*forge, error) {
	provider := a.Repo.Provider
	if provider == "" {
		provider = guessProvider(a.Repo.URL)
	}
	if provider == "" {
		return nil, errors.New("não sei qual é o Git deste repositório: escolha o provedor na configuração da app")
	}
	origin, host, segs, err := repoAddress(a.Repo.URL)
	if err != nil {
		return nil, err
	}
	owner, name := url.PathEscape(segs[len(segs)-2]), url.PathEscape(segs[len(segs)-1])
	f := &forge{provider: provider, web: origin + "/" + strings.Join(segs, "/"), client: e.httpClient()}
	switch provider {
	case ProviderGitHub:
		if len(segs) != 2 {
			return nil, errors.New("o endereço do GitHub deve ser dono/repositório")
		}
		f.api = origin + "/api/v3" // GitHub Enterprise Server
		if host == "github.com" || host == "www.github.com" {
			f.api = "https://api.github.com"
		}
		f.repo = "repos/" + owner + "/" + name
	case ProviderGitea:
		// Gitea may live under a sub-path: https://host/git/owner/repo.
		prefix := ""
		if len(segs) > 2 {
			prefix = "/" + strings.Join(segs[:len(segs)-2], "/")
		}
		f.api = origin + prefix + "/api/v1"
		f.repo = "repos/" + owner + "/" + name
	case ProviderGitLab:
		f.api = origin + "/api/v4"
		f.repo = "projects/" + url.PathEscape(strings.Join(segs, "/"))
	case ProviderBitbucket:
		if host != "bitbucket.org" && host != "www.bitbucket.org" {
			return nil, errors.New("só o Bitbucket Cloud (bitbucket.org) recebe status do Dockpilot")
		}
		if len(segs) != 2 {
			return nil, errors.New("o endereço do Bitbucket deve ser workspace/repositório")
		}
		f.api = "https://api.bitbucket.org/2.0"
		f.repo = "repositories/" + owner + "/" + name
	default:
		return nil, errors.New("provedor desconhecido")
	}
	cred, err := e.Store.Credential(a)
	if err != nil {
		return nil, fmt.Errorf("credencial do repositório: %w", err)
	}
	cred = strings.TrimSpace(cred)
	switch {
	case cred == "":
		return nil, errors.New("sem credencial: o status no commit usa um token de acesso do repositório")
	case strings.Contains(cred, "BEGIN"):
		return nil, errors.New("a credencial é uma chave SSH: o status no commit precisa de um token (clone por https)")
	}
	user, token := "", cred
	if i := strings.Index(cred, ":"); i > 0 {
		user, token = cred[:i], cred[i+1:]
	}
	switch provider {
	case ProviderGitHub:
		f.auth = func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+token)
			r.Header.Set("Accept", "application/vnd.github+json")
			r.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		}
	case ProviderGitea:
		f.auth = func(r *http.Request) { r.Header.Set("Authorization", "token "+token) }
	case ProviderGitLab:
		f.auth = func(r *http.Request) { r.Header.Set("PRIVATE-TOKEN", token) }
	case ProviderBitbucket:
		if user != "" && user != "x-token-auth" {
			basic := base64.StdEncoding.EncodeToString([]byte(user + ":" + token)) // app password
			f.auth = func(r *http.Request) { r.Header.Set("Authorization", "Basic "+basic) }
		} else {
			f.auth = func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
		}
	}
	return f, nil
}

// forgeHTTPError is an answer outside 2xx. The body is not kept: it is not
// needed, and it would end up in run logs.
type forgeHTTPError struct{ code int }

func (e *forgeHTTPError) Error() string {
	switch e.code {
	case http.StatusUnauthorized:
		return "HTTP 401: token inválido ou expirado"
	case http.StatusForbidden:
		return "HTTP 403: o token não tem permissão para isso"
	case http.StatusNotFound:
		return "HTTP 404: repositório ou PR não encontrado com este token"
	}
	return fmt.Sprintf("HTTP %d", e.code)
}

func notFound(err error) bool {
	var he *forgeHTTPError
	return errors.As(err, &he) && he.code == http.StatusNotFound
}

func (f *forge) do(ctx context.Context, method, path string, body any) (map[string]any, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, f.api+"/"+path, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Dockpilot")
	f.auth(req)
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &forgeHTTPError{resp.StatusCode}
	}
	out := map[string]any{}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	_ = dec.Decode(&out)
	return out, nil
}

// statusReq is a commit status. State is pending, success, failure or error;
// each host has its own words for them.
type statusReq struct {
	SHA, State, Context, Key, Description, Target string
}

func (f *forge) status(ctx context.Context, s statusReq) error {
	desc := truncateRunes(s.Description, 140)
	switch f.provider {
	case ProviderGitHub, ProviderGitea:
		body := map[string]string{"state": s.State, "context": s.Context, "description": desc}
		if s.Target != "" {
			body["target_url"] = s.Target
		}
		_, err := f.do(ctx, http.MethodPost, f.repo+"/statuses/"+s.SHA, body)
		return err
	case ProviderGitLab:
		state := map[string]string{"pending": "running", "success": "success", "failure": "failed", "error": "canceled"}[s.State]
		body := map[string]string{"state": state, "name": s.Context, "description": desc}
		if s.Target != "" {
			body["target_url"] = s.Target
		}
		_, err := f.do(ctx, http.MethodPost, f.repo+"/statuses/"+s.SHA, body)
		return err
	case ProviderBitbucket:
		state := map[string]string{"pending": "INPROGRESS", "success": "SUCCESSFUL", "failure": "FAILED", "error": "STOPPED"}[s.State]
		target := s.Target
		if target == "" {
			target = f.web // required by Bitbucket
		}
		body := map[string]string{"key": s.Key, "state": state, "name": s.Context, "description": desc, "url": target}
		_, err := f.do(ctx, http.MethodPost, f.repo+"/commit/"+s.SHA+"/statuses/build", body)
		return err
	}
	return errors.New("provedor desconhecido")
}

// comment creates or updates Dockpilot's comment on pull request pr and
// returns its id. A comment someone deleted is posted again.
func (f *forge) comment(ctx context.Context, pr int, id, body string) (string, error) {
	n := strconv.Itoa(pr)
	bb := map[string]any{"content": map[string]string{"raw": body}}
	plain := map[string]string{"body": body}
	if commentIDRE.MatchString(id) {
		var err error
		switch f.provider {
		case ProviderGitHub, ProviderGitea:
			_, err = f.do(ctx, http.MethodPatch, f.repo+"/issues/comments/"+id, plain)
		case ProviderGitLab:
			_, err = f.do(ctx, http.MethodPut, f.repo+"/merge_requests/"+n+"/notes/"+id, plain)
		case ProviderBitbucket:
			_, err = f.do(ctx, http.MethodPut, f.repo+"/pullrequests/"+n+"/comments/"+id, bb)
		}
		if !notFound(err) {
			return id, err
		}
	}
	var out map[string]any
	var err error
	switch f.provider {
	case ProviderGitHub, ProviderGitea:
		out, err = f.do(ctx, http.MethodPost, f.repo+"/issues/"+n+"/comments", plain)
	case ProviderGitLab:
		out, err = f.do(ctx, http.MethodPost, f.repo+"/merge_requests/"+n+"/notes", plain)
	case ProviderBitbucket:
		out, err = f.do(ctx, http.MethodPost, f.repo+"/pullrequests/"+n+"/comments", bb)
	default:
		err = errors.New("provedor desconhecido")
	}
	if err != nil {
		return "", err
	}
	newID := fmt.Sprint(out["id"])
	if !commentIDRE.MatchString(newID) {
		return "", errors.New("o provedor não devolveu o id do comentário")
	}
	return newID, nil
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// ---------------------------------------------------------------------------
// Pipeline side

// reportsToForge: the app asked for commit statuses and this run builds a
// commit of its own (a rollback deploys one that was already reported).
func (p *pipeline) reportsToForge() bool {
	return p.app.Repo.ReportStatus && p.run.RollbackOf == "" && fullSHARE.MatchString(p.run.Commit)
}

func (p *pipeline) statusContext() string {
	if p.run.Preview > 0 {
		return "dockpilot/" + p.app.Name + " (preview)"
	}
	return "dockpilot/" + p.app.Name
}

// statusKey identifies the status on Bitbucket (at most 40 characters).
func (p *pipeline) statusKey() string {
	k := "dockpilot-" + strings.TrimPrefix(p.app.ID, "app_")
	if p.run.Preview > 0 {
		k += "-preview"
	}
	return k
}

// forgeStart marks the commit as deploying. It runs in the background, so a
// slow Git host does not hold the build; forgeFinish waits for it.
func (p *pipeline) forgeStart() {
	if p.forgeTried || !p.reportsToForge() {
		return
	}
	p.forgeTried = true
	f, err := p.e.forgeFor(p.app)
	if err != nil {
		p.log.Printf("• status no commit desligado nesta execução: %v", err)
		return
	}
	p.forge = f
	req := statusReq{SHA: p.run.Commit, State: "pending", Context: p.statusContext(), Key: p.statusKey(),
		Description: fmt.Sprintf("Deploy #%d em andamento", p.run.Number), Target: p.e.runLink(p.app.ID, p.run.ID)}
	done := make(chan struct{})
	p.forgeDone = done
	go func() {
		defer close(done)
		ctx, cancel := context.WithTimeout(context.Background(), forgeTimeout)
		defer cancel()
		if err := f.status(ctx, req); err != nil {
			p.log.Printf("• status no %s: %v", f.label(), err)
		}
	}()
}

// forgeFinish publishes the outcome on the commit and, for a preview, keeps
// the pull request comment with its address up to date.
func (p *pipeline) forgeFinish() {
	f := p.forge
	if f == nil {
		return
	}
	if p.forgeDone != nil {
		<-p.forgeDone
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*forgeTimeout)
	defer cancel()
	run := p.run
	state, desc := "success", fmt.Sprintf("#%d publicado", run.Number)
	switch run.Status {
	case StatusSuccess:
		if run.URL != "" {
			desc = fmt.Sprintf("#%d no ar: %s", run.Number, run.URL)
		}
	case StatusCancelled:
		state, desc = "error", fmt.Sprintf("#%d cancelado", run.Number)
	default:
		// Only the step: public repositories show statuses to everyone.
		state, desc = "failure", fmt.Sprintf("#%d falhou", run.Number)
		if s := failedStep(run); s != "" {
			desc += " em " + s
		}
	}
	link := p.e.runLink(p.app.ID, run.ID)
	if err := f.status(ctx, statusReq{SHA: run.Commit, State: state, Context: p.statusContext(), Key: p.statusKey(),
		Description: desc, Target: firstNonEmpty(link, run.URL)}); err != nil {
		p.log.Printf("• status no %s: %v", f.label(), err)
	} else {
		p.log.Printf("• status publicado no %s (%s)", f.label(), p.statusContext())
	}
	if run.Preview == 0 || (run.Status != StatusSuccess && run.Status != StatusFailed) {
		return
	}
	cur, err := p.e.Store.Get("", p.app.ID)
	if err != nil {
		return
	}
	key := itoa(run.Preview)
	var live *Release
	if run.Status == StatusFailed {
		live = p.app.Previews[key] // what was up before this run: it stays up
	}
	id, err := f.comment(ctx, run.Preview, cur.PRComments[key], previewComment(p.app, run.Preview, run, live, link))
	if err != nil {
		p.log.Printf("• comentário no PR #%d: %v", run.Preview, err)
		return
	}
	if id != cur.PRComments[key] {
		p.e.Store.SetPRComment(p.app.ID, run.Preview, id)
	}
	p.log.Printf("• comentário do preview atualizado no PR #%d", run.Preview)
}

// forgePreviewRemoved tells the pull request its preview is gone.
func (e *Engine) forgePreviewRemoved(ctx context.Context, a *App, pr int) {
	id := a.PRComments[itoa(pr)]
	if id == "" {
		return
	}
	defer e.Store.SetPRComment(a.ID, pr, "")
	if !a.Repo.ReportStatus {
		return
	}
	f, err := e.forgeFor(a)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, forgeTimeout)
	defer cancel()
	_, _ = f.comment(ctx, pr, id, previewComment(a, pr, nil, nil, ""))
}

func failedStep(r *Run) string {
	for _, s := range r.Steps {
		if s.Status == StatusFailed {
			if l := stepLabels[s.Name]; l != "" {
				return l
			}
			return s.Name
		}
	}
	return ""
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// previewComment is the pull request comment: the address while the preview
// is up, what failed, or that it was removed (run nil). Everything in it comes
// from Dockpilot's own settings, never from the pull request.
func previewComment(a *App, pr int, run *Run, live *Release, link string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<!-- dockpilot:%s:pr-%d -->\n", a.ID, pr)
	switch {
	case run == nil:
		fmt.Fprintf(&b, "### 🧹 Preview removido · %s\n\nO pull request foi fechado e o ambiente dele saiu do ar.\n", a.Name)
	case run.Status == StatusSuccess:
		fmt.Fprintf(&b, "### ✅ Preview no ar · %s\n\n", a.Name)
		if run.URL != "" {
			fmt.Fprintf(&b, "**%s**\n\n", run.URL)
		}
		fmt.Fprintf(&b, "Deploy #%d do commit `%s`", run.Number, short(run.Commit))
		if link != "" {
			fmt.Fprintf(&b, " · [ver no Dockpilot](%s)", link)
		}
		b.WriteString("\n\nAtualizado a cada push neste PR; sai do ar quando o PR fechar.\n")
	default:
		fmt.Fprintf(&b, "### ❌ Preview falhou · %s\n\nO deploy #%d do commit `%s` falhou", a.Name, run.Number, short(run.Commit))
		if s := failedStep(run); s != "" {
			fmt.Fprintf(&b, " em **%s**", s)
		}
		b.WriteString(".")
		if link != "" {
			fmt.Fprintf(&b, " [Ver o log](%s).", link)
		}
		if live != nil && live.URL != "" {
			fmt.Fprintf(&b, "\n\nA versão anterior continua no ar: %s", live.URL)
		}
		b.WriteString("\n")
	}
	return b.String()
}
