package pipelines

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/image"
)

const devopsPipeline = `env:
  SUITE_LABEL: suite-{{var.SUITE}}
steps:
  - name: testes
    image: busybox:1.36
    run: |
      echo "alvo=$TARGET $SUITE_LABEL via {{var.TARGET}}"
      if [ "$FAIL_TESTS" = "1" ]; then echo "--- FAIL: TestCheckout (0.01s)"; exit 1; fi
  - name: imagem
    build:
      image: dockpilot-devops/app
      tags: ["{{short}}"]
  - name: producao
    deploy:
      type: compose
      project: dpdevops
      healthTimeout: 30
`

// TestLiveDevOpsFlow: a schedule fires a real run with its variables, a
// manual run ships v2, rollback puts v1 back in production, and a failing
// run is diagnosed with the commits since the last green run.
func TestLiveDevOpsFlow(t *testing.T) {
	svc, pool := liveEnv(t)
	c, _ := pool.Get("local")
	defer func() {
		ctx := context.Background()
		list, _ := c.CLI.ContainerList(ctx, container.ListOptions{All: true, Filters: filters.NewArgs(filters.Arg("label", "com.docker.compose.project=dpdevops"))})
		for _, ct := range list {
			_ = c.CLI.ContainerRemove(ctx, ct.ID, container.RemoveOptions{Force: true})
		}
		imgs, _ := c.CLI.ImageList(ctx, image.ListOptions{Filters: filters.NewArgs(filters.Arg("reference", "dockpilot-devops/app"))})
		for _, im := range imgs {
			_, _ = c.CLI.ImageRemove(ctx, im.ID, image.RemoveOptions{Force: true, PruneChildren: true})
		}
	}()
	g := newGitRepo(t, map[string]string{
		"app.txt":            "v1",
		"Dockerfile":         "FROM busybox:1.36\nCOPY app.txt /app.txt\nCMD [\"sh\", \"-c\", \"cat /app.txt; sleep 3600\"]\n",
		"docker-compose.yml": "services:\n  app:\n    image: dockpilot-devops/app:${DOCKPILOT_SHORT}\n",
		".dockpilot.yml":     devopsPipeline,
	})
	repo, _, err := svc.CreateRepo("", "ana", RepoInput{URL: "file://" + g.bare})
	if err != nil {
		t.Fatal(err)
	}
	p, err := svc.CreatePipeline("", "ana", PipelineInput{Name: "devops", RepoID: repo.ID, HostID: ptr("local")})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	svc.Start(ctx, StartOptions{Execute: true})
	running := func() string {
		list, _ := c.CLI.ContainerList(context.Background(), container.ListOptions{Filters: filters.NewArgs(filters.Arg("label", "com.docker.compose.project=dpdevops"))})
		if len(list) == 0 {
			return ""
		}
		return list[0].Image
	}

	// 1. Um agendamento que vence agora dispara uma execução real.
	now := time.Now().UTC()
	due := now.Add(-2 * time.Minute)
	sc, err := svc.SaveSchedule("", p.ID, ScheduleInput{Cron: fmt.Sprintf("%d %d * * *", due.Minute(), due.Hour()), Vars: map[string]string{"TARGET": "noturno", "SUITE": "full"}})
	if err != nil {
		t.Fatal(err)
	}
	_ = svc.st.update(func(c *config) error {
		c.Pipelines[0].Schedules[0].CreatedAt = now.Add(-10 * time.Minute)
		return nil
	})
	svc.fireSchedules(now)
	list, _ := svc.Schedules("")
	if len(list) != 1 || list[0].LastRunID == "" || list[0].ID != sc.ID {
		t.Fatalf("agendamento não disparou: %+v", list)
	}
	r1 := waitRun(t, svc, list[0].LastRunID, 4*time.Minute)
	text := runLogText(svc, r1.ID)
	if r1.Status != StatusSuccess || r1.Trigger != "schedule" || !strings.Contains(text, "alvo=noturno suite-full via noturno") || !strings.Contains(text, "variáveis desta execução: SUITE, TARGET") {
		t.Fatalf("execução agendada: %s %s\n%s", r1.Status, r1.Error, text)
	}
	v1 := "dockpilot-devops/app:" + shortSHA(r1.Commit)
	if running() != v1 || r1.CommitAt.IsZero() {
		t.Fatalf("v1 não está no ar: %q %+v", running(), r1)
	}

	// 2. v2 manual, com outras variáveis.
	g.push("versão 2", map[string]string{"app.txt": "v2"})
	run2, _, err := svc.Enqueue("", Trigger{PipelineID: p.ID, Actor: "ana", Vars: map[string]string{"TARGET": "manual"}})
	if err != nil {
		t.Fatal(err)
	}
	r2 := waitRun(t, svc, run2.ID, 4*time.Minute)
	v2 := "dockpilot-devops/app:" + shortSHA(r2.Commit)
	if r2.Status != StatusSuccess || running() != v2 {
		t.Fatalf("v2: %s %q\n%s", r2.Status, running(), runLogText(svc, r2.ID))
	}
	envs := svc.Environments("", p.ID)
	if len(envs) != 1 || envs[0].Status != "healthy" || envs[0].Current.RunID != r2.ID || envs[0].Previous.RunID != r1.ID || envs[0].Target != "dpdevops" {
		t.Fatalf("ambientes: %+v", envs)
	}

	// 3. Rollback: v1 volta ao ar sem testes nem build.
	res, err := svc.Rollback("", p.ID, "", "bia")
	if err != nil {
		t.Fatal(err)
	}
	r3 := waitRun(t, svc, res.Run.ID, 3*time.Minute)
	if r3.Status != StatusSuccess || r3.Trigger != "rollback" || r3.Steps[1].Status != StepSkipped || r3.Steps[2].Status != StepSkipped {
		t.Fatalf("rollback: %+v\n%s", r3, runLogText(svc, r3.ID))
	}
	if running() != v1 {
		t.Fatalf("depois do rollback rodando %q, queria %q", running(), v1)
	}
	envs = svc.Environments("", p.ID)
	if envs[0].Current.RunID != r3.ID || envs[0].Current.Commit != r1.Commit || envs[0].Previous.RunID != r2.ID {
		t.Fatalf("ambiente depois do rollback: %+v", envs[0])
	}

	// 4. Testes quebrados: diagnóstico aponta o passo, a causa e o que mudou.
	run4, _, _ := svc.Enqueue("", Trigger{PipelineID: p.ID, Actor: "ana", Vars: map[string]string{"FAIL_TESTS": "1"}})
	r4 := waitRun(t, svc, run4.ID, 3*time.Minute)
	if r4.Status != StatusFailed {
		t.Fatalf("queria falha: %+v", r4)
	}
	d, err := svc.Diagnose(context.Background(), "", r4.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d.Step == nil || d.Step.Name != "testes" || d.Category != "testes" || d.Flaky || d.LastSuccess == nil || d.LastSuccess.ID != r1.ID || len(d.Changes) != 1 || d.Changes[0].Subject != "versão 2" {
		t.Fatalf("diagnóstico: %+v", d)
	}
	if running() != v1 {
		t.Fatalf("falha de teste mexeu em produção: %q", running())
	}
	view, err := svc.RunLog("", r4.ID, "testes", "FAIL", 0, 0)
	if err != nil || view.Matches != 1 || !strings.Contains(view.Lines[0].Text, "TestCheckout") {
		t.Fatalf("log do passo: %+v %v", view, err)
	}

	m := svc.Metrics("", p.ID, 1)
	if m.DORA.Deploys != 3 || m.DORA.FailedDeploys != 0 || m.Runs != 4 || m.DORA.LeadSamples != 2 {
		t.Fatalf("métricas: %+v", m.DORA)
	}
}
