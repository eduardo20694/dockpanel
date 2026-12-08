package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"dockerpilot/internal/agent"
	"dockerpilot/internal/discover"
	"dockerpilot/internal/dockerclient"
	"dockerpilot/internal/envx"
	"dockerpilot/internal/kube"
	"dockerpilot/internal/rbac"
	"dockerpilot/internal/swarm"
	"dockerpilot/internal/swarmstack"

	"github.com/docker/docker/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func registerOrchestratorTools(s *server.MCPServer, pool *dockerclient.Pool, clusters *kube.Set) {
	text := func(v any) *mcp.CallToolResult {
		raw, _ := json.MarshalIndent(v, "", "  ")
		return mcp.NewToolResultText(string(raw))
	}
	// engineOf resolves host_id to the manager's client and, for the docker
	// CLI, its DOCKER_HOST (an ssh:// host is not the local daemon).
	engineOf := func(ctx context.Context, req mcp.CallToolRequest) (*client.Client, string, error) {
		id := req.GetString("host_id", "")
		dc, err := hostClient(pool, id)
		if err != nil {
			return nil, "", err
		}
		dockerHost := ""
		kind := "auto"
		if pool != nil {
			for _, h := range pool.List() {
				if h.ID == id || (id == "" && h.ID == pool.DefaultID()) {
					dockerHost = h.DockerHost
					kind = h.Kind
				}
			}
		}
		view := discover.Classify(kind, discover.ProbeEngine(ctx, dc.CLI, dockerHost))
		if !view.ManageSwarm() {
			msg := view.Detail
			if msg == "" {
				msg = "a gestão do Swarm só está disponível num manager"
			}
			return nil, "", fmt.Errorf("%s", msg)
		}
		return dc.CLI, dockerHost, nil
	}
	cliOf := func(ctx context.Context, req mcp.CallToolRequest) (*client.Client, error) {
		cli, _, err := engineOf(ctx, req)
		return cli, err
	}
	stackTarget := func(ctx context.Context, req mcp.CallToolRequest) (swarmstack.Target, error) {
		cli, dockerHost, err := engineOf(ctx, req)
		return swarmstack.Target{CLI: cli, DockerHost: dockerHost, DataDir: envx.DataDir()}, err
	}
	stackResult := func(res swarmstack.Result, err error) *mcp.CallToolResult {
		var pe *swarmstack.PlacementError
		if errors.As(err, &pe) {
			return mcp.NewToolResultError(pe.Error() + ". Confira deploy.placement (swarm_cluster lista os nodes) ou repita com force=true se for de propósito.")
		}
		if err != nil {
			return mcp.NewToolResultError(err.Error())
		}
		return text(map[string]any{"output": res.Output, "revision_id": res.Revision.ID, "at": res.Revision.At})
	}
	clusterOf := func(req mcp.CallToolRequest) (*kube.Cluster, error) {
		if clusters == nil {
			return nil, errNoCluster
		}
		return clusters.Get(req.GetString("host_id", ""))
	}

	add := func(name, desc string, fn server.ToolHandlerFunc, opts ...mcp.ToolOption) {
		opts = append([]mcp.ToolOption{mcp.WithDescription(desc), mcp.WithString("host_id", mcp.Description("ambiente (list_environments)"))}, opts...)
		s.AddTool(mcp.NewTool(name, opts...), fn)
	}

	// The cluster seen from the manager: one host per node that runs the
	// Dockpilot agent, usable as host_id by every other tool.
	key, _ := agent.ReadKey()
	if !agent.ValidKey(key) {
		key = ""
	}
	nodes := swarm.DiscoveryFromEnv(pool, key)
	s.AddTool(mcp.NewTool("swarm_cluster",
		mcp.WithDescription("Varre o Swarm a partir do manager e mostra todos os nodes: papel, líder, estado, disponibilidade, CPU, memória, engine, tarefas e o agente do Dockpilot (online, offline, missing). Cada node com agente vira um ambiente: use o hostId dele como host_id em containers, logs, métricas e deploy. Instalação do agente: deploy/swarm no repositório."),
	), func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if pool == nil || !nodes.Enabled() {
			return mcp.NewToolResultError("descoberta de nodes desligada (DOCKERPILOT_SWARM_DISCOVERY)"), nil
		}
		if err := nodes.Scan(ctx); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		st := nodes.State()
		if !st.Manager {
			return mcp.NewToolResultError("nenhum ambiente configurado é manager de um Swarm"), nil
		}
		return text(st), nil
	})

	add("swarm_nodes", "Lista os nós do Swarm no ambiente.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		cli, err := cliOf(ctx, req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		list, err := swarm.ListNodes(ctx, cli)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return text(list), nil
	})
	add("swarm_services", "Lista serviços do Swarm, com imagem, réplicas e stack.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		cli, err := cliOf(ctx, req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		list, err := swarm.ListServices(ctx, cli)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return text(list), nil
	})
	add("swarm_tasks", "Lista as tasks de um serviço Swarm.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		cli, err := cliOf(ctx, req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		list, err := swarm.Tasks(ctx, cli, req.GetString("service", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return text(list), nil
	}, mcp.WithString("service", mcp.Required()))
	add("swarm_logs", "Lê o log de um serviço Swarm.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		cli, err := cliOf(ctx, req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		logs, err := swarm.Logs(ctx, cli, req.GetString("service", ""), req.GetString("tail", "100"))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText(logs), nil
	}, mcp.WithString("service", mcp.Required()), mcp.WithString("tail"))
	add("swarm_scale", "Escala um serviço replicated.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		cli, err := cliOf(ctx, req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if err := swarm.Scale(ctx, cli, req.GetString("service", ""), uint64(atoi(req.GetString("replicas", "1")))); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return text(map[string]bool{"ok": true}), nil
	}, mcp.WithString("service", mcp.Required()), mcp.WithString("replicas", mcp.Required()))
	add("swarm_update", "Rolling update da imagem de um serviço. O rollback fica disponível em swarm_rollback.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		cli, err := cliOf(ctx, req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if err := swarm.UpdateImage(ctx, cli, req.GetString("service", ""), req.GetString("image", "")); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return text(map[string]bool{"ok": true}), nil
	}, mcp.WithString("service", mcp.Required()), mcp.WithString("image", mcp.Required()))
	add("swarm_rollback", "Volta o serviço Swarm para a spec anterior.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		cli, err := cliOf(ctx, req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if err := swarm.Rollback(ctx, cli, req.GetString("service", "")); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return text(map[string]bool{"ok": true}), nil
	}, mcp.WithString("service", mcp.Required()))
	add("swarm_secrets", "Lista secrets do Swarm. O conteúdo não é devolvido.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		cli, err := cliOf(ctx, req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		list, err := swarm.ListSecrets(ctx, cli)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return text(list), nil
	})
	add("swarm_configs", "Lista configs do Swarm.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		cli, err := cliOf(ctx, req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		list, err := swarm.ListConfigs(ctx, cli)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return text(list), nil
	})
	add("swarm_stacks", "Lista stacks pelo rótulo com.docker.stack.namespace.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		cli, err := cliOf(ctx, req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		list, err := swarm.ListStacks(ctx, cli)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return text(list), nil
	})
	add("swarm_stack_deploy", "Cria ou atualiza uma stack do Swarm a partir do compose (como docker stack deploy). Antes confere se algum node atende cada deploy.placement: se nenhum atende (ex.: hostname errado), recusa em vez de deixar as tarefas pendentes; force=true sobe mesmo assim. Cada deploy vira uma versão (swarm_stack_revisions / swarm_stack_rollback). Para editar uma stack que já existe, leia antes com swarm_stack_compose.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		t, err := stackTarget(ctx, req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return stackResult(swarmstack.Deploy(ctx, t, req.GetString("name", ""), req.GetString("compose", ""), actorOf(ctx), "deploy", req.GetString("force", "") == "true")), nil
	}, mcp.WithString("name", mcp.Required()), mcp.WithString("compose", mcp.Required()), mcp.WithString("force", mcp.Description("true para subir mesmo com placement que nenhum node atende")))
	add("swarm_stack_compose", "Abre o compose de uma stack que está rodando, para editar e subir de novo com swarm_stack_deploy: o último deploy feito pelo Dockpilot ou, para stacks vindas do Portainer ou do CLI, um compose escrito a partir dos serviços (imagem, réplicas, placement, env, portas, redes, volumes, healthcheck). Avisa quando a stack mudou por fora desde o último deploy daqui. Exige papel operator (o compose traz valores de env).", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if role := principalRole(ctx); role != "" && rbac.Rank(role) < rbac.Rank(rbac.RoleOperator) {
			return mcp.NewToolResultError("abrir o compose exige o papel de operador"), nil
		}
		t, err := stackTarget(ctx, req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		cur, err := swarmstack.Open(ctx, t, req.GetString("name", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return text(cur), nil
	}, mcp.WithString("name", mcp.Required(), mcp.Description("nome da stack (swarm_stacks)")))
	add("swarm_stack_revisions", "Lista as versões de uma stack do Swarm subidas pelo Dockpilot (painel ou MCP), da mais nova para a mais antiga, com quem subiu e quando. O id serve para swarm_stack_rollback.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		t, err := stackTarget(ctx, req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		list, err := swarmstack.Revisions(ctx, t, req.GetString("name", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		type brief struct {
			ID     string `json:"id"`
			At     string `json:"at"`
			Actor  string `json:"actor,omitempty"`
			Action string `json:"action,omitempty"`
			Tag    string `json:"image_tag,omitempty"`
		}
		out := []brief{}
		for _, r := range list {
			out = append(out, brief{ID: r.ID, At: r.At.Format("2006-01-02 15:04:05Z07:00"), Actor: r.Actor, Action: r.Action, Tag: r.Tag})
		}
		return text(map[string]any{"revisions": out}), nil
	}, mcp.WithString("name", mcp.Required()))
	add("swarm_stack_rollback", "Sobe de novo uma versão salva de uma stack do Swarm (id de swarm_stack_revisions), com a mesma checagem de placement. Não apaga volumes. Bloqueado em modo somente leitura.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		t, err := stackTarget(ctx, req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return stackResult(swarmstack.Rollback(ctx, t, req.GetString("name", ""), req.GetString("revision_id", ""), actorOf(ctx), req.GetString("force", "") == "true")), nil
	}, mcp.WithString("name", mcp.Required()), mcp.WithString("revision_id", mcp.Required()), mcp.WithString("force"))
	add("k8s_namespaces", "Lista namespaces do cluster Kubernetes selecionado.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		c, err := clusterOf(req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		list, err := c.Namespaces(ctx)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return text(list), nil
	})
	add("k8s_workloads", "Lista Deployments, StatefulSets e DaemonSets.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		c, err := clusterOf(req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		list, err := c.Workloads(ctx, req.GetString("namespace", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return text(list), nil
	}, mcp.WithString("namespace"))
	add("k8s_pods", "Lista pods do namespace.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		c, err := clusterOf(req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		list, err := c.Pods(ctx, req.GetString("namespace", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return text(list), nil
	}, mcp.WithString("namespace"))
	add("k8s_pod_logs", "Lê o log de um pod.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		c, err := clusterOf(req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		logs, err := c.PodLogs(ctx, req.GetString("namespace", "default"), req.GetString("pod", ""), req.GetString("container", ""), 200)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText(logs), nil
	}, mcp.WithString("namespace"), mcp.WithString("pod", mcp.Required()), mcp.WithString("container"))
	add("k8s_what_broke", "Aponta CrashLoopBackOff, ImagePullBackOff, OOMKilled e pods Pending.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		c, err := clusterOf(req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		list, err := c.WhatBroke(ctx, req.GetString("namespace", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return text(list), nil
	}, mcp.WithString("namespace"))
	add("k8s_events", "Lista eventos do namespace.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		c, err := clusterOf(req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		list, err := c.Events(ctx, req.GetString("namespace", ""))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return text(list), nil
	}, mcp.WithString("namespace"))
	add("k8s_apply", "Aplica um manifesto YAML (Namespace, Deployment, StatefulSet, DaemonSet, Service, Ingress, ConfigMap).", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		c, err := clusterOf(req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		applied, err := c.ApplyYAML(ctx, []byte(req.GetString("yaml", "")), req.GetString("namespace", "default"))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return text(applied), nil
	}, mcp.WithString("yaml", mcp.Required()), mcp.WithString("namespace"))
	add("k8s_scale", "Escala um Deployment ou StatefulSet.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		c, err := clusterOf(req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if err := c.Scale(ctx, req.GetString("kind", "Deployment"), req.GetString("namespace", "default"), req.GetString("name", ""), int32(atoi(req.GetString("replicas", "1")))); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return text(map[string]bool{"ok": true}), nil
	}, mcp.WithString("name", mcp.Required()), mcp.WithString("namespace"), mcp.WithString("kind"), mcp.WithString("replicas", mcp.Required()))
	add("k8s_rollout", "Reinicia o rollout de um Deployment, StatefulSet ou DaemonSet.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		c, err := clusterOf(req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if err := c.RolloutRestart(ctx, req.GetString("kind", "Deployment"), req.GetString("namespace", "default"), req.GetString("name", "")); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return text(map[string]bool{"ok": true}), nil
	}, mcp.WithString("name", mcp.Required()), mcp.WithString("namespace"), mcp.WithString("kind"))
	add("k8s_undo", "Desfaz o Deployment para a ReplicaSet anterior.", func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if err := ensureWritable(); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		c, err := clusterOf(req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if err := c.Undo(ctx, req.GetString("namespace", "default"), req.GetString("name", "")); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return text(map[string]bool{"ok": true}), nil
	}, mcp.WithString("name", mcp.Required()), mcp.WithString("namespace"))
}

var errNoCluster = errString("nenhum cluster Kubernetes configurado")

type errString string

func (e errString) Error() string { return string(e) }
