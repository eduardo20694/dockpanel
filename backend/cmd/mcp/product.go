package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"dockerpilot/internal/audit"
	"dockerpilot/internal/cost"
	"dockerpilot/internal/delivery"
	"dockerpilot/internal/deploy"
	"dockerpilot/internal/discover"
	"dockerpilot/internal/dockerclient"
	"dockerpilot/internal/envx"
	"dockerpilot/internal/kube"
	"dockerpilot/internal/org"
	"dockerpilot/internal/proxy"
	"dockerpilot/internal/rbac"
	"dockerpilot/internal/resolved"
	"dockerpilot/internal/triage"

	dockerContainer "github.com/docker/docker/api/types/container"
	"github.com/docker/docker/client"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func registerProductTools(s *server.MCPServer, pool *dockerclient.Pool, orgs *org.Store, aud *audit.Log, resolvedStore *resolved.Store, clusters *kube.Set, deliv *delivery.Settings) {
	registerWhatBroke(s, pool)
	registerResolveProblem(s, resolvedStore)
	registerListEnvironments(s, pool, clusters)
	registerUsersAndTeams(s, orgs)
	registerStackWrite(s)
	registerProxies(s, pool)
	registerAuditTool(s, aud)
	registerCostTool(s, pool)
	registerGuidance(s, deliv)
}

func registerGuidance(s *server.MCPServer, deliv *delivery.Settings) {
	tool := mcp.NewTool("dockpilot_guidance",
		mcp.WithDescription("Leia isto quando não souber qual ferramenta Dockpilot usar. Não altera nada. Explica a ordem segura: ambientes, diagnóstico, ship/rollback, segurança, logs, custo. Diferente do Portainer MCP, esta chamada não bloqueia as outras ferramentas."),
	)
	s.AddTool(tool, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		// Read on each call: an admin can switch the CI/CD while the agent is connected.
		return mcp.NewToolResultText(guidanceText(deliv.Current().Mode)), nil
	})
}

// guidanceText numbers the steps; the CI/CD ones follow the delivery mode.
func guidanceText(mode delivery.Mode) string {
	items := []string{`gitops_*, secrets_*, image_updates, list_templates, create_guest_access e render_report cobrem repo, cofre, imagem, acesso temporário e relatório. container_exec grava o comando. Chave com escopo precisa de host_id e stack.`}
	if mode.Has(delivery.Apps) {
		items = append(items, `Apps (CI/CD do push ao ar, o caminho mais curto): list_apps e app_status mostram cada app (repo → build → deploy) e a release no ar; list_runs e run_logs explicam um deploy que falhou; deploy_app, rollback_app, promote_app, apply_config e cancel_run pedem a ação ao painel, que precisa estar rodando com o mesmo DATA_DIR. Rollback sem run volta para a release anterior. promote_app publica na app de destino a mesma imagem de uma release da origem (staging → produção); apply_config sobe a mesma versão com a configuração nova, depois de mudar variáveis ou domínios.`)
	}
	if mode.Has(delivery.Pipelines) {
		items = append(items, `Pipelines (CI/CD com YAML de passos, para quem quer controle fino): git_repos / git_refs / git_commits / git_file / git_compare para ler o código; cicd_pipelines e cicd_run para testar, construir a imagem e fazer o deploy (compose no Docker, stack ou service no Swarm) com rollback automático; cicd_run_status para acompanhar; cicd_approve, cicd_cancel, cicd_retry e cicd_redeploy (voltar a uma versão). cicd_validate checa um .dockpilot.yml; cicd_suggest_pipeline escreve a pipeline a partir do que há no repositório. Com previews ligado, cada pull request ganha um ambiente próprio: cicd_previews lista os links e cicd_preview_remove derruba um.
   Para DevOps: cicd_wait espera o fim (e já diagnostica se falhar); cicd_diagnose explica uma falha (passo, linhas de erro, causa, flaky, commits desde o último verde); cicd_logs lê o log por passo com grep; cicd_environments mostra o que está no ar em cada alvo e cicd_rollback volta para a versão boa anterior; cicd_metrics dá as 4 métricas DORA, passos lentos e testes flaky; cicd_schedules / cicd_schedule_save / cicd_schedule_delete agendam pipelines por cron; cicd_run aceita vars.`)
	}
	var b strings.Builder
	b.WriteString(strings.TrimSpace(`
Dockpilot fala com o Docker Engine (socket ou ssh://), sem exigir Portainer.
Ordem sugerida:
1. list_environments — escolha host_id. Não invente o id.
2. what_broke — depois de um deploy, antes de reiniciar no escuro.
3. diagnose_container / scan_problems / security_audit / scan_image (Trivy) / compose_drift.
4. search_logs — Log Center, não só o tail ao vivo.
5. Escritas (container_action, create_stack, update_stack, rollback_stack, swarm_stack_deploy, swarm_stack_rollback, docker_proxy POST) respeitam DOCKERPILOT_READONLY e devem ser confirmadas pelo operador.
6. Ambientes suportados: Docker standalone, Docker Swarm e Kubernetes (k8s_* e kubernetes_proxy, que só funciona com DOCKERPILOT_K8S_API; sem isso, diga em vez de improvisar kubectl). Num Swarm, swarm_cluster mostra todos os nodes; cada node com o agente do Dockpilot vira um ambiente (host_id node-<hostname>) para containers, logs e métricas daquele node. Para editar uma stack do Swarm (inclusive vinda do Portainer ou do CLI): swarm_stack_compose, mude o YAML, swarm_stack_deploy; se um node do placement estiver errado, a chamada diz qual em vez de deixar as tarefas pendentes. swarm_stack_revisions / swarm_stack_rollback voltam versões.
7. list_audit mostra quem mudou o quê. create_user / create_team exigem papel de admin na API; aqui o processo MCP usa o diretório local.`))
	for i, it := range items {
		fmt.Fprintf(&b, "\n%d. %s", 8+i, it)
	}
	return b.String()
}

func registerWhatBroke(s *server.MCPServer, pool *dockerclient.Pool) {
	tool := mcp.NewTool("what_broke",
		mcp.WithDescription("Responde 'o que quebrou' neste host: último ship (last-ship.json), restarts, OOM, problemas e incidentes do Log Center, e sugere rollback, restart ou nada a fazer. Use depois de um deploy. Não reinicia nem faz rollback — só recomenda. Para aplicar, use rollback_stack ou container_action."),
		mcp.WithString("host_id", mcp.Description("id do ambiente (list_environments). Vazio usa o host padrão.")),
	)
	s.AddTool(tool, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		host := req.GetString("host_id", "")
		if host == "" {
			host = pool.DefaultID()
		}
		ship, _ := triage.LoadShipFromHost(envx.DataDir(), host)
		sig := triage.Signals{Now: time.Now()}
		if eng, _, err := diagnosticsFor(pool, host); err == nil {
			if problems, err := eng.ScanProblems(ctx); err == nil {
				for _, p := range problems {
					sig.Problems = append(sig.Problems, triage.ProblemBrief{
						ContainerID: p.ContainerID, Name: p.Name, Reason: p.Reason, Severity: string(p.Severity),
					})
					if string(p.Severity) == "critical" {
						sig.CriticalCount++
					} else {
						sig.WarningCount++
					}
					if p.OOMKilled {
						sig.OOMKilled = true
					}
					if p.RestartCount > sig.RestartCount {
						sig.RestartCount = p.RestartCount
					}
				}
			} else {
				sig.DockerNote = err.Error()
			}
		} else {
			sig.DockerNote = err.Error()
		}
		rep := triage.Build(ship, sig)
		raw, _ := json.MarshalIndent(rep, "", "  ")
		return mcp.NewToolResultText(string(raw)), nil
	})
}

func registerResolveProblem(s *server.MCPServer, st *resolved.Store) {
	tool := mcp.NewTool("resolve_problem",
		mcp.WithDescription("Marca um problema como resolvido em resolved_problems.json para ele sair da varredura até a razão mudar. Não conserta o container. Exige container_id e reason iguais aos de scan_problems. Bloqueado em modo somente leitura."),
		mcp.WithString("container_id", mcp.Required(), mcp.Description("id do container")),
		mcp.WithString("reason", mcp.Required(), mcp.Description("razão exata devolvida por scan_problems")),
		mcp.WithString("name", mcp.Description("nome do container, só para o registro")),
		mcp.WithString("host_id", mcp.Description("ambiente")),
	)
	s.AddTool(tool, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if st == nil {
			return mcp.NewToolResultError("store de problemas resolvidos indisponível"), nil
		}
		id, err := req.RequireString("container_id")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		reason, err := req.RequireString("reason")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		host := req.GetString("host_id", "default")
		if err := st.Mark(resolved.Item{HostID: host, ContainerID: id, Name: req.GetString("name", ""), Reason: reason, By: "mcp"}); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText("marcado como resolvido"), nil
	})
}

func registerListEnvironments(s *server.MCPServer, pool *dockerclient.Pool, clusters *kube.Set) {
	tool := mcp.NewTool("list_environments",
		mcp.WithDescription("Lista os ambientes e o tipo detectado (docker, podman, swarm manager/worker ou kubernetes), o status e o motivo. A gestão do Swarm só existe quando role é manager. Passe o id como host_id. Somente leitura."),
	)
	s.AddTool(tool, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		raw, _ := json.MarshalIndent(describeEnvironments(ctx, pool, clusters), "", "  ")
		return mcp.NewToolResultText(string(raw)), nil
	})
}

func describeEnvironments(ctx context.Context, pool *dockerclient.Pool, clusters *kube.Set) []map[string]any {
	var out []map[string]any
	if pool != nil {
		for _, h := range pool.List() {
			kind := strings.ToLower(strings.TrimSpace(h.Kind))
			if kind == "kubernetes" || kind == "k8s" || h.Kubeconfig != "" {
				continue
			}
			var cli *client.Client
			if dc, err := pool.Get(h.ID); err == nil && dc != nil {
				cli = dc.CLI
			}
			view := discover.Classify(h.Kind, discover.ProbeEngine(ctx, cli, h.DockerHost))
			out = append(out, map[string]any{
				"id": h.ID, "label": h.Label, "dockerHost": h.DockerHost,
				"kind": view.Kind, "detectedKind": view.DetectedKind, "role": view.Role,
				"status": view.Status, "detail": view.Detail, "capabilities": view.Capabilities, "manual": view.Manual,
			})
		}
	}
	if clusters != nil {
		for _, c := range clusters.List() {
			out = append(out, map[string]any{
				"id": c.ID, "label": c.Label, "kind": "kubernetes", "detectedKind": "kubernetes",
				"status": c.Status, "detail": c.Detail, "capabilities": []string{"workloads", "pods", "services", "eventos"},
			})
		}
	}
	if out == nil {
		out = []map[string]any{}
	}
	return out
}

func registerUsersAndTeams(s *server.MCPServer, orgs *org.Store) {
	listUsers := mcp.NewTool("list_users",
		mcp.WithDescription("Lista usuários do diretório Dockpilot (organização, papel: admin, operator, auditor, viewer). Não inclui hash de senha. O admin de ambiente (DOCKERPILOT_ADMIN_EMAIL) vive fora deste arquivo. Somente leitura."),
	)
	s.AddTool(listUsers, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if orgs == nil {
			return mcp.NewToolResultError("diretório indisponível"), nil
		}
		raw, _ := json.MarshalIndent(orgs.Users(orgScope(ctx)), "", "  ")
		return mcp.NewToolResultText(string(raw)), nil
	})

	createUser := mcp.NewTool("create_user",
		mcp.WithDescription("Cria um usuário na organização (RBAC). Papéis: admin, operator, auditor, viewer. Senha mínima de 8 caracteres. Não altera o admin definido por variável de ambiente. Bloqueado em modo somente leitura. Não use para o break-glass admin."),
		mcp.WithString("email", mcp.Required(), mcp.Description("email único")),
		mcp.WithString("password", mcp.Required(), mcp.Description("senha com pelo menos 8 caracteres")),
		mcp.WithString("name", mcp.Description("nome de exibição")),
		mcp.WithString("role", mcp.Required(), mcp.Description("admin, operator, auditor ou viewer")),
		mcp.WithString("org_id", mcp.Description("organização; padrão default")),
	)
	s.AddTool(createUser, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if orgs == nil {
			return mcp.NewToolResultError("diretório indisponível"), nil
		}
		email, err := req.RequireString("email")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		pass, err := req.RequireString("password")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		role, err := req.RequireString("role")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		orgID, err := targetOrg(ctx, req.GetString("org_id", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if !rbac.CanGrant(principalRole(ctx), role) {
			return mcp.NewToolResultError("o usuário não pode ter papel acima do da sua chave"), nil
		}
		u, err := orgs.CreateUser(email, req.GetString("name", ""), pass, role, orgID)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		raw, _ := json.MarshalIndent(u, "", "  ")
		return mcp.NewToolResultText(string(raw)), nil
	})

	listTeams := mcp.NewTool("list_teams",
		mcp.WithDescription("Lista times e membros da organização. Somente leitura. Use antes de add_team_member para não duplicar time."),
	)
	s.AddTool(listTeams, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if orgs == nil {
			return mcp.NewToolResultError("diretório indisponível"), nil
		}
		teams := orgs.Teams(orgScope(ctx))
		var members []org.Membership
		for _, t := range teams {
			members = append(members, orgs.Memberships(t.ID)...)
		}
		if members == nil {
			members = []org.Membership{}
		}
		payload := map[string]any{"teams": teams, "memberships": members}
		raw, _ := json.MarshalIndent(payload, "", "  ")
		return mcp.NewToolResultText(string(raw)), nil
	})

	createTeam := mcp.NewTool("create_team",
		mcp.WithDescription("Cria um time dentro da organização. Não concede acesso ao Docker por si só: o papel da conta é o que a API aplica. Bloqueado em modo somente leitura."),
		mcp.WithString("name", mcp.Required(), mcp.Description("nome do time")),
		mcp.WithString("org_id", mcp.Description("organização; padrão default")),
	)
	s.AddTool(createTeam, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if orgs == nil {
			return mcp.NewToolResultError("diretório indisponível"), nil
		}
		name, err := req.RequireString("name")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		orgID, err := targetOrg(ctx, req.GetString("org_id", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		t, err := orgs.CreateTeam(orgID, name)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		raw, _ := json.MarshalIndent(t, "", "  ")
		return mcp.NewToolResultText(string(raw)), nil
	})

	addMember := mcp.NewTool("add_team_member",
		mcp.WithDescription("Associa um usuário existente a um time. user_id vem de list_users (não use o email). role é o papel dentro do time. Bloqueado em modo somente leitura."),
		mcp.WithString("team_id", mcp.Required(), mcp.Description("id do time")),
		mcp.WithString("user_id", mcp.Required(), mcp.Description("id do usuário")),
		mcp.WithString("role", mcp.Description("admin, operator, auditor ou viewer")),
	)
	s.AddTool(addMember, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if orgs == nil {
			return mcp.NewToolResultError("diretório indisponível"), nil
		}
		teamID, err := req.RequireString("team_id")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		userID, err := req.RequireString("user_id")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if scope := orgScope(ctx); scope != "" {
			team, okTeam := orgs.Team(teamID)
			user, okUser := orgs.User(userID)
			if !okTeam || !okUser || team.OrgID != scope || user.OrgID != scope {
				return mcp.NewToolResultError("time ou usuário não encontrado nesta organização"), nil
			}
		}
		m, err := orgs.AddMember(teamID, userID, req.GetString("role", "operator"))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		raw, _ := json.MarshalIndent(m, "", "  ")
		return mcp.NewToolResultText(string(raw)), nil
	})
}

func registerStackWrite(s *server.MCPServer) {
	create := mcp.NewTool("create_stack",
		mcp.WithDescription("Cria uma stack: grava o compose no project_path, guarda uma revisão para rollback e registra o ship. Não executa docker compose a menos que apply=true. Confirme o YAML com o operador antes de apply. Bloqueado em modo somente leitura."),
		mcp.WithString("project", mcp.Required(), mcp.Description("nome do projeto")),
		mcp.WithString("compose", mcp.Required(), mcp.Description("conteúdo do docker-compose.yml")),
		mcp.WithString("project_path", mcp.Description("pasta destino; padrão DOCKERPILOT_COMPOSE_PATH")),
		mcp.WithString("apply", mcp.Description("true para rodar compose up depois de gravar")),
	)
	s.AddTool(create, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return stackWrite(ctx, req, "create")
	})
	update := mcp.NewTool("update_stack",
		mcp.WithDescription("Atualiza o compose de uma stack existente e guarda a revisão anterior implicitamente (uma nova revisão é salva antes de qualquer up). Use list de revisões via a API /api/stacks/revisions se precisar escolher um ponto. apply=true sobe a stack. Bloqueado em modo somente leitura."),
		mcp.WithString("project", mcp.Required(), mcp.Description("nome do projeto")),
		mcp.WithString("compose", mcp.Required(), mcp.Description("compose completo novo")),
		mcp.WithString("project_path", mcp.Description("pasta do projeto")),
		mcp.WithString("apply", mcp.Description("true para compose up")),
	)
	s.AddTool(update, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return stackWrite(ctx, req, "update")
	})
	rollback := mcp.NewTool("rollback_stack",
		mcp.WithDescription("Restaura uma revisão de stack já salva (id de create_stack/update_stack ou do deploy) e registra o ship como rollback. apply=true executa compose up. Não apaga volumes. Bloqueado em modo somente leitura. Prefira what_broke antes, para confirmar que o rollback é a sugestão."),
		mcp.WithString("revision_id", mcp.Required(), mcp.Description("id da revisão")),
		mcp.WithString("project_path", mcp.Description("pasta onde reescrever o compose; padrão: a pasta gravada na revisão")),
		mcp.WithString("apply", mcp.Description("true para subir depois de restaurar o arquivo")),
	)
	s.AddTool(rollback, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		id, err := req.RequireString("revision_id")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		rev, err := deploy.LoadRevision(envx.DataDir(), id)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if rev.Kind != "" {
			return mcp.NewToolResultError("essa versão é de uma stack do Swarm: use swarm_stack_rollback"), nil
		}
		path := req.GetString("project_path", rev.Path)
		if path == "" {
			path = deploy.DefaultComposePath()
		}
		if path, err = deploy.CheckProjectPath(path); err != nil || path == "" {
			return mcp.NewToolResultError(deploy.ErrPathOutsideRoots.Error()), nil
		}
		written, err := deploy.WriteComposeFile(path, rev.Compose)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		_ = triage.SaveShip(envx.DataDir(), triage.ShipRecord{
			Tag: rev.Tag, Project: rev.Project, HostID: "default", Action: "rollback", Actor: actorOf(ctx),
		})
		msg := fmt.Sprintf("compose restaurado em %s (revisão %s, tag %s)", written, rev.ID, rev.Tag)
		if req.GetString("apply", "") == "true" {
			res, err := deploy.RunCompose(ctx, deploy.ComposeRequest{ProjectPath: path, Action: "up", Detach: true})
			if err != nil {
				return mcp.NewToolResultError(msg + " mas o up falhou: " + err.Error()), nil
			}
			msg += "\n" + res.Output
		}
		return mcp.NewToolResultText(msg), nil
	})
}

func stackWrite(ctx context.Context, req mcp.CallToolRequest, action string) (*mcp.CallToolResult, error) {
	if err := ensureWritable(); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	project, err := req.RequireString("project")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	compose, err := req.RequireString("compose")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := deploy.ValidName(project); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	path, err := deploy.CheckProjectPath(req.GetString("project_path", deploy.DefaultComposePath()))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	rev, err := deploy.SaveRevision(envx.DataDir(), deploy.Revision{
		Project: project, Path: path, Compose: compose, Actor: actorOf(ctx), Action: action,
	})
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	written := ""
	if path != "" {
		written, err = deploy.WriteComposeFile(path, compose)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
	}
	_, tag := deploy.FirstImageTag(compose)
	prev, _ := triage.LoadShipFromHost(envx.DataDir(), "default")
	_ = triage.SaveShip(envx.DataDir(), triage.ShipRecord{
		Tag: tag, PreviousTag: prev.Tag, Project: project, HostID: "default", Action: action, Actor: actorOf(ctx),
	})
	msg := fmt.Sprintf("revisão %s gravada (%s), arquivo %s, tag %s", rev.ID, action, written, tag)
	if req.GetString("apply", "") == "true" {
		res, err := deploy.RunCompose(ctx, deploy.ComposeRequest{ProjectPath: path, Action: "up", Build: true, Detach: true})
		if err != nil {
			return mcp.NewToolResultError(msg + " mas o up falhou: " + err.Error()), nil
		}
		msg += "\n" + res.Output
	}
	return mcp.NewToolResultText(msg), nil
}

func registerProxies(s *server.MCPServer, pool *dockerclient.Pool) {
	dockerTool := mcp.NewTool("docker_proxy",
		mcp.WithDescription("Proxy cru da Engine API no ambiente Dockpilot (não passa por Portainer). path começa com / e não pode conter .., ? ou #. Em DOCKERPILOT_READONLY só GET e HEAD. Prefira as ferramentas nomeadas (list_containers, container_logs) quando existirem — use o proxy para rotas sem ferramenta, como /info ou /containers/{id}/json. Não envie segredos no body."),
		mcp.WithString("method", mcp.Required(), mcp.Description("GET, HEAD, POST, PUT, PATCH ou DELETE")),
		mcp.WithString("path", mcp.Required(), mcp.Description("caminho da Engine API, ex: /containers/json")),
		mcp.WithString("body", mcp.Description("JSON cru, só em escritas")),
		mcp.WithString("host_id", mcp.Description("ambiente")),
	)
	s.AddTool(dockerTool, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		method, err := req.RequireString("method")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		path, err := req.RequireString("path")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if err := proxy.ValidatePath(path); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if err := proxy.ValidateMethod(method, envx.ReadOnly()); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		dc, err := hostClient(pool, req.GetString("host_id", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		status, raw, err := proxy.DoDocker(ctx, dc.CLI, method, path, []byte(req.GetString("body", "")), envx.ReadOnly())
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		text := string(raw)
		if len(text) > 8000 {
			text = text[:8000] + "\n…(truncado)"
		}
		return mcp.NewToolResultText(fmt.Sprintf("status %d\n%s", status, text)), nil
	})

	k8s := mcp.NewTool("kubernetes_proxy",
		mcp.WithDescription("Proxy da API Kubernetes quando DOCKERPILOT_K8S_API (e opcionalmente DOCKERPILOT_K8S_TOKEN) estão definidos. Sem isso, recuse a operação e explique que o cluster não está configurado — não invente um kubeconfig. path começa com /, sem .. nem query string. Somente GET/HEAD em modo somente leitura."),
		mcp.WithString("method", mcp.Required(), mcp.Description("GET, HEAD, POST, PUT, PATCH ou DELETE")),
		mcp.WithString("path", mcp.Required(), mcp.Description("caminho, ex: /api/v1/namespaces")),
		mcp.WithString("body", mcp.Description("JSON cru")),
	)
	s.AddTool(k8s, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		method, err := req.RequireString("method")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		path, err := req.RequireString("path")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		status, raw, err := proxy.DoKubernetes(ctx, method, path, []byte(req.GetString("body", "")), envx.ReadOnly())
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		text := string(raw)
		if len(text) > 8000 {
			text = text[:8000] + "\n…(truncado)"
		}
		return mcp.NewToolResultText(fmt.Sprintf("status %d\n%s", status, text)), nil
	})
}

func registerAuditTool(s *server.MCPServer, aud *audit.Log) {
	tool := mcp.NewTool("list_audit",
		mcp.WithDescription("Lista as ações de escrita recentes do painel (quem, rota, status HTTP). Não inclui corpos de request. Use para investigar quem fez um deploy ou um restart. Somente leitura."),
	)
	s.AddTool(tool, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if aud == nil {
			return mcp.NewToolResultText("[]"), nil
		}
		all, err := aud.List(500)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		// A key sees its own organization only; stdio sees everything.
		org := orgScope(ctx)
		events := make([]audit.Event, 0, 50)
		for _, ev := range all {
			evOrg := ev.OrgID
			if evOrg == "" {
				evOrg = "default"
			}
			if org == "" || evOrg == org {
				events = append(events, ev)
			}
		}
		if len(events) > 50 {
			events = events[len(events)-50:]
		}
		raw, _ := json.MarshalIndent(events, "", "  ")
		return mcp.NewToolResultText(string(raw)), nil
	})
}

func registerCostTool(s *server.MCPServer, pool *dockerclient.Pool) {
	tool := mcp.NewTool("cost_insights",
		mcp.WithDescription("Estima USD/dia a partir de reservas de CPU e memória e das taxas DOCKERPILOT_CPU_USD_HOUR e DOCKERPILOT_MEM_GB_USD_HOUR. É uma estimativa para conversa com a organização, não uma fatura de cloud. Somente leitura. Sem reservas configuradas o valor daquele container é zero."),
		mcp.WithString("host_id", mcp.Description("ambiente")),
	)
	s.AddTool(tool, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var rows []cost.Reservation
		if dc, err := hostClient(pool, hostIDFrom(req, pool)); err == nil {
			list, err := dc.CLI.ContainerList(ctx, dockerContainer.ListOptions{All: true})
			if err == nil {
				for _, c := range list {
					info, err := dc.CLI.ContainerInspect(ctx, c.ID)
					if err != nil || info.HostConfig == nil {
						continue
					}
					name := shortID(c.ID)
					if len(c.Names) > 0 {
						name = strings.TrimPrefix(c.Names[0], "/")
					}
					rows = append(rows, cost.Reservation{Name: name, NanoCPUs: info.HostConfig.NanoCPUs, MemoryBytes: info.HostConfig.Memory})
				}
			}
		}
		sum := cost.FromReservations(rows, cost.RatesFromEnv())
		raw, _ := json.MarshalIndent(sum, "", "  ")
		return mcp.NewToolResultText(string(raw)), nil
	})
}
