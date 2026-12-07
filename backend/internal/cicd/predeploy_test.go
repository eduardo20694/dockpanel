package cicd

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"dockerpilot/internal/audit"
)

// exitErr is what a process that ended with a status looks like.
type exitErr int

func (e exitErr) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
func (e exitErr) ExitCode() int { return int(e) }

// oneOffSim answers like dockerSim and plays the throwaway containers:
// it keeps the env file each one got and can make them fail.
type oneOffSim struct {
	dockerSim
	mu    sync.Mutex
	envs  map[string]string // container → env file content
	fail  map[string]int    // container prefix → exit code
	order []string          // creates and starts, in order
}

func newOneOffSim() *oneOffSim {
	return &oneOffSim{dockerSim: dockerSim{healthy: true}, envs: map[string]string{}, fail: map[string]int{}}
}

func argAfter(c Cmd, flag string) string {
	for i := 0; i+1 < len(c.Args); i++ {
		if c.Args[i] == flag {
			return c.Args[i+1]
		}
	}
	return ""
}

func (s *oneOffSim) handle(c Cmd) (string, error) {
	if len(c.Args) > 2 && c.Args[0] == "create" {
		name := argAfter(c, "--name")
		raw, _ := os.ReadFile(argAfter(c, "--env-file"))
		s.mu.Lock()
		s.envs[name] = string(raw)
		s.order = append(s.order, "create "+name)
		s.mu.Unlock()
	}
	if len(c.Args) == 3 && c.Args[0] == "start" && c.Args[1] == "--attach" {
		name := c.Args[2]
		s.mu.Lock()
		s.order = append(s.order, "run "+name)
		code := -1
		for prefix, n := range s.fail {
			if strings.HasPrefix(name, prefix) {
				code = n
			}
		}
		s.mu.Unlock()
		if code >= 0 {
			return "migration 0042 failed: relation exists\n", exitErr(code)
		}
		return "applied 2 migrations\n", nil
	}
	return s.dockerSim.handle(c)
}

// setFail makes the containers whose name starts with prefix exit with
// code; an empty prefix makes them all work again.
func (s *oneOffSim) setFail(prefix string, code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if prefix == "" {
		s.fail = map[string]int{}
		return
	}
	s.fail[prefix] = code
}

func (s *oneOffSim) env(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.envs[name]
}

func (s *oneOffSim) steps() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.order...)
}

func stepNames(r *Run) string {
	var out []string
	for _, s := range r.Steps {
		out = append(out, s.Name+":"+string(s.Status))
	}
	return strings.Join(out, " ")
}

func TestPreDeployRunsBeforeTrafficMoves(t *testing.T) {
	sim := newOneOffSim()
	fx := &fakeExec{handler: sim.handle}
	e := newTestEngine(t, fx)
	e.Secrets = fakeSecrets{env: map[string]string{"DATABASE_URL": "postgres://app:s3cr3t-pass@db/app"},
		files: map[string][]byte{"tls/key.pem": []byte("-----BEGIN KEY-----")}}
	var secretReads int32
	e.Audit = func(ev audit.Event) {
		if ev.Action == "secrets read" {
			atomic.AddInt32(&secretReads, 1)
		}
	}
	in := imageInput("web", "web.acme.dev")
	in.Deploy.PreDeployCmd = "  ./migrate up  "
	in.Deploy.Memory = "256m"
	in.Deploy.Volumes = []Volume{{Name: "data", Path: "/data"}}
	a, _, err := e.Store.Create("default", "x", in)
	if err != nil {
		t.Fatal(err)
	}
	if a.Deploy.PreDeployCmd != "./migrate up" {
		t.Fatalf("comando %q", a.Deploy.PreDeployCmd)
	}
	run, _ := e.Trigger(a.ID, Trigger{Kind: "manual"})
	got := waitRun(t, e.Store, run.ID)
	log := readFile(t, e.Store.LogPath(run.ID))
	if got.Status != StatusSuccess {
		t.Fatalf("%s: %s\n%s", got.Status, got.Error, log)
	}
	// Image apps keep no images of their own to clean.
	if s := stepNames(got); s != "pull:success predeploy:success deploy:success healthcheck:success cleanup:skipped" {
		t.Fatalf("etapas: %s", s)
	}
	if order := strings.Join(sim.steps(), ", "); order != "create dp-web-predeploy-1, run dp-web-predeploy-1, create dp-web-1" {
		t.Fatalf("ordem: %s", order)
	}
	creates := fx.find(func(c Cmd) bool { return argsHave(c, "create", "--name dp-web-predeploy-1") })
	if len(creates) != 1 {
		t.Fatalf("%d creates", len(creates))
	}
	for _, want := range []string{"--network dockpilot", "no-new-privileges", "--log-driver none", "--memory 256m", "-v dp-web-data:/data",
		"dockpilot.oneoff=predeploy", "dockpilot.app.id=" + a.ID, "--entrypoint sh " + got.Image + " -c ./migrate up"} {
		if !argsHave(creates[0], want) {
			t.Fatalf("falta %q em %v", want, creates[0].Args)
		}
	}
	if argsHave(creates[0], "dockpilot.slot") || argsHave(creates[0], "traefik.") {
		t.Fatalf("o pré-deploy não faz parte do slot nem recebe tráfego: %v", creates[0].Args)
	}
	env := sim.env("dp-web-predeploy-1")
	for _, want := range []string{"DATABASE_URL=postgres://app:s3cr3t-pass@db/app", "DOCKPILOT_PHASE=predeploy", "DOCKPILOT_RELEASE=1", "PORT=80"} {
		if !strings.Contains(env, want) {
			t.Fatalf("falta %s no ambiente do pré-deploy:\n%s", want, env)
		}
	}
	if app := sim.env("dp-web-1"); strings.Contains(app, "DOCKPILOT_PHASE") || !strings.Contains(app, "DATABASE_URL=") {
		t.Fatalf("ambiente da release:\n%s", app)
	}
	if n := atomic.LoadInt32(&secretReads); n != 1 {
		t.Fatalf("o cofre foi lido %d vezes num deploy", n)
	}
	if cp := fx.find(func(c Cmd) bool { return argsHave(c, "cp", "-", "dp-web-predeploy-1:/") }); len(cp) != 1 {
		t.Fatal("os segredos de arquivo não chegaram ao pré-deploy")
	}
	if rm := fx.find(func(c Cmd) bool { return argsHave(c, "rm", "-f", "dp-web-predeploy-1") }); len(rm) != 1 {
		t.Fatal("o container do pré-deploy ficou para trás")
	}
	if !strings.Contains(log, "applied 2 migrations") || strings.Contains(log, "s3cr3t-pass") {
		t.Fatalf("log do pré-deploy:\n%s", log)
	}
}

func TestPreDeployFailureKeepsTheRunningRelease(t *testing.T) {
	sim := newOneOffSim()
	fx := &fakeExec{handler: sim.handle}
	e := newTestEngine(t, fx)
	a, _, err := e.Store.Create("default", "x", imageInput("web"))
	if err != nil {
		t.Fatal(err)
	}
	first, _ := e.Trigger(a.ID, Trigger{Kind: "manual"})
	if r := waitRun(t, e.Store, first.ID); r.Status != StatusSuccess {
		t.Fatalf("%s: %s", r.Status, r.Error)
	}
	deploy := DeploySpec{Port: 80, PreDeployCmd: "./migrate up"}
	if _, err := e.Store.Update("default", a.ID, AppInput{Deploy: &deploy}); err != nil {
		t.Fatal(err)
	}
	sim.setFail("dp-web-predeploy-", 3)
	second, _ := e.Trigger(a.ID, Trigger{Kind: "manual", Image: "nginx:1.27.3"})
	got := waitRun(t, e.Store, second.ID)
	if got.Status != StatusFailed || !strings.Contains(got.Error, "saiu com código 3") || !strings.Contains(got.Error, "nada foi trocado") {
		t.Fatalf("%s: %s", got.Status, got.Error)
	}
	if s := stepNames(got); s != "pull:success predeploy:failed deploy:skipped healthcheck:skipped cleanup:skipped" {
		t.Fatalf("etapas: %s", s)
	}
	if c := fx.find(func(c Cmd) bool { return argsHave(c, "create", "--name dp-web-2") }); len(c) != 0 {
		t.Fatal("a release nova subiu mesmo com o pré-deploy falhando")
	}
	if rm := fx.find(func(c Cmd) bool { return argsHave(c, "rm", "-f", "dp-web-predeploy-2") }); len(rm) != 1 {
		t.Fatal("o container do pré-deploy que falhou ficou para trás")
	}
	b, _ := e.Store.Get("", a.ID)
	if b.Current == nil || b.Current.RunID != first.ID {
		t.Fatalf("a release no ar mudou: %+v", b.Current)
	}
	if !strings.Contains(readFile(t, e.Store.LogPath(second.ID)), "migration 0042 failed") {
		t.Fatal("a saída do comando não foi para o log")
	}

	// A rollback brings back a version that already went through it.
	sim.setFail("", 0)
	rb, err := e.Trigger(a.ID, Trigger{Kind: "rollback", RollbackOf: first.ID})
	if err != nil {
		t.Fatal(err)
	}
	r := waitRun(t, e.Store, rb.ID)
	if r.Status != StatusSuccess || contains(r.Steps, "predeploy") {
		t.Fatalf("rollback: %s %s (%s)", r.Status, r.Error, stepNames(r))
	}
	if !strings.Contains(readFile(t, e.Store.LogPath(rb.ID)), "não roda de novo") {
		t.Fatal("o log do rollback não explica o pré-deploy")
	}
}

func TestPreDeployRules(t *testing.T) {
	compose := App{Name: "stack", Repo: Repo{URL: "https://github.com/acme/stack.git"}, Build: BuildSpec{Type: BuildCompose},
		Deploy: DeploySpec{PreDeployCmd: "./migrate"}}
	if err := Normalize(&compose); err == nil || !strings.Contains(err.Error(), "service_completed_successfully") {
		t.Fatalf("compose: %v", err)
	}
	multi := App{Name: "web", Build: BuildSpec{Type: BuildImage, Image: "nginx:1.27"}, Deploy: DeploySpec{PreDeployCmd: "a\nb"}}
	if err := Normalize(&multi); err == nil {
		t.Fatal("comando com quebra de linha aceito")
	}
	a := &App{Build: BuildSpec{Type: BuildImage}, Deploy: DeploySpec{PreDeployCmd: "x"}}
	if got := strings.Join(plannedSteps(a, Trigger{}), " "); got != "pull predeploy deploy healthcheck cleanup" {
		t.Fatalf("plano: %s", got)
	}
	b := &App{Build: BuildSpec{Type: BuildAuto, TestCmd: "t"}, Deploy: DeploySpec{PreDeployCmd: "x"}}
	if got := strings.Join(plannedSteps(b, Trigger{Preview: 3}), " "); got != "checkout build test deploy healthcheck cleanup" {
		t.Fatalf("preview: %s", got)
	}
	if got := strings.Join(plannedSteps(b, Trigger{RollbackOf: "run_x"}), " "); got != "release deploy healthcheck" {
		t.Fatalf("rollback: %s", got)
	}
}
