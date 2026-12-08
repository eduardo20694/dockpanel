package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"dockerpilot/internal/auth"
	"dockerpilot/internal/cicd"
)

func TestCICDAccessPasswordHTTP(t *testing.T) {
	s := testServer(t)
	e := withCICD(t, s)
	admin := login(t, s, "admin@dockpilot.dev", "secret-pass")
	rr := do(s, http.MethodPost, "/api/apps", `{"name":"web","build":{"type":"image","image":"nginx:1.27"},"deploy":{"port":80,"domains":["web.acme.dev"]},`+
		`"access":{"password":"all","user":"qa","allowIps":["203.0.113.7"]}}`, admin)
	if rr.Code != 200 {
		t.Fatalf("criar %d %s", rr.Code, rr.Body.String())
	}
	var created struct {
		App cicd.AppView `json:"app"`
	}
	decode(t, rr, &created)
	id := created.App.ID
	raw, _ := e.Store.Get("default", id)
	body := rr.Body.String() + do(s, http.MethodGet, "/api/apps/"+id, "", admin).Body.String() + do(s, http.MethodGet, "/api/apps", "", admin).Body.String()
	if !created.App.HasAccessPassword || strings.Contains(body, raw.AccessHash) || strings.Contains(body, "accessSecret") || strings.Contains(body, "accessHash") {
		t.Fatalf("resposta expõe o segredo: %s", body)
	}

	reveal := do(s, http.MethodPost, "/api/apps/"+id+"/access/reveal", "", admin)
	var got struct{ User, Password string }
	decode(t, reveal, &got)
	if reveal.Code != 200 || got.User != "qa" || len(got.Password) != 24 || reveal.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("revelar %d %s", reveal.Code, reveal.Body.String())
	}
	rotate := do(s, http.MethodPost, "/api/apps/"+id+"/access/rotate", "", admin)
	var fresh struct{ User, Password string }
	decode(t, rotate, &fresh)
	if rotate.Code != 200 || fresh.Password == got.Password || len(fresh.Password) != 24 {
		t.Fatalf("trocar %d %s", rotate.Code, rotate.Body.String())
	}
	if cur, _ := e.Store.Get("default", id); cur.ConfigAt == nil {
		t.Fatal("a senha nova não marcou a configuração pendente")
	}
	events, _ := s.Audit.List(50)
	seen := map[string]bool{}
	for _, ev := range events {
		seen[ev.Action] = true
		if strings.Contains(ev.Detail, got.Password) || strings.Contains(ev.Detail, fresh.Password) {
			t.Fatalf("senha na auditoria: %+v", ev)
		}
	}
	if !seen["cicd access password reveal"] || !seen["cicd access password rotate"] {
		t.Fatalf("auditoria: %v", seen)
	}

	// Viewers and scoped keys never see it.
	if rr := do(s, http.MethodPost, "/api/users", `{"email":"view@dockpilot.dev","name":"V","password":"senha-forte","role":"viewer"}`, admin); rr.Code != 200 {
		t.Fatal(rr.Body.String())
	}
	viewer := login(t, s, "view@dockpilot.dev", "senha-forte")
	for _, path := range []string{"/access/reveal", "/access/rotate"} {
		if rr := do(s, http.MethodPost, "/api/apps/"+id+path, "", viewer); rr.Code != http.StatusForbidden {
			t.Fatalf("viewer %s: %d", path, rr.Code)
		}
	}
	u := &auth.User{Email: "key", Role: "operator", OrgID: "default", Stacks: []string{"web"}}
	for _, path := range []string{"/access/reveal", "/access/rotate"} {
		req := httptest.NewRequest(http.MethodPost, "/api/apps/"+id+path, nil)
		if err := s.checkScope(req.WithContext(context.WithValue(req.Context(), userCtxKey, u)), u); err == nil {
			t.Fatalf("chave com escopo em %s", path)
		}
	}

	// Without protection there is nothing to show.
	if rr := do(s, http.MethodPut, "/api/apps/"+id, `{"access":{}}`, admin); rr.Code != 200 {
		t.Fatalf("desligar %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodPost, "/api/apps/"+id+"/access/reveal", "", admin); rr.Code != http.StatusBadRequest {
		t.Fatalf("revelar desligada: %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodPut, "/api/apps/"+id, `{"access":{"allowIps":["não é ip"]}}`, admin); rr.Code != http.StatusBadRequest {
		t.Fatalf("IP inválido: %d %s", rr.Code, rr.Body.String())
	}
}
