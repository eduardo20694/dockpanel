package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"dockerpilot/internal/apikey"
	"dockerpilot/internal/audit"
	"dockerpilot/internal/dockerclient"
	"dockerpilot/internal/org"
	"dockerpilot/internal/pipelines"
	"dockerpilot/internal/resolved"
)

func TestCICDToolsSDK(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("sem git")
	}
	dir := t.TempDir()
	t.Setenv("DOCKERPILOT_DATA_DIR", dir)
	t.Setenv("DOCKERPILOT_SECRETS_KEY", "chave-mestra-de-teste-com-32-caracteres!")
	t.Setenv("DOCKERPILOT_CI_ALLOW_FILE", "1")
	t.Setenv("DOCKERPILOT_READONLY", "")
	t.Setenv("DOCKPANEL_READONLY", "")
	pool, err := dockerclient.NewPool([]dockerclient.HostConfig{{ID: "local", Label: "Local"}}, "local")
	if err != nil {
		t.Fatal(err)
	}
	orgs, _ := org.Open(dir)
	aud, _ := audit.Open(dir)
	res, _ := resolved.Open(dir)
	keys, _ := apikey.Open(dir)
	ci, err := pipelines.Open(dir, pool)
	if err != nil {
		t.Fatal(err)
	}

	// A local repository with a pipeline file.
	root := t.TempDir()
	bare, work := filepath.Join(root, "r.git"), filepath.Join(root, "w")
	git := func(d string, args ...string) {
		cmd := exec.Command("git", append([]string{"-c", "user.name=T", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = d
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	git(root, "init", "-q", "--bare", "-b", "main", bare)
	git(root, "init", "-q", "-b", "main", work)
	_ = writeFile(filepath.Join(work, ".dockpilot.yml"), "steps:\n  - run: echo oi\n    image: busybox:1.36\n")
	_ = writeFile(filepath.Join(work, "go.mod"), "module app\n\ngo 1.24\n")
	_ = writeFile(filepath.Join(work, "Dockerfile"), "FROM busybox:1.36\n")
	git(work, "add", "-A")
	git(work, "commit", "-qm", "início do app")
	git(work, "push", "-q", bare, "main")

	c := mustClient(t, buildMCP(pool, orgs, aud, res, Services{Pipelines: ci, Keys: keys}))
	out, isErr, err := callTool(t, c, "git_repo_add", map[string]any{"url": "file://" + bare, "name": "app"})
	if err != nil || isErr || !strings.Contains(out, "webhookSecret") {
		t.Fatalf("%v %s", err, out)
	}
	out, isErr, _ = callTool(t, c, "git_commits", map[string]any{"repo": "app"})
	if isErr || !strings.Contains(out, "início do app") {
		t.Fatalf("commits: %s", out)
	}
	out, isErr, _ = callTool(t, c, "git_file", map[string]any{"repo": "app", "path": ".dockpilot.yml"})
	if isErr || !strings.Contains(out, "busybox") {
		t.Fatalf("file: %s", out)
	}
	out, isErr, _ = callTool(t, c, "cicd_suggest_pipeline", map[string]any{"repo": "app"})
	if isErr || !strings.Contains(out, "golang:1.24") || !strings.Contains(out, "build:") || !strings.Contains(out, `"existing": ".dockpilot.yml"`) {
		t.Fatalf("suggest: %s", out)
	}
	out, isErr, _ = callTool(t, c, "cicd_pipeline_save", map[string]any{"name": "app-ci", "repo": "app", "host_id": "local", "require_approval": "true"})
	if isErr || !strings.Contains(out, `"requireApproval": true`) {
		t.Fatalf("pipeline: %s", out)
	}
	out, isErr, _ = callTool(t, c, "cicd_run", map[string]any{"pipeline": "app-ci"})
	if isErr || !strings.Contains(out, `"status": "queued"`) || !strings.Contains(out, "cicd_wait run_id=") {
		t.Fatalf("run: %s", out)
	}
	out, isErr, _ = callTool(t, c, "cicd_runs", map[string]any{"pipeline": "app-ci", "status": "active"})
	if isErr || !strings.Contains(out, `"trigger": "mcp"`) {
		t.Fatalf("runs: %s", out)
	}
	out, _, _ = callTool(t, c, "cicd_validate", map[string]any{"yaml": "steps:\n  - deploy: {type: kubernetes}\n"})
	if !strings.Contains(out, `"valid": false`) {
		t.Fatalf("validate: %s", out)
	}
	out, _, _ = callTool(t, c, "cicd_validate", nil)
	if !strings.Contains(out, "steps:") {
		t.Fatalf("exemplo: %s", out)
	}
	out, _, _ = callTool(t, c, "cicd_overview", nil)
	if !strings.Contains(out, `"queued": 1`) {
		t.Fatalf("overview: %s", out)
	}
	out, isErr, _ = callTool(t, c, "cicd_pipeline_save", map[string]any{"pipeline": "app-ci", "previews": "true", "preview_base_url": "https://pr.exemplo.com", "preview_ttl_hours": 24})
	if isErr || !strings.Contains(out, `"previews": true`) || !strings.Contains(out, `"previewTtlHours": 24`) {
		t.Fatalf("previews na pipeline: %s", out)
	}
	out, isErr, _ = callTool(t, c, "cicd_previews", map[string]any{"status": "active"})
	if isErr || strings.TrimSpace(out) != "[]" {
		t.Fatalf("previews: %s", out)
	}
	if out, isErr, _ = callTool(t, c, "cicd_preview_remove", map[string]any{"preview_id": "prv_nada"}); !isErr {
		t.Fatalf("removeu preview inexistente: %s", out)
	}

	// DevOps: variáveis, agendamentos, métricas, ambientes, rollback,
	// diagnóstico, logs, espera e apagar.
	out, isErr, _ = callTool(t, c, "cicd_run", map[string]any{"pipeline": "app-ci", "vars": "TARGET=staging, SUITE=smoke"})
	if isErr || !strings.Contains(out, `"TARGET": "staging"`) || !strings.Contains(out, "cicd_wait") {
		t.Fatalf("run com vars: %s", out)
	}
	if out, isErr, _ = callTool(t, c, "cicd_run", map[string]any{"pipeline": "app-ci", "vars": map[string]any{"DOCKPILOT_SHA": "x"}}); !isErr {
		t.Fatalf("aceitou variável reservada: %s", out)
	}
	out, isErr, _ = callTool(t, c, "cicd_schedule_save", map[string]any{"pipeline": "app-ci", "cron": "0 3 * * *", "timezone": "America/Sao_Paulo", "vars": `{"SUITE":"full"}`})
	if isErr || !strings.Contains(out, "todo dia às 03:00") || !strings.Contains(out, `"proximas"`) {
		t.Fatalf("agendar: %s", out)
	}
	var saved struct {
		Schedule pipelines.Schedule `json:"schedule"`
	}
	_ = json.Unmarshal([]byte(out), &saved)
	if out, isErr, _ = callTool(t, c, "cicd_schedule_save", map[string]any{"pipeline": "app-ci", "cron": "*/2 * * * *"}); !isErr {
		t.Fatalf("aceitou cron curto: %s", out)
	}
	out, isErr, _ = callTool(t, c, "cicd_schedules", nil)
	if isErr || !strings.Contains(out, saved.Schedule.ID) || !strings.Contains(out, `"SUITE": "full"`) {
		t.Fatalf("agendamentos: %s", out)
	}
	out, isErr, _ = callTool(t, c, "cicd_metrics", map[string]any{"pipeline": "app-ci", "days": 7})
	if isErr || !strings.Contains(out, "Frequência de deploy") || !strings.Contains(out, `"runs": 2`) || strings.Contains(out, `"series"`) {
		t.Fatalf("métricas: %s", out)
	}
	if out, _, _ = callTool(t, c, "cicd_metrics", map[string]any{"include_series": true}); !strings.Contains(out, `"series"`) {
		t.Fatalf("série: %s", out)
	}
	if out, isErr, _ = callTool(t, c, "cicd_environments", nil); isErr || strings.TrimSpace(out) != "[]" {
		t.Fatalf("ambientes: %s", out)
	}
	if out, isErr, _ = callTool(t, c, "cicd_rollback", map[string]any{"pipeline": "app-ci"}); !isErr || !strings.Contains(out, "nenhum deploy") {
		t.Fatalf("rollback: %s", out)
	}
	if out, _, _ = callTool(t, c, "cicd_diagnose", map[string]any{"pipeline": "app-ci"}); !strings.Contains(out, "Tudo verde") {
		t.Fatalf("diagnose: %s", out)
	}
	var queued []pipelines.Run
	out, _, _ = callTool(t, c, "cicd_runs", map[string]any{"pipeline": "app-ci"})
	_ = json.Unmarshal([]byte(out), &queued)
	if len(queued) == 0 {
		t.Fatalf("runs: %s", out)
	}
	if out, isErr, _ = callTool(t, c, "cicd_logs", map[string]any{"run_id": queued[0].ID, "step": "checkout"}); isErr || !strings.Contains(out, "passo checkout") {
		t.Fatalf("logs: %s", out)
	}
	out, isErr, _ = callTool(t, c, "cicd_wait", map[string]any{"run_id": queued[0].ID, "timeout_seconds": 1})
	if isErr || !strings.Contains(out, "chame cicd_wait de novo") {
		t.Fatalf("wait: %s", out)
	}
	if out, isErr, _ = callTool(t, c, "cicd_pipeline_delete", map[string]any{"pipeline": "app-ci", "confirm": false}); !isErr {
		t.Fatalf("apagou sem confirmar: %s", out)
	}
	if out, isErr, _ = callTool(t, c, "cicd_pipeline_delete", map[string]any{"pipeline": "app-ci", "confirm": true}); !isErr || !strings.Contains(out, "andamento") {
		t.Fatalf("apagou com execução na fila: %s", out)
	}
	if out, isErr, _ = callTool(t, c, "cicd_schedule_delete", map[string]any{"pipeline": "app-ci", "schedule_id": saved.Schedule.ID}); isErr {
		t.Fatalf("apagar agendamento: %s", out)
	}
	out, isErr, _ = callTool(t, c, "cicd_pipeline_save", map[string]any{"pipeline": "app-ci", "enabled": "false"})
	if isErr || !strings.Contains(out, `"enabled": false`) {
		t.Fatalf("desligar: %s", out)
	}
}

// noArgs is a tool call without arguments, for the policy checks.
func noArgs(string) string { return "" }

func TestScopedKeysCannotUseCICD(t *testing.T) {
	guest := apikey.Principal{Role: "operator", Guest: true, Hosts: []string{"prod"}}
	for _, tool := range []string{"cicd_run", "cicd_pipelines", "git_file", "git_repo_add"} {
		if err := guest.AllowsCall(tool, "prod", noArgs, nil); err == nil {
			t.Errorf("convidado usou %s", tool)
		}
	}
	viewer := apikey.Principal{Role: "viewer"}
	if err := apikey.AllowTool(viewer, "cicd_run", noArgs); err == nil {
		t.Fatal("viewer disparou pipeline")
	}
	if err := apikey.AllowTool(viewer, "cicd_runs", noArgs); err != nil {
		t.Fatal("viewer não leu execuções")
	}
	if err := apikey.AllowTool(apikey.Principal{Role: "operator"}, "cicd_approve", noArgs); err != nil {
		t.Fatal("operator não aprova")
	}
	if apikey.AllowTool(viewer, "cicd_preview_remove", noArgs) == nil || apikey.AllowTool(viewer, "cicd_previews", noArgs) != nil {
		t.Fatal("viewer e previews")
	}
	for _, tool := range []string{"cicd_rollback", "cicd_schedule_save", "cicd_schedule_delete", "cicd_pipeline_delete"} {
		if apikey.AllowTool(viewer, tool, noArgs) == nil || !apikey.IsMutating(tool) {
			t.Errorf("viewer usou %s", tool)
		}
	}
	for _, tool := range []string{"cicd_metrics", "cicd_environments", "cicd_diagnose", "cicd_logs", "cicd_wait", "cicd_schedules"} {
		if apikey.AllowTool(viewer, tool, noArgs) != nil || apikey.IsMutating(tool) {
			t.Errorf("viewer não leu %s", tool)
		}
	}
}

func writeFile(path, body string) error {
	return os.WriteFile(path, []byte(body), 0o644)
}
