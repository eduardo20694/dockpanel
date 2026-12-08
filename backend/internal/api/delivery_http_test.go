package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dockerpilot/internal/delivery"
)

func TestDeliverySide(t *testing.T) {
	for path, want := range map[string]delivery.Mode{
		"/api/apps":                   delivery.Apps,
		"/api/apps/app_1/deploy":      delivery.Apps,
		"/api/runs/run_1/stream":      delivery.Apps,
		"/api/edge":                   delivery.Apps,
		"/api/cicd/hook/app_1":        delivery.Apps,
		"/api/cicd/webhook/app_1":     delivery.Apps,
		"/api/cicd/webhook/repo_1":    delivery.Pipelines,
		"/api/cicd/pipelines":         delivery.Pipelines,
		"/api/cicd/runs/run_1/events": delivery.Pipelines,
		"/api/appsx":                  "",
		"/api/stacks":                 "",
		"/api/delivery":               "",
		"/api/swarm/stacks":           "",
		"/api/containers/runs":        "",
		"/api/cicdx/whatever":         "",
	} {
		if got := deliverySide(path); got != want {
			t.Errorf("%s: %q, quero %q", path, got, want)
		}
	}
}

func TestDeliveryModeHTTP(t *testing.T) {
	t.Setenv("DOCKERPILOT_DELIVERY", "")
	s := cicdServer(t)
	s.Delivery = delivery.Open(s.DataDir, func() delivery.Mode { return delivery.Both })
	admin := cookieOf(t, do(s, http.MethodPost, "/api/auth/login", `{"email":"admin@dockpilot.dev","password":"secret-pass"}`, ""))

	var st struct {
		Mode   string `json:"mode"`
		Source string `json:"source"`
		Locked bool   `json:"locked"`
	}
	rr := do(s, http.MethodGet, "/api/delivery", "", admin)
	_ = json.Unmarshal(rr.Body.Bytes(), &st)
	if rr.Code != 200 || st.Mode != "both" || st.Source != "auto" {
		t.Fatalf("estado inicial: %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodGet, "/api/cicd/overview", "", admin); rr.Code != 200 {
		t.Fatalf("pipelines ligadas: %d %s", rr.Code, rr.Body.String())
	}

	// Only the Apps: the Pipelines answer 409, their webhooks too.
	if rr := do(s, http.MethodPut, "/api/delivery", `{"mode":"apps"}`, admin); rr.Code != 200 || !strings.Contains(rr.Body.String(), `"mode":"apps"`) {
		t.Fatalf("trocar para apps: %d %s", rr.Code, rr.Body.String())
	}
	rr = do(s, http.MethodGet, "/api/cicd/overview", "", admin)
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), `"code":"delivery_off"`) || !strings.Contains(rr.Body.String(), "Organização → Entrega") {
		t.Fatalf("pipelines desligadas: %d %s", rr.Code, rr.Body.String())
	}
	req := httptest.NewRequest(http.MethodPost, "/api/cicd/webhook/repo_x", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	s.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("webhook das pipelines com elas desligadas: %d %s", rec.Code, rec.Body.String())
	}

	// Only the Pipelines: the Apps answer 409.
	if rr := do(s, http.MethodPut, "/api/delivery", `{"mode":"pipelines"}`, admin); rr.Code != 200 {
		t.Fatalf("trocar para pipelines: %d %s", rr.Code, rr.Body.String())
	}
	for _, p := range []string{"/api/apps", "/api/runs", "/api/edge"} {
		if rr := do(s, http.MethodGet, p, "", admin); rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), `"side":"apps"`) {
			t.Fatalf("%s com apps desligadas: %d %s", p, rr.Code, rr.Body.String())
		}
	}
	if rr := do(s, http.MethodGet, "/api/cicd/overview", "", admin); rr.Code != 200 {
		t.Fatalf("pipelines ligadas de novo: %d %s", rr.Code, rr.Body.String())
	}

	// Invalid mode, and an operator can read but not change it.
	if rr := do(s, http.MethodPut, "/api/delivery", `{"mode":"tudo"}`, admin); rr.Code != http.StatusBadRequest {
		t.Fatalf("modo inválido: %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodPost, "/api/users", `{"email":"op@x.dev","name":"Op","password":"senha-forte-1","role":"operator"}`, admin); rr.Code != 200 {
		t.Fatalf("user %d %s", rr.Code, rr.Body.String())
	}
	op := cookieOf(t, do(s, http.MethodPost, "/api/auth/login", `{"email":"op@x.dev","password":"senha-forte-1"}`, ""))
	if rr := do(s, http.MethodGet, "/api/delivery", "", op); rr.Code != 200 || !strings.Contains(rr.Body.String(), `"mode":"pipelines"`) {
		t.Fatalf("operator lê: %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodPut, "/api/delivery", `{"mode":"both"}`, op); rr.Code != http.StatusForbidden {
		t.Fatalf("operator trocou o modo: %d %s", rr.Code, rr.Body.String())
	}

	// DOCKERPILOT_DELIVERY locks the choice.
	t.Setenv("DOCKERPILOT_DELIVERY", "both")
	rr = do(s, http.MethodPut, "/api/delivery", `{"mode":"apps"}`, admin)
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "DOCKERPILOT_DELIVERY") {
		t.Fatalf("env trava: %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodGet, "/api/delivery", "", admin); !strings.Contains(rr.Body.String(), `"locked":true`) {
		t.Fatalf("estado travado: %s", rr.Body.String())
	}
}
