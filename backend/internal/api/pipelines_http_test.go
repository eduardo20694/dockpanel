package api

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dockerpilot/internal/apikey"
	"dockerpilot/internal/auth"
	"dockerpilot/internal/dockerclient"
	"dockerpilot/internal/org"
	"dockerpilot/internal/pipelines"
)

func cicdServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("DOCKERPILOT_DATA_DIR", dir)
	t.Setenv("DOCKERPILOT_ADMIN_EMAIL", "admin@dockpilot.dev")
	t.Setenv("DOCKERPILOT_ADMIN_PASSWORD", "secret-pass")
	t.Setenv("DOCKERPILOT_JWT_SECRET", "unit-test-secret-key-32-characters!")
	t.Setenv("DOCKERPILOT_SECRETS_KEY", "chave-mestra-de-teste-com-32-caracteres!")
	t.Setenv("DOCKERPILOT_READONLY", "")
	t.Setenv("DOCKPANEL_READONLY", "")
	svc, err := auth.NewService()
	if err != nil {
		t.Fatal(err)
	}
	orgs, _ := org.Open(dir)
	keys, _ := apikey.Open(dir)
	pool, err := dockerclient.NewPool([]dockerclient.HostConfig{{ID: "prod", Label: "Produção", DockerHost: "tcp://127.0.0.1:1"}}, "prod")
	if err != nil {
		t.Fatal(err)
	}
	ci, err := pipelines.Open(dir, pool)
	if err != nil {
		t.Fatal(err)
	}
	return NewServerFromDeps(Deps{Auth: svc, Orgs: orgs, Keys: keys, Hosts: pool, DataDir: dir, Pipelines: ci})
}

func TestCICDHTTP(t *testing.T) {
	s := cicdServer(t)
	admin := cookieOf(t, do(s, http.MethodPost, "/api/auth/login", `{"email":"admin@dockpilot.dev","password":"secret-pass"}`, ""))

	rr := do(s, http.MethodPost, "/api/cicd/repos", `{"url":"https://github.com/acme/api.git","credential":"ghp_segredo_do_repo_123"}`, admin)
	if rr.Code != 200 {
		t.Fatalf("repo %d %s", rr.Code, rr.Body.String())
	}
	var created struct {
		Repo          pipelines.RepoView `json:"repo"`
		WebhookSecret string             `json:"webhookSecret"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &created)
	if created.WebhookSecret == "" || created.Repo.WebhookPath != "/api/cicd/webhook/"+created.Repo.ID {
		t.Fatalf("%s", rr.Body.String())
	}
	list := do(s, http.MethodGet, "/api/cicd/repos", "", admin)
	if strings.Contains(list.Body.String(), "ghp_segredo") || strings.Contains(list.Body.String(), created.WebhookSecret) || !strings.Contains(list.Body.String(), `"credentialSet":true`) {
		t.Fatalf("listagem vazou ou perdeu dados: %s", list.Body.String())
	}

	rr = do(s, http.MethodPost, "/api/cicd/pipelines", `{"name":"api","repoId":"`+created.Repo.ID+`","hostId":"nao-existe"}`, admin)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("host inexistente aceito: %d %s", rr.Code, rr.Body.String())
	}
	rr = do(s, http.MethodPost, "/api/cicd/pipelines", `{"name":"api","repoId":"`+created.Repo.ID+`","hostId":"prod","requireApproval":true}`, admin)
	if rr.Code != 200 {
		t.Fatalf("pipeline %d %s", rr.Code, rr.Body.String())
	}
	var p pipelines.Pipeline
	_ = json.Unmarshal(rr.Body.Bytes(), &p)
	if !p.RequireApproval || p.HostID != "prod" {
		t.Fatalf("%+v", p)
	}
	if rr := do(s, http.MethodPost, "/api/cicd/validate", `{"yaml":"steps:\n  - run: echo\n"}`, admin); !strings.Contains(rr.Body.String(), `"valid":false`) {
		t.Fatalf("validate: %s", rr.Body.String())
	}

	// Signed webhook: public route, queues a run.
	body := `{"ref":"refs/heads/main","after":"` + strings.Repeat("e", 40) + `","repository":{"clone_url":"https://github.com/acme/api.git"},"head_commit":{"message":"novo","author":{"name":"Ana"}}}`
	m := hmac.New(sha256.New, []byte(created.WebhookSecret))
	m.Write([]byte(body))
	hook := func(sig string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/cicd/webhook/"+created.Repo.ID, strings.NewReader(body))
		req.Header.Set("X-GitHub-Event", "push")
		if sig != "" {
			req.Header.Set("X-Hub-Signature-256", sig)
		}
		rec := httptest.NewRecorder()
		s.Router.ServeHTTP(rec, req)
		return rec
	}
	if rr := hook(""); rr.Code != http.StatusUnauthorized {
		t.Fatalf("webhook sem assinatura: %d %s", rr.Code, rr.Body.String())
	}
	rr = hook("sha256=" + hex.EncodeToString(m.Sum(nil)))
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"queued":["run_`) {
		t.Fatalf("webhook assinado: %d %s", rr.Code, rr.Body.String())
	}
	req := httptest.NewRequest(http.MethodPost, "/api/cicd/webhook/repo_nao_existe", strings.NewReader(body))
	rec := httptest.NewRecorder()
	s.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("repo inexistente revelado: %d", rec.Code)
	}

	runs := do(s, http.MethodGet, "/api/cicd/runs?pipeline="+p.ID, "", admin)
	var rl []pipelines.Run
	_ = json.Unmarshal(runs.Body.Bytes(), &rl)
	if len(rl) != 1 || rl[0].Trigger != "webhook" || rl[0].CommitMessage != "novo" {
		t.Fatalf("runs: %s", runs.Body.String())
	}
	if rr := do(s, http.MethodGet, "/api/cicd/runs/"+rl[0].ID+"/log", "", admin); rr.Code != 200 {
		t.Fatalf("log %d", rr.Code)
	}
	if rr := do(s, http.MethodGet, "/api/cicd/runs/run_000000000000", "", admin); rr.Code != http.StatusNotFound {
		t.Fatalf("run inexistente: %d", rr.Code)
	}

	// Live stream: the queued run, then its cancellation and "done".
	srv := httptest.NewServer(s.Router)
	defer srv.Close()
	ctx, cancelStream := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelStream()
	sreq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/cicd/runs/"+rl[0].ID+"/events", nil)
	sreq.AddCookie(&http.Cookie{Name: "dockerpilot_token", Value: admin})
	sres, err := http.DefaultClient.Do(sreq)
	if err != nil || sres.StatusCode != 200 || !strings.HasPrefix(sres.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("stream: %v %v", err, sres)
	}
	defer sres.Body.Close()
	events := bufio.NewReader(sres.Body)
	next := func() (string, string) {
		t.Helper()
		var ev, data string
		for {
			line, err := events.ReadString('\n')
			if err != nil {
				t.Fatalf("stream terminou: %v (último %s %s)", err, ev, data)
			}
			line = strings.TrimRight(line, "\n")
			switch {
			case strings.HasPrefix(line, "event: "):
				ev = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				data = strings.TrimPrefix(line, "data: ")
			case line == "" && ev != "":
				return ev, data
			}
		}
	}
	if ev, data := next(); ev != "run" || !strings.Contains(data, `"status":"queued"`) {
		t.Fatalf("primeiro evento: %s %s", ev, data)
	}
	if rr := do(s, http.MethodPost, "/api/cicd/runs/"+rl[0].ID+"/cancel", `{}`, admin); rr.Code != 200 || !strings.Contains(rr.Body.String(), `"status":"cancelled"`) {
		t.Fatalf("cancel: %d %s", rr.Code, rr.Body.String())
	}
	sawCancel := false
	for {
		ev, data := next()
		if ev == "run" && strings.Contains(data, `"status":"cancelled"`) {
			sawCancel = true
		}
		if ev == "done" {
			if !sawCancel || !strings.Contains(data, "cancelled") {
				t.Fatalf("done sem cancelamento: %s", data)
			}
			break
		}
	}
	oreq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/cicd/events", nil)
	oreq.AddCookie(&http.Cookie{Name: "dockerpilot_token", Value: admin})
	ores, err := http.DefaultClient.Do(oreq)
	if err != nil || ores.StatusCode != 200 {
		t.Fatalf("overview stream: %v", err)
	}
	ob := bufio.NewReader(ores.Body)
	line, _ := ob.ReadString('\n')
	for strings.HasPrefix(line, "retry") || strings.TrimSpace(line) == "" {
		line, _ = ob.ReadString('\n')
	}
	ores.Body.Close()
	if !strings.HasPrefix(line, "event: overview") {
		t.Fatalf("overview stream: %q", line)
	}

	// Viewer reads, cannot write.
	if rr := do(s, http.MethodPost, "/api/users", `{"email":"v@x.dev","name":"V","password":"senha-forte-1","role":"viewer"}`, admin); rr.Code != 200 {
		t.Fatalf("user %d", rr.Code)
	}
	viewer := cookieOf(t, do(s, http.MethodPost, "/api/auth/login", `{"email":"v@x.dev","password":"senha-forte-1"}`, ""))
	if rr := do(s, http.MethodGet, "/api/cicd/pipelines", "", viewer); rr.Code != 200 {
		t.Fatalf("viewer não leu: %d", rr.Code)
	}
	if rr := do(s, http.MethodPost, "/api/cicd/pipelines/"+p.ID+"/run", `{}`, viewer); rr.Code != http.StatusForbidden {
		t.Fatalf("viewer executou pipeline: %d", rr.Code)
	}

	// Guest keys stay out of CI/CD entirely.
	rr = do(s, http.MethodPost, "/api/sessions", `{"name":"c","role":"operator","hours":1,"hosts":["prod"]}`, admin)
	var g struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &g)
	for _, c := range []struct{ m, p string }{{http.MethodGet, "/api/cicd/repos"}, {http.MethodPost, "/api/cicd/pipelines/" + p.ID + "/run"}, {http.MethodGet, "/api/cicd/runs"}} {
		if rr := doBearer(s, c.m, c.p, `{}`, g.Token); rr.Code != http.StatusForbidden {
			t.Errorf("convidado em %s %s: %d", c.m, c.p, rr.Code)
		}
	}

	// Read-only mode blocks new runs.
	t.Setenv("DOCKERPILOT_READONLY", "1")
	if rr := do(s, http.MethodPost, "/api/cicd/pipelines/"+p.ID+"/run", `{}`, admin); rr.Code != http.StatusForbidden {
		t.Fatalf("somente leitura: %d %s", rr.Code, rr.Body.String())
	}
}

func TestCICDWebhookPathIsNarrow(t *testing.T) {
	if !isPublicRoute("/api/cicd/webhook/repo_abc") {
		t.Fatal("webhook deveria ser público")
	}
	for _, p := range []string{"/api/cicd/webhook/a/b", "/api/cicd/webhook", "/api/cicd/repos"} {
		if isPublicRoute(p) {
			t.Errorf("%s público", p)
		}
	}
}
