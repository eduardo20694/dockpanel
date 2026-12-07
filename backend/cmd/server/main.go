package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"dockerpilot/internal/agent"
	"dockerpilot/internal/alerts"
	"dockerpilot/internal/api"
	"dockerpilot/internal/apikey"
	"dockerpilot/internal/audit"
	"dockerpilot/internal/auth"
	"dockerpilot/internal/collector"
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
	if authSvc.Enabled {
		log.Printf("auth: login ativo (admin env)")
	} else {
		log.Printf("auth: desabilitado (defina DOCKERPILOT_ADMIN_EMAIL e DOCKERPILOT_ADMIN_PASSWORD)")
	}

	dataDir := envx.DataDir()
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
		ciSvc.Start(ctx, pipelines.StartOptions{Execute: true, Poll: true})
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

	server := api.NewServerFromDeps(api.Deps{
		Hosts: pool, Store: st, LogStore: logStore, Auth: authSvc,
		Audit: auditLog, Orgs: orgs, Resolved: resolvedStore, DataDir: dataDir,
		Keys: keys, GitOps: gitStore, Secrets: secretStore, Updates: updateSvc, Kube: kubeSet, Agents: agentHub, MFA: mfaStore,
		Pipelines: ciSvc, Nodes: nodes,
	})

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           server.Router,
		ReadHeaderTimeout: 10 * time.Second,
	}
	// SIGTERM (docker stop) cancels ctx: stop accepting requests, let the
	// ones in flight finish, then return so the deferred cleanups run.
	go func() {
		<-ctx.Done()
		shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancelShutdown()
		_ = srv.Shutdown(shutdownCtx)
	}()

	log.Printf("dockpilot backend ouvindo em :%s", port)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	log.Printf("dockpilot backend encerrado")
}
