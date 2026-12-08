package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dockerpilot/internal/cicd"
)

func TestCICDUptimeHTTP(t *testing.T) {
	s := testServer(t)
	e := withCICD(t, s)
	admin := login(t, s, "admin@dockpilot.dev", "secret-pass")
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer site.Close()
	mk := func(org, name string, domains ...string) *cicd.App {
		a, _, err := e.Store.Create(org, "x", cicd.AppInput{Name: strPtrAPI(name),
			Build: &cicd.BuildSpec{Type: cicd.BuildImage, Image: "nginx:1.27"}, Deploy: &cicd.DeploySpec{Port: 80, Domains: domains}})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.Store.SetRelease(a.ID, 0, &cicd.Release{RunID: "run_0000000000000009", Number: 1, URL: site.URL, At: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := mk("default", "site", "site.acme.dev")
	internal := mk("default", "worker")
	foreign := mk("other", "site-x", "site-x.acme.dev")

	if rr := do(s, http.MethodGet, "/api/apps/"+a.ID+"/uptime", "", admin); rr.Code != 200 ||
		!strings.Contains(rr.Body.String(), `"uptime":null`) || !strings.Contains(rr.Body.String(), `"monitored":true`) ||
		!strings.Contains(rr.Body.String(), `"everySeconds":60`) {
		t.Fatalf("antes da primeira verificação: %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodPost, "/api/users", `{"email":"view@dockpilot.dev","name":"V","password":"senha-forte","role":"viewer"}`, admin); rr.Code != 200 {
		t.Fatal(rr.Body.String())
	}
	viewer := login(t, s, "view@dockpilot.dev", "senha-forte")
	if rr := do(s, http.MethodPost, "/api/apps/"+a.ID+"/uptime/check", "", viewer); rr.Code != http.StatusForbidden {
		t.Fatalf("viewer verificou: %d", rr.Code)
	}
	if rr := do(s, http.MethodPost, "/api/apps/"+a.ID+"/uptime/check", "", admin); rr.Code != 200 || !strings.Contains(rr.Body.String(), `"state":"up"`) {
		t.Fatalf("verificar agora: %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodGet, "/api/apps/"+a.ID+"/uptime", "", viewer); rr.Code != 200 || !strings.Contains(rr.Body.String(), `"buckets":[{`) {
		t.Fatalf("viewer lê o histórico: %d %s", rr.Code, rr.Body.String())
	}
	list := do(s, http.MethodGet, "/api/apps", "", viewer).Body.String()
	if !strings.Contains(list, `"uptime":{"state":"up","since":`) || strings.Count(list, `"uptime":`) != 1 {
		t.Fatalf("lista: %s", list)
	}
	// Without a domain the monitor has nothing to ask.
	if rr := do(s, http.MethodPost, "/api/apps/"+internal.ID+"/uptime/check", "", admin); rr.Code != http.StatusBadRequest {
		t.Fatalf("app sem domínio: %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodGet, "/api/apps/"+internal.ID+"/uptime", "", admin); !strings.Contains(rr.Body.String(), `"monitored":false`) {
		t.Fatalf("app sem domínio: %s", rr.Body.String())
	}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		path := "/api/apps/" + foreign.ID + "/uptime"
		if method == http.MethodPost {
			path += "/check"
		}
		if rr := do(s, method, path, "", admin); rr.Code != http.StatusNotFound {
			t.Fatalf("%s de outra org: %d", method, rr.Code)
		}
	}
}
