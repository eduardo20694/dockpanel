package cicd

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sign(secret, body string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(body))
	return hex.EncodeToString(m.Sum(nil))
}

func TestVerifyWebhook(t *testing.T) {
	body := `{"ref":"refs/heads/main"}`
	h := http.Header{}
	if VerifyWebhook(h, []byte(body), "s3cret") == nil {
		t.Fatal("sem assinatura aceito")
	}
	h.Set("X-Hub-Signature-256", "sha256="+sign("s3cret", body))
	if err := VerifyWebhook(h, []byte(body), "s3cret"); err != nil {
		t.Fatal(err)
	}
	if VerifyWebhook(h, []byte(body+" "), "s3cret") == nil {
		t.Fatal("corpo alterado aceito")
	}
	if VerifyWebhook(h, []byte(body), "") == nil {
		t.Fatal("segredo vazio aceito")
	}
	g := http.Header{}
	g.Set("X-Gitea-Signature", sign("s3cret", body))
	if VerifyWebhook(g, []byte(body), "s3cret") != nil {
		t.Fatal("gitea recusado")
	}
	l := http.Header{}
	l.Set("X-Gitlab-Token", "s3cret")
	if VerifyWebhook(l, []byte(body), "s3cret") != nil {
		t.Fatal("gitlab recusado")
	}
	l.Set("X-Gitlab-Token", "wrong")
	if VerifyWebhook(l, []byte(body), "s3cret") == nil {
		t.Fatal("token gitlab errado aceito")
	}
}

func TestParseWebhooks(t *testing.T) {
	gh := http.Header{"X-Github-Event": {"push"}}
	ev, err := ParseWebhook(gh, []byte(`{"ref":"refs/heads/main","after":"abc1234def","head_commit":{"message":"fix: x\n\nlong"},"pusher":{"name":"ana"},"repository":{"clone_url":"https://github.com/acme/api.git"}}`))
	if err != nil || ev.Kind != "push" || ev.Branch != "main" || ev.Message != "fix: x" || ev.Author != "ana" || len(ev.Repos) != 1 {
		t.Fatalf("github push: %+v %v", ev, err)
	}
	pr, _ := ParseWebhook(http.Header{"X-Github-Event": {"pull_request"}}, []byte(`{"action":"synchronize","number":7,"pull_request":{"title":"T","head":{"ref":"feat","sha":"abcdef1","repo":{"full_name":"evil/api"}},"base":{"ref":"main","repo":{"full_name":"acme/api"}}}}`))
	if pr.Kind != "pr" || pr.PR != 7 || pr.PRAction != "updated" || !pr.PRFork || pr.PRRef != "refs/pull/7/head" {
		t.Fatalf("github pr: %+v", pr)
	}
	gl, _ := ParseWebhook(http.Header{"X-Gitlab-Event": {"Merge Request Hook"}}, []byte(`{"object_kind":"merge_request","object_attributes":{"iid":3,"action":"open","source_branch":"feat","target_branch":"main","source_project_id":1,"target_project_id":1,"last_commit":{"id":"abcdef12"}},"project":{"git_http_url":"https://gitlab.com/acme/api.git"}}`))
	if gl.PR != 3 || gl.PRAction != "opened" || gl.PRFork || gl.PRRef != "refs/heads/feat" {
		t.Fatalf("gitlab mr: %+v", gl)
	}
	bb, _ := ParseWebhook(http.Header{"X-Event-Key": {"repo:push"}}, []byte(`{"push":{"changes":[{"new":{"type":"branch","name":"main","target":{"hash":"abcdef12","message":"m"}}}]},"repository":{"links":{"html":{"href":"https://bitbucket.org/acme/api"}}}}`))
	if bb.Kind != "push" || bb.Branch != "main" || bb.Commit != "abcdef12" {
		t.Fatalf("bitbucket: %+v", bb)
	}
	gt, _ := ParseWebhook(http.Header{"X-Gitea-Event": {"push"}, "X-Github-Event": {"push"}}, []byte(`{"ref":"refs/heads/main","after":"0000000000000000000000000000000000000000"}`))
	if gt.Provider != "gitea" || !gt.Deleted {
		t.Fatalf("gitea delete: %+v", gt)
	}
	if _, err := ParseWebhook(http.Header{}, []byte(`{}`)); err == nil {
		t.Fatal("provedor desconhecido aceito")
	}
}

func TestHandleEventRules(t *testing.T) {
	fx := &fakeExec{handler: (&dockerSim{healthy: true}).handle}
	e := newTestEngine(t, fx)
	in := AppInput{Name: strPtr("api"), Repo: &RepoInput{URL: strPtr("https://github.com/acme/api.git")}, AutoDeploy: boolPtr(false),
		Preview: &PreviewSpec{Enabled: true, Domain: "preview.acme.dev"}}
	a, _, err := e.Store.Create("default", "x", in)
	if err != nil {
		t.Fatal(err)
	}
	push := HookEvent{Provider: "github", Kind: "push", Branch: "main", Repos: []string{"git@github.com:acme/api.git"}}
	if res, _ := e.HandleEvent(a, push); res.Action != "ignored" || !strings.Contains(res.Reason, "automático") {
		t.Fatalf("auto deploy desligado: %+v", res)
	}
	_, _ = e.Store.Update("default", a.ID, AppInput{AutoDeploy: boolPtr(true)})
	a, _ = e.Store.Get("", a.ID)
	other := push
	other.Repos = []string{"https://github.com/evil/api.git"}
	if res, _ := e.HandleEvent(a, other); res.Action != "ignored" {
		t.Fatal("repositório diferente aceito")
	}
	dev := push
	dev.Branch = "dev"
	if res, _ := e.HandleEvent(a, dev); res.Action != "ignored" {
		t.Fatal("outra branch aceita")
	}
	fork := HookEvent{Provider: "github", Kind: "pr", PR: 4, PRAction: "opened", PRBase: "main", PRFork: true, PRRef: "refs/pull/4/head"}
	if res, _ := e.HandleEvent(a, fork); res.Action != "ignored" || !strings.Contains(res.Reason, "fork") {
		t.Fatalf("PR de fork aceito: %+v", res)
	}
	res, err := e.HandleEvent(a, push)
	if err != nil || res.Action != "deploy" {
		t.Fatalf("%+v %v", res, err)
	}
	waitRun(t, e.Store, res.RunID)
	if r, _ := e.HandleEvent(a, HookEvent{Kind: "ping"}); r.Action != "pong" {
		t.Fatal("ping")
	}
}

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestDetect(t *testing.T) {
	cases := []struct {
		files map[string]string
		kind  string
		port  int
		has   string
	}{
		{map[string]string{"package.json": `{"scripts":{"start":"node s.js","build":"tsc"},"engines":{"node":"20.x"}}`, "pnpm-lock.yaml": ""}, "node", 3000, "corepack pnpm install --frozen-lockfile"},
		{map[string]string{"package.json": `{"scripts":{"build":"vite build"},"devDependencies":{"vite":"5"}}`, "package-lock.json": "{}"}, "node-static", 80, "/app/dist"},
		{map[string]string{"go.mod": "module x\n\ngo 1.24\n", "main.go": "package main\nfunc main(){}\n"}, "go", 8080, "golang:1.24-alpine"},
		{map[string]string{"go.mod": "module x\n", "cmd/api/main.go": "package main\n"}, "go", 8080, "./cmd/api"},
		{map[string]string{"requirements.txt": "fastapi\nuvicorn\n", "main.py": ""}, "python", 8000, "uvicorn main:app"},
		{map[string]string{"index.html": "<h1>oi</h1>"}, "static", 80, "nginx"},
		{map[string]string{"Dockerfile": "FROM x\nEXPOSE 5000\n"}, "dockerfile", 5000, ""},
	}
	for _, c := range cases {
		dir := writeTree(t, c.files)
		p, err := Detect(dir, BuildSpec{Type: BuildAuto}, DeploySpec{HealthPath: "/health", HealthTimeout: 30})
		if err != nil {
			t.Fatalf("%s: %v", c.kind, err)
		}
		if p.Kind != c.kind || p.Port != c.port || !strings.Contains(p.Files[generatedDockerfile], c.has) {
			t.Fatalf("%s: %+v\n%s", c.kind, p, p.Files[generatedDockerfile])
		}
		if c.kind != "dockerfile" && !strings.Contains(p.Files[generatedDockerfile], "HEALTHCHECK") {
			t.Fatalf("%s sem HEALTHCHECK", c.kind)
		}
	}
	if _, err := Detect(writeTree(t, map[string]string{"README.md": "x"}), BuildSpec{Type: BuildAuto}, DeploySpec{}); err == nil {
		t.Fatal("projeto vazio aceito")
	}
	// A command with quotes stays one JSON argument.
	dir := writeTree(t, map[string]string{"package.json": `{"scripts":{"start":"x"}}`})
	p, _ := Detect(dir, BuildSpec{Type: BuildAuto, StartCmd: `node -e "console.log('oi')"`}, DeploySpec{})
	if !strings.Contains(p.Files[generatedDockerfile], `CMD ["sh", "-c", "node -e \"console.log('oi')\""]`) {
		t.Fatal(p.Files[generatedDockerfile])
	}
	if err := writePlan(dir, p); err != nil {
		t.Fatal(err)
	}
	if ig := readFile(t, filepath.Join(dir, ".dockerignore")); !strings.Contains(ig, ".git") || !strings.Contains(ig, "!"+generatedDockerfile) {
		t.Fatal(ig)
	}
}

func TestReadInsideRefusesLinks(t *testing.T) {
	dir := writeTree(t, map[string]string{"a.txt": "ok"})
	if err := os.Symlink(filepath.Join(dir, "a.txt"), filepath.Join(dir, "Dockerfile")); err != nil {
		t.Skip("sem permissão para links simbólicos")
	}
	if _, err := readInside(dir, "Dockerfile", 1<<10); err == nil {
		t.Fatal("link simbólico lido")
	}
	if _, err := readInside(dir, "../x", 1<<10); err == nil {
		t.Fatal("caminho fora aceito")
	}
}

func TestComposeGuard(t *testing.T) {
	bad := precheckCompose([]byte("include:\n  - other.yml\nservices:\n  a:\n    image: x\n    env_file: ../../secrets.env\n    build:\n      context: .\n      ssh: [default]\n"), false)
	if len(bad) != 3 {
		t.Fatalf("precheck: %v", bad)
	}
	dir := t.TempDir()
	resolved := `{"services":{
	  "web":{"image":"x","privileged":true,"cap_add":["SYS_ADMIN","CHOWN"],"network_mode":"host",
	    "volumes":[{"type":"bind","source":"/var/run/docker.sock","target":"/s"},{"type":"bind","source":"` + filepath.ToSlash(filepath.Join(dir, "data")) + `","target":"/d"},{"type":"volume","source":"panel","target":"/p"}],
	    "labels":{"traefik.http.routers.x.rule":"Host(x)"}},
	  "ok":{"image":"y","volumes":[{"type":"volume","source":"data","target":"/data"}]}},
	  "volumes":{"panel":{"name":"dockpilot-data","external":true},"data":{"name":"p_data"}}}`
	got := guardResolved([]byte(resolved), guardOpts{Dir: dir, Local: true})
	joined := strings.Join(got, "\n")
	for _, want := range []string{"privileged", "SYS_ADMIN", "network_mode", "docker.sock", "volume externo", "traefik"} {
		if !strings.Contains(joined, want) {
			t.Errorf("faltou %q em:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "CHOWN") || strings.Contains(joined, "/d ") || strings.Contains(joined, "ok:") {
		t.Errorf("recusou o que é permitido:\n%s", joined)
	}
	// Remote hosts: relative binds are refused, labels always.
	remote := guardResolved([]byte(`{"services":{"a":{"volumes":[{"type":"bind","source":"/srv/x","target":"/x"}]}}}`), guardOpts{Dir: dir})
	if len(remote) != 1 {
		t.Fatalf("remoto: %v", remote)
	}
	allowed := guardResolved([]byte(`{"services":{"a":{"privileged":true,"labels":{"dockpilot.app":"x"}}}}`), guardOpts{AllowPrivileged: true})
	if len(allowed) != 1 || !strings.Contains(allowed[0], "dockpilot.app") {
		t.Fatalf("modo privilegiado: %v", allowed)
	}
}

func TestRunLogRedacts(t *testing.T) {
	l, err := openRunLog(filepath.Join(t.TempDir(), "x.log"))
	if err != nil {
		t.Fatal(err)
	}
	l.hide("hunter2-password")
	off, ch, stop := l.Subscribe()
	defer stop()
	if off != 0 {
		t.Fatal(off)
	}
	_, _ = l.Write([]byte("conectando com hunter2-password\r\npartial"))
	line := string(<-ch)
	if strings.Contains(line, "hunter2") || !strings.Contains(line, "****") {
		t.Fatal(line)
	}
	_ = l.Close()
	if string(<-ch) != "partial\n" {
		t.Fatal("linha parcial perdida")
	}
	if _, open := <-ch; open {
		t.Fatal("canal não fechou")
	}
}

func TestGitEnvKeepsTokenOutOfArgs(t *testing.T) {
	env, hide, cleanup, err := gitEnv(checkoutOpts{URL: "https://gitlab.com/acme/api.git", Credential: "glpat-abcdefgh"})
	defer cleanup()
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "GIT_CONFIG_KEY_0=http.https://gitlab.com/.extraHeader") || !strings.Contains(joined, "GIT_CONFIG_GLOBAL=") {
		t.Fatal(joined)
	}
	if len(hide) < 2 {
		t.Fatal("valores a esconder")
	}
	if _, _, _, err := gitEnv(checkoutOpts{URL: "git@github.com:a/b.git", Credential: "token"}); err == nil {
		t.Fatal("token em ssh aceito")
	}
	if _, err := refspecFor("refs/pull/../x"); err == nil {
		t.Fatal("ref inválida aceita")
	}
}
