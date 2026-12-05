package api

import (
	"net/http"
	"strings"
	"testing"

	"dockerpilot/internal/dockerclient"
)

func TestHostsShowDetectedStatusAndBlockSwarm(t *testing.T) {
	pool, err := dockerclient.NewPool([]dockerclient.HostConfig{
		{ID: "local", Label: "Local", DockerHost: "unix:///tmp/dockpilot-ausente.sock"},
		{ID: "pod", Label: "Podman", Kind: "auto", DockerHost: "unix:///run/podman/podman.sock"},
		{ID: "manual", Label: "Forçado", Kind: "docker", DockerHost: "unix:///tmp/dockpilot-ausente.sock"},
	}, "local")
	if err != nil {
		t.Fatal(err)
	}
	s := testServer(t)
	s.Hosts = pool
	tok := login(t, s, "admin@dockpilot.dev", "secret-pass")

	rr := do(s, http.MethodGet, "/api/hosts", "", tok)
	body := rr.Body.String()
	if rr.Code != 200 {
		t.Fatalf("%d %s", rr.Code, body)
	}
	for _, want := range []string{
		`"id":"local"`,
		"Falha de conexão",
		`"kind":"podman"`,
		`"detectedKind":"podman"`,
		`"manual":true`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("falta %q em %s", want, body)
		}
	}

	nodes := do(s, http.MethodGet, "/api/swarm/nodes?host=local", "", tok)
	if nodes.Code == http.StatusOK || !strings.Contains(nodes.Body.String(), "Falha de conexão") {
		t.Fatalf("swarm %d %s", nodes.Code, nodes.Body.String())
	}
}

// Kubernetes is no longer a kind of environment: a leftover kind=kubernetes
// entry is dropped from the pool and the /api/k8s routes are gone.
func TestHostsNeverReportKubernetes(t *testing.T) {
	pool, err := dockerclient.NewPool([]dockerclient.HostConfig{
		{ID: "cluster", Label: "Antigo", Kind: "kubernetes"},
		{ID: "local", Label: "Local", DockerHost: "unix:///tmp/dockpilot-ausente.sock"},
	}, "cluster")
	if err != nil {
		t.Fatal(err)
	}
	if pool.DefaultID() != "local" {
		t.Fatalf("default %q", pool.DefaultID())
	}
	s := testServer(t)
	s.Hosts = pool
	tok := login(t, s, "admin@dockpilot.dev", "secret-pass")
	body := do(s, http.MethodGet, "/api/hosts", "", tok).Body.String()
	if strings.Contains(body, "kubernetes") || strings.Contains(body, `"id":"cluster"`) || !strings.Contains(body, `"id":"local"`) {
		t.Fatalf("hosts: %s", body)
	}
	if rr := do(s, http.MethodGet, "/api/k8s/pods", "", tok); rr.Code != http.StatusNotFound {
		t.Fatalf("/api/k8s ainda responde: %d", rr.Code)
	}
	if _, err := dockerclient.NewPool([]dockerclient.HostConfig{{ID: "so-k8s", Kind: "k8s"}}, "so-k8s"); err == nil {
		t.Fatal("pool só com Kubernetes deveria falhar")
	}
}
