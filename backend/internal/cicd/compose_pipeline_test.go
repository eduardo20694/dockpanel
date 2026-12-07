package cicd

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// composeSim answers the commands of a compose pipeline whose repository
// mounts ./nginx.conf. shared says whether the Docker daemon sees the
// checkout at the panel's path (panel on the host, or SRC_DIR mounted at the
// same path) or not (panel in a container with its data in a volume).
type composeSim struct {
	shared bool
}

func (s *composeSim) handle(c Cmd) (string, error) {
	if c.Name == "git" {
		if argsHave(c, " checkout ") {
			_ = os.WriteFile(filepath.Join(c.Dir, "compose.yaml"), []byte("services:\n  web:\n    image: nginx:1.27\n    volumes:\n      - ./nginx.conf:/etc/nginx/nginx.conf:ro\n"), 0o644)
			_ = os.WriteFile(filepath.Join(c.Dir, "nginx.conf"), []byte("events {}\n"), 0o644)
		}
		if argsHave(c, " log ", "-1") {
			return "0123456789abcdef0123456789abcdef01234567\x1fAna\x1fadd nginx", nil
		}
		return "", nil
	}
	switch {
	case argsHave(c, " config --format json "):
		// What compose prints: the relative bind resolved against the checkout.
		cfg := map[string]any{"name": "dp-web", "services": map[string]any{"web": map[string]any{
			"image":   "nginx:1.27",
			"volumes": []any{map[string]any{"type": "bind", "source": filepath.Join(c.Dir, "nginx.conf"), "target": "/etc/nginx/nginx.conf"}},
		}}}
		b, _ := json.Marshal(cfg)
		return string(b), nil
	case argsHave(c, "type=bind,source="):
		if !s.shared {
			return "", errors.New("invalid mount config for type \"bind\": bind source path does not exist")
		}
		// The probe container reads the marker through the mount.
		var src, file string
		for i, a := range c.Args {
			if strings.HasPrefix(a, "type=bind,source=") {
				src = strings.TrimSuffix(strings.TrimPrefix(a, "type=bind,source="), ",target=/probe,readonly")
			}
			if a == "cat" && i+1 < len(c.Args) {
				file = strings.TrimPrefix(c.Args[i+1], "/probe/")
			}
		}
		b, err := os.ReadFile(filepath.Join(src, file))
		return string(b), err
	case argsHave(c, " ps -a "):
		return `[{"Name":"dp-web-web-1","Service":"web","State":"running","ExitCode":0}]`, nil
	}
	return "", nil
}

func composeApp(t *testing.T, e *Engine) *App {
	t.Helper()
	a, _, err := e.Store.Create("default", "x", AppInput{
		Name:  strPtr("web"),
		Repo:  &RepoInput{URL: strPtr("https://github.com/acme/web.git")},
		Build: &BuildSpec{Type: BuildCompose},
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func noMarkersLeft(t *testing.T, e *Engine, appID string) {
	t.Helper()
	entries, _ := os.ReadDir(filepath.Join(e.Store.SrcDir(), appID))
	for _, en := range entries {
		if strings.HasPrefix(en.Name(), ".dockpilot-visible-") {
			t.Fatalf("arquivo de teste ficou para trás: %s", en.Name())
		}
	}
}

func TestComposeBindsStopWhenTheDaemonCannotSeeTheCheckout(t *testing.T) {
	t.Setenv("DOCKER_HOST", "") // the local daemon
	fx := &fakeExec{handler: (&composeSim{shared: false}).handle}
	e := newTestEngine(t, fx)
	a := composeApp(t, e)
	run, err := e.Trigger(a.ID, Trigger{Kind: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	got := waitRun(t, e.Store, run.ID)
	if got.Status != StatusFailed || !strings.Contains(got.Error, "DOCKERPILOT_CICD_SRC_DIR") {
		t.Fatalf("status %s erro %q\n%s", got.Status, got.Error, readFile(t, e.Store.LogPath(run.ID)))
	}
	// Nothing went up with empty folders in place of the repository's files.
	if n := len(fx.find(func(c Cmd) bool { return argsHave(c, " up ") })); n != 0 {
		t.Fatalf("compose up rodou %d vez(es)", n)
	}
	// The probe used --mount, which never creates a missing source on the host.
	probes := fx.find(func(c Cmd) bool { return argsHave(c, "dockpilot.probe=true", " cat ") })
	if len(probes) != 1 || argsHave(probes[0], " -v ") || !argsHave(probes[0], " --mount ", ",readonly", "--network none") {
		t.Fatalf("sondas: %v", probes)
	}
	noMarkersLeft(t, e, a.ID)
}

func TestComposeBindsDeployWhenTheDaemonSeesTheCheckout(t *testing.T) {
	t.Setenv("DOCKER_HOST", "")
	fx := &fakeExec{handler: (&composeSim{shared: true}).handle}
	e := newTestEngine(t, fx)
	a := composeApp(t, e)
	for i := 0; i < 2; i++ {
		run, err := e.Trigger(a.ID, Trigger{Kind: "manual"})
		if err != nil {
			t.Fatal(err)
		}
		if got := waitRun(t, e.Store, run.ID); got.Status != StatusSuccess {
			t.Fatalf("deploy %d: %s %q\n%s", i+1, got.Status, got.Error, readFile(t, e.Store.LogPath(run.ID)))
		}
	}
	if n := len(fx.find(func(c Cmd) bool { return argsHave(c, " up ") })); n != 2 {
		t.Fatalf("compose up rodou %d vez(es)", n)
	}
	// The answer is remembered per host: the second deploy did not probe.
	if n := len(fx.find(func(c Cmd) bool { return argsHave(c, "type=bind,source=") })); n != 1 {
		t.Fatalf("%d sondas", n)
	}
	noMarkersLeft(t, e, a.ID)
}

func TestBindsInto(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	var cfg ccConfig
	raw := `{"services":{"web":{"volumes":[{"type":"volume","source":"data","target":"/data"},{"type":"bind","source":"/srv/x","target":"/x"}]}}}`
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	if bindsInto(&cfg, dir) {
		t.Fatal("volume nomeado e bind fora do repositório não contam")
	}
	cfg.Services["web"] = ccService{Volumes: []ccVolume{{Type: "bind", Source: filepath.Join(dir, "conf", "app.ini"), Target: "/etc/app.ini"}}}
	if !bindsInto(&cfg, dir) {
		t.Fatal("bind dentro do repositório")
	}
	cfg.Services["web"] = ccService{}
	cfg.Secrets = map[string]struct {
		File string `json:"file"`
	}{"db": {File: filepath.Join(dir, "db.txt")}}
	if !bindsInto(&cfg, dir) {
		t.Fatal("secret de arquivo do repositório")
	}
	if bindsInto(nil, dir) || bindsInto(&cfg, "") {
		t.Fatal("entradas vazias")
	}
}

func TestSrcDirFromEnv(t *testing.T) {
	s := newTestStore(t)
	def := filepath.Join(s.Dir(), "src")
	for value, want := range map[string]string{
		"":                       def,
		"/var/lib/dockpilot/src": "/var/lib/dockpilot/src",
		"/srv/src/":              "/srv/src",
		"relativo/src":           def,
		"/srv/../etc":            def,
		"/":                      def,
		"/srv/a,b":               def,
	} {
		t.Setenv("DOCKERPILOT_CICD_SRC_DIR", value)
		if got := s.SrcDir(); got != want {
			t.Errorf("SRC_DIR=%q: %q, queria %q", value, got, want)
		}
	}
}
