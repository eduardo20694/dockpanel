package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"dockerpilot/internal/pipelines"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// toolVars reads the "vars" argument: an object {"A":"1"} or a string
// "A=1, B=2" (one per line also works).
func toolVars(req mcp.CallToolRequest) (map[string]string, error) {
	switch v := req.GetArguments()["vars"].(type) {
	case nil:
		return nil, nil
	case string:
		if strings.TrimSpace(v) == "" {
			return nil, nil
		}
		if strings.HasPrefix(strings.TrimSpace(v), "{") {
			var m map[string]string
			if err := json.Unmarshal([]byte(v), &m); err != nil {
				return nil, errors.New("vars: JSON inválido (use {\"NOME\":\"valor\"} ou NOME=valor, NOME2=valor)")
			}
			return pipelines.CleanVars(m)
		}
		return pipelines.ParseVars(v)
	case map[string]any:
		m := map[string]string{}
		for k, x := range v {
			m[k] = fmt.Sprint(x)
		}
		return pipelines.CleanVars(m)
	}
	return nil, errors.New("vars: use um objeto ou NOME=valor, NOME2=valor")
}

// humanSecs writes a duration the way people say it.
func humanSecs(sec float64) string {
	d := time.Duration(sec * float64(time.Second))
	switch {
	case sec <= 0:
		return "—"
	case d < time.Minute:
		return fmt.Sprintf("%.0f s", d.Seconds())
	case d < time.Hour:
		return fmt.Sprintf("%.0f min", d.Minutes())
	case d < 48*time.Hour:
		return fmt.Sprintf("%.1f h", d.Hours())
	}
	return fmt.Sprintf("%.1f dias", d.Hours()/24)
}

func levelPT(l string) string {
	switch l {
	case "elite":
		return "elite"
	case "high":
		return "alto"
	case "medium":
		return "médio"
	case "low":
		return "baixo"
	}
	return "sem dados"
}

// doraSummary is the four metrics in four lines.
func doraSummary(m pipelines.Metrics) []string {
	d, p := m.DORA, m.Previous
	trend := func(now, before float64, higherIsBetter bool) string {
		if before == 0 || now == before {
			return ""
		}
		better := now > before
		if !higherIsBetter {
			better = !better
		}
		if better {
			return " ▲ melhor que o período anterior"
		}
		return " ▼ pior que o período anterior"
	}
	return []string{
		fmt.Sprintf("Frequência de deploy: %d em %d dias (%.2f/dia) — %s%s", d.Deploys, m.Days, d.DeploysPerDay, levelPT(d.FrequencyLvl), trend(d.DeploysPerDay, p.DeploysPerDay, true)),
		fmt.Sprintf("Lead time (commit → produção): p50 %s, p90 %s em %d deploys — %s%s", humanSecs(d.LeadTimeP50), humanSecs(d.LeadTimeP90), d.LeadSamples, levelPT(d.LeadTimeLvl), trend(d.LeadTimeP50, p.LeadTimeP50, false)),
		fmt.Sprintf("Taxa de falha de mudança: %.0f%% (%d de %d deploys) — %s%s", d.ChangeFailureRate*100, d.FailedDeploys, d.Deploys+d.FailedDeploys, levelPT(d.FailureLvl), trend(d.ChangeFailureRate, p.ChangeFailureRate, false)),
		fmt.Sprintf("Tempo de recuperação: p50 %s (%d recuperações, %d ainda quebradas) — %s", humanSecs(d.RecoveryP50), d.Recoveries, d.Unrecovered, levelPT(d.RecoveryLvl)),
		fmt.Sprintf("Execuções: %d, sucesso %.0f%%, duração p50 %s / p95 %s, fila p50 %s", m.Runs, m.SuccessRate*100, humanSecs(m.DurationP50), humanSecs(m.DurationP95), humanSecs(m.QueueP50)),
	}
}

func registerPipelineDevOpsTools(s *server.MCPServer, ci *pipelines.Service, pipelineOf func(org, ref string) (pipelines.PipelineView, error)) {
	text := func(v any) *mcp.CallToolResult {
		raw, _ := json.MarshalIndent(v, "", "  ")
		return mcp.NewToolResultText(string(raw))
	}
	fail := func(err error) (*mcp.CallToolResult, error) { return mcp.NewToolResultError(err.Error()), nil }
	optPipeline := func(org, ref string) (string, error) {
		if strings.TrimSpace(ref) == "" {
			return "", nil
		}
		p, err := pipelineOf(org, ref)
		return p.ID, err
	}

	s.AddTool(mcp.NewTool("cicd_metrics",
		mcp.WithDescription("Métricas DORA e saúde do CI/CD num período: frequência de deploy, lead time (commit → produção), taxa de falha de mudança e tempo de recuperação, com o nível (elite, alto, médio, baixo) e a comparação com o período anterior. Também: sucesso e duração por pipeline, passos mais lentos, passos que mais falham e commits flaky (falharam e passaram no mesmo commit). Não muda nada."),
		mcp.WithString("pipeline", mcp.Description("id ou nome; vazio soma todas")),
		mcp.WithNumber("days", mcp.Description("período em dias (padrão 30, máx. 365)")),
		mcp.WithBoolean("include_series", mcp.Description("inclui a série diária (para gráfico)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		org, _, _ := mcpCaller(ctx)
		pid, err := optPipeline(org, req.GetString("pipeline", ""))
		if err != nil {
			return fail(err)
		}
		m := ci.Metrics(org, pid, int(req.GetFloat("days", 30)))
		out := map[string]any{"resumo": doraSummary(m), "metrics": m}
		if !req.GetBool("include_series", false) {
			m.Series = nil
			out["metrics"] = m
		}
		return text(out), nil
	})

	s.AddTool(mcp.NewTool("cicd_environments",
		mcp.WithDescription("O que está no ar em cada alvo de deploy (projeto compose, stack ou service por host): a versão atual (execução, commit, imagem, quem e quando), a anterior (para onde o rollback volta), a última tentativa e o histórico. Status healthy, rolled_back (falhou e voltou sozinho) ou failed (quebrado). Não inclui previews de PR. Não muda nada."),
		mcp.WithString("pipeline", mcp.Description("id ou nome; vazio lista todas")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		org, _, _ := mcpCaller(ctx)
		pid, err := optPipeline(org, req.GetString("pipeline", ""))
		if err != nil {
			return fail(err)
		}
		return text(ci.Environments(org, pid)), nil
	})

	s.AddTool(mcp.NewTool("cicd_rollback",
		mcp.WithDescription("Volta a produção de uma pipeline para uma versão boa anterior, sem testes nem build (reimplanta o que aquela execução construiu) e sem esperar aprovação. Sem to_run_id: se o último deploy quebrou e não voltou sozinho, reimplanta a última versão boa; senão troca a versão no ar pela anterior (veja cicd_environments). Acompanhe com cicd_wait."),
		mcp.WithString("pipeline", mcp.Required(), mcp.Description("id ou nome")),
		mcp.WithString("to_run_id", mcp.Description("execução de sucesso para onde voltar (opcional)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return fail(err)
		}
		org, actor, _ := mcpCaller(ctx)
		p, err := pipelineOf(org, req.GetString("pipeline", ""))
		if err != nil {
			return fail(err)
		}
		res, err := ci.Rollback(org, p.ID, req.GetString("to_run_id", ""), actor)
		if err != nil {
			return fail(err)
		}
		return text(map[string]any{"rollback": res, "next": "cicd_wait run_id=" + res.Run.ID}), nil
	})

	s.AddTool(mcp.NewTool("cicd_diagnose",
		mcp.WithDescription("Explica por que uma execução falhou: o passo que quebrou e o código de saída, as linhas de erro do log, a causa provável (testes, compilação, dependências, registry, imagem, rede, disco, memória, tempo, porta, permissão, saúde do deploy) com a correção, se é flaky (o mesmo commit passou noutra execução), os commits desde o último sucesso da branch e o próximo passo. Sem run_id, usa a última falha da pipeline. Não muda nada."),
		mcp.WithString("run_id", mcp.Description("execução (run_…)")),
		mcp.WithString("pipeline", mcp.Description("id ou nome: diagnostica a última falha dela")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		org, _, _ := mcpCaller(ctx)
		id := strings.TrimSpace(req.GetString("run_id", ""))
		if id == "" {
			pid, err := optPipeline(org, req.GetString("pipeline", ""))
			if err != nil {
				return fail(err)
			}
			for _, r := range ci.Runs(org, pid, "", 200) {
				if r.Status == pipelines.StatusFailed || r.Status == pipelines.StatusRolledBack {
					id = r.ID
					break
				}
			}
			if id == "" {
				return mcp.NewToolResultText("Nenhuma execução falhou nas últimas 200. Tudo verde."), nil
			}
		}
		d, err := ci.Diagnose(ctx, org, id)
		if err != nil {
			return fail(err)
		}
		return text(d), nil
	})

	s.AddTool(mcp.NewTool("cicd_logs",
		mcp.WithDescription("Lê o log de uma execução: inteiro ou de um passo (nome ou número; 0 é o checkout), filtrado por uma expressão regular (sem diferenciar maiúsculas) com linhas de contexto. Cada linha vem com o número. Não muda nada."),
		mcp.WithString("run_id", mcp.Required()),
		mcp.WithString("step", mcp.Description("nome ou número do passo; vazio é o log todo")),
		mcp.WithString("grep", mcp.Description("regexp, ex.: error|FAIL")),
		mcp.WithNumber("context", mcp.Description("linhas de contexto em volta de cada achado (0–20)")),
		mcp.WithNumber("tail", mcp.Description("últimas linhas a devolver (padrão 200, máx. 2000)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		org, _, _ := mcpCaller(ctx)
		v, err := ci.RunLog(org, req.GetString("run_id", ""), req.GetString("step", ""), req.GetString("grep", ""),
			int(req.GetFloat("context", 0)), int(req.GetFloat("tail", 200)))
		if err != nil {
			return fail(err)
		}
		var b strings.Builder
		head := "log de " + v.RunID
		if v.Step != "" {
			head += ", passo " + v.Step
		}
		fmt.Fprintf(&b, "%s: %d linhas", head, v.Total)
		if g := req.GetString("grep", ""); g != "" {
			fmt.Fprintf(&b, ", %d com /%s/", v.Matches, g)
		}
		if v.Truncated {
			fmt.Fprintf(&b, " (mostrando as últimas %d)", len(v.Lines))
		}
		b.WriteString("\n")
		prev := 0
		for _, l := range v.Lines {
			if prev != 0 && l.N > prev+1 {
				b.WriteString("     ┆\n")
			}
			fmt.Fprintf(&b, "%5d│ %s\n", l.N, l.Text)
			prev = l.N
		}
		return mcp.NewToolResultText(b.String()), nil
	})

	s.AddTool(mcp.NewTool("cicd_wait",
		mcp.WithDescription("Espera uma execução terminar (ou parar em aprovação) e devolve o resultado; se falhou, já traz o diagnóstico. Use depois de cicd_run, cicd_retry, cicd_redeploy ou cicd_rollback em vez de consultar várias vezes."),
		mcp.WithString("run_id", mcp.Required()),
		mcp.WithNumber("timeout_seconds", mcp.Description("quanto esperar no máximo (padrão 600, máx. 1800)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		org, _, _ := mcpCaller(ctx)
		id := req.GetString("run_id", "")
		timeout := time.Duration(req.GetFloat("timeout_seconds", 600)) * time.Second
		if timeout <= 0 || timeout > 30*time.Minute {
			timeout = 10 * time.Minute
		}
		deadline := time.Now().Add(timeout)
		for {
			run, err := ci.Run(org, id)
			if err != nil {
				return fail(err)
			}
			out := map[string]any{"run": run, "status": run.Status}
			switch {
			case run.Status == pipelines.StatusWaiting:
				out["note"] = "parada esperando aprovação: cicd_approve run_id=" + run.ID + " (quem iniciou não pode aprovar, salvo admin)"
				return text(out), nil
			case run.Finished():
				if run.Status == pipelines.StatusFailed || run.Status == pipelines.StatusRolledBack {
					if d, err := ci.Diagnose(ctx, org, run.ID); err == nil {
						out["diagnosis"] = d
					}
				}
				return text(out), nil
			case time.Now().After(deadline):
				out["note"] = fmt.Sprintf("ainda %s depois de %s; chame cicd_wait de novo", run.Status, timeout)
				return text(out), nil
			}
			select {
			case <-ctx.Done():
				return fail(ctx.Err())
			case <-time.After(2 * time.Second):
			}
		}
	})

	s.AddTool(mcp.NewTool("cicd_schedules",
		mcp.WithDescription("Lista os agendamentos (cron) de todas as pipelines: expressão, fuso, branch, variáveis, as próximas 3 execuções, a última execução e o status dela, e o último aviso (horário perdido, execução anterior ainda rodando). Não muda nada."),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		org, _, _ := mcpCaller(ctx)
		list, err := ci.Schedules(org)
		if err != nil {
			return fail(err)
		}
		return text(list), nil
	})

	s.AddTool(mcp.NewTool("cicd_schedule_save",
		mcp.WithDescription("Cria ou edita um agendamento de pipeline (build noturno, teste periódico, imagem atualizada toda semana). cron tem 5 campos (minuto hora dia mês dia-da-semana) ou @daily, @hourly, @weekly, @monthly; intervalo mínimo de 5 min. Sem schedule_id cria um novo. Horário perdido com o painel fora do ar não é compensado; se a execução anterior do agendamento ainda roda, o horário é pulado."),
		mcp.WithString("pipeline", mcp.Required(), mcp.Description("id ou nome")),
		mcp.WithString("schedule_id", mcp.Description("id (sch_…) para editar; vazio cria")),
		mcp.WithString("cron", mcp.Required(), mcp.Description("ex.: 0 3 * * * (todo dia às 03:00), */30 * * * *, 0 9 * * 1-5")),
		mcp.WithString("timezone", mcp.Description("fuso IANA, ex.: America/Sao_Paulo; vazio é UTC")),
		mcp.WithString("ref", mcp.Description("branch; vazio usa a padrão do repositório")),
		mcp.WithString("enabled", mcp.Description("true ou false (padrão true)")),
		mcp.WithString("description"),
		mcp.WithString("vars", mcp.Description("variáveis da execução: NOME=valor, NOME2=valor ou objeto JSON")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return fail(err)
		}
		org, _, _ := mcpCaller(ctx)
		p, err := pipelineOf(org, req.GetString("pipeline", ""))
		if err != nil {
			return fail(err)
		}
		vars, err := toolVars(req)
		if err != nil {
			return fail(err)
		}
		in := pipelines.ScheduleInput{
			ID: req.GetString("schedule_id", ""), Cron: req.GetString("cron", ""), Timezone: req.GetString("timezone", ""),
			Ref: req.GetString("ref", ""), Description: req.GetString("description", ""), Vars: vars,
		}
		if v := req.GetString("enabled", ""); v != "" {
			b := v == "true" || v == "1" || v == "sim"
			in.Enabled = &b
		}
		sc, err := ci.SaveSchedule(org, p.ID, in)
		if err != nil {
			return fail(err)
		}
		out := map[string]any{"schedule": sc}
		if spec, err := pipelines.ParseCron(sc.Cron, sc.Timezone); err == nil {
			out["quando"] = spec.Human()
			out["proximas"] = spec.NextN(time.Now(), 3)
		}
		if !p.Enabled {
			out["aviso"] = "a pipeline está desligada: o agendamento só dispara quando ela for ligada (cicd_pipeline_save enabled=true)"
		}
		return text(out), nil
	})

	s.AddTool(mcp.NewTool("cicd_schedule_delete",
		mcp.WithDescription("Apaga um agendamento de uma pipeline."),
		mcp.WithString("pipeline", mcp.Required(), mcp.Description("id ou nome")),
		mcp.WithString("schedule_id", mcp.Required()),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return fail(err)
		}
		org, _, _ := mcpCaller(ctx)
		p, err := pipelineOf(org, req.GetString("pipeline", ""))
		if err != nil {
			return fail(err)
		}
		if err := ci.DeleteSchedule(org, p.ID, req.GetString("schedule_id", "")); err != nil {
			return fail(err)
		}
		return mcp.NewToolResultText("agendamento apagado"), nil
	})

	s.AddTool(mcp.NewTool("cicd_pipeline_delete",
		mcp.WithDescription("Apaga uma pipeline e derruba os previews dela. O histórico de execuções fica. Recusa se há execução em andamento. Peça confirmação ao usuário antes: passe confirm=true."),
		mcp.WithString("pipeline", mcp.Required(), mcp.Description("id ou nome")),
		mcp.WithBoolean("confirm", mcp.Required()),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return fail(err)
		}
		if !req.GetBool("confirm", false) {
			return fail(errors.New("confirme com confirm=true depois de perguntar ao usuário"))
		}
		org, _, _ := mcpCaller(ctx)
		p, err := pipelineOf(org, req.GetString("pipeline", ""))
		if err != nil {
			return fail(err)
		}
		if err := ci.DeletePipeline(org, p.ID); err != nil {
			return fail(err)
		}
		return mcp.NewToolResultText("pipeline " + p.Name + " apagada"), nil
	})
}
