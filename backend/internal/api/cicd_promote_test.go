package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"dockerpilot/internal/auth"
	"dockerpilot/internal/cicd"
)

func TestCICDApplyAndPromoteHTTP(t *testing.T) {
	s := testServer(t)
	e := withCICD(t, s)
	admin := login(t, s, "admin@dockpilot.dev", "secret-pass")
	mk := func(org, name string) *cicd.App {
		a, _, err := e.Store.Create(org, "x", cicd.AppInput{Name: strPtrAPI(name),
			Build: &cicd.BuildSpec{Type: cicd.BuildImage, Image: "nginx:1.27"}, Deploy: &cicd.DeploySpec{Port: 80}})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	deployed := func(a *cicd.App) *cicd.Run {
		run, err := e.Trigger(a.ID, cicd.Trigger{Kind: "manual"})
		if err != nil {
			t.Fatal(err)
		}
		r := waitDone(t, e, run.ID)
		if r.Status != cicd.StatusSuccess {
			t.Fatalf("%s: %s", r.Status, r.Error)
		}
		return r
	}
	staging, prod := mk("default", "web-staging"), mk("default", "web")
	post := func(path, body, who string) *httptest.ResponseRecorder {
		return do(s, http.MethodPost, path, body, who)
	}

	if rr := post("/api/apps/"+prod.ID+"/apply", "", admin); rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "nada publicado") {
		t.Fatalf("aplicar sem release: %d %s", rr.Code, rr.Body.String())
	}
	src := deployed(staging)
	foreign := deployed(mk("other", "web-other"))

	if rr := post("/api/users", `{"email":"view@dockpilot.dev","name":"V","password":"senha-forte","role":"viewer"}`, admin); rr.Code != 200 {
		t.Fatal(rr.Body.String())
	}
	viewer := login(t, s, "view@dockpilot.dev", "senha-forte")
	for _, path := range []string{"/api/apps/" + prod.ID + "/apply", "/api/apps/" + prod.ID + "/promote"} {
		if rr := post(path, `{"runId":"`+src.ID+`"}`, viewer); rr.Code != http.StatusForbidden {
			t.Fatalf("viewer POST %s: %d", path, rr.Code)
		}
	}
	if rr := post("/api/apps/"+prod.ID+"/promote", `{"runId":"nada"}`, admin); rr.Code != http.StatusBadRequest {
		t.Fatalf("runId inválido: %d", rr.Code)
	}
	// A release of another organization does not exist for this one.
	if rr := post("/api/apps/"+prod.ID+"/promote", `{"runId":"`+foreign.ID+`"}`, admin); rr.Code != http.StatusNotFound {
		t.Fatalf("release de outra org: %d %s", rr.Code, rr.Body.String())
	}

	rr := post("/api/apps/"+prod.ID+"/promote", `{"runId":"`+src.ID+`"}`, admin)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"promotedFrom":{"appId":"`+staging.ID+`","app":"web-staging"`) {
		t.Fatalf("promover %d %s", rr.Code, rr.Body.String())
	}
	var promoted struct {
		Run cicd.Run `json:"run"`
	}
	decode(t, rr, &promoted)
	if got := waitDone(t, e, promoted.Run.ID); got.Status != cicd.StatusSuccess || got.Image != src.Image || got.Trigger != "promote" {
		t.Fatalf("promoção %s %q %s: %s", got.Status, got.Image, got.Trigger, got.Error)
	}

	rr = post("/api/apps/"+prod.ID+"/apply", "", admin)
	var applied struct {
		Runs []cicd.Run `json:"runs"`
	}
	decode(t, rr, &applied)
	if rr.Code != 200 || len(applied.Runs) != 1 || applied.Runs[0].Trigger != "config" {
		t.Fatalf("aplicar %d %s", rr.Code, rr.Body.String())
	}
	if got := waitDone(t, e, applied.Runs[0].ID); got.Status != cicd.StatusSuccess || got.Image != src.Image {
		t.Fatalf("configuração %s %q: %s", got.Status, got.Image, got.Error)
	}

	// A key scoped to "web" reaches the app, but not a release of an app it
	// cannot see.
	u := &auth.User{Email: "key", Role: "operator", OrgID: "default", Stacks: []string{"web"}}
	for _, path := range []string{"/api/apps/" + prod.ID + "/apply", "/api/apps/" + prod.ID + "/promote"} {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		if err := s.checkScope(req.WithContext(context.WithValue(req.Context(), userCtxKey, u)), u); err != nil {
			t.Fatalf("%s deveria passar: %v", path, err)
		}
	}
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", prod.ID)
	req := httptest.NewRequest(http.MethodPost, "/api/apps/"+prod.ID+"/promote", strings.NewReader(`{"runId":"`+src.ID+`"}`))
	req = req.WithContext(context.WithValue(context.WithValue(req.Context(), chi.RouteCtxKey, rctx), userCtxKey, u))
	rr = httptest.NewRecorder()
	s.promoteApp(rr, req)
	if rr.Code != http.StatusNotFound || !strings.Contains(rr.Body.String(), "release de origem") {
		t.Fatalf("chave com escopo promoveu de outra app: %d %s", rr.Code, rr.Body.String())
	}
}
