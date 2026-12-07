package cicd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const testSHA = "0123456789abcdef0123456789abcdef01234567" // what dockerSim's git log answers

// forgeRec plays a Git host API and records what Dockpilot sent.
type forgeRec struct {
	mu    sync.Mutex
	reqs  []forgeCall
	codes map[string]int // path suffix → answer
	count int
}

type forgeCall struct {
	Method, URL, Auth, Token string
	Body                     map[string]any
}

func (f *forgeRec) RoundTrip(r *http.Request) (*http.Response, error) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, forgeCall{Method: r.Method, URL: r.URL.String(), Auth: r.Header.Get("Authorization"),
		Token: r.Header.Get("PRIVATE-TOKEN"), Body: body})
	code := http.StatusCreated
	for suffix, c := range f.codes {
		if strings.HasSuffix(r.URL.EscapedPath(), suffix) {
			code = c
		}
	}
	f.count++
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"id":%d}`, 1000+f.count))), Request: r}, nil
}

func (f *forgeRec) calls() []forgeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]forgeCall(nil), f.reqs...)
}

func (f *forgeRec) setCode(suffix string, code int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.codes == nil {
		f.codes = map[string]int{}
	}
	f.codes[suffix] = code
}

func TestRepoAddressAndProvider(t *testing.T) {
	cases := []struct{ url, origin, path, provider string }{
		{"https://github.com/acme/web.git", "https://github.com", "acme/web", ProviderGitHub},
		{"git@gitlab.com:group/sub/api.git", "https://gitlab.com", "group/sub/api", ProviderGitLab},
		{"ssh://git@git.acme.dev:2222/team/app.git", "https://git.acme.dev", "team/app", ""},
		{"https://codeberg.org/ana/site", "https://codeberg.org", "ana/site", ProviderGitea},
		{"https://bitbucket.org/ws/repo.git", "https://bitbucket.org", "ws/repo", ProviderBitbucket},
		{"http://gitea.lan:3000/forge/ana/site.git", "http://gitea.lan:3000", "forge/ana/site", ProviderGitea},
	}
	for _, c := range cases {
		origin, _, segs, err := repoAddress(c.url)
		if err != nil || origin != c.origin || strings.Join(segs, "/") != c.path {
			t.Errorf("%s: origem %q caminho %q erro %v", c.url, origin, strings.Join(segs, "/"), err)
		}
		if got := guessProvider(c.url); got != c.provider {
			t.Errorf("%s: provedor %q, esperado %q", c.url, got, c.provider)
		}
	}
	for _, bad := range []string{"https://github.com/acme", "https://github.com/acme/../x", "file:///tmp/repo/x"} {
		if _, _, _, err := repoAddress(bad); err == nil {
			t.Errorf("%s aceito", bad)
		}
	}
}

func TestForgeForHostsAndTokens(t *testing.T) {
	e := newTestEngine(t, &fakeExec{})
	n := 0
	mk := func(url, cred, provider string) *App {
		t.Helper()
		n++
		in := AppInput{Name: strPtr(fmt.Sprintf("app%d", n)), Repo: &RepoInput{URL: strPtr(url), Credential: strPtr(cred), Provider: strPtr(provider)},
			Build: &BuildSpec{Type: BuildDockerfile}}
		a, _, err := e.Store.Create("default", "x", in)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	authOf := func(f *forge) string {
		r, _ := http.NewRequest(http.MethodPost, "https://x/", nil)
		f.auth(r)
		return r.Header.Get("Authorization") + r.Header.Get("PRIVATE-TOKEN")
	}
	cases := []struct {
		app             *App
		api, repo, auth string
	}{
		{mk("https://github.com/acme/web.git", "ghp_abc123token", ""), "https://api.github.com", "repos/acme/web", "Bearer ghp_abc123token"},
		{mk("https://github.acme.dev/team/app.git", "x-access-token:ghs_inst", ""), "https://github.acme.dev/api/v3", "repos/team/app", "Bearer ghs_inst"},
		{mk("https://gitlab.com/group/sub/api.git", "oauth2:glpat-xyz123456", ""), "https://gitlab.com/api/v4", "projects/group%2Fsub%2Fapi", "glpat-xyz123456"},
		{mk("https://git.acme.dev/forge/ana/site.git", "tok123456", "gitea"), "https://git.acme.dev/forge/api/v1", "repos/ana/site", "token tok123456"},
		{mk("https://bitbucket.org/ws/repo.git", "ana:app-pass-123", ""), "https://api.bitbucket.org/2.0", "repositories/ws/repo",
			"Basic " + base64.StdEncoding.EncodeToString([]byte("ana:app-pass-123"))},
		{mk("https://bitbucket.org/ws/other.git", "x-token-auth:repo-token", ""), "https://api.bitbucket.org/2.0", "repositories/ws/other", "Bearer repo-token"},
	}
	for _, c := range cases {
		f, err := e.forgeFor(c.app)
		if err != nil {
			t.Errorf("%s: %v", c.app.Repo.URL, err)
			continue
		}
		if f.api != c.api || f.repo != c.repo || authOf(f) != c.auth {
			t.Errorf("%s: api %q repo %q auth %q", c.app.Repo.URL, f.api, f.repo, authOf(f))
		}
	}
	for _, bad := range []struct {
		app  *App
		want string
	}{
		{mk("https://bitbucket.acme.dev/scm/team/app.git", "tok", ""), "Bitbucket Cloud"},
		{mk("https://github.com/acme/key.git", "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----", ""), "chave SSH"},
		{mk("https://github.com/acme/none.git", "", ""), "sem credencial"},
		{mk("https://git.acme.dev/team/app.git", "tok", ""), "provedor"},
	} {
		if _, err := e.forgeFor(bad.app); err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("%s: erro %v, esperado %q", bad.app.Repo.URL, err, bad.want)
		}
	}
}

func TestBitbucketStatusAlwaysHasALink(t *testing.T) {
	rec := &forgeRec{}
	f := &forge{provider: ProviderBitbucket, api: "https://api.bitbucket.org/2.0", repo: "repositories/ws/repo",
		web: "https://bitbucket.org/ws/repo", client: &http.Client{Transport: rec}, auth: func(*http.Request) {}}
	err := f.status(context.Background(), statusReq{SHA: testSHA, State: "failure", Context: "dockpilot/web", Key: "dockpilot-abc",
		Description: strings.Repeat("x", 200)})
	if err != nil {
		t.Fatal(err)
	}
	c := rec.calls()[0]
	desc, _ := c.Body["description"].(string)
	if c.URL != "https://api.bitbucket.org/2.0/repositories/ws/repo/commit/"+testSHA+"/statuses/build" ||
		c.Body["state"] != "FAILED" || c.Body["url"] != "https://bitbucket.org/ws/repo" || c.Body["key"] != "dockpilot-abc" ||
		len([]rune(desc)) != 140 {
		t.Fatalf("%+v", c)
	}
}

// A redirect must not carry the token to another host: Go forwards custom
// headers such as PRIVATE-TOKEN when it follows one.
func TestForgeDoesNotFollowRedirects(t *testing.T) {
	var leaked atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("PRIVATE-TOKEN") != "" {
			leaked.Store(true)
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer other.Close()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	defer api.Close()
	f := &forge{provider: ProviderGitLab, api: api.URL + "/api/v4", repo: "projects/x%2Fy", client: forgeHTTP,
		auth: func(r *http.Request) { r.Header.Set("PRIVATE-TOKEN", "glpat-segredo") }}
	err := f.status(context.Background(), statusReq{SHA: testSHA, State: "success", Context: "dockpilot/x"})
	if err == nil || !strings.Contains(err.Error(), "307") {
		t.Fatalf("erro %v", err)
	}
	if leaked.Load() {
		t.Fatal("o token seguiu o redirecionamento")
	}
}

func TestCommitStatusOnGitHub(t *testing.T) {
	sim := &dockerSim{healthy: true, dockerfile: "FROM alpine\nEXPOSE 8080\n"}
	e := newTestEngine(t, &fakeExec{handler: sim.handle})
	rec := &forgeRec{}
	e.HTTP = &http.Client{Transport: rec}
	e.PublicURL = "https://painel.acme.dev"
	in := AppInput{Name: strPtr("web"),
		Repo:   &RepoInput{URL: strPtr("https://github.com/acme/web.git"), Credential: strPtr("ghp_tokentokentoken"), ReportStatus: boolPtr(true)},
		Build:  &BuildSpec{Type: BuildDockerfile},
		Deploy: &DeploySpec{WatchSeconds: -1}}
	a, _, err := e.Store.Create("default", "x", in)
	if err != nil {
		t.Fatal(err)
	}
	run, _ := e.Trigger(a.ID, Trigger{Kind: "manual"})
	if got := waitRun(t, e.Store, run.ID); got.Status != StatusSuccess {
		t.Fatalf("%s: %s", got.Status, got.Error)
	}
	waitFor(t, "status final", func() bool {
		return strings.Contains(readFile(t, e.Store.LogPath(run.ID)), "status publicado no GitHub (dockpilot/web)")
	})
	calls := rec.calls()
	if len(calls) != 2 {
		t.Fatalf("%d chamadas: %+v", len(calls), calls)
	}
	link := "https://painel.acme.dev/apps/" + a.ID + "?run=" + run.ID
	for i, state := range []string{"pending", "success"} {
		c := calls[i]
		if c.Method != http.MethodPost || c.URL != "https://api.github.com/repos/acme/web/statuses/"+testSHA ||
			c.Auth != "Bearer ghp_tokentokentoken" || c.Body["state"] != state || c.Body["context"] != "dockpilot/web" || c.Body["target_url"] != link {
			t.Fatalf("chamada %d: %+v", i, c)
		}
	}
	if strings.Contains(readFile(t, e.Store.LogPath(run.ID)), "ghp_tokentokentoken") {
		t.Fatal("token no log")
	}

	// A failed build marks the commit failed, naming only the step: public
	// repositories show statuses to everyone.
	sim.failBuild = true
	run2, _ := e.Trigger(a.ID, Trigger{Kind: "manual"})
	waitRun(t, e.Store, run2.ID)
	waitFor(t, "status de falha", func() bool { return len(rec.calls()) == 4 })
	if c := rec.calls()[3]; c.Body["state"] != "failure" || c.Body["description"] != "#2 falhou em Build" {
		t.Fatalf("%+v", c)
	}
}

func TestPreviewCommentOnGitLab(t *testing.T) {
	sim := &dockerSim{healthy: true, dockerfile: "FROM alpine\nEXPOSE 8080\n"}
	e := newTestEngine(t, &fakeExec{handler: sim.handle})
	rec := &forgeRec{}
	e.HTTP = &http.Client{Transport: rec}
	in := AppInput{Name: strPtr("api"),
		Repo:    &RepoInput{URL: strPtr("https://gitlab.com/group/sub/api.git"), Credential: strPtr("oauth2:glpat-abcdefghijk"), ReportStatus: boolPtr(true)},
		Build:   &BuildSpec{Type: BuildDockerfile},
		Preview: &PreviewSpec{Enabled: true, Domain: "preview.acme.dev"}}
	a, _, err := e.Store.Create("default", "x", in)
	if err != nil {
		t.Fatal(err)
	}
	comment := func() string {
		b, _ := e.Store.Get("", a.ID)
		return b.PRComments["12"]
	}
	preview := func(calls int) {
		t.Helper()
		run, err := e.Trigger(a.ID, Trigger{Kind: "webhook", Preview: 12, PreviewRef: "refs/heads/feat-x", Branch: "feat-x", Title: "Checkout novo"})
		if err != nil {
			t.Fatal(err)
		}
		if got := waitRun(t, e.Store, run.ID); got.Status != StatusSuccess {
			t.Fatalf("%s: %s", got.Status, got.Error)
		}
		waitFor(t, fmt.Sprintf("%d chamadas", calls), func() bool { return len(rec.calls()) == calls })
		waitFor(t, "comentário gravado", func() bool { return strings.Contains(readFile(t, e.Store.LogPath(run.ID)), "comentário do preview") })
	}
	project := "https://gitlab.com/api/v4/projects/group%2Fsub%2Fapi"

	preview(3)
	calls := rec.calls()
	if c := calls[0]; c.URL != project+"/statuses/"+testSHA || c.Token != "glpat-abcdefghijk" || c.Body["state"] != "running" || c.Body["name"] != "dockpilot/api (preview)" {
		t.Fatalf("status inicial: %+v", c)
	}
	if c := calls[1]; c.Body["state"] != "success" {
		t.Fatalf("status final: %+v", c)
	}
	body := fmt.Sprint(calls[2].Body["body"])
	if c := calls[2]; c.Method != http.MethodPost || c.URL != project+"/merge_requests/12/notes" ||
		!strings.Contains(body, "http://pr-12.preview.acme.dev") || !strings.Contains(body, "<!-- dockpilot:"+a.ID+":pr-12 -->") {
		t.Fatalf("comentário: %+v", c)
	}
	first := comment()
	if first != "1003" {
		t.Fatalf("id do comentário %q", first)
	}

	// A new push to the pull request edits the same comment...
	preview(6)
	if c := rec.calls()[5]; c.Method != http.MethodPut || c.URL != project+"/merge_requests/12/notes/"+first {
		t.Fatalf("edição: %+v", c)
	}
	// ...and one someone deleted is posted again.
	rec.setCode("/notes/"+first, http.StatusNotFound)
	preview(10)
	second := comment()
	if c := rec.calls()[9]; c.Method != http.MethodPost || second == first || second == "" {
		t.Fatalf("recriação: %+v (id %q)", c, second)
	}

	// Closing the pull request says so in the comment.
	if err := e.RemovePreview(context.Background(), a.ID, 12, "gitlab:ana"); err != nil {
		t.Fatal(err)
	}
	calls = rec.calls()
	if c := calls[len(calls)-1]; c.Method != http.MethodPut || !strings.HasSuffix(c.URL, "/notes/"+second) || !strings.Contains(fmt.Sprint(c.Body["body"]), "Preview removido") {
		t.Fatalf("remoção: %+v", c)
	}
	if comment() != "" {
		t.Fatal("o id do comentário ficou para trás")
	}
}

func TestReportStatusNeedsARepositoryBuild(t *testing.T) {
	in := imageInput("web")
	in.Repo = &RepoInput{URL: strPtr("https://github.com/acme/web.git"), ReportStatus: boolPtr(true)}
	if _, _, err := newTestStore(t).Create("default", "x", in); err == nil || !strings.Contains(err.Error(), "imagem pronta") {
		t.Fatalf("erro %v", err)
	}
	in2 := AppInput{Name: strPtr("api"), Repo: &RepoInput{URL: strPtr("https://git.acme.dev/a/b.git"), Provider: strPtr("svn")}}
	if _, _, err := newTestStore(t).Create("default", "x", in2); err == nil || !strings.Contains(err.Error(), "provedor") {
		t.Fatalf("erro %v", err)
	}
}

// A webhook from a self-hosted Git tells which API to call.
func TestWebhookTeachesTheProvider(t *testing.T) {
	e := newTestEngine(t, &fakeExec{})
	in := AppInput{Name: strPtr("api"), Repo: &RepoInput{URL: strPtr("https://git.acme.dev/team/api.git")}, AutoDeploy: boolPtr(false)}
	a, _, err := e.Store.Create("default", "x", in)
	if err != nil {
		t.Fatal(err)
	}
	other := HookEvent{Provider: "gitlab", Kind: "push", Branch: "main", Repos: []string{"https://git.other.dev/x/y.git"}}
	if _, err := e.HandleEvent(a, other); err != nil {
		t.Fatal(err)
	}
	if b, _ := e.Store.Get("", a.ID); b.Repo.Provider != "" {
		t.Fatalf("aprendeu de outro repositório: %q", b.Repo.Provider)
	}
	ping := HookEvent{Provider: "gitea", Kind: "ping", Repos: []string{"https://git.acme.dev/team/api.git"}}
	if _, err := e.HandleEvent(a, ping); err != nil {
		t.Fatal(err)
	}
	if b, _ := e.Store.Get("", a.ID); b.Repo.Provider != ProviderGitea {
		t.Fatalf("provedor %q", b.Repo.Provider)
	}
}
