package pipelines

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestParseCronAndNext(t *testing.T) {
	sp := time.FixedZone("BRT", -3*3600)
	cases := []struct {
		expr, tz string
		from     time.Time
		want     []string
	}{
		{"0 3 * * *", "", time.Date(2026, 12, 5, 2, 59, 0, 0, time.UTC), []string{"2026-12-05T03:00Z", "2026-12-06T03:00Z"}},
		{"*/15 * * * *", "", time.Date(2026, 12, 5, 10, 7, 30, 0, time.UTC), []string{"2026-12-05T10:15Z", "2026-12-05T10:30Z"}},
		{"30 9 * * 1-5", "", time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC), []string{"2026-12-07T09:30Z", "2026-12-08T09:30Z"}}, // sexta → segunda
		{"0 0 1 * *", "", time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC), []string{"2027-01-01T00:00Z", "2027-02-01T00:00Z"}},
		{"@weekly", "", time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC), []string{"2026-12-06T00:00Z", "2026-12-13T00:00Z"}},
		{"0 12 * * sun", "", time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC), []string{"2026-12-06T12:00Z"}},
		{"0 12 * * 7", "", time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC), []string{"2026-12-06T12:00Z"}},
		{"0 0 29 2 *", "", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), []string{"2028-02-29T00:00Z"}},
		// Dia do mês e da semana restritos: vale qualquer um dos dois.
		{"0 8 1 * mon", "", time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), []string{"2026-12-07T08:00Z", "2026-12-14T08:00Z"}},
	}
	for _, c := range cases {
		spec, err := ParseCron(c.expr, c.tz)
		if err != nil {
			t.Fatalf("%s: %v", c.expr, err)
		}
		got := spec.NextN(c.from, len(c.want))
		for i, w := range c.want {
			if g := got[i].UTC().Format("2006-01-02T15:04Z"); g != w {
				t.Fatalf("%s #%d: %s, queria %s", c.expr, i, g, w)
			}
		}
	}
	// Fuso: 03:00 em São Paulo é 06:00 UTC.
	spec, err := ParseCron("0 3 * * *", "America/Sao_Paulo")
	if err != nil {
		t.Skip("sem tzdata:", err)
	}
	if n := spec.Next(time.Date(2026, 12, 5, 0, 0, 0, 0, sp)); n.UTC().Hour() != 6 {
		t.Fatalf("fuso: %s", n.UTC())
	}
	if h := spec.Human(); h != "todo dia às 03:00 (America/Sao_Paulo)" {
		t.Fatalf("human: %q", h)
	}
	for expr, want := range map[string]string{
		"*/10 * * * *": "a cada 10 min", "15 * * * *": "a cada hora, no minuto 15", "0 */6 * * *": "a cada 6 h, no minuto 0",
		"0 9 * * 1-5": "dias úteis às 09:00", "0 9 * * 1,3": "toda seg, qua às 09:00", "0 4 1 * *": "todo dia 1 do mês às 04:00",
		"5 4 1-7 * 0": "5 4 1-7 * 0",
	} {
		sp, _ := ParseCron(expr, "")
		if got := sp.Human(); got != want {
			t.Fatalf("%s: %q, queria %q", expr, got, want)
		}
	}
	for _, bad := range []string{"", "* * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *", "*/0 * * * *", "5-1 * * * *", "a b c d e"} {
		if _, err := ParseCron(bad, ""); err == nil {
			t.Fatalf("aceitou %q", bad)
		}
	}
	if _, err := ParseCron("0 3 * * *", "Lua/Base"); err == nil {
		t.Fatal("aceitou fuso inexistente")
	}
}

func TestVarsValidation(t *testing.T) {
	v, err := ParseVars("A=1, B_2 = dois ,C=")
	if err != nil || v["A"] != "1" || v["B_2"] != "dois" || v["C"] != "" || len(v) != 3 {
		t.Fatalf("%v %v", v, err)
	}
	v, err = ParseVars("X=a,b\nY=2")
	if err != nil || v["X"] != "a,b" || v["Y"] != "2" {
		t.Fatalf("uma por linha: %v %v", v, err)
	}
	for _, bad := range []map[string]string{{"1A": "x"}, {"A-B": "x"}, {"DOCKPILOT_COMMIT": "x"}, {"CI": "false"}, {"A": strings.Repeat("x", 5000)}} {
		if _, err := CleanVars(bad); err == nil {
			t.Fatalf("aceitou %v", bad)
		}
	}
	if _, err := ParseVars("sem-igual"); err == nil {
		t.Fatal("aceitou item sem =")
	}
}

func TestSchedulesFireOnceAndSkipMissed(t *testing.T) {
	svc := newTestService(t)
	repo, _, _ := svc.CreateRepo("", "ana", RepoInput{URL: "https://github.com/acme/nightly.git"})
	p, err := svc.CreatePipeline("", "ana", PipelineInput{Name: "nightly", RepoID: repo.ID,
		Schedules: &[]ScheduleInput{{Cron: "*/1 * * * *"}}})
	if err == nil || !strings.Contains(err.Error(), "mínimo") {
		t.Fatalf("cron a cada minuto deveria ser recusado: %v", err)
	}
	p, err = svc.CreatePipeline("", "ana", PipelineInput{Name: "nightly", RepoID: repo.ID,
		Schedules: &[]ScheduleInput{{Cron: "0 3 * * *", Ref: "main", Vars: map[string]string{"SUITE": "full"}, Description: "noturno"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Schedules) != 1 || !p.Schedules[0].Enabled || p.Schedules[0].ID == "" {
		t.Fatalf("%+v", p.Schedules)
	}
	sc := p.Schedules[0]
	created := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	setSchedule := func(fn func(sc *Schedule)) {
		_ = svc.st.update(func(c *config) error {
			fn(&c.Pipelines[0].Schedules[0])
			return nil
		})
	}
	setSchedule(func(s *Schedule) { s.CreatedAt = created })

	// Antes das 03:00 do dia 5: nada.
	svc.fireSchedules(time.Date(2026, 12, 5, 2, 59, 0, 0, time.UTC))
	if runs := svc.Runs("", p.ID, "", 10); len(runs) != 0 {
		t.Fatalf("disparou cedo: %d", len(runs))
	}
	// 03:00:20: dispara uma vez, com as variáveis do agendamento.
	at := time.Date(2026, 12, 5, 3, 0, 20, 0, time.UTC)
	svc.fireSchedules(at)
	svc.fireSchedules(at.Add(15 * time.Second))
	runs := svc.Runs("", p.ID, "", 10)
	if len(runs) != 1 {
		t.Fatalf("queria 1 execução, veio %d", len(runs))
	}
	r := runs[0]
	if r.Trigger != "schedule" || r.Ref != "main" || r.Vars["SUITE"] != "full" || !strings.Contains(r.Actor, sc.ID) {
		t.Fatalf("%+v", r)
	}
	list, err := svc.Schedules("")
	if err != nil || len(list) != 1 || list[0].LastRunID != r.ID || list[0].LastStatus != StatusQueued || list[0].Human != "todo dia às 03:00" || len(list[0].Next) != 3 {
		t.Fatalf("%+v %v", list, err)
	}

	// Dia seguinte: a execução anterior ainda está na fila → pula e avisa.
	svc.fireSchedules(time.Date(2026, 12, 6, 3, 0, 5, 0, time.UTC))
	if n := len(svc.Runs("", p.ID, "", 10)); n != 1 {
		t.Fatalf("empilhou execuções: %d", n)
	}
	list, _ = svc.Schedules("")
	if !strings.Contains(list[0].LastError, "ainda não terminou") {
		t.Fatalf("%q", list[0].LastError)
	}
	r.Status = StatusSuccess
	_ = svc.st.saveRun(&r)

	// Painel fora do ar por dois dias: o horário perdido não é compensado.
	svc.fireSchedules(time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC))
	if n := len(svc.Runs("", p.ID, "", 10)); n != 1 {
		t.Fatalf("compensou horário perdido: %d", n)
	}
	list, _ = svc.Schedules("")
	if !strings.Contains(list[0].LastError, "perdido") {
		t.Fatalf("%q", list[0].LastError)
	}
	svc.fireSchedules(time.Date(2026, 12, 9, 3, 1, 0, 0, time.UTC))
	if n := len(svc.Runs("", p.ID, "", 10)); n != 2 {
		t.Fatalf("não voltou a disparar: %d", n)
	}

	// Desligado não dispara; editar mantém o id.
	off := false
	got, err := svc.SaveSchedule("", p.ID, ScheduleInput{ID: sc.ID, Cron: "0 3 * * *", Ref: "main", Enabled: &off})
	if err != nil || got.ID != sc.ID || got.Enabled {
		t.Fatalf("%+v %v", got, err)
	}
	svc.fireSchedules(time.Date(2026, 12, 10, 3, 1, 0, 0, time.UTC))
	if n := len(svc.Runs("", p.ID, "", 10)); n != 2 {
		t.Fatalf("desligado disparou: %d", n)
	}
	if _, err := svc.SaveSchedule("outra-org", p.ID, ScheduleInput{Cron: "0 4 * * *"}); err == nil {
		t.Fatal("outra organização mexeu no agendamento")
	}
	if err := svc.DeleteSchedule("", p.ID, sc.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := svc.Schedules(""); len(list) != 0 {
		t.Fatalf("%+v", list)
	}
}

// fakeRun saves a finished run for the metrics tests.
func fakeRun(t *testing.T, svc *Service, p Pipeline, n int, status string, created time.Time, deploy string, commitAge time.Duration) Run {
	t.Helper()
	r := Run{
		ID: newID("run_"), Number: n, PipelineID: p.ID, PipelineName: p.Name, OrgID: p.OrgID, RepoID: p.RepoID,
		Ref: "main", RefType: "branch", Commit: fmt.Sprintf("%040x", n), Trigger: "webhook", Status: status,
		CreatedAt: created, StartedAt: created.Add(10 * time.Second), FinishedAt: created.Add(5 * time.Minute), DurationSecs: 290,
		CommitAt: created.Add(-commitAge),
	}
	test := StepState{Name: "test", Kind: "run", Status: StepSuccess, StartedAt: r.StartedAt, FinishedAt: r.StartedAt.Add(2 * time.Minute)}
	dep := StepState{Name: "deploy", Kind: "deploy", Status: StepSkipped}
	if status == StatusFailed && deploy == "" {
		test.Status = StepFailed
	}
	switch deploy {
	case "ok":
		dep.Status, dep.StartedAt, dep.FinishedAt = StepSuccess, r.FinishedAt.Add(-time.Minute), r.FinishedAt
		r.Deploys = []DeployRecord{{Type: "compose", Target: "api", Image: "reg/api:" + r.Commit[:7], At: r.FinishedAt, Healthy: true}}
	case "failed":
		dep.Status, dep.StartedAt, dep.FinishedAt = StepFailed, r.FinishedAt.Add(-time.Minute), r.FinishedAt
		r.Deploys = []DeployRecord{{Type: "compose", Target: "api", Image: "reg/api:" + r.Commit[:7], At: r.FinishedAt, Healthy: false}}
	}
	r.Steps = []StepState{{Name: "checkout", Kind: "checkout", Status: StepSuccess}, test, dep}
	if err := svc.st.saveRun(&r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestMetricsDORA(t *testing.T) {
	svc := newTestService(t)
	repo, _, _ := svc.CreateRepo("", "ana", RepoInput{URL: "https://github.com/acme/api.git"})
	p, _ := svc.CreatePipeline("", "ana", PipelineInput{Name: "api", RepoID: repo.ID})
	now := time.Now().UTC()
	day := 24 * time.Hour
	// 10 deploys bons em 10 dias (lead time 2 h), 1 deploy que voltou
	// sozinho, 1 que quebrou e foi consertado 3 h depois, 1 teste que
	// falhou e passou no mesmo commit (flaky).
	for i := 0; i < 10; i++ {
		fakeRun(t, svc, p, i+1, StatusSuccess, now.Add(-time.Duration(i+1)*day), "ok", 2*time.Hour)
	}
	rb := fakeRun(t, svc, p, 20, StatusRolledBack, now.Add(-12*time.Hour), "failed", time.Hour)
	broken := fakeRun(t, svc, p, 21, StatusFailed, now.Add(-30*time.Hour), "failed", time.Hour)
	fix := fakeRun(t, svc, p, 22, StatusSuccess, broken.CreatedAt.Add(3*time.Hour), "ok", time.Hour)
	flakyFail := fakeRun(t, svc, p, 23, StatusFailed, now.Add(-2*time.Hour), "", time.Hour)
	flakyOK := fakeRun(t, svc, p, 24, StatusSuccess, now.Add(-time.Hour), "", time.Hour)
	flakyOK.Commit = flakyFail.Commit
	_ = svc.st.saveRun(&flakyOK)
	// Fora da janela de 30 dias: conta só no período anterior.
	fakeRun(t, svc, p, 30, StatusSuccess, now.Add(-40*day), "ok", time.Hour)

	m := svc.Metrics("", "", 30)
	d := m.DORA
	if d.Deploys != 11 || d.FailedDeploys != 2 {
		t.Fatalf("deploys %d falhos %d", d.Deploys, d.FailedDeploys)
	}
	if want := 2.0 / 13; d.ChangeFailureRate < want-0.001 || d.ChangeFailureRate > want+0.001 {
		t.Fatalf("CFR %f", d.ChangeFailureRate)
	}
	if d.LeadTimeP50 < 2*3600 || d.LeadTimeP50 > 2*3600+600 {
		t.Fatalf("lead time %f", d.LeadTimeP50)
	}
	// Recuperações: o rollback (1 min, do início do deploy ao fim) e o
	// conserto (3 h depois do fim da quebrada).
	if d.Recoveries != 2 || d.Unrecovered != 0 {
		t.Fatalf("recuperações %d abertas %d", d.Recoveries, d.Unrecovered)
	}
	if d.FrequencyLvl != "high" || d.LeadTimeLvl != "elite" || d.FailureLvl != "low" || d.Overall != "low" {
		t.Fatalf("níveis %s %s %s %s", d.FrequencyLvl, d.LeadTimeLvl, d.FailureLvl, d.Overall)
	}
	if m.Previous.Deploys != 1 {
		t.Fatalf("período anterior: %d", m.Previous.Deploys)
	}
	if len(m.Flaky) != 1 || m.Flaky[0].Commit != flakyFail.Commit || m.Flaky[0].FailedSteps[0] != "test" {
		t.Fatalf("flaky %+v", m.Flaky)
	}
	if len(m.Pipelines) != 1 || m.Pipelines[0].Runs != 15 || m.Pipelines[0].Deploys != 11 {
		t.Fatalf("pipelines %+v", m.Pipelines)
	}
	if len(m.Series) < 30 || len(m.FailingStep) == 0 || m.FailingStep[0].Step != "deploy" && m.FailingStep[0].Step != "test" {
		t.Fatalf("série %d, passos %+v", len(m.Series), m.FailingStep)
	}
	var deploys int
	for _, s := range m.Series {
		deploys += s.Deploys
	}
	if deploys != 11 {
		t.Fatalf("série soma %d deploys", deploys)
	}
	if other := svc.Metrics("outra-org", "", 30); other.Runs != 0 {
		t.Fatal("outra organização viu as métricas")
	}
	_ = rb
	_ = fix
}

func TestEnvironmentsAndRollback(t *testing.T) {
	svc := newTestService(t)
	repo, _, _ := svc.CreateRepo("", "ana", RepoInput{URL: "https://github.com/acme/web.git"})
	p, _ := svc.CreatePipeline("", "ana", PipelineInput{Name: "web", RepoID: repo.ID})
	now := time.Now().UTC()
	v1 := fakeRun(t, svc, p, 1, StatusSuccess, now.Add(-3*time.Hour), "ok", time.Hour)
	v2 := fakeRun(t, svc, p, 2, StatusSuccess, now.Add(-2*time.Hour), "ok", time.Hour)

	envs := svc.Environments("", "")
	if len(envs) != 1 || envs[0].Status != "healthy" || envs[0].Current.RunID != v2.ID || envs[0].Previous.RunID != v1.ID || len(envs[0].History) != 2 {
		t.Fatalf("%+v", envs)
	}
	// Rollback sem alvo: volta para a anterior, sem pedir aprovação.
	res, err := svc.Rollback("", p.ID, "", "bia")
	if err != nil {
		t.Fatal(err)
	}
	if res.To.RunID != v1.ID || res.From.RunID != v2.ID || !res.Run.DeployOnly || res.Run.Trigger != "rollback" || res.Run.SourceRunID != v1.ID {
		t.Fatalf("%+v", res)
	}
	res.Run.Status = StatusCancelled
	_ = svc.st.saveRun(&res.Run)

	// Um deploy quebrado sem rollback automático: volta para a última boa (v2).
	fakeRun(t, svc, p, 3, StatusFailed, now.Add(-time.Hour), "failed", time.Hour)
	envs = svc.Environments("", p.ID)
	if envs[0].Status != "failed" || envs[0].Current.RunID != v2.ID {
		t.Fatalf("%+v", envs[0])
	}
	res, err = svc.Rollback("", p.ID, "", "bia")
	if err != nil || res.To.RunID != v2.ID {
		t.Fatalf("%+v %v", res, err)
	}
	// Alvo explícito: precisa ser desta pipeline e ter feito deploy.
	if _, err := svc.Rollback("", p.ID, v1.ID, "bia"); err != nil {
		t.Fatal(err)
	}
	other, _ := svc.CreatePipeline("", "ana", PipelineInput{Name: "outra", RepoID: repo.ID})
	o := fakeRun(t, svc, other, 1, StatusSuccess, now, "ok", time.Hour)
	if _, err := svc.Rollback("", p.ID, o.ID, "bia"); err == nil {
		t.Fatal("voltou para execução de outra pipeline")
	}
	noDeploy := fakeRun(t, svc, p, 9, StatusSuccess, now, "", time.Hour)
	if _, err := svc.Rollback("", p.ID, noDeploy.ID, "bia"); err == nil {
		t.Fatal("voltou para execução sem deploy")
	}
	if _, err := svc.Rollback("", other.ID, "", "bia"); err == nil {
		t.Fatal("rollback sem versão anterior")
	}
}

func TestDiagnoseAndStepLogs(t *testing.T) {
	svc := newTestService(t)
	repo, _, _ := svc.CreateRepo("", "ana", RepoInput{URL: "https://github.com/acme/app.git"})
	p, _ := svc.CreatePipeline("", "ana", PipelineInput{Name: "app", RepoID: repo.ID})
	now := time.Now().UTC()
	code := 1
	r := fakeRun(t, svc, p, 7, StatusFailed, now, "", time.Hour)
	r.Steps[1].ExitCode = &code
	r.Steps[1].Detail = "saiu com código 1"
	r.Error = "passo test: saiu com código 1"
	_ = svc.st.saveRun(&r)
	log := strings.Join([]string{
		"[10:00:00] ▸ repositório app",
		"[10:00:01] ▸ commit abc · ana · feat",
		"[10:00:02] ▸ ━━ passo 1/2 · test (run) ━━",
		"=== RUN   TestSoma",
		"    soma_test.go:12: expected 4, got 5",
		"--- FAIL: TestSoma (0.00s)",
		"FAIL\tacme/app\t0.01s",
		"ok  \tacme/app/util\t0.01s 0 errors",
		"[10:00:09] ▸ ━━ passo 2/2 · deploy (deploy) ━━",
		"[10:00:10] ▸ ✖ falhou: passo test: saiu com código 1",
	}, "\n") + "\n"
	if err := os.WriteFile(svc.st.logPath(r.ID), []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}

	view, err := svc.RunLog("", r.ID, "test", "", 0, 0)
	if err != nil || view.Step != "test" || len(view.Lines) != 6 || view.Lines[0].N != 3 {
		t.Fatalf("%+v %v", view, err)
	}
	view, _ = svc.RunLog("", r.ID, "", "fail", 1, 0)
	if view.Matches != 2 || len(view.Lines) != 4 {
		t.Fatalf("grep: %+v", view)
	}
	if _, err := svc.RunLog("", r.ID, "nao-existe", "", 0, 0); err == nil || !strings.Contains(err.Error(), "test") {
		t.Fatalf("%v", err)
	}
	if _, err := svc.RunLog("", r.ID, "", "(", 0, 0); err == nil {
		t.Fatal("grep inválido aceito")
	}

	d, err := svc.Diagnose(context.Background(), "", r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !d.Failed || d.Step == nil || d.Step.Name != "test" || d.Category != "testes" || d.Flaky {
		t.Fatalf("%+v", d)
	}
	if !strings.Contains(d.Summary, "test (run) falhou com código 1") || !strings.Contains(d.Summary, "testes") {
		t.Fatalf("%q", d.Summary)
	}
	joined := ""
	for _, l := range d.ErrorLines {
		joined += l.Text + "\n"
	}
	if !strings.Contains(joined, "--- FAIL: TestSoma") || strings.Contains(joined, "0 errors") {
		t.Fatalf("linhas de erro:\n%s", joined)
	}
	if !strings.Contains(d.ChangesNote, "não há execução de sucesso") {
		t.Fatalf("%q", d.ChangesNote)
	}

	// O mesmo commit passou depois: é flaky, e o próximo passo é repetir.
	ok := fakeRun(t, svc, p, 8, StatusSuccess, now.Add(time.Minute), "", time.Hour)
	ok.Commit = r.Commit
	_ = svc.st.saveRun(&ok)
	d, _ = svc.Diagnose(context.Background(), "", r.ID)
	if !d.Flaky || d.PassedRun == nil || d.PassedRun.Number != 8 || !strings.HasPrefix(d.Next[0], "cicd_retry") {
		t.Fatalf("%+v", d)
	}

	// Sem memória num build.
	oom := fakeRun(t, svc, p, 9, StatusFailed, now, "", time.Hour)
	_ = os.WriteFile(svc.st.logPath(oom.ID), []byte("[10:00:02] ▸ ━━ passo 1/2 · test (run) ━━\nnpm run build\nKilled\nerror: exit code 137\n"), 0o600)
	d, _ = svc.Diagnose(context.Background(), "", oom.ID)
	if d.Category != "memória" || len(d.Hints) == 0 || !strings.Contains(d.Hints[0], "memória") {
		t.Fatalf("%+v", d)
	}
	if d, _ := svc.Diagnose(context.Background(), "", ok.ID); d.Failed {
		t.Fatal("diagnosticou sucesso como falha")
	}
	if _, err := svc.Diagnose(context.Background(), "outra-org", r.ID); err == nil {
		t.Fatal("outra organização leu o diagnóstico")
	}
}

func TestRunVarsReachEnvAndSurviveRetry(t *testing.T) {
	svc := newTestService(t)
	repo, _, _ := svc.CreateRepo("", "ana", RepoInput{URL: "https://github.com/acme/v.git"})
	p, _ := svc.CreatePipeline("", "ana", PipelineInput{Name: "v", RepoID: repo.ID})
	if _, _, err := svc.Enqueue("", Trigger{PipelineID: p.ID, Vars: map[string]string{"DOCKPILOT_REF": "x"}}); err == nil {
		t.Fatal("aceitou variável reservada")
	}
	run, _, err := svc.Enqueue("", Trigger{PipelineID: p.ID, Vars: map[string]string{"TARGET": "staging"}})
	if err != nil || run.Vars["TARGET"] != "staging" {
		t.Fatalf("%+v %v", run, err)
	}
	run.Status = StatusFailed
	_ = svc.st.saveRun(&run)
	again, err := svc.Retry("", run.ID, "ana")
	if err != nil || again.Vars["TARGET"] != "staging" {
		t.Fatalf("retry perdeu as variáveis: %+v %v", again, err)
	}
	x := &execution{s: svc, run: run, spec: &Spec{Env: map[string]string{"TARGET": "prod", "URL": "https://{{var.TARGET}}.acme.dev"}}}
	logPath := svc.st.logPath(run.ID)
	x.log, _ = openRunLog(logPath)
	defer x.log.Close()
	x.buildEnv()
	if x.baseEnv["TARGET"] != "staging" || x.baseEnv["URL"] != "https://staging.acme.dev" {
		t.Fatalf("%v", x.baseEnv)
	}
}
