package cicd

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dockerpilot/internal/audit"
)

// dockerSim answers the docker and git commands of a pipeline.
type dockerSim struct {
	healthy     bool
	oldNames    string
	imageConfig string
	dockerfile  string
	failBuild   bool
}

func (d *dockerSim) handle(c Cmd) (string, error) {
	if c.Name == "git" {
		if argsHave(c, "checkout") && d.dockerfile != "" {
			_ = os.WriteFile(filepath.Join(c.Dir, "Dockerfile"), []byte(d.dockerfile), 0o644)
		}
		if argsHave(c, "log", "-1") {
			return "0123456789abcdef0123456789abcdef01234567\x1fAna\x1fadd feature", nil
		}
		return "", nil
	}
	switch {
	case argsHave(c, "build"):
		if d.failBuild {
			return "step 3/5 failed", errors.New("exit status 1")
		}
		return "#1 done", nil
	case argsHave(c, "image", "inspect", "RepoDigests"):
		return "docker.io/library/nginx@sha256:" + strings.Repeat("a", 64), nil
	case argsHave(c, "image", "inspect", "{{json .Config}}"):
		if d.imageConfig != "" {
			return d.imageConfig, nil
		}
		return `{"Labels":{},"ExposedPorts":{"80/tcp":{}},"Healthcheck":null}`, nil
	case argsHave(c, "ps", "-a", "{{.Names}}"):
		return d.oldNames, nil
	case argsHave(c, "info", "LoggingDriver"):
		return "json-file", nil
	case argsHave(c, "run", "--rm", "--network none", "command -v wget"):
		return "/usr/bin/wget", nil
	case argsHave(c, "inspect", "{{json .State}}"):
		if d.healthy {
			return `{"Status":"running","Running":true,"ExitCode":0,"Health":{"Status":"healthy"}}|0`, nil
		}
		return `{"Status":"running","Running":true,"ExitCode":0,"Health":{"Status":"unhealthy"}}|0`, nil
	}
	return "", nil
}

func TestImagePipelineDeploysWithRouting(t *testing.T) {
	sim := &dockerSim{healthy: true, oldNames: "dp-web-old"}
	fx := &fakeExec{handler: sim.handle}
	e := newTestEngine(t, fx)
	e.Secrets = fakeSecrets{env: map[string]string{"DATABASE_URL": "postgres://u:hunter2-secret@db/app"}}
	var events int32
	e.Audit = func(audit.Event) { atomic.AddInt32(&events, 1) }
	_ = e.saveProxy("", ProxySettings{Installed: true, HTTPS: true, Email: "ops@acme.dev"})
	in := imageInput("web", "web.acme.dev")
	in.Deploy.HealthPath = "/health"
	in.Env = &map[string]string{"MODE": "prod"}
	a, _, err := e.Store.Create("default", "x", in)
	if err != nil {
		t.Fatal(err)
	}
	run, err := e.Trigger(a.ID, Trigger{Kind: "manual", Actor: "ana"})
	if err != nil {
		t.Fatal(err)
	}
	got := waitRun(t, e.Store, run.ID)
	if got.Status != StatusSuccess {
		t.Fatalf("status %s: %s\n%s", got.Status, got.Error, readFile(t, e.Store.LogPath(run.ID)))
	}
	if got.URL != "https://web.acme.dev" || !strings.Contains(got.Image, "@sha256:") {
		t.Fatalf("url %q imagem %q", got.URL, got.Image)
	}
	creates := fx.find(func(c Cmd) bool { return argsHave(c, "create", "--name") })
	if len(creates) != 1 {
		t.Fatalf("%d creates", len(creates))
	}
	cr := creates[0]
	for _, want := range []string{"--name dp-web-1", "--network dockpilot", "--network-alias web", "no-new-privileges",
		"traefik.http.routers.dp-web.rule=Host(`web.acme.dev`)", "traefik.http.routers.dp-web.tls.certresolver=le",
		"dockpilot.app.id=" + a.ID, "--health-cmd", "--env-file"} {
		if !argsHave(cr, want) {
			t.Errorf("create sem %q: %v", want, cr.Args)
		}
	}
	if argsHave(cr, "hunter2") {
		t.Fatal("segredo do cofre na linha de comando")
	}
	// The old container goes away only after the new one is healthy.
	if len(fx.find(func(c Cmd) bool { return argsHave(c, "rm", "dp-web-old") })) == 0 {
		t.Fatal("container antigo não foi removido")
	}
	cur, _ := e.Store.Get("", a.ID)
	if cur.Current == nil || cur.Current.RunID != run.ID || cur.Current.Container != "dp-web-1" {
		t.Fatalf("release atual: %+v", cur.Current)
	}
	log := readFile(t, e.Store.LogPath(run.ID))
	if strings.Contains(log, "hunter2") {
		t.Fatal("segredo no log")
	}
	if atomic.LoadInt32(&events) == 0 {
		t.Fatal("nada auditado")
	}
	// The work folder (with the env file) is gone.
	if entries, _ := os.ReadDir(filepath.Join(e.Store.Dir(), "work")); len(entries) != 0 {
		t.Fatal("pasta de trabalho ficou para trás")
	}
}

func TestLockedEnvStopsDeploy(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cicd")
	s, err := Open(dir, memSealer{})
	if err != nil {
		t.Fatal(err)
	}
	in := imageInput("web")
	in.Env = &map[string]string{"DB_PASSWORD": "valor-secreto-123"}
	a, _, err := s.Create("default", "x", in)
	if err != nil {
		t.Fatal(err)
	}
	// The panel comes back with another key: deploying without the
	// variables would start the app half configured.
	locked, err := Open(dir, noKeySealer{})
	if err != nil {
		t.Fatal(err)
	}
	sim := &dockerSim{healthy: true}
	fx := &fakeExec{handler: sim.handle}
	e := &Engine{Store: locked, Exec: fx, Workers: 1, Timeout: time.Minute, ProbeImage: "busybox:1.36"}
	e.ResolveHost = func(string) (string, bool) { return "", true }
	run, err := e.Trigger(a.ID, Trigger{Kind: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	got := waitRun(t, locked, run.ID)
	if got.Status != StatusFailed || !strings.Contains(got.Error, "DOCKERPILOT_SECRETS_KEY") {
		t.Fatalf("status %s erro %q", got.Status, got.Error)
	}
	if n := len(fx.find(func(c Cmd) bool { return argsHave(c, " pull ") || argsHave(c, " create ") })); n != 0 {
		t.Fatalf("o deploy seguiu sem as variáveis (%d comandos)", n)
	}
}

func TestSensitiveValuesStayOutOfRunLog(t *testing.T) {
	sim := &dockerSim{healthy: true}
	fx := &fakeExec{handler: func(c Cmd) (string, error) {
		if argsHave(c, " pull -- ") {
			// A tool that prints what it received, without NAME= in front.
			return "conectando com valor-secreto-123 em postgres://app:senha-do-banco@db/app modo production-mode\n", nil
		}
		return sim.handle(c)
	}}
	e := newTestEngine(t, fx)
	in := imageInput("web")
	in.Env = &map[string]string{
		"DB_PASS":      "valor-secreto-123",
		"DATABASE_URL": "postgres://app:senha-do-banco@db/app",
		"MODE":         "production-mode",
	}
	a, _, err := e.Store.Create("default", "x", in)
	if err != nil {
		t.Fatal(err)
	}
	run, err := e.Trigger(a.ID, Trigger{Kind: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	got := waitRun(t, e.Store, run.ID)
	log := readFile(t, e.Store.LogPath(run.ID))
	if got.Status != StatusSuccess {
		t.Fatalf("status %s: %s\n%s", got.Status, got.Error, log)
	}
	if strings.Contains(log, "valor-secreto-123") || strings.Contains(log, "senha-do-banco") {
		t.Fatalf("segredo das variáveis no log:\n%s", log)
	}
	if !strings.Contains(log, "production-mode") {
		t.Fatalf("variável comum escondida:\n%s", log)
	}
}

func TestSensitiveEnv(t *testing.T) {
	cases := []struct {
		name, value string
		want        bool
	}{
		{"DB_PASSWORD", "x", true},
		{"stripe_secret", "x", true},
		{"GITHUB_TOKEN", "x", true},
		{"API_KEY", "x", true},
		{"SENTRY_DSN", "x", true},
		{"JWT_PRIVATE", "x", true},
		{"DATABASE_URL", "postgres://u:p@db/app", true},
		{"REDIS_URL", "redis://db:6379/0", false},
		{"MODE", "production", false},
		{"PORT", "8080", false},
	}
	for _, c := range cases {
		if got := sensitiveEnv(c.name, c.value); got != c.want {
			t.Errorf("sensitiveEnv(%q, %q) = %v", c.name, c.value, got)
		}
	}
}

func TestFailedHealthcheckKeepsOldRelease(t *testing.T) {
	sim := &dockerSim{healthy: false, oldNames: "dp-web-old"}
	fx := &fakeExec{handler: sim.handle}
	e := newTestEngine(t, fx)
	a, _, _ := e.Store.Create("default", "x", imageInput("web"))
	prev := &Release{RunID: "run_0000000000000001", Number: 0, Container: "dp-web-old"}
	_ = e.Store.SetRelease(a.ID, 0, prev)
	run, _ := e.Trigger(a.ID, Trigger{Kind: "manual"})
	got := waitRun(t, e.Store, run.ID)
	if got.Status != StatusFailed || !strings.Contains(got.Error, "healthcheck") {
		t.Fatalf("status %s erro %q", got.Status, got.Error)
	}
	if len(fx.find(func(c Cmd) bool { return argsHave(c, "rm", "-f", "dp-web-1") })) == 0 {
		t.Fatal("o container novo não foi removido")
	}
	if len(fx.find(func(c Cmd) bool { return argsHave(c, "rm", "dp-web-old") })) != 0 {
		t.Fatal("o container antigo foi removido")
	}
	cur, _ := e.Store.Get("", a.ID)
	if cur.Current == nil || cur.Current.RunID != prev.RunID {
		t.Fatal("a release anterior deixou de ser a atual")
	}
}

func TestDockerfilePipelineBuildsAndBlocksLabels(t *testing.T) {
	sim := &dockerSim{healthy: true, dockerfile: "FROM alpine\nEXPOSE 8080\n"}
	fx := &fakeExec{handler: sim.handle}
	e := newTestEngine(t, fx)
	in := AppInput{Name: strPtr("api"), Repo: &RepoInput{URL: strPtr("https://github.com/acme/api.git"), Credential: strPtr("ghp_tokentokentoken")},
		Build: &BuildSpec{Type: BuildDockerfile, Args: map[string]string{"NPM_TOKEN": "npm_secret_value"}}}
	a, _, err := e.Store.Create("default", "x", in)
	if err != nil {
		t.Fatal(err)
	}
	run, _ := e.Trigger(a.ID, Trigger{Kind: "manual"})
	got := waitRun(t, e.Store, run.ID)
	if got.Status != StatusSuccess {
		t.Fatalf("%s: %s\n%s", got.Status, got.Error, readFile(t, e.Store.LogPath(run.ID)))
	}
	if got.Commit != "0123456789abcdef0123456789abcdef01234567" || got.Image != "dockpilot/api:1-0123456" {
		t.Fatalf("commit %q imagem %q", got.Commit, got.Image)
	}
	// The token never reaches argv; it goes through GIT_CONFIG_* only.
	for _, c := range fx.find(func(c Cmd) bool { return c.Name == "git" }) {
		if argsHave(c, "ghp_") {
			t.Fatalf("token no argv do git: %v", c.Args)
		}
	}
	fetch := fx.find(func(c Cmd) bool { return c.Name == "git" && argsHave(c, "fetch") })
	if len(fetch) != 1 || !strings.Contains(strings.Join(fetch[0].Env, " "), "GIT_CONFIG_VALUE_0=Authorization: Basic") {
		t.Fatalf("fetch sem credencial no ambiente: %+v", fetch)
	}
	if strings.Contains(readFile(t, e.Store.LogPath(run.ID)), "npm_secret_value") {
		t.Fatal("build arg no log")
	}
	b, _ := e.Store.Get("", a.ID)
	if b.Deploy.Port != 8080 {
		t.Fatalf("porta detectada %d", b.Deploy.Port)
	}

	// An image that tries to route a domain by itself is refused.
	sim.imageConfig = `{"Labels":{"traefik.http.routers.x.rule":"Host(` + "`" + `bank.example` + "`" + `)"}}`
	run2, _ := e.Trigger(a.ID, Trigger{Kind: "manual"})
	got2 := waitRun(t, e.Store, run2.ID)
	if got2.Status != StatusFailed || !strings.Contains(got2.Error, "traefik") {
		t.Fatalf("rótulo traefik aceito: %s %s", got2.Status, got2.Error)
	}
}

func TestBuildFailureStopsPipeline(t *testing.T) {
	sim := &dockerSim{healthy: true, dockerfile: "FROM alpine\n", failBuild: true}
	fx := &fakeExec{handler: sim.handle}
	e := newTestEngine(t, fx)
	a, _, _ := e.Store.Create("default", "x", AppInput{Name: strPtr("api"), Repo: &RepoInput{URL: strPtr("https://github.com/acme/api.git")}, Build: &BuildSpec{Type: BuildDockerfile}})
	run, _ := e.Trigger(a.ID, Trigger{Kind: "manual"})
	got := waitRun(t, e.Store, run.ID)
	if got.Status != StatusFailed {
		t.Fatal(got.Status)
	}
	steps := map[string]Status{}
	for _, s := range got.Steps {
		steps[s.Name] = s.Status
	}
	if steps["build"] != StatusFailed || steps["deploy"] != StatusSkipped {
		t.Fatalf("passos: %+v", steps)
	}
	if len(fx.find(func(c Cmd) bool { return argsHave(c, "create", "--name") })) != 0 {
		t.Fatal("publicou depois de falhar o build")
	}
}

func TestTriggerRules(t *testing.T) {
	block := make(chan struct{})
	fx := &fakeExec{handler: func(c Cmd) (string, error) {
		if argsHave(c, "pull") {
			<-block
		}
		return (&dockerSim{healthy: true}).handle(c)
	}}
	e := newTestEngine(t, fx)
	a, _, _ := e.Store.Create("default", "x", imageInput("web"))
	if _, err := e.Trigger(a.ID, Trigger{Kind: "hook", Image: "evil.example/backdoor:1"}); err == nil {
		t.Fatal("imagem de outro repositório aceita")
	}
	if _, err := e.Trigger(a.ID, Trigger{Kind: "hook", Commit: "not-a-sha"}); err == nil {
		t.Fatal("commit inválido aceito")
	}
	first, err := e.Trigger(a.ID, Trigger{Kind: "manual", Image: "nginx:1.27.3"})
	if err != nil {
		t.Fatal(err)
	}
	// While the first one runs, two pushes queue: the older is superseded.
	q1, _ := e.Trigger(a.ID, Trigger{Kind: "hook"})
	q2, _ := e.Trigger(a.ID, Trigger{Kind: "hook"})
	manual, _ := e.Trigger(a.ID, Trigger{Kind: "manual"})
	if err := e.Cancel(manual.ID, "ana"); err != nil {
		t.Fatal(err)
	}
	close(block)
	for _, id := range []string{first.ID, q1.ID, q2.ID, manual.ID} {
		waitRun(t, e.Store, id)
	}
	r1, _ := e.Store.Run("", q1.ID)
	r2, _ := e.Store.Run("", q2.ID)
	rm, _ := e.Store.Run("", manual.ID)
	if r1.Status != StatusSkipped || r2.Status != StatusSuccess || rm.Status != StatusCancelled {
		t.Fatalf("q1 %s q2 %s manual %s", r1.Status, r2.Status, rm.Status)
	}
	// Rollback only to successful main releases.
	if _, err := e.Trigger(a.ID, Trigger{Kind: "rollback", RollbackOf: q1.ID}); err == nil {
		t.Fatal("rollback para release pulada")
	}
	rb, err := e.Trigger(a.ID, Trigger{Kind: "rollback", RollbackOf: q2.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got := waitRun(t, e.Store, rb.ID); got.Status != StatusSuccess || got.Image != r2.Image {
		t.Fatalf("rollback %s imagem %q (esperada %q)", got.Status, got.Image, r2.Image)
	}
}

func TestInboxDeploy(t *testing.T) {
	fx := &fakeExec{handler: (&dockerSim{healthy: true}).handle}
	e := newTestEngine(t, fx)
	a, _, _ := e.Store.Create("acme", "x", imageInput("web"))
	res := e.handleInbox(InboxRequest{Action: "deploy", OrgID: "other", AppID: a.ID, At: nowUTC()})
	if res.OK {
		t.Fatal("pedido de outra org aceito")
	}
	res = e.handleInbox(InboxRequest{Action: "deploy", OrgID: "acme", AppID: a.ID, Actor: "mcp:key1", At: nowUTC()})
	if !res.OK || res.RunID == "" {
		t.Fatalf("%+v", res)
	}
	waitRun(t, e.Store, res.RunID)
}
