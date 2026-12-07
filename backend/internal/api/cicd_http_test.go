package api

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dockerpilot/internal/auth"
	"dockerpilot/internal/cicd"
)

// okDocker answers every docker call as if it worked.
type okDocker struct{}

func (okDocker) Run(ctx context.Context, c cicd.Cmd, out io.Writer) error { return nil }

func (okDocker) Output(ctx context.Context, c cicd.Cmd) (string, error) {
	joined := strings.Join(c.Args, " ")
	switch {
	case strings.Contains(joined, "{{json .State}}"):
		return `{"Status":"running","Running":true,"ExitCode":0,"Health":{"Status":"healthy"}}|0`, nil
	case strings.Contains(joined, "{{json .Config}}"):
		return `{"Labels":{}}`, nil
	}
	return "", nil
}

// chattyDocker prints a registry URL with its password while pulling, as some
// tools do on error paths.
type chattyDocker struct{ okDocker }

func (chattyDocker) Run(ctx context.Context, c cicd.Cmd, out io.Writer) error {
	if len(c.Args) > 0 && c.Args[0] == "pull" {
		_, _ = io.WriteString(out, "baixando de https://ci:senha-do-registry@registry.acme.dev/v2/\n")
	}
	return nil
}

func withCICD(t *testing.T, s *Server) *cicd.Engine {
	t.Helper()
	store, err := cicd.Open(filepath.Join(s.DataDir, "cicd"), nil)
	if err != nil {
		t.Fatal(err)
	}
	e := cicd.NewEngine(store, func(string) (string, bool) { return "", true }, nil)
	e.Exec = okDocker{}
	s.CICD = e
	t.Cleanup(e.Close)
	return e
}

func decode(t *testing.T, rr *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(rr.Body.Bytes(), v); err != nil {
		t.Fatalf("json %v: %s", err, rr.Body.String())
	}
}

func waitDone(t *testing.T, e *cicd.Engine, id string) *cicd.Run {
	t.Helper()
	for i := 0; i < 500; i++ {
		if r, err := e.Store.Run("", id); err == nil && r.Status.Done() {
			return r
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("execução não terminou")
	return nil
}

func TestCICDAppsPermissionsAndIsolation(t *testing.T) {
	s := testServer(t)
	e := withCICD(t, s)
	admin := login(t, s, "admin@dockpilot.dev", "secret-pass")

	rr := do(s, http.MethodPost, "/api/apps", `{"name":"web","build":{"type":"image","image":"nginx:1.27"},"deploy":{"port":80},"env":{"API_KEY":"super-secret-value"}}`, admin)
	if rr.Code != 200 {
		t.Fatalf("criar %d %s", rr.Code, rr.Body.String())
	}
	var created struct {
		App           cicd.AppView `json:"app"`
		WebhookSecret string       `json:"webhookSecret"`
	}
	decode(t, rr, &created)
	id := created.App.ID
	if !strings.HasPrefix(created.WebhookSecret, "whsec_") || strings.Contains(rr.Body.String(), "sealed:") {
		t.Fatalf("resposta: %s", rr.Body.String())
	}
	if rr := do(s, http.MethodPost, "/api/apps", `{"name":"Bad Name","build":{"type":"image","image":"nginx"}}`, admin); rr.Code != http.StatusBadRequest {
		t.Fatalf("nome inválido: %d", rr.Code)
	}

	if rr := do(s, http.MethodPost, "/api/users", `{"email":"view@dockpilot.dev","name":"V","password":"senha-forte","role":"viewer"}`, admin); rr.Code != 200 {
		t.Fatal(rr.Body.String())
	}
	viewer := login(t, s, "view@dockpilot.dev", "senha-forte")
	list := do(s, http.MethodGet, "/api/apps", "", viewer)
	if list.Code != 200 || !strings.Contains(list.Body.String(), `"web"`) || strings.Contains(list.Body.String(), "super-secret-value") {
		t.Fatalf("viewer lista: %d %s", list.Code, list.Body.String())
	}
	for _, path := range []string{"/api/apps", "/api/apps/" + id + "/deploy", "/api/apps/" + id + "/deploy-token", "/api/edge/install"} {
		if rr := do(s, http.MethodPost, path, `{}`, viewer); rr.Code != http.StatusForbidden {
			t.Fatalf("viewer POST %s: %d", path, rr.Code)
		}
	}
	if rr := do(s, http.MethodGet, "/api/apps/"+id, "", admin); rr.Code != 200 || !strings.Contains(rr.Body.String(), "super-secret-value") {
		t.Fatalf("admin vê o env: %d", rr.Code)
	}

	// Another organization's app does not exist for this one.
	other, _, err := e.Store.Create("other", "x", cicd.AppInput{Name: strPtrAPI("api2"), Build: &cicd.BuildSpec{Type: cicd.BuildImage, Image: "nginx"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/apps/" + other.ID, "/api/apps/" + other.ID + "/runs"} {
		if rr := do(s, http.MethodGet, path, "", admin); rr.Code != http.StatusNotFound {
			t.Fatalf("outra org %s: %d", path, rr.Code)
		}
	}
	if rr := do(s, http.MethodPost, "/api/apps/"+other.ID+"/deploy", "", admin); rr.Code != http.StatusNotFound {
		t.Fatalf("deploy em outra org: %d", rr.Code)
	}
	if strings.Contains(do(s, http.MethodGet, "/api/apps", "", admin).Body.String(), "api2") {
		t.Fatal("lista mostra app de outra org")
	}

	// Manual deploy, run feed and log.
	dep := do(s, http.MethodPost, "/api/apps/"+id+"/deploy", "", admin)
	if dep.Code != 200 {
		t.Fatalf("deploy %d %s", dep.Code, dep.Body.String())
	}
	var started struct {
		Run cicd.Run `json:"run"`
	}
	decode(t, dep, &started)
	if fin := waitDone(t, e, started.Run.ID); fin.Status != cicd.StatusSuccess {
		t.Fatalf("deploy %s: %s", fin.Status, fin.Error)
	}
	if rr := do(s, http.MethodGet, "/api/runs", "", viewer); !strings.Contains(rr.Body.String(), started.Run.ID) {
		t.Fatalf("feed: %s", rr.Body.String())
	}
	if rr := do(s, http.MethodGet, "/api/runs/"+started.Run.ID+"/log", "", viewer); rr.Code != 200 || !strings.Contains(rr.Body.String(), "web #1") {
		t.Fatalf("log %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodGet, "/api/runs/run_0000000000000000", "", admin); rr.Code != http.StatusNotFound {
		t.Fatalf("run inexistente: %d", rr.Code)
	}
	if rr := do(s, http.MethodDelete, "/api/apps/"+id, "", admin); rr.Code != 200 {
		t.Fatalf("remover %d %s", rr.Code, rr.Body.String())
	}
}

func strPtrAPI(s string) *string { return &s }

func TestCICDScopeForRestrictedKeys(t *testing.T) {
	s := testServer(t)
	e := withCICD(t, s)
	image := &cicd.BuildSpec{Type: cicd.BuildImage, Image: "nginx"}
	web, _, err := e.Store.Create("default", "x", cicd.AppInput{Name: strPtrAPI("web"), Build: image})
	if err != nil {
		t.Fatal(err)
	}
	api, _, err := e.Store.Create("default", "x", cicd.AppInput{Name: strPtrAPI("api"), Build: image})
	if err != nil {
		t.Fatal(err)
	}
	webRun, _ := e.Store.NewRun(web.ID, cicd.Trigger{Kind: "manual"}, nil)
	apiRun, _ := e.Store.NewRun(api.ID, cicd.Trigger{Kind: "manual"}, nil)
	u := &auth.User{Email: "key", Role: "operator", OrgID: "default", Stacks: []string{"web"}}
	check := func(method, path string) error {
		req := httptest.NewRequest(method, path, nil)
		req = req.WithContext(context.WithValue(req.Context(), userCtxKey, u))
		return s.checkScope(req, u)
	}
	allowed := [][2]string{
		{"GET", "/api/apps"}, {"GET", "/api/runs"}, {"GET", "/api/apps/" + web.ID},
		{"POST", "/api/apps/" + web.ID + "/deploy"}, {"GET", "/api/runs/" + webRun.ID + "/stream"},
		{"POST", "/api/runs/" + webRun.ID + "/cancel"},
	}
	for _, c := range allowed {
		if err := check(c[0], c[1]); err != nil {
			t.Errorf("%s %s deveria passar: %v", c[0], c[1], err)
		}
	}
	denied := [][2]string{
		{"POST", "/api/apps"}, {"POST", "/api/apps/detect"}, {"GET", "/api/apps/" + api.ID},
		{"POST", "/api/apps/" + api.ID + "/deploy"}, {"GET", "/api/runs/" + apiRun.ID + "/log"},
		{"DELETE", "/api/apps/" + web.ID}, {"POST", "/api/apps/" + web.ID + "/deploy-token"},
		{"POST", "/api/apps/" + web.ID + "/webhook-secret"}, {"GET", "/api/edge"}, {"POST", "/api/edge/install"},
		{"GET", "/api/apps/app_0000000000000000"},
	}
	for _, c := range denied {
		if err := check(c[0], c[1]); err == nil {
			t.Errorf("%s %s deveria ser recusado", c[0], c[1])
		}
	}
	// The list handler filters what the key cannot see.
	req := httptest.NewRequest(http.MethodGet, "/api/apps", nil)
	req = req.WithContext(context.WithValue(req.Context(), userCtxKey, u))
	rr := httptest.NewRecorder()
	s.listApps(rr, req)
	if !strings.Contains(rr.Body.String(), `"web"`) || strings.Contains(rr.Body.String(), `"api"`) {
		t.Fatalf("lista filtrada: %s", rr.Body.String())
	}
	rr = httptest.NewRecorder()
	s.listRuns(rr, req)
	if !strings.Contains(rr.Body.String(), webRun.ID) || strings.Contains(rr.Body.String(), apiRun.ID) {
		t.Fatalf("feed filtrado: %s", rr.Body.String())
	}
	if !isPublicRoute("/api/cicd/webhook/"+web.ID) || !isPublicRoute("/api/cicd/hook/"+web.ID) ||
		isPublicRoute("/api/cicd/hook/../../apps") || isPublicRoute("/api/cicd/other/"+web.ID) {
		t.Fatal("rotas públicas do CI/CD")
	}
}

func signBody(secret, body string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

func TestCICDWebhookAndDeployHook(t *testing.T) {
	s := testServer(t)
	e := withCICD(t, s)
	admin := login(t, s, "admin@dockpilot.dev", "secret-pass")
	rr := do(s, http.MethodPost, "/api/apps", `{"name":"api","repo":{"url":"https://github.com/acme/api.git"},"autoDeploy":false}`, admin)
	if rr.Code != 200 {
		t.Fatal(rr.Body.String())
	}
	var created struct {
		App           cicd.AppView `json:"app"`
		WebhookSecret string       `json:"webhookSecret"`
	}
	decode(t, rr, &created)
	id := created.App.ID

	post := func(path, body string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rr := httptest.NewRecorder()
		s.Router.ServeHTTP(rr, req)
		return rr
	}
	push := `{"ref":"refs/heads/main","after":"abc1234","repository":{"clone_url":"https://github.com/acme/api.git"}}`
	if rr := post("/api/cicd/webhook/"+id, push, map[string]string{"X-GitHub-Event": "push"}); rr.Code != http.StatusUnauthorized {
		t.Fatalf("sem assinatura: %d", rr.Code)
	}
	if rr := post("/api/cicd/webhook/"+id, push, map[string]string{"X-GitHub-Event": "push", "X-Hub-Signature-256": signBody("errado", push)}); rr.Code != http.StatusUnauthorized {
		t.Fatalf("assinatura errada: %d", rr.Code)
	}
	if rr := post("/api/cicd/webhook/app_0000000000000000", push, map[string]string{"X-GitHub-Event": "push"}); rr.Code != http.StatusUnauthorized {
		t.Fatalf("app inexistente: %d", rr.Code)
	}
	ok := post("/api/cicd/webhook/"+id, push, map[string]string{"X-GitHub-Event": "push", "X-Hub-Signature-256": signBody(created.WebhookSecret, push)})
	if ok.Code != 200 || !strings.Contains(ok.Body.String(), "automático") {
		t.Fatalf("webhook válido: %d %s", ok.Code, ok.Body.String())
	}

	// Deploy hook: off until a token exists, then only with it.
	if rr := post("/api/cicd/hook/"+id, "", map[string]string{"Authorization": "Bearer dph_x"}); rr.Code != http.StatusUnauthorized {
		t.Fatalf("hook sem token: %d", rr.Code)
	}
	tokRR := do(s, http.MethodPost, "/api/apps/"+id+"/deploy-token", "", admin)
	var tok struct {
		Token string `json:"token"`
	}
	decode(t, tokRR, &tok)
	if rr := post("/api/cicd/hook/"+id, "", map[string]string{"Authorization": "Bearer " + tok.Token + "x"}); rr.Code != http.StatusUnauthorized {
		t.Fatalf("token errado: %d", rr.Code)
	}
	if rr := post("/api/cicd/hook/"+id, `{"commit":"zzz"}`, map[string]string{"Authorization": "Bearer " + tok.Token}); rr.Code != http.StatusBadRequest {
		t.Fatalf("commit inválido: %d", rr.Code)
	}
	hook := post("/api/cicd/hook/"+id, "", map[string]string{"Authorization": "Bearer " + tok.Token})
	if hook.Code != 200 || !strings.Contains(hook.Body.String(), "runId") {
		t.Fatalf("hook: %d %s", hook.Code, hook.Body.String())
	}
	var res struct {
		RunID string `json:"runId"`
	}
	decode(t, hook, &res)
	run := waitDone(t, e, res.RunID)
	if run.Trigger != "hook" || run.Actor != "deploy-hook" {
		t.Fatalf("%+v", run)
	}
	// The app view never shows the token or the webhook secret.
	view := do(s, http.MethodGet, "/api/apps/"+id, "", admin).Body.String()
	if strings.Contains(view, tok.Token) || strings.Contains(view, created.WebhookSecret) || !strings.Contains(view, `"hasDeployToken":true`) {
		t.Fatalf("visão: %s", view)
	}
}

// The history answers "why did my push not deploy?" and keeps what failed
// the signature check, without anything from its body.
func TestCICDDeliveriesExplainEachCall(t *testing.T) {
	s := testServer(t)
	withCICD(t, s)
	admin := login(t, s, "admin@dockpilot.dev", "secret-pass")
	rr := do(s, http.MethodPost, "/api/apps", `{"name":"api","repo":{"url":"https://github.com/acme/api.git"}}`, admin)
	if rr.Code != 200 {
		t.Fatal(rr.Body.String())
	}
	var created struct {
		App           cicd.AppView `json:"app"`
		WebhookSecret string       `json:"webhookSecret"`
	}
	decode(t, rr, &created)
	id := created.App.ID
	post := func(path, body string, headers map[string]string) {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		s.Router.ServeHTTP(httptest.NewRecorder(), req)
	}
	sha := "0123456789abcdef0123456789abcdef01234567"
	push := `{"ref":"refs/heads/feat-x","after":"` + sha + `","repository":{"clone_url":"https://github.com/acme/api.git"}}`
	post("/api/cicd/webhook/"+id, push, map[string]string{"X-GitHub-Event": "push", "X-Hub-Signature-256": signBody("errado", push)})
	post("/api/cicd/webhook/"+id, push, map[string]string{"X-GitHub-Event": "push", "X-Hub-Signature-256": signBody(created.WebhookSecret, push)})
	post("/api/cicd/hook/"+id, "", map[string]string{"Authorization": "Bearer dph_errado"})

	var got struct {
		Deliveries []cicd.Delivery `json:"deliveries"`
	}
	rr = do(s, http.MethodGet, "/api/apps/"+id+"/deliveries", "", admin)
	decode(t, rr, &got)
	if len(got.Deliveries) != 3 {
		t.Fatalf("%d entregas: %s", len(got.Deliveries), rr.Body.String())
	}
	hook, ignored, rejected := got.Deliveries[0], got.Deliveries[1], got.Deliveries[2]
	if hook.Source != "hook" || hook.Action != "rejected" {
		t.Fatalf("deploy hook: %+v", hook)
	}
	if ignored.Action != "ignored" || ignored.Ref != "feat-x" || ignored.Commit != sha || !strings.Contains(ignored.Reason, "a app publica main") {
		t.Fatalf("push ignorado: %+v", ignored)
	}
	if rejected.Action != "rejected" || rejected.Source != "github" || rejected.Ref != "" || rejected.Commit != "" {
		t.Fatalf("assinatura errada: %+v", rejected)
	}
	if rr := do(s, http.MethodGet, "/api/apps/app_0000000000000000/deliveries", "", admin); rr.Code != http.StatusNotFound {
		t.Fatalf("app inexistente: %d", rr.Code)
	}
}

func TestCICDHookWaitStreamsLog(t *testing.T) {
	s := testServer(t)
	e := withCICD(t, s)
	e.Exec = chattyDocker{}
	admin := login(t, s, "admin@dockpilot.dev", "secret-pass")
	rr := do(s, http.MethodPost, "/api/apps", `{"name":"web","build":{"type":"image","image":"nginx:1.27"},"deploy":{"port":80}}`, admin)
	if rr.Code != 200 {
		t.Fatal(rr.Body.String())
	}
	var created struct {
		App cicd.AppView `json:"app"`
	}
	decode(t, rr, &created)
	var tok struct {
		Token string `json:"token"`
	}
	decode(t, do(s, http.MethodPost, "/api/apps/"+created.App.ID+"/deploy-token", "", admin), &tok)

	// What a CI job does: wait for the deploy and read its log as text.
	req := httptest.NewRequest(http.MethodPost, "/api/cicd/hook/"+created.App.ID+"?wait=1", nil)
	req.Header.Set("Authorization", "Bearer "+tok.Token)
	out := httptest.NewRecorder()
	s.Router.ServeHTTP(out, req)
	body := out.Body.String()
	if out.Code != 200 || !strings.HasPrefix(out.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("hook ?wait=1: %d %s", out.Code, body)
	}
	if !strings.Contains(body, "$ docker pull nginx:1.27") || !strings.HasSuffix(body, "DOCKPILOT_STATUS=success\n") {
		t.Fatalf("saída do hook:\n%s", body)
	}
	// CI logs are often public: what a tool prints is redacted before it leaves.
	if strings.Contains(body, "senha-do-registry") {
		t.Fatalf("senha no log do CI:\n%s", body)
	}
}
