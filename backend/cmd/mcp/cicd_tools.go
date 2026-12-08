package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dockerpilot/internal/apikey"
	"dockerpilot/internal/cicd"
	"dockerpilot/internal/envx"
	"dockerpilot/internal/rbac"
	"dockerpilot/internal/secrets"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// The MCP process reads the CI/CD state from the files the panel writes and
// asks the panel to act through the inbox folder: runs only ever execute in
// the panel, which holds the vault key and the job queue.

func cicdDir() string { return filepath.Join(envx.DataDir(), "cicd") }

// cicdReader opens a fresh snapshot of the panel's CI/CD store for each call.
// With the vault it reads app variables sealed with DOCKERPILOT_SECRETS_KEY,
// as the panel does.
type cicdReader struct{ seal cicd.Sealer }

func (r cicdReader) snapshot() (*cicd.Store, error) {
	st, err := cicd.OpenSnapshot(cicdDir(), r.seal)
	if err != nil {
		return nil, fmt.Errorf("não consegui ler o CI/CD: %v", err)
	}
	return st, nil
}

// appAllowed applies a scoped key's hosts and stacks to an app.
func appAllowed(ctx context.Context, a *cicd.App) bool {
	if p, ok := apikey.FromContext(ctx); ok {
		return p.AllowsApp(a.HostID, a.Name)
	}
	return true
}

// findApp resolves an app by id or name in the caller's organization and scope.
func findApp(ctx context.Context, st *cicd.Store, ref string) (*cicd.App, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, errors.New("informe a app (id ou nome)")
	}
	org := orgScope(ctx)
	var found *cicd.App
	if cicd.ValidAppID(ref) {
		found, _ = st.Get(org, ref)
	} else {
		for _, v := range st.List(org) {
			if v.Name == ref {
				app := v.App
				found = &app
				break
			}
		}
	}
	if found == nil || !appAllowed(ctx, found) {
		return nil, errors.New("app não encontrada")
	}
	return found, nil
}

// findRun resolves a run and its app, with the same checks as findApp.
func findRun(ctx context.Context, st *cicd.Store, id string) (*cicd.Run, *cicd.App, error) {
	id = strings.TrimSpace(id)
	if !cicd.ValidRunID(id) {
		return nil, nil, errors.New("execução não encontrada")
	}
	run, err := st.Run(orgScope(ctx), id)
	if err != nil {
		return nil, nil, errors.New("execução não encontrada")
	}
	a, err := st.Get(orgScope(ctx), run.AppID)
	if err != nil || !appAllowed(ctx, a) {
		return nil, nil, errors.New("execução não encontrada")
	}
	return run, a, nil
}

func belowOperatorCtx(ctx context.Context) bool {
	role := principalRole(ctx)
	return role != "" && rbac.Rank(role) < rbac.Rank(rbac.RoleOperator)
}

// maskedView hides env and build args from viewers and auditors.
func maskedView(ctx context.Context, v cicd.AppView) cicd.AppView {
	if !belowOperatorCtx(ctx) {
		return v
	}
	mask := func(m map[string]string) map[string]string {
		if m == nil {
			return nil
		}
		out := make(map[string]string, len(m))
		for k := range m {
			out[k] = "••••"
		}
		return out
	}
	v.Env = mask(v.Env)
	v.Build.Args = mask(v.Build.Args)
	return v
}

type runBrief struct {
	ID        string      `json:"id"`
	App       string      `json:"app"`
	Number    int         `json:"number"`
	Status    cicd.Status `json:"status"`
	Trigger   string      `json:"trigger"`
	Actor     string      `json:"actor,omitempty"`
	Branch    string      `json:"branch,omitempty"`
	Commit    string      `json:"commit,omitempty"`
	Image     string      `json:"image,omitempty"`
	Preview   int         `json:"preview,omitempty"`
	Message   string      `json:"message,omitempty"`
	Error     string      `json:"error,omitempty"`
	URL       string      `json:"url,omitempty"`
	Steps     string      `json:"steps,omitempty"`
	CreatedAt time.Time   `json:"createdAt"`
	Duration  string      `json:"duration,omitempty"`
}

func briefRun(r cicd.Run) runBrief {
	steps := make([]string, 0, len(r.Steps))
	for _, s := range r.Steps {
		steps = append(steps, s.Name+":"+string(s.Status))
	}
	b := runBrief{
		ID: r.ID, App: r.App, Number: r.Number, Status: r.Status, Trigger: r.Trigger, Actor: r.Actor,
		Branch: r.Branch, Commit: r.Commit, Image: r.Image, Preview: r.Preview, Message: r.Message,
		Error: r.Error, URL: r.URL, Steps: strings.Join(steps, " "), CreatedAt: r.CreatedAt,
	}
	if r.StartedAt != nil {
		end := time.Now()
		if r.EndedAt != nil {
			end = *r.EndedAt
		}
		b.Duration = end.Sub(*r.StartedAt).Round(time.Second).String()
	}
	return b
}

type appBrief struct {
	ID         string        `json:"id"`
	Name       string        `json:"name"`
	Host       string        `json:"host,omitempty"`
	Type       string        `json:"type"`
	Repo       string        `json:"repo,omitempty"`
	Branch     string        `json:"branch,omitempty"`
	Image      string        `json:"image,omitempty"`
	Domains    []string      `json:"domains,omitempty"`
	AutoDeploy bool          `json:"autoDeploy"`
	Stopped    bool          `json:"stopped,omitempty"`
	Release    *cicd.Release `json:"release,omitempty"`
	LastRun    *runBrief     `json:"lastRun,omitempty"`
	Previews   []string      `json:"previews,omitempty"`
}

func jsonResult(v any) *mcp.CallToolResult {
	raw, _ := json.MarshalIndent(v, "", "  ")
	return mcp.NewToolResultText(string(raw))
}

// logTail returns the end of a run log; viewers get it redacted.
func logTail(ctx context.Context, st *cicd.Store, runID string, max int64) string {
	raw, err := cicd.ReadLog(st.LogPath(runID), max)
	if err != nil {
		return ""
	}
	text := string(raw)
	if belowOperatorCtx(ctx) {
		text = secrets.Redact(text)
	}
	return text
}

func submitCICD(ctx context.Context, req cicd.InboxRequest) (cicd.InboxResult, error) {
	req.Actor = actorOf(ctx)
	res, err := cicd.SubmitInbox(filepath.Join(cicdDir(), "inbox"), req, 30*time.Second)
	if err != nil {
		return res, err
	}
	if !res.OK {
		return res, errors.New(res.Error)
	}
	return res, nil
}

// followRun waits up to wait for a run to end and returns it with the log tail.
func followRun(ctx context.Context, rd cicdReader, runID string, wait time.Duration) map[string]any {
	deadline := time.Now().Add(wait)
	for {
		st, err := rd.snapshot()
		if err == nil {
			if run, err := st.Run("", runID); err == nil && (run.Status.Done() || time.Now().After(deadline)) {
				out := map[string]any{"run": briefRun(*run), "log": logTail(ctx, st, runID, 16<<10)}
				if !run.Status.Done() {
					out["note"] = "ainda rodando: acompanhe com list_runs ou run_logs"
				}
				return out
			}
		}
		if time.Now().After(deadline) {
			return map[string]any{"runId": runID, "note": "ainda rodando: acompanhe com list_runs ou run_logs"}
		}
		select {
		case <-ctx.Done():
			return map[string]any{"runId": runID, "note": "chamada cancelada; a execução continua no painel"}
		case <-time.After(2 * time.Second):
		}
	}
}

func waitArg(req mcp.CallToolRequest) time.Duration {
	n, _ := strconv.Atoi(strings.TrimSpace(req.GetString("wait_seconds", "")))
	if n < 0 {
		n = 0
	}
	if n > 600 {
		n = 600
	}
	return time.Duration(n) * time.Second
}

func registerCICDTools(s *server.MCPServer, seal cicd.Sealer) {
	rd := cicdReader{seal: seal}
	s.AddTool(mcp.NewTool("list_apps",
		mcp.WithDescription("Lista as apps do CI/CD do Dockpilot (repo → build → deploy): release no ar, última execução e previews. Não altera nada."),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		st, err := rd.snapshot()
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		out := []appBrief{}
		for _, v := range st.List(orgScope(ctx)) {
			app := v.App
			if !appAllowed(ctx, &app) {
				continue
			}
			b := appBrief{
				ID: v.ID, Name: v.Name, Host: v.HostID, Type: string(v.Build.Type), Repo: v.Repo.URL, Branch: v.Repo.Branch,
				Image: v.Build.Image, Domains: v.Deploy.Domains, AutoDeploy: v.AutoDeploy, Stopped: v.Stopped, Release: v.Current,
			}
			if v.LastRun != nil {
				lr := briefRun(*v.LastRun)
				b.LastRun = &lr
			}
			for pr := range v.Previews {
				b.Previews = append(b.Previews, "pr-"+pr)
			}
			out = append(out, b)
		}
		return jsonResult(map[string]any{"apps": out}), nil
	})

	s.AddTool(mcp.NewTool("app_status",
		mcp.WithDescription("Mostra a configuração de uma app do CI/CD, a release no ar, as últimas execuções, as últimas chamadas do webhook e do deploy hook (com o motivo de cada push ter feito deploy ou não), as últimas execuções das tarefas agendadas e a disponibilidade vista pelo monitor (estado, % em 24 h, incidentes, certificado HTTPS). Segredos nunca aparecem; viewers veem o env mascarado."),
		mcp.WithString("app", mcp.Required(), mcp.Description("id (app_…) ou nome da app")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		st, err := rd.snapshot()
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		a, err := findApp(ctx, st, req.GetString("app", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		runs := []runBrief{}
		for _, r := range st.Runs(a.OrgID, a.ID, 10) {
			runs = append(runs, briefRun(r))
		}
		out := map[string]any{"app": maskedView(ctx, st.View(a)), "runs": runs}
		if list, err := st.Deliveries(a.OrgID, a.ID); err == nil && len(list) > 0 {
			if len(list) > 10 {
				list = list[:10]
			}
			out["deliveries"] = list
		}
		if list, err := st.JobRuns(a.OrgID, a.ID); err == nil && len(list) > 0 {
			if len(list) > 10 {
				list = list[:10]
			}
			out["jobRuns"] = list
		}
		if u := st.ReadUptime(a.ID); u != nil && cicd.Monitored(a) {
			up := map[string]any{"url": u.URL, "summary": u.Summary(), "checkedAt": u.CheckedAt}
			if u.Error != "" {
				up["lastError"] = u.Error
			}
			if u.Note != "" {
				up["note"] = u.Note
			}
			if n := len(u.Incidents); n > 0 {
				up["incidents"] = u.Incidents[max(0, n-5):]
			}
			if u.Cert != nil {
				up["cert"] = u.Cert
			}
			out["uptime"] = up
		}
		if a.EnvSealed != "" {
			// This process cannot open them; the panel may have the key.
			out["note"] = "as variáveis estão cifradas com DOCKERPILOT_SECRETS_KEY e este processo MCP não tem essa chave. " +
				"Se o painel tiver, o deploy usa as variáveis normalmente; se também não tiver, o deploy para com um aviso."
		}
		return jsonResult(out), nil
	})

	s.AddTool(mcp.NewTool("list_runs",
		mcp.WithDescription("Lista as execuções do CI/CD (deploys, rollbacks, previews), as mais novas primeiro, com o estado de cada etapa."),
		mcp.WithString("app", mcp.Description("id ou nome da app; vazio lista todas")),
		mcp.WithString("limit", mcp.Description("máximo de execuções (padrão 20, até 100)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		st, err := rd.snapshot()
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		limit, _ := strconv.Atoi(strings.TrimSpace(req.GetString("limit", "")))
		if limit <= 0 || limit > 100 {
			limit = 20
		}
		appID := ""
		if ref := strings.TrimSpace(req.GetString("app", "")); ref != "" {
			a, err := findApp(ctx, st, ref)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			appID = a.ID
		}
		visible := map[string]bool{}
		for _, v := range st.List(orgScope(ctx)) {
			app := v.App
			visible[v.ID] = appAllowed(ctx, &app)
		}
		out := []runBrief{}
		for _, r := range st.Runs(orgScope(ctx), appID, 0) {
			if !visible[r.AppID] {
				continue
			}
			out = append(out, briefRun(r))
			if len(out) >= limit {
				break
			}
		}
		return jsonResult(map[string]any{"runs": out}), nil
	})

	s.AddTool(mcp.NewTool("run_logs",
		mcp.WithDescription("Devolve o log de uma execução do CI/CD (build, testes, scan, deploy, healthcheck). Use para explicar por que um deploy falhou."),
		mcp.WithString("run", mcp.Required(), mcp.Description("id da execução (run_…), veja list_runs")),
		mcp.WithString("max_kb", mcp.Description("quanto do fim do log devolver, em KiB (padrão 64, até 1024)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		st, err := rd.snapshot()
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		run, _, err := findRun(ctx, st, req.GetString("run", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		kb, _ := strconv.Atoi(strings.TrimSpace(req.GetString("max_kb", "")))
		if kb <= 0 || kb > 1024 {
			kb = 64
		}
		return jsonResult(map[string]any{"run": briefRun(*run), "log": logTail(ctx, st, run.ID, int64(kb)<<10)}), nil
	})

	s.AddTool(mcp.NewTool("deploy_app",
		mcp.WithDescription("Dispara um deploy de uma app do CI/CD: build do repositório (ou pull da imagem), testes, scan, deploy sem downtime e healthcheck, com rollback automático se falhar. Respeita DOCKERPILOT_READONLY; confirme com o operador antes."),
		mcp.WithString("app", mcp.Required(), mcp.Description("id ou nome da app")),
		mcp.WithString("commit", mcp.Description("SHA para fixar (apps com repositório); vazio usa a ponta da branch")),
		mcp.WithString("image", mcp.Description("nova tag da mesma imagem (apps do tipo imagem)")),
		mcp.WithString("wait_seconds", mcp.Description("espera o fim por até N segundos (0–600) e devolve o resultado com o log")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		st, err := rd.snapshot()
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		a, err := findApp(ctx, st, req.GetString("app", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		res, err := submitCICD(ctx, cicd.InboxRequest{Action: "deploy", OrgID: a.OrgID, AppID: a.ID,
			Commit: strings.TrimSpace(req.GetString("commit", "")), Image: strings.TrimSpace(req.GetString("image", ""))})
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if wait := waitArg(req); wait > 0 {
			return jsonResult(followRun(ctx, rd, res.RunID, wait)), nil
		}
		return jsonResult(map[string]any{"runId": res.RunID, "number": res.Number, "app": a.Name,
			"note": "na fila: acompanhe com list_runs ou run_logs"}), nil
	})

	s.AddTool(mcp.NewTool("rollback_app",
		mcp.WithDescription("Volta uma app do CI/CD para uma release anterior publicada com sucesso (mesma imagem ou commit). Sem run, usa a release anterior à que está no ar."),
		mcp.WithString("app", mcp.Required(), mcp.Description("id ou nome da app")),
		mcp.WithString("run", mcp.Description("id da execução da release de destino (list_runs); vazio = a anterior")),
		mcp.WithString("wait_seconds", mcp.Description("espera o fim por até N segundos (0–600)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		st, err := rd.snapshot()
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		a, err := findApp(ctx, st, req.GetString("app", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		target := strings.TrimSpace(req.GetString("run", ""))
		if target == "" {
			prev, err := st.PreviousRelease(a)
			if err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			target = prev.ID
		} else if r, ra, err := findRun(ctx, st, target); err != nil || ra.ID != a.ID {
			return mcp.NewToolResultError("release de destino não encontrada nesta app"), nil
		} else {
			target = r.ID
		}
		res, err := submitCICD(ctx, cicd.InboxRequest{Action: "rollback", OrgID: a.OrgID, AppID: a.ID, RunID: target})
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if wait := waitArg(req); wait > 0 {
			return jsonResult(followRun(ctx, rd, res.RunID, wait)), nil
		}
		return jsonResult(map[string]any{"runId": res.RunID, "number": res.Number, "app": a.Name, "rollbackOf": target}), nil
	})

	s.AddTool(mcp.NewTool("promote_app",
		mcp.WithDescription("Promove para uma app (produção, por exemplo) uma release publicada de outra app da mesma organização (staging): a mesma imagem, sem rebuild, com o pré-deploy e o healthcheck da app de destino. As duas apps precisam ser do mesmo tipo e do mesmo repositório. Confirme com o operador antes."),
		mcp.WithString("app", mcp.Required(), mcp.Description("app de destino (id ou nome)")),
		mcp.WithString("from", mcp.Required(), mcp.Description("app de origem (id ou nome)")),
		mcp.WithString("run", mcp.Description("execução da release de origem (list_runs); vazio = a release no ar na origem")),
		mcp.WithString("wait_seconds", mcp.Description("espera o fim por até N segundos (0–600)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		st, err := rd.snapshot()
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		a, err := findApp(ctx, st, req.GetString("app", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		from, err := findApp(ctx, st, req.GetString("from", ""))
		if err != nil {
			return mcp.NewToolResultError("origem: " + err.Error()), nil
		}
		source := strings.TrimSpace(req.GetString("run", ""))
		if source == "" {
			if from.Current == nil {
				return mcp.NewToolResultError(from.Name + " não tem release no ar"), nil
			}
			source = from.Current.RunID
		} else if r, ra, err := findRun(ctx, st, source); err != nil || ra.ID != from.ID {
			return mcp.NewToolResultError("release de origem não encontrada em " + from.Name), nil
		} else {
			source = r.ID
		}
		res, err := submitCICD(ctx, cicd.InboxRequest{Action: "promote", OrgID: a.OrgID, AppID: a.ID, RunID: source})
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if wait := waitArg(req); wait > 0 {
			return jsonResult(followRun(ctx, rd, res.RunID, wait)), nil
		}
		return jsonResult(map[string]any{"runId": res.RunID, "number": res.Number, "app": a.Name, "from": from.Name}), nil
	})

	s.AddTool(mcp.NewTool("apply_config",
		mcp.WithDescription("Aplica a configuração atual de uma app (variáveis, domínios, limites, acesso) sem rebuild: sobe um container novo da mesma imagem em produção e em cada preview, com healthcheck e volta automática se falhar. Use depois de mudar a configuração."),
		mcp.WithString("app", mcp.Required(), mcp.Description("id ou nome da app")),
		mcp.WithString("wait_seconds", mcp.Description("espera o fim (da produção) por até N segundos (0–600)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		st, err := rd.snapshot()
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		a, err := findApp(ctx, st, req.GetString("app", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		res, err := submitCICD(ctx, cicd.InboxRequest{Action: "apply", OrgID: a.OrgID, AppID: a.ID})
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if wait := waitArg(req); wait > 0 {
			return jsonResult(followRun(ctx, rd, res.RunID, wait)), nil
		}
		return jsonResult(map[string]any{"runId": res.RunID, "number": res.Number, "app": a.Name}), nil
	})

	s.AddTool(mcp.NewTool("cancel_run",
		mcp.WithDescription("Cancela uma execução do CI/CD na fila ou rodando. Se o deploy já tinha começado, a versão anterior continua no ar."),
		mcp.WithString("run", mcp.Required(), mcp.Description("id da execução (run_…)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		st, err := rd.snapshot()
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		run, a, err := findRun(ctx, st, req.GetString("run", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if run.Status.Done() {
			return mcp.NewToolResultError("essa execução já terminou: " + string(run.Status)), nil
		}
		res, err := submitCICD(ctx, cicd.InboxRequest{Action: "cancel", OrgID: a.OrgID, RunID: run.ID})
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return jsonResult(map[string]any{"ok": true, "runId": res.RunID, "number": res.Number}), nil
	})
}
