package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"dockerpilot/internal/cicd"
)

func TestCICDJobsAPI(t *testing.T) {
	s := testServer(t)
	e := withCICD(t, s)
	admin := login(t, s, "admin@dockpilot.dev", "secret-pass")
	rr := do(s, http.MethodPost, "/api/apps", `{"name":"web","build":{"type":"image","image":"nginx:1.27"},"deploy":{"port":80},
		"jobs":[{"name":"backup","schedule":"0 3 * * *","tz":"America/Sao_Paulo","command":"./backup.sh","enabled":true}]}`, admin)
	if rr.Code != 200 {
		t.Fatal(rr.Body.String())
	}
	var created struct {
		App cicd.AppView `json:"app"`
	}
	decode(t, rr, &created)
	id := created.App.ID
	if len(created.App.Jobs) != 1 || !cicd.ValidJobID(created.App.Jobs[0].ID) {
		t.Fatalf("tarefas: %+v", created.App.Jobs)
	}
	jobID := created.App.Jobs[0].ID

	type listing struct {
		Jobs []struct {
			cicd.Job
			Next    *time.Time `json:"next"`
			Running string     `json:"running"`
		} `json:"jobs"`
		Runs []cicd.JobRun `json:"runs"`
	}
	var got listing
	decode(t, do(s, http.MethodGet, "/api/apps/"+id+"/jobs", "", admin), &got)
	if len(got.Jobs) != 1 || got.Jobs[0].Next == nil || got.Jobs[0].Next.UTC().Hour() != 6 || len(got.Runs) != 0 {
		t.Fatalf("listagem: %+v", got)
	}
	if rr := do(s, http.MethodPost, "/api/apps/"+id+"/jobs/"+jobID+"/run", `{}`, admin); rr.Code != http.StatusBadRequest ||
		!strings.Contains(rr.Body.String(), "nada publicado") {
		t.Fatalf("sem release: %d %s", rr.Code, rr.Body.String())
	}

	var started struct {
		Run cicd.Run `json:"run"`
	}
	decode(t, do(s, http.MethodPost, "/api/apps/"+id+"/deploy", `{}`, admin), &started)
	if r := waitDone(t, e, started.Run.ID); r.Status != cicd.StatusSuccess {
		t.Fatalf("deploy: %s %s", r.Status, r.Error)
	}
	var ran struct {
		Run cicd.JobRun `json:"run"`
	}
	rr = do(s, http.MethodPost, "/api/apps/"+id+"/jobs/"+jobID+"/run", `{}`, admin)
	decode(t, rr, &ran)
	if rr.Code != 200 || ran.Run.Trigger != "manual" || ran.Run.Actor != "admin@dockpilot.dev" || ran.Run.Release != 1 {
		t.Fatalf("rodar: %d %s", rr.Code, rr.Body.String())
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		got = listing{} // a reused value would keep fields the answer omits
		decode(t, do(s, http.MethodGet, "/api/apps/"+id+"/jobs", "", admin), &got)
		if len(got.Runs) == 1 && got.Runs[0].Status == cicd.StatusSuccess && got.Jobs[0].Running == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a execução não terminou: %+v", got)
		}
		time.Sleep(20 * time.Millisecond)
	}
	var logged struct {
		Run cicd.JobRun `json:"run"`
		Log string      `json:"log"`
	}
	decode(t, do(s, http.MethodGet, "/api/apps/"+id+"/jobs/runs/"+ran.Run.ID+"/log", "", admin), &logged)
	if logged.Run.ID != ran.Run.ID || !strings.Contains(logged.Log, "tarefa backup") || !strings.Contains(logged.Log, "$ ./backup.sh") {
		t.Fatalf("log: %+v", logged)
	}
	if rr := do(s, http.MethodPost, "/api/apps/"+id+"/jobs/runs/"+ran.Run.ID+"/cancel", `{}`, admin); rr.Code != http.StatusBadRequest {
		t.Fatalf("cancelar o que terminou: %d", rr.Code)
	}
	for path, want := range map[string]int{
		"/api/apps/" + id + "/jobs/job_ffffffffffffffff/run":          http.StatusNotFound,
		"/api/apps/" + id + "/jobs/..%2f..%2fx/run":                   http.StatusNotFound,
		"/api/apps/" + id + "/jobs/runs/jrun_ffffffffffffffff/cancel": http.StatusNotFound,
		"/api/apps/app_0000000000000000/jobs/" + jobID + "/run":       http.StatusNotFound,
	} {
		if rr := do(s, http.MethodPost, path, `{}`, admin); rr.Code != want {
			t.Errorf("%s: %d, queria %d", path, rr.Code, want)
		}
	}
	rr = do(s, http.MethodPut, "/api/apps/"+id, `{"jobs":[{"name":"x","schedule":"0 25 * * *","command":"y"}]}`, admin)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "hora") {
		t.Fatalf("cron inválido: %d %s", rr.Code, rr.Body.String())
	}

	// Viewers see the jobs and their output; running one is an operator's call.
	if rr := do(s, http.MethodPost, "/api/users", `{"email":"view@dockpilot.dev","name":"V","password":"senha-forte","role":"viewer"}`, admin); rr.Code != 200 {
		t.Fatal(rr.Body.String())
	}
	viewer := login(t, s, "view@dockpilot.dev", "senha-forte")
	if rr := do(s, http.MethodGet, "/api/apps/"+id+"/jobs", "", viewer); rr.Code != 200 {
		t.Fatalf("viewer lista: %d", rr.Code)
	}
	if rr := do(s, http.MethodPost, "/api/apps/"+id+"/jobs/"+jobID+"/run", `{}`, viewer); rr.Code != http.StatusForbidden {
		t.Fatalf("viewer roda tarefa: %d", rr.Code)
	}
}
