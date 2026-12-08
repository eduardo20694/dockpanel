package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dockerpilot/internal/apikey"
	"dockerpilot/internal/auth"
	"dockerpilot/internal/dockerclient"
	"dockerpilot/internal/org"
)

// securityServer is a server with keys, orgs and two Docker hosts. The hosts
// point nowhere: these tests stop at authorization, before any Docker call.
func securityServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("DOCKERPILOT_DATA_DIR", dir)
	t.Setenv("DOCKERPILOT_ADMIN_EMAIL", "admin@dockpilot.dev")
	t.Setenv("DOCKERPILOT_ADMIN_PASSWORD", "secret-pass")
	t.Setenv("DOCKERPILOT_JWT_SECRET", "unit-test-secret-key-32-characters!")
	t.Setenv("DOCKERPILOT_READONLY", "")
	t.Setenv("DOCKPANEL_READONLY", "")
	svc, err := auth.NewService()
	if err != nil {
		t.Fatal(err)
	}
	orgs, err := org.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := apikey.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := dockerclient.NewPool([]dockerclient.HostConfig{
		{ID: "prod", Label: "Produção", DockerHost: "tcp://127.0.0.1:1"},
		{ID: "lab", Label: "Lab", DockerHost: "tcp://127.0.0.1:1"},
	}, "prod")
	if err != nil {
		t.Fatal(err)
	}
	return NewServerFromDeps(Deps{Auth: svc, Orgs: orgs, Keys: keys, Hosts: pool, DataDir: dir})
}

func doBearer(s *Server, method, path, body, token string, headers ...string) *httptest.ResponseRecorder {
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rr := httptest.NewRecorder()
	s.Router.ServeHTTP(rr, req)
	return rr
}

func cookieOf(t *testing.T, rr *httptest.ResponseRecorder) string {
	t.Helper()
	for _, c := range rr.Result().Cookies() {
		if c.Name == "dockerpilot_token" {
			return c.Value
		}
	}
	t.Fatalf("sem cookie: %d %s", rr.Code, rr.Body.String())
	return ""
}

func TestOperatorCannotMintAdminKeyOrGuest(t *testing.T) {
	s := securityServer(t)
	admin := cookieOf(t, do(s, http.MethodPost, "/api/auth/login", `{"email":"admin@dockpilot.dev","password":"secret-pass"}`, ""))
	if rr := do(s, http.MethodPost, "/api/users", `{"email":"op@x.dev","name":"Op","password":"senha-forte-1","role":"operator"}`, admin); rr.Code != 200 {
		t.Fatalf("user %d %s", rr.Code, rr.Body.String())
	}
	op := cookieOf(t, do(s, http.MethodPost, "/api/auth/login", `{"email":"op@x.dev","password":"senha-forte-1"}`, ""))

	if rr := do(s, http.MethodPost, "/api/api-keys", `{"name":"x","role":"admin"}`, op); rr.Code != http.StatusForbidden {
		t.Fatalf("operator emitiu chave admin: %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodPost, "/api/api-keys", `{"name":"x","role":"operator","userId":"admin"}`, op); rr.Code != http.StatusForbidden {
		t.Fatalf("operator emitiu chave para outra pessoa: %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodPost, "/api/api-keys", `{"name":"x","role":"viewer"}`, op); rr.Code != 200 {
		t.Fatalf("operator deveria emitir chave viewer: %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodPost, "/api/sessions", `{"name":"c","role":"admin","hours":2,"stacks":["loja"]}`, admin); rr.Code != http.StatusForbidden {
		t.Fatalf("consultor admin aceito: %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodPost, "/api/api-keys", `{"name":"x","role":"admin"}`, admin); rr.Code != 200 {
		t.Fatalf("admin deveria emitir chave admin: %d %s", rr.Code, rr.Body.String())
	}
}

func TestGuestKeyStaysInsideScope(t *testing.T) {
	s := securityServer(t)
	admin := cookieOf(t, do(s, http.MethodPost, "/api/auth/login", `{"email":"admin@dockpilot.dev","password":"secret-pass"}`, ""))
	rr := do(s, http.MethodPost, "/api/sessions", `{"name":"consultor","role":"operator","hours":2,"hosts":["lab"]}`, admin)
	if rr.Code != 200 {
		t.Fatalf("session %d %s", rr.Code, rr.Body.String())
	}
	var out struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	guest := out.Token

	refused := []struct{ method, path, body string }{
		{http.MethodGet, "/api/users", ""},
		{http.MethodPost, "/api/api-keys", `{"name":"y","role":"viewer"}`},
		{http.MethodGet, "/api/secrets", ""},
		{http.MethodPost, "/api/proxy/docker", `{"method":"GET","path":"/containers/json"}`},
		{http.MethodPost, "/api/deploy/compose", `{"projectPath":"/tmp"}`},
		{http.MethodGet, "/api/stacks/all", ""},
		{http.MethodGet, "/api/system/security/all", ""},
		{http.MethodPost, "/api/sessions", `{"name":"z","role":"viewer","hours":1,"hosts":["prod"]}`},
	}
	for _, c := range refused {
		if rr := doBearer(s, c.method, c.path, c.body, guest); rr.Code != http.StatusForbidden {
			t.Errorf("%s %s: consultor recebeu %d %s", c.method, c.path, rr.Code, rr.Body.String())
		}
	}
	// Another host, named explicitly, is out of scope.
	if rr := doBearer(s, http.MethodGet, "/api/containers/", "", guest, "X-Dockerpilot-Host", "prod"); rr.Code != http.StatusForbidden {
		t.Fatalf("host fora do escopo aceito: %d %s", rr.Code, rr.Body.String())
	}
	// Its own host passes authorization (and then fails to reach Docker).
	if rr := doBearer(s, http.MethodGet, "/api/containers/", "", guest, "X-Dockerpilot-Host", "lab"); rr.Code == http.StatusForbidden || rr.Code == http.StatusUnauthorized {
		t.Fatalf("host do escopo recusado: %d %s", rr.Code, rr.Body.String())
	}
	if rr := doBearer(s, http.MethodGet, "/api/auth/me", "", guest); rr.Code != 200 {
		t.Fatalf("me %d", rr.Code)
	}
}

func TestComposeIgnoresDockerHostFromBody(t *testing.T) {
	s := securityServer(t)
	admin := cookieOf(t, do(s, http.MethodPost, "/api/auth/login", `{"email":"admin@dockpilot.dev","password":"secret-pass"}`, ""))
	dir := t.TempDir()
	rr := do(s, http.MethodPost, "/api/deploy/compose", `{"projectPath":"`+dir+`","action":"ps","dockerHost":"ssh://-oProxyCommand=touch /tmp/pwned"}`, admin)
	if strings.Contains(rr.Body.String(), "ProxyCommand") {
		t.Fatalf("dockerHost do corpo foi usado: %s", rr.Body.String())
	}
}

func TestWebSocketOriginCheck(t *testing.T) {
	mk := func(host, origin string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "http://"+host+"/api/containers/x/terminal/ws", nil)
		r.Host = host
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		return r
	}
	if !checkWSOrigin(mk("painel.org.dev", "https://painel.org.dev")) {
		t.Error("mesma origem recusada")
	}
	if !checkWSOrigin(mk("localhost:8080", "")) {
		t.Error("cliente sem Origin recusado")
	}
	// The Vite proxy keeps the browser's Host, so the dev server is same-origin.
	if !checkWSOrigin(mk("localhost:5173", "http://localhost:5173")) {
		t.Error("vite dev recusado")
	}
	if checkWSOrigin(mk("painel.org.dev", "https://outro.org.dev")) {
		t.Error("outra origem aceita")
	}
	t.Setenv("DOCKERPILOT_ALLOWED_ORIGINS", "https://outro.org.dev")
	if !checkWSOrigin(mk("painel.org.dev", "https://outro.org.dev")) {
		t.Error("origem configurada recusada")
	}
}

func TestLoginLimitPerAccount(t *testing.T) {
	s := securityServer(t)
	var last int
	for i := 0; i < 12; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"email":"alvo@x.dev","password":"errada"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", "10.0.0."+string(rune('1'+i%9))) // a new "IP" each time
		rr := httptest.NewRecorder()
		s.Router.ServeHTTP(rr, req)
		last = rr.Code
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("trocar de IP burlou o limite: %d", last)
	}
}

func TestLogTail(t *testing.T) {
	for in, want := range map[string]string{"": "300", "50": "50", "-1": "300", "abc": "300", "999999": "5000"} {
		if got := logTail(in); got != want {
			t.Errorf("logTail(%q) = %q, want %q", in, got, want)
		}
	}
}
