package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dockerpilot/internal/auth"
)

func TestCSRFBlocksCrossSiteWrites(t *testing.T) {
	s := testServer(t)
	admin := login(t, s, "admin@dockpilot.dev", "secret-pass")

	post := func(origin, site string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/users", strings.NewReader(`{"email":"x@dockpilot.dev","name":"X","password":"senha-forte","role":"viewer"}`))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: "dockerpilot_token", Value: admin})
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if site != "" {
			req.Header.Set("Sec-Fetch-Site", site)
		}
		rr := httptest.NewRecorder()
		s.Router.ServeHTTP(rr, req)
		return rr.Code
	}
	if code := post("https://evil.example", ""); code != http.StatusForbidden {
		t.Fatalf("origem estranha: %d", code)
	}
	if code := post("null", ""); code != http.StatusForbidden {
		t.Fatalf("origem null: %d", code)
	}
	if code := post("", "cross-site"); code != http.StatusForbidden {
		t.Fatalf("sec-fetch-site cross-site: %d", code)
	}
	// httptest requests go to example.com: the same origin passes.
	if code := post("http://example.com", ""); code != http.StatusOK {
		t.Fatalf("mesma origem: %d", code)
	}
}

func TestRoleCeilings(t *testing.T) {
	s := testServer(t)
	admin := login(t, s, "admin@dockpilot.dev", "secret-pass")
	rr := do(s, http.MethodPost, "/api/users", `{"email":"op@dockpilot.dev","name":"Op","password":"senha-forte","role":"operator"}`, admin)
	if rr.Code != 200 {
		t.Fatalf("criar operator %d %s", rr.Code, rr.Body.String())
	}
	op := login(t, s, "op@dockpilot.dev", "senha-forte")

	if rr := do(s, http.MethodPost, "/api/users", `{"email":"x@dockpilot.dev","name":"X","password":"senha-forte","role":"admin"}`, op); rr.Code != http.StatusForbidden {
		t.Fatalf("operator criou admin: %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodPost, "/api/agents", `{"name":"edge"}`, op); rr.Code != http.StatusForbidden {
		t.Fatalf("operator cadastrou agente: %d %s", rr.Code, rr.Body.String())
	}
}

func TestLogoutRevokesToken(t *testing.T) {
	s := testServer(t)
	rev, err := auth.OpenRevocations(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s.Auth.Revoked = rev
	tok := login(t, s, "admin@dockpilot.dev", "secret-pass")
	if rr := do(s, http.MethodGet, "/api/audit", "", tok); rr.Code != 200 {
		t.Fatalf("antes do logout %d", rr.Code)
	}
	if rr := do(s, http.MethodPost, "/api/auth/logout", "", tok); rr.Code >= 300 {
		t.Fatalf("logout %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodGet, "/api/audit", "", tok); rr.Code != http.StatusUnauthorized {
		t.Fatalf("token ainda vale depois do logout: %d", rr.Code)
	}
}

func TestNoLoginConfiguredFailsClosed(t *testing.T) {
	s := testServer(t)
	s.Auth = &auth.Service{Enabled: false}
	t.Setenv("DOCKERPILOT_INSECURE_NO_AUTH", "")
	if rr := do(s, http.MethodGet, "/api/audit", "", ""); rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("sem login configurado: %d", rr.Code)
	}
	if rr := do(s, http.MethodGet, "/api/health", "", ""); rr.Code == http.StatusServiceUnavailable && strings.Contains(rr.Body.String(), "login") {
		t.Fatalf("health deveria continuar público: %s", rr.Body.String())
	}
	t.Setenv("DOCKERPILOT_INSECURE_NO_AUTH", "1")
	if rr := do(s, http.MethodGet, "/api/audit", "", ""); rr.Code != 200 {
		t.Fatalf("modo inseguro explícito: %d", rr.Code)
	}
}

func TestMetricsNeedLogin(t *testing.T) {
	s := testServer(t)
	t.Setenv("DOCKERPILOT_METRICS_PUBLIC", "")
	if rr := do(s, http.MethodGet, "/metrics", "", ""); rr.Code != http.StatusUnauthorized {
		t.Fatalf("/metrics sem login: %d", rr.Code)
	}
	t.Setenv("DOCKERPILOT_METRICS_PUBLIC", "1")
	if rr := do(s, http.MethodGet, "/metrics", "", ""); rr.Code != 200 {
		t.Fatalf("/metrics público: %d", rr.Code)
	}
}

func TestOpenAPIListsRoutes(t *testing.T) {
	s := testServer(t)
	rr := do(s, http.MethodGet, "/api/openapi.json", "", "")
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "Dockpilot API") || !strings.Contains(rr.Body.String(), "/api/auth/login") {
		t.Fatalf("%d %s", rr.Code, rr.Body.String())
	}
}
