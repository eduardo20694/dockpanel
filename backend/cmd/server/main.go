package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"dockerpilot/internal/agent"
	"dockerpilot/internal/alerts"
	"dockerpilot/internal/api"
	"dockerpilot/internal/apikey"
	"dockerpilot/internal/audit"
	"dockerpilot/internal/auth"
	"dockerpilot/internal/cicd"
	"dockerpilot/internal/collector"
	"dockerpilot/internal/delivery"
	"dockerpilot/internal/discover"
	"dockerpilot/internal/dockerclient"
	"dockerpilot/internal/envx"
	"dockerpilot/internal/gitops"
	"dockerpilot/internal/kube"
	"dockerpilot/internal/logcenter"
	"dockerpilot/internal/observability"
	"dockerpilot/internal/org"
	"dockerpilot/internal/pipelines"
	"dockerpilot/internal/resolved"
	"dockerpilot/internal/secrets"
	"dockerpilot/internal/store"
	"dockerpilot/internal/swarm"
	"dockerpilot/internal/telegram"
	"dockerpilot/internal/updates"

	"github.com/joho/godotenv"
)

func loadEnv() {
	candidates := []string{
		filepath.Join("..", ".env"),
		".env",
	}
	if root := envx.Get("ROOT"); root != "" {
		candidates = append([]string{filepath.Join(root, ".env")}, candidates...)
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		if err := godotenv.Load(p); err != nil {
			log.Printf("aviso: erro ao ler %s: %v", p, err)
			continue
		}
		log.Printf("config: .env carregado (%s)", p)
		return
	}
	log.Printf("config: nenhum .env encontrado — use variáveis do sistema ou crie ../.env")
}

func main() {
	loadEnv()
	observability.Init()
	defer observability.Flush()

	pool, err := dockerclient.NewPoolFromEnv()
	if err != nil {
		log.Fatalf("erro ao conectar hosts Docker: %v", err)
	}

	st, err := store.Open("")
	if err != nil {
		log.Printf("aviso: histórico desabilitado: %v", err)
	}

	for _, h := range pool.List() {
		cli, _ := pool.Get(h.ID)
		if err := cli.Ping(context.Background()); err != nil {
			log.Printf("aviso: host %q (%s) não respondeu ping: %v", h.ID, h.Label, err)
		} else {
			log.Printf("host Docker ok: %s (%s)", h.Label, h.ID)
		}
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	authSvc, err := auth.NewService()
	if err != nil {
		log.Fatalf("auth: %v", err)
	}
	dataDir := envx.DataDir()
	if authSvc.Enabled {
		// Logout and password changes revoke tokens; the list outlives restarts.
		rev, err := auth.OpenRevocations(dataDir)
		if err != nil {
			log.Fatalf("auth: lista de revogação: %v", err)
		}
		authSvc.Revoked = rev
		log.Printf("auth: login ativo (admin env)")
	} else if envx.InsecureNoAuth() {
		log.Printf("AVISO: DOCKERPILOT_INSECURE_NO_AUTH=1 — a API está aberta sem login e controla o Docker deste host")
	} else {
		log.Printf("auth: login não configurado — a API responde 503 até definir DOCKERPILOT_ADMIN_EMAIL e DOCKERPILOT_ADMIN_PASSWORD (ou DOCKERPILOT_INSECURE_NO_AUTH=1 em laboratório)")
	}

	var auditLog *audit.Log
	if al, err := audit.Open(dataDir); err != nil {
		log.Printf("aviso: auditoria desabilitada: %v", err)
	} else {
		auditLog = al
	}
	var orgs *org.Store
	if og, err := org.Open(dataDir); err != nil {
		log.Printf("aviso: organizações desabilitadas: %v", err)
	} else {
		orgs = og
	}
	var resolvedStore *resolved.Store
	if rs, err := resolved.Open(dataDir); err != nil {
		log.Printf("aviso: problemas resolvidos desabilitados: %v", err)
	} else {
		resolvedStore = rs
	}
	var keys *apikey.Store
	if ks, err := apikey.Open(dataDir); err != nil {
		log.Printf("aviso: chaves MCP desabilitadas: %v", err)
	} else {
		keys = ks
	}
	var gitStore *gitops.Store
	if gs, err := gitops.Open(dataDir); err != nil {
		log.Printf("aviso: gitops desabilitado: %v", err)
	} else {
		gitStore = gs
		gitStore.Start(ctx, auditLog)
	}
	var secretStore *secrets.Store
	if ss, err := secrets.Open(dataDir); err != nil {
		log.Printf("aviso: cofre desabilitado: %v", err)
	} else {
		secretStore = ss
	}
	var updateSvc *updates.Service
	if us, err := updates.Open(dataDir); err != nil {
		log.Printf("aviso: atualizações desabilitadas: %v", err)
	} else {
		updateSvc = us
		if c, err := pool.Get(pool.DefaultID()); err == nil && c != nil {
			updateSvc.Engine = updates.NewDockerEngine(c.CLI)
		}
		updateSvc.Start(ctx, auditLog)
	}
	notifier := alerts.NewFromEnv()
	if updateSvc != nil {
		updateSvc.Notify = func(title, body string) { _ = notifier.SendSeverity("warning", title, body, nil) }
	}
	var ciSvc *pipelines.Service
	if cs, err := pipelines.Open(dataDir, pool); err != nil {
		log.Printf("aviso: CI/CD desabilitado: %v", err)
	} else {
		ciSvc = cs
		ciSvc.Secrets = secretStore
		ciSvc.Audit = auditLog
		ciSvc.Notify = func(severity, title, body string) { _ = notifier.SendSeverity(severity, title, body, nil) }
	}
	// On a Swarm manager, every node running the Dockpilot agent becomes a
	// host by itself (see deploy/swarm).
	agentKey, err := agent.ReadKey()
	if err != nil {
		log.Printf("aviso: chave do agente do Swarm: %v", err)
	} else if agentKey != "" && !agent.ValidKey(agentKey) {
		log.Printf("aviso: chave do agente do Swarm inválida (16 a 128 letras, números, - ou _); descoberta sem chave")
		agentKey = ""
	}
	nodes := swarm.DiscoveryFromEnv(pool, agentKey)
	go nodes.Run(ctx)

	alerts.NewScanner(pool, notifier, st).Start(ctx)
	telegram.NewFromEnv(pool, notifier).Start(ctx)
	collector.New(pool, st).Start(ctx)

	var logStore *logcenter.Store
	if ls, err := logcenter.Open(""); err != nil {
		log.Printf("aviso: log center desabilitado: %v", err)
	} else {
		logStore = ls
		logcenter.NewCollector(pool, logStore).Start(ctx)
		defer logStore.Close()
	}

	var kubeSources []kube.Source
	for _, target := range discover.KubeTargetsFromHosts(pool.List()) {
		kubeSources = append(kubeSources, kube.Source{
			ID: target.ID, Label: target.Label, Kubeconfig: target.Kubeconfig, Context: target.Context, InCluster: target.InCluster,
		})
	}
	kubeSources = append(kubeSources, kube.SourcesFromEnv()...)
	kubeSet := kube.Open(kubeSources)

	mfaStore, err := auth.OpenMFA(dataDir)
	if err != nil {
		log.Printf("aviso: MFA desabilitado: %v", err)
	}
	var agentHub *agent.Hub
	if ca, err := agent.NewCA(); err != nil {
		log.Printf("aviso: agente remoto desabilitado: %v", err)
	} else {
		agentHub = agent.NewHub(ca)
	}

	// CI/CD: apps built and deployed from Git, webhooks, deploy hooks, previews.
	var cicdEngine *cicd.Engine
	var sealer cicd.Sealer
	var secretSource cicd.SecretSource
	if secretStore != nil {
		sealer, secretSource = secretStore, secretStore
	}
	if cs, err := cicd.Open(filepath.Join(dataDir, "cicd"), sealer); err != nil {
		log.Printf("aviso: CI/CD desabilitado: %v", err)
	} else {
		resolveHost := func(id string) (string, bool) {
			if id == "" {
				id = pool.DefaultID()
			}
			for _, h := range pool.List() {
				if h.ID == id {
					if h.Kind == "kubernetes" || h.Kind == "k8s" {
						return "", false
					}
					return h.DockerHost, true
				}
			}
			return "", false
		}
		cicdEngine = cicd.NewEngine(cs, resolveHost, secretSource)
		cicdEngine.Audit = func(ev audit.Event) {
			if auditLog != nil {
				_ = auditLog.Append(ev)
			}
		}
		cicdEngine.Notify = func(severity, title, body string) { _ = notifier.SendSeverity(severity, title, body, nil) }
	}

	// Which CI/CD the panel offers (Organização → Entrega). Decided before the
	// engines start, so nothing of a side that is off runs.
	deliverySettings := delivery.Open(dataDir, func() delivery.Mode {
		hasApps := cicdEngine != nil && len(cicdEngine.Store.List("")) > 0
		hasPipes := false
		if ciSvc != nil {
			if list, err := ciSvc.Pipelines(""); err == nil && len(list) > 0 {
				hasPipes = true
			} else if repos, err := ciSvc.Repos(""); err == nil && len(repos) > 0 {
				hasPipes = true
			}
		}
		return delivery.Guess(hasApps, hasPipes)
	})
	log.Printf("entrega: %s (%s)", deliverySettings.Current().Mode, deliverySettings.Current().Source)
	if ciSvc != nil {
		ciSvc.Enabled = deliverySettings.Pipelines
		ciSvc.Start(ctx, pipelines.StartOptions{Execute: true, Poll: true})
	}
	if cicdEngine != nil {
		cicdEngine.Enabled = deliverySettings.Apps
		cicdEngine.Start(ctx)
	}

	server := api.NewServerFromDeps(api.Deps{
		Hosts: pool, Store: st, LogStore: logStore, Auth: authSvc,
		Audit: auditLog, Orgs: orgs, Resolved: resolvedStore, DataDir: dataDir,
		Keys: keys, GitOps: gitStore, Secrets: secretStore, Updates: updateSvc, Kube: kubeSet, Agents: agentHub, MFA: mfaStore,
		Pipelines: ciSvc, Nodes: nodes, CICD: cicdEngine, Delivery: deliverySettings,
	})

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	addr := strings.TrimSpace(envx.Get("LISTEN"))
	if addr == "" {
		addr = ":" + port
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           server.Router,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		// No Read/WriteTimeout: logs, terminals and SSE stay open for long.
	}
	go func() {
		<-ctx.Done()
		shutdown, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_ = srv.Shutdown(shutdown)
	}()
	log.Printf("dockpilot backend ouvindo em %s", addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
