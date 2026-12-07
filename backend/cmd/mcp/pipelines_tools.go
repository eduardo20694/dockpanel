package main

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"dockerpilot/internal/apikey"
	"dockerpilot/internal/pipelines"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// mcpCaller is who calls a tool: the API key's owner, or the local operator.
func mcpCaller(ctx context.Context) (orgID, actor, role string) {
	if p, ok := apikey.FromContext(ctx); ok {
		actor = p.UserID
		if actor == "" {
			actor = p.Name
		}
		return p.OrgID, "mcp:" + actor, p.Role
	}
	return "", "mcp", ""
}

func registerPipelineTools(s *server.MCPServer, ci *pipelines.Service) {
	if ci == nil {
		return
	}
	text := func(v any) *mcp.CallToolResult {
		raw, _ := json.MarshalIndent(v, "", "  ")
		return mcp.NewToolResultText(string(raw))
	}
	fail := func(err error) (*mcp.CallToolResult, error) { return mcp.NewToolResultError(err.Error()), nil }

	pipelineOf := func(org, ref string) (pipelines.PipelineView, error) {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return pipelines.PipelineView{}, errors.New("informe pipeline (id ou nome; veja cicd_pipelines)")
		}
		list, err := ci.Pipelines(org)
		if err != nil {
			return pipelines.PipelineView{}, err
		}
		for _, p := range list {
			if p.ID == ref || strings.EqualFold(p.Name, ref) {
				return p, nil
			}
		}
		return pipelines.PipelineView{}, errors.New("pipeline não encontrada: " + ref)
	}
	repoOf := func(org, ref string) (pipelines.RepoView, error) {
		ref = strings.TrimSpace(ref)
		list, err := ci.Repos(org)
		if err != nil {
			return pipelines.RepoView{}, err
		}
		for _, r := range list {
			if r.ID == ref || strings.EqualFold(r.Name, ref) || (ref != "" && r.URL == ref) {
				return r, nil
			}
		}
		return pipelines.RepoView{}, errors.New("repositório não encontrado: " + ref + " (veja git_repos)")
	}

	s.AddTool(mcp.NewTool("cicd_overview",
		mcp.WithDescription("Resumo do CI/CD: execuções rodando, na fila e aguardando aprovação, taxa de sucesso e deploys das últimas 24 h, e as execuções recentes. Não muda nada."),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		org, _, _ := mcpCaller(ctx)
		return text(ci.Overview(org)), nil
	})

	s.AddTool(mcp.NewTool("cicd_pipelines",
		mcp.WithDescription("Lista as pipelines (repositório, branches, host, aprovação, rollback automático) com a última execução de cada. Não muda nada."),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		org, _, _ := mcpCaller(ctx)
		list, err := ci.Pipelines(org)
		if err != nil {
			return fail(err)
		}
		return text(list), nil
	})

	s.AddTool(mcp.NewTool("cicd_runs",
		mcp.WithDescription("Lista execuções, mais novas primeiro. Filtre por pipeline (id ou nome) e status (queued, running, waiting_approval, success, failed, cancelled, rolled_back ou active)."),
		mcp.WithString("pipeline"), mcp.WithString("status"), mcp.WithNumber("limit", mcp.Description("padrão 20")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		org, _, _ := mcpCaller(ctx)
		pid := ""
		if ref := req.GetString("pipeline", ""); ref != "" {
			p, err := pipelineOf(org, ref)
			if err != nil {
				return fail(err)
			}
			pid = p.ID
		}
		return text(ci.Runs(org, pid, req.GetString("status", ""), int(req.GetFloat("limit", 20)))), nil
	})

	s.AddTool(mcp.NewTool("cicd_run_status",
		mcp.WithDescription("Mostra uma execução (passos, commit, imagens, deploys, erro) e o fim do log. Use depois de cicd_run para acompanhar."),
		mcp.WithString("run_id", mcp.Required()),
		mcp.WithNumber("log_lines", mcp.Description("linhas finais do log (padrão 60, máx. 400)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		org, _, _ := mcpCaller(ctx)
		run, err := ci.Run(org, req.GetString("run_id", ""))
		if err != nil {
			return fail(err)
		}
		n := int(req.GetFloat("log_lines", 60))
		if n <= 0 || n > 400 {
			n = 60
		}
		var all strings.Builder
		var off int64
		for i := 0; i < 100; i++ {
			chunk, err := ci.Log(org, run.ID, off)
			if err != nil || chunk.Text == "" {
				break
			}
			all.WriteString(chunk.Text)
			off = chunk.Next
			if all.Len() > 4<<20 {
				break
			}
		}
		lines := strings.Split(strings.TrimRight(all.String(), "\n"), "\n")
		if len(lines) > n {
			lines = lines[len(lines)-n:]
		}
		return text(map[string]any{"run": run, "logTail": strings.Join(lines, "\n")}), nil
	})

	s.AddTool(mcp.NewTool("cicd_run",
		mcp.WithDescription("Coloca uma pipeline na fila: clona o commit, roda os passos (testes em container, docker build/push) e faz o deploy no Docker (compose) ou no Swarm (stack/service), com rollback automático se o deploy não ficar saudável. Sem ref usa a branch padrão. Espere o fim com cicd_wait."),
		mcp.WithString("pipeline", mcp.Required(), mcp.Description("id ou nome")),
		mcp.WithString("ref", mcp.Description("branch ou tag")),
		mcp.WithString("ref_type", mcp.Description("branch (padrão) ou tag")),
		mcp.WithString("commit", mcp.Description("commit exato (opcional)")),
		mcp.WithString("vars", mcp.Description("variáveis desta execução, viram ambiente dos passos e {{var.NOME}}: NOME=valor, NOME2=valor ou objeto JSON. Não use para segredos (ficam visíveis na execução); segredos vão no cofre.")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return fail(err)
		}
		org, actor, _ := mcpCaller(ctx)
		p, err := pipelineOf(org, req.GetString("pipeline", ""))
		if err != nil {
			return fail(err)
		}
		vars, err := toolVars(req)
		if err != nil {
			return fail(err)
		}
		run, _, err := ci.Enqueue(org, pipelines.Trigger{
			PipelineID: p.ID, Ref: req.GetString("ref", ""), RefType: req.GetString("ref_type", ""),
			Commit: req.GetString("commit", ""), Trigger: "mcp", Actor: actor, Vars: vars,
		})
		if err != nil {
			return fail(err)
		}
		return text(map[string]any{"run": run, "next": "cicd_wait run_id=" + run.ID}), nil
	})

	for _, act := range []struct{ name, desc string }{
		{"cicd_cancel", "Cancela uma execução na fila ou rodando; containers de passo são removidos."},
		{"cicd_approve", "Aprova o deploy de uma execução em waiting_approval. Quem iniciou a execução não pode aprová-la, salvo admin."},
		{"cicd_retry", "Roda de novo a mesma pipeline no mesmo commit."},
		{"cicd_redeploy", "Reimplanta o que uma execução de sucesso construiu (só os passos de deploy): é o jeito de voltar a qualquer versão anterior."},
	} {
		act := act
		s.AddTool(mcp.NewTool(act.name, mcp.WithDescription(act.desc), mcp.WithString("run_id", mcp.Required())),
			func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				if err := ensureWritable(); err != nil {
					return fail(err)
				}
				org, actor, role := mcpCaller(ctx)
				id := req.GetString("run_id", "")
				var run pipelines.Run
				var err error
				switch act.name {
				case "cicd_cancel":
					run, err = ci.Cancel(org, id, actor)
				case "cicd_approve":
					run, err = ci.Approve(org, id, actor, role)
				case "cicd_retry":
					run, err = ci.Retry(org, id, actor)
				case "cicd_redeploy":
					run, err = ci.Redeploy(org, id, actor)
				}
				if err != nil {
					return fail(err)
				}
				return text(run), nil
			})
	}

	s.AddTool(mcp.NewTool("cicd_previews",
		mcp.WithDescription("Lista os ambientes de preview de pull request: PR, pipeline, links, commit, status (active, failed, removed) e por que foi removido. Os ativos vêm primeiro."),
		mcp.WithString("status", mcp.Description("active, failed, removed ou vazio para todos")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		org, _, _ := mcpCaller(ctx)
		list, err := ci.Previews(org)
		if err != nil {
			return fail(err)
		}
		if st := req.GetString("status", ""); st != "" {
			out := list[:0]
			for _, p := range list {
				if p.Status == st {
					out = append(out, p)
				}
			}
			list = out
		}
		return text(list), nil
	})

	s.AddTool(mcp.NewTool("cicd_preview_remove",
		mcp.WithDescription("Derruba o ambiente de preview de um pull request: containers, volumes, a stack e as imagens construídas para ele. Acontece sozinho quando o PR fecha ou passa do prazo."),
		mcp.WithString("preview_id", mcp.Required(), mcp.Description("id (prv_…) de cicd_previews")),
		mcp.WithString("reason"),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return fail(err)
		}
		org, actor, _ := mcpCaller(ctx)
		reason := strings.TrimSpace(req.GetString("reason", ""))
		if reason == "" {
			reason = "removido via MCP"
		}
		p, err := ci.RemovePreview(ctx, org, req.GetString("preview_id", ""), actor, reason)
		if err != nil {
			return fail(err)
		}
		return text(p), nil
	})

	s.AddTool(mcp.NewTool("cicd_validate",
		mcp.WithDescription("Valida um .dockpilot.yml sem salvar nada e devolve os erros por passo. Sem yaml, devolve um exemplo comentado."),
		mcp.WithString("yaml"),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		raw := req.GetString("yaml", "")
		if strings.TrimSpace(raw) == "" {
			return mcp.NewToolResultText(pipelines.ExampleSpec), nil
		}
		sp, err := pipelines.ParseSpec([]byte(raw))
		if err != nil {
			return text(map[string]any{"valid": false, "errors": strings.Split(err.Error(), "; ")}), nil
		}
		return text(map[string]any{"valid": true, "spec": sp}), nil
	})

	s.AddTool(mcp.NewTool("cicd_suggest_pipeline",
		mcp.WithDescription("Lê um commit do repositório e escreve a pipeline pronta: testes para as linguagens encontradas (Node, Go, Python, Rust, Java, PHP, Ruby, .NET…, inclusive em monorepo), imagem quando há Dockerfile e deploy quando há docker-compose.yml (compose) ou docker-stack.yml (Swarm). Devolve o YAML, o que foi detectado e o que conferir. Não salva nada: passe o yaml para cicd_pipeline_save (spec_yaml)."),
		mcp.WithString("repo", mcp.Required(), mcp.Description("id, nome ou url (git_repos)")),
		mcp.WithString("ref", mcp.Description("branch, tag ou commit; vazio usa a branch padrão")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		org, _, _ := mcpCaller(ctx)
		r, err := repoOf(org, req.GetString("repo", ""))
		if err != nil {
			return fail(err)
		}
		out, err := ci.SuggestPipeline(ctx, org, r.ID, req.GetString("ref", ""))
		if err != nil {
			return fail(err)
		}
		return text(out), nil
	})

	s.AddTool(mcp.NewTool("cicd_pipeline_save",
		mcp.WithDescription("Cria ou edita uma pipeline. Os passos vêm do .dockpilot.yml do repositório; spec_yaml é o reserva do painel. branches separadas por vírgula; vazio mantém."),
		mcp.WithString("pipeline", mcp.Description("id ou nome para editar; vazio cria")),
		mcp.WithString("name"), mcp.WithString("repo", mcp.Description("id ou nome do repositório (git_repos)")),
		mcp.WithString("enabled", mcp.Description("true ou false: desligada não dispara por push, polling nem agendamento")),
		mcp.WithString("branches"), mcp.WithString("tags", mcp.Description("glob de tags, ex. v*")),
		mcp.WithString("host_id"), mcp.WithString("spec_yaml"),
		mcp.WithString("require_approval", mcp.Description("true ou false")),
		mcp.WithString("auto_rollback", mcp.Description("true ou false")),
		mcp.WithString("pull_requests", mcp.Description("true ou false")),
		mcp.WithNumber("poll_seconds", mcp.Description("0 desliga; mínimo 30")),
		mcp.WithString("previews", mcp.Description("true ou false: cada pull request ganha um ambiente próprio (compose ou stack), removido quando o PR fecha")),
		mcp.WithString("preview_base_url", mcp.Description("início dos links dos previews, ex. http://preview.exemplo.com; vazio usa o host")),
		mcp.WithNumber("preview_ttl_hours", mcp.Description("remove previews sem atividade depois de tantas horas (padrão 168)")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return fail(err)
		}
		org, actor, _ := mcpCaller(ctx)
		in := pipelines.PipelineInput{Name: req.GetString("name", "")}
		if ref := req.GetString("repo", ""); ref != "" {
			r, err := repoOf(org, ref)
			if err != nil {
				return fail(err)
			}
			in.RepoID = r.ID
		}
		if v := req.GetString("branches", ""); v != "" {
			list := strings.Split(v, ",")
			in.Branches = &list
		}
		str := func(key string) *string {
			if v, ok := req.GetArguments()[key].(string); ok {
				return &v
			}
			return nil
		}
		boolean := func(key string) *bool {
			if v, ok := req.GetArguments()[key].(string); ok && v != "" {
				b := v == "true" || v == "1" || v == "sim"
				return &b
			}
			return nil
		}
		in.Enabled = boolean("enabled")
		in.Tags, in.HostID, in.SpecYAML = str("tags"), str("host_id"), str("spec_yaml")
		in.RequireApproval, in.AutoRollback, in.PullRequests = boolean("require_approval"), boolean("auto_rollback"), boolean("pull_requests")
		if _, ok := req.GetArguments()["poll_seconds"]; ok {
			n := int(req.GetFloat("poll_seconds", 0))
			in.PollSeconds = &n
		}
		in.Previews, in.PreviewBaseURL = boolean("previews"), str("preview_base_url")
		if _, ok := req.GetArguments()["preview_ttl_hours"]; ok {
			n := int(req.GetFloat("preview_ttl_hours", 0))
			in.PreviewTTLHours = &n
		}
		if ref := req.GetString("pipeline", ""); ref != "" {
			p, err := pipelineOf(org, ref)
			if err != nil {
				return fail(err)
			}
			out, err := ci.UpdatePipeline(org, p.ID, in)
			if err != nil {
				return fail(err)
			}
			return text(out), nil
		}
		out, err := ci.CreatePipeline(org, actor, in)
		if err != nil {
			return fail(err)
		}
		return text(out), nil
	})

	registerPipelineDevOpsTools(s, ci, pipelineOf)

	s.AddTool(mcp.NewTool("git_repos",
		mcp.WithDescription("Lista os repositórios git cadastrados (url, provedor, branch padrão, se há credencial, caminho do webhook). Credenciais nunca são devolvidas."),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		org, _, _ := mcpCaller(ctx)
		list, err := ci.Repos(org)
		if err != nil {
			return fail(err)
		}
		return text(list), nil
	})

	s.AddTool(mcp.NewTool("git_repo_add",
		mcp.WithDescription("Cadastra um repositório git (https, ssh ou git@host:org/repo). credential é um token (HTTPS) ou chave SSH privada (deploy key); fica cifrada com DOCKERPILOT_SECRETS_KEY. Devolve o segredo do webhook uma única vez."),
		mcp.WithString("url", mcp.Required()), mcp.WithString("name"), mcp.WithString("default_branch"),
		mcp.WithString("credential"), mcp.WithString("username", mcp.Description("usuário para o token; padrão x-access-token (GitHub) ou oauth2 (GitLab)")),
		mcp.WithString("provider", mcp.Description("github, gitlab, gitea ou generic; vazio detecta")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return fail(err)
		}
		org, actor, _ := mcpCaller(ctx)
		in := pipelines.RepoInput{
			URL: req.GetString("url", ""), Name: req.GetString("name", ""), DefaultBranch: req.GetString("default_branch", ""),
			Username: req.GetString("username", ""), Provider: req.GetString("provider", ""),
		}
		if c := req.GetString("credential", ""); c != "" {
			in.Credential = &c
		}
		repo, secret, err := ci.CreateRepo(org, actor, in)
		if err != nil {
			return fail(err)
		}
		return text(map[string]any{"repo": repo, "webhookSecret": secret, "aviso": "guarde o segredo do webhook: ele não é mostrado de novo"}), nil
	})

	s.AddTool(mcp.NewTool("git_refs",
		mcp.WithDescription("Branches e tags de um repositório, com o commit de cada."),
		mcp.WithString("repo", mcp.Required(), mcp.Description("id, nome ou url")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		org, _, _ := mcpCaller(ctx)
		r, err := repoOf(org, req.GetString("repo", ""))
		if err != nil {
			return fail(err)
		}
		refs, err := ci.Refs(ctx, org, r.ID)
		if err != nil {
			return fail(err)
		}
		return text(refs), nil
	})

	s.AddTool(mcp.NewTool("git_commits",
		mcp.WithDescription("Commits de uma branch, tag ou commit, mais novos primeiro (autor, data, assunto)."),
		mcp.WithString("repo", mcp.Required()), mcp.WithString("ref", mcp.Description("vazio usa a branch padrão")),
		mcp.WithNumber("limit", mcp.Description("padrão 20, máx. 200")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		org, _, _ := mcpCaller(ctx)
		r, err := repoOf(org, req.GetString("repo", ""))
		if err != nil {
			return fail(err)
		}
		list, err := ci.Commits(ctx, org, r.ID, req.GetString("ref", ""), int(req.GetFloat("limit", 20)), 0)
		if err != nil {
			return fail(err)
		}
		return text(list), nil
	})

	s.AddTool(mcp.NewTool("git_tree",
		mcp.WithDescription("Lista uma pasta do repositório em uma ref."),
		mcp.WithString("repo", mcp.Required()), mcp.WithString("ref"), mcp.WithString("path", mcp.Description("vazio é a raiz")),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		org, _, _ := mcpCaller(ctx)
		r, err := repoOf(org, req.GetString("repo", ""))
		if err != nil {
			return fail(err)
		}
		list, sha, err := ci.Tree(ctx, org, r.ID, req.GetString("ref", ""), req.GetString("path", ""))
		if err != nil {
			return fail(err)
		}
		return text(map[string]any{"commit": sha, "entries": list}), nil
	})

	s.AddTool(mcp.NewTool("git_file",
		mcp.WithDescription("Lê um arquivo do repositório em uma ref (até 512 KB), por exemplo o .dockpilot.yml ou o docker-compose.yml."),
		mcp.WithString("repo", mcp.Required()), mcp.WithString("path", mcp.Required()), mcp.WithString("ref"),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		org, _, _ := mcpCaller(ctx)
		r, err := repoOf(org, req.GetString("repo", ""))
		if err != nil {
			return fail(err)
		}
		body, truncated, sha, err := ci.File(ctx, org, r.ID, req.GetString("ref", ""), req.GetString("path", ""))
		if err != nil {
			return fail(err)
		}
		head := "commit " + sha
		if truncated {
			head += " (cortado em 512 KB)"
		}
		return mcp.NewToolResultText(head + "\n\n" + string(body)), nil
	})

	s.AddTool(mcp.NewTool("git_compare",
		mcp.WithDescription("O que mudou entre duas refs: commits e arquivos alterados (diff --stat). Útil antes de aprovar um deploy."),
		mcp.WithString("repo", mcp.Required()), mcp.WithString("base", mcp.Required()), mcp.WithString("head", mcp.Required()),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		org, _, _ := mcpCaller(ctx)
		r, err := repoOf(org, req.GetString("repo", ""))
		if err != nil {
			return fail(err)
		}
		commits, stat, err := ci.Compare(ctx, org, r.ID, req.GetString("base", ""), req.GetString("head", ""))
		if err != nil {
			return fail(err)
		}
		return text(map[string]any{"commits": commits, "stat": stat, "total": strconv.Itoa(len(commits))}), nil
	})
}
