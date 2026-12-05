package dockerclient_test

import (
	"testing"

	"dockerpilot/internal/dockerclient"
)

func TestGetIfAllowedBlocksForeignHost(t *testing.T) {
	pool, err := dockerclient.NewPool([]dockerclient.HostConfig{
		{ID: "env-a", Label: "A", DockerHost: ""},
		{ID: "env-b", Label: "B", DockerHost: ""},
	}, "env-a")
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{"env-a": true}
	if _, _, err := pool.GetIfAllowed("env-b", allowed); err == nil {
		t.Fatal("expected foreign host to be denied")
	}
	cli, id, err := pool.GetIfAllowed("env-a", allowed)
	if err != nil || cli == nil || id != "env-a" {
		t.Fatalf("allowed host failed: %v id=%s", err, id)
	}
}

func TestBaselineDoesNotIncludeUpserted(t *testing.T) {
	pool, err := dockerclient.NewPool([]dockerclient.HostConfig{
		{ID: "env", Label: "env", DockerHost: ""},
	}, "env")
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.UpsertHost(dockerclient.HostConfig{ID: "extra", Label: "extra", DockerHost: ""}); err != nil {
		t.Fatal(err)
	}
	base := pool.Baseline()
	for _, h := range base {
		if h.ID == "extra" {
			t.Fatal("upserted host must not appear in Baseline")
		}
	}
	if !pool.IsBaseline("env") {
		t.Fatal("env should be baseline")
	}
	if pool.IsBaseline("extra") {
		t.Fatal("extra must not be baseline")
	}
}

func TestRedactHost(t *testing.T) {
	for in, want := range map[string]string{
		"tcp://10.0.1.5:9001/chave-secreta-0123456789": "tcp://10.0.1.5:9001 (agente)",
		"tcp://10.0.1.5:2376":                          "tcp://10.0.1.5:2376",
		"https://user:senha@docker.exemplo.com:2376":   "https://docker.exemplo.com:2376",
		"ssh://deploy@10.0.2.4":                        "ssh://deploy@10.0.2.4",
		"unix:///var/run/docker.sock":                  "unix:///var/run/docker.sock",
		"":                                             "",
	} {
		if got := dockerclient.RedactHost(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}
