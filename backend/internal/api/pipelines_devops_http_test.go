package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"dockerpilot/internal/pipelines"
)

func TestCICDDevOpsHTTP(t *testing.T) {
	s := cicdServer(t)
	admin := cookieOf(t, do(s, http.MethodPost, "/api/auth/login", `{"email":"admin@dockpilot.dev","password":"secret-pass"}`, ""))
	rr := do(s, http.MethodPost, "/api/cicd/repos", `{"url":"https://github.com/acme/web.git"}`, admin)
	var created struct {
		Repo pipelines.RepoView `json:"repo"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &created)
	rr = do(s, http.MethodPost, "/api/cicd/pipelines", `{"name":"web","repoId":"`+created.Repo.ID+`","hostId":"prod"}`, admin)
	var p pipelines.Pipeline
	if err := json.Unmarshal(rr.Body.Bytes(), &p); err != nil || p.ID == "" {
		t.Fatalf("pipeline %d %s", rr.Code, rr.Body.String())
	}
	base := "/api/cicd/pipelines/" + p.ID

	// Agendamentos.
	rr = do(s, http.MethodPost, base+"/schedules", `{"cron":"0 3 * * *","timezone":"America/Sao_Paulo","ref":"main","vars":{"SUITE":"full"}}`, admin)
	var sc pipelines.Schedule
	if err := json.Unmarshal(rr.Body.Bytes(), &sc); rr.Code != 200 || err != nil || !strings.HasPrefix(sc.ID, "sch_") || !sc.Enabled {
		t.Fatalf("agendar %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodPost, base+"/schedules", `{"cron":"* * * * *"}`, admin); rr.Code != 400 || !strings.Contains(rr.Body.String(), "mínimo") {
		t.Fatalf("cron a cada minuto %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodPost, base+"/schedules", `{"cron":"0 3 * *"}`, admin); rr.Code != 400 {
		t.Fatalf("cron inválido %d", rr.Code)
	}
	if rr := do(s, http.MethodPut, base+"/schedules/"+sc.ID, `{"cron":"0 4 * * 1-5","timezone":"","ref":"main"}`, admin); rr.Code != 200 {
		t.Fatalf("editar %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodPut, base+"/schedules/sch_nao_existe", `{"cron":"0 4 * * *"}`, admin); rr.Code != http.StatusNotFound {
		t.Fatalf("editar inexistente %d", rr.Code)
	}
	rr = do(s, http.MethodGet, "/api/cicd/schedules", "", admin)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "dias úteis às 04:00") || !strings.Contains(rr.Body.String(), `"pipelineName":"web"`) {
		t.Fatalf("listar %d %s", rr.Code, rr.Body.String())
	}

	// Execução com variáveis.
	if rr := do(s, http.MethodPost, base+"/run", `{"vars":{"DOCKPILOT_X":"1"}}`, admin); rr.Code != 400 {
		t.Fatalf("variável reservada %d", rr.Code)
	}
	rr = do(s, http.MethodPost, base+"/run", `{"vars":{"TARGET":"staging"}}`, admin)
	var run pipelines.Run
	if err := json.Unmarshal(rr.Body.Bytes(), &run); rr.Code != 200 || err != nil || run.Vars["TARGET"] != "staging" {
		t.Fatalf("run %d %s", rr.Code, rr.Body.String())
	}

	// Leitura: métricas, ambientes, linhas por passo, diagnóstico.
	rr = do(s, http.MethodGet, "/api/cicd/metrics?days=7&pipeline="+p.ID, "", admin)
	var m pipelines.Metrics
	if err := json.Unmarshal(rr.Body.Bytes(), &m); rr.Code != 200 || err != nil || m.Days != 7 || m.Runs != 1 || len(m.Series) < 7 {
		t.Fatalf("métricas %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodGet, "/api/cicd/environments", "", admin); rr.Code != 200 || strings.TrimSpace(rr.Body.String()) != "[]" {
		t.Fatalf("ambientes %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodGet, "/api/cicd/runs/"+run.ID+"/lines?step=checkout&tail=50", "", admin); rr.Code != 200 || !strings.Contains(rr.Body.String(), `"step":"checkout"`) {
		t.Fatalf("linhas %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodGet, "/api/cicd/runs/"+run.ID+"/lines?step=nada", "", admin); rr.Code != 400 {
		t.Fatalf("passo inexistente %d", rr.Code)
	}
	if rr := do(s, http.MethodGet, "/api/cicd/runs/"+run.ID+"/diagnosis", "", admin); rr.Code != 200 || !strings.Contains(rr.Body.String(), "ainda não terminou") {
		t.Fatalf("diagnóstico %d %s", rr.Code, rr.Body.String())
	}
	if rr := do(s, http.MethodPost, base+"/rollback", ``, admin); rr.Code != 400 || !strings.Contains(rr.Body.String(), "nenhum deploy") {
		t.Fatalf("rollback sem deploy %d %s", rr.Code, rr.Body.String())
	}

	// Viewer lê, mas não volta versão nem agenda.
	if rr := do(s, http.MethodPost, "/api/users", `{"email":"v@x.dev","name":"V","password":"senha-forte-1","role":"viewer"}`, admin); rr.Code != 200 {
		t.Fatalf("viewer %d", rr.Code)
	}
	viewer := cookieOf(t, do(s, http.MethodPost, "/api/auth/login", `{"email":"v@x.dev","password":"senha-forte-1"}`, ""))
	if rr := do(s, http.MethodGet, "/api/cicd/metrics", "", viewer); rr.Code != 200 {
		t.Fatalf("viewer métricas %d", rr.Code)
	}
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, base + "/rollback"}, {http.MethodPost, base + "/schedules"}, {http.MethodDelete, base + "/schedules/" + sc.ID},
	} {
		if rr := do(s, c.method, c.path, `{}`, viewer); rr.Code != http.StatusForbidden {
			t.Fatalf("viewer %s %s: %d", c.method, c.path, rr.Code)
		}
	}

	if rr := do(s, http.MethodDelete, base+"/schedules/"+sc.ID, "", admin); rr.Code != 200 {
		t.Fatalf("apagar %d", rr.Code)
	}
	if rr := do(s, http.MethodDelete, base+"/schedules/"+sc.ID, "", admin); rr.Code != http.StatusNotFound {
		t.Fatalf("apagar de novo %d", rr.Code)
	}
}
