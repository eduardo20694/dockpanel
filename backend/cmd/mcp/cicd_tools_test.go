package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dockerpilot/internal/apikey"
	"dockerpilot/internal/audit"
	"dockerpilot/internal/cicd"
	"dockerpilot/internal/dockerclient"
	"dockerpilot/internal/org"
	"dockerpilot/internal/resolved"
)

// fakeDocker answers the image pipeline as if every docker call worked.
type fakeDocker struct{}

func (fakeDocker) Run(ctx context.Context, c cicd.Cmd, out io.Writer) error { return nil }

func (fakeDocker) Output(ctx context.Context, c cicd.Cmd) (string, error) {
	joined := strings.Join(c.Args, " ")
	switch {
	case strings.Contains(joined, "{{json .State}}"):
		return `{"Status":"running","Running":true,"ExitCode":0,"Health":{"Status":"healthy"}}|0`, nil
	case strings.Contains(joined, "{{json .Config}}"):
		return `{"Labels":{}}`, nil
	}
	return "", nil
}

func TestCICDToolsOverMCP(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DOCKERPILOT_DATA_DIR", dir)
	t.Setenv("DOCKERPILOT_HOSTS", `[{"id":"local","label":"Local","dockerHost":"`+localSock()+`"}]`)
	pool, err := dockerclient.NewPoolFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	orgs, _ := org.Open(dir)
	aud, _ := audit.Open(dir)
	res, _ := resolved.Open(dir)
	keys, err := apikey.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = keys.Close() })

	// The panel side: store and engine reading the inbox.
	store, err := cicd.Open(filepath.Join(dir, "cicd"), nil)
	if err != nil {
		t.Fatal(err)
	}
	str := func(s string) *string { return &s }
	image := func(ref string) *cicd.BuildSpec { return &cicd.BuildSpec{Type: cicd.BuildImage, Image: ref} }
	env := map[string]string{"DB_PASSWORD": "valor-secreto-123"}
	web, _, err := store.Create("default", "x", cicd.AppInput{Name: str("web"), Build: image("nginx:1.27"), Deploy: &cicd.DeploySpec{Port: 80}, Env: &env})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Create("default", "x", cicd.AppInput{Name: str("api"), Build: image("nginx:1.27"), Deploy: &cicd.DeploySpec{Port: 80}}); err != nil {
		t.Fatal(err)
	}
	foreign, _, err := store.Create("other", "x", cicd.AppInput{Name: str("intruso"), Build: image("nginx:1.27")})
	if err != nil {
		t.Fatal(err)
	}
	engine := cicd.NewEngine(store, func(string) (string, bool) { return "", true }, nil)
	engine.Exec = fakeDocker{}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	engine.Start(ctx)

	admin, _, err := keys.Issue("default", "admin", "admin", "admin", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	viewer, _, err := keys.Issue("default", "view", "view", "viewer", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	guest, _, err := keys.IssueGuest("default", "lia", "operator", 2, []string{"web"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(mcpHandler(buildMCP(pool, orgs, aud, res, Services{Keys: keys}), keys, aud))
	defer ts.Close()

	out := httpCall(t, ts.URL, admin, "list_apps", nil)
	if !strings.Contains(out, `"web"`) || !strings.Contains(out, `"api"`) || strings.Contains(out, "intruso") {
		t.Fatalf("list_apps: %s", out)
	}
	if out := httpCall(t, ts.URL, admin, "app_status", map[string]any{"app": foreign.ID}); !strings.Contains(out, "não encontrada") {
		t.Fatalf("app de outra org: %s", out)
	}
	if out := httpCall(t, ts.URL, viewer, "app_status", map[string]any{"app": "web"}); strings.Contains(out, "valor-secreto-123") || !strings.Contains(out, "DB_PASSWORD") {
		t.Fatalf("viewer vê o env: %s", out)
	}
	if out := httpCall(t, ts.URL, admin, "app_status", map[string]any{"app": "web"}); !strings.Contains(out, "valor-secreto-123") {
		t.Fatalf("admin sem env: %s", out)
	}
	if out := httpCall(t, ts.URL, viewer, "deploy_app", map[string]any{"app": "web"}); !strings.Contains(out, "permissão") {
		t.Fatalf("viewer fez deploy: %s", out)
	}

	// Scoped guest key: only the web app exists for it.
	if out := httpCall(t, ts.URL, guest, "list_apps", nil); !strings.Contains(out, `"web"`) || strings.Contains(out, `"api"`) {
		t.Fatalf("guest list_apps: %s", out)
	}
	for _, tool := range []string{"app_status", "deploy_app", "rollback_app", "list_runs"} {
		if out := httpCall(t, ts.URL, guest, tool, map[string]any{"app": "api"}); !strings.Contains(out, "não encontrada") {
			t.Fatalf("guest %s na app fora do escopo: %s", tool, out)
		}
	}

	// Two deploys, then a rollback to the first without naming it.
	first := httpCall(t, ts.URL, admin, "deploy_app", map[string]any{"app": "web", "wait_seconds": "20"})
	if !strings.Contains(first, `"status": "success"`) || !strings.Contains(first, `"trigger": "mcp"`) {
		t.Fatalf("deploy 1: %s", first)
	}
	second := httpCall(t, ts.URL, guest, "deploy_app", map[string]any{"app": "web", "wait_seconds": "20"})
	if !strings.Contains(second, `"status": "success"`) {
		t.Fatalf("deploy 2 (guest no escopo): %s", second)
	}
	runs := store.Runs("default", web.ID, 0)
	if len(runs) != 2 {
		t.Fatalf("%d execuções", len(runs))
	}
	firstID := runs[1].ID
	back := httpCall(t, ts.URL, admin, "rollback_app", map[string]any{"app": "web", "wait_seconds": "20"})
	if !strings.Contains(back, `"status": "success"`) || !strings.Contains(back, `"trigger": "rollback"`) {
		t.Fatalf("rollback: %s", back)
	}
	cur, _ := store.Get("default", web.ID)
	if cur.Current == nil || cur.Current.Number != 3 {
		t.Fatalf("release atual: %+v", cur.Current)
	}
	last, _ := store.Run("default", cur.Current.RunID)
	if last.RollbackOf != firstID {
		t.Fatalf("rollback de %q, esperava %q", last.RollbackOf, firstID)
	}

	if out := httpCall(t, ts.URL, viewer, "run_logs", map[string]any{"run": firstID}); !strings.Contains(out, "web #1") {
		t.Fatalf("run_logs: %s", out)
	}
	if out := httpCall(t, ts.URL, admin, "cancel_run", map[string]any{"run": firstID}); !strings.Contains(out, "já terminou") {
		t.Fatalf("cancel_run: %s", out)
	}
	if out := httpCall(t, ts.URL, admin, "list_runs", map[string]any{"app": "web"}); strings.Count(out, `"id": "run_`) != 3 {
		t.Fatalf("list_runs: %s", out)
	}
	if out := httpCall(t, ts.URL, admin, "run_logs", map[string]any{"run": "run_0000000000000000"}); !strings.Contains(out, "não encontrada") {
		t.Fatalf("run inexistente: %s", out)
	}

	// Promotion and applying the configuration are writes, like deploys.
	for _, tool := range []string{"promote_app", "apply_config"} {
		if out := httpCall(t, ts.URL, viewer, tool, map[string]any{"app": "api", "from": "web"}); !strings.Contains(out, "permissão") {
			t.Fatalf("viewer %s: %s", tool, out)
		}
	}
	// The guest key sees web only: it neither takes web's release into api
	// nor brings api's into web.
	for _, args := range []map[string]any{{"app": "api", "from": "web"}, {"app": "web", "from": "api"}} {
		if out := httpCall(t, ts.URL, guest, "promote_app", args); !strings.Contains(out, "não encontrada") {
			t.Fatalf("guest promote_app %v: %s", args, out)
		}
	}
	if out := httpCall(t, ts.URL, admin, "promote_app", map[string]any{"app": "api", "from": "web", "run": "run_0000000000000000"}); !strings.Contains(out, "não encontrada em web") {
		t.Fatalf("release inexistente: %s", out)
	}
	promoted := httpCall(t, ts.URL, admin, "promote_app", map[string]any{"app": "api", "from": "web", "wait_seconds": "20"})
	if !strings.Contains(promoted, `"status": "success"`) || !strings.Contains(promoted, `"trigger": "promote"`) {
		t.Fatalf("promote_app: %s", promoted)
	}
	applied := httpCall(t, ts.URL, guest, "apply_config", map[string]any{"app": "web", "wait_seconds": "20"})
	if !strings.Contains(applied, `"status": "success"`) || !strings.Contains(applied, `"trigger": "config"`) {
		t.Fatalf("apply_config: %s", applied)
	}

	// What the uptime monitor saw reaches app_status.
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer site.Close()
	mon, _, err := store.Create("default", "x", cicd.AppInput{Name: str("site"), Build: image("nginx:1.27"),
		Deploy: &cicd.DeploySpec{Port: 80, Domains: []string{"site.acme.dev"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetRelease(mon.ID, 0, &cicd.Release{RunID: "run_0000000000000009", Number: 1, URL: site.URL, At: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.CheckUptime(ctx, mon.ID); err != nil {
		t.Fatal(err)
	}
	if out := httpCall(t, ts.URL, viewer, "app_status", map[string]any{"app": "site"}); !strings.Contains(out, `"state": "up"`) || !strings.Contains(out, `"percent": 100`) {
		t.Fatalf("app_status sem o monitor: %s", out)
	}
}
