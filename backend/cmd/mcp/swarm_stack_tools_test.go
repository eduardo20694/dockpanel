package main

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"

	"dockerpilot/internal/apikey"
	"dockerpilot/internal/audit"
	"dockerpilot/internal/dockerclient"
	"dockerpilot/internal/org"
	"dockerpilot/internal/resolved"
	"dockerpilot/internal/swarm"

	"github.com/docker/docker/api/types"
	"github.com/mark3labs/mcp-go/mcp"
)

// An agent edits a Swarm stack the way a person does in the panel: open the
// compose, change it, deploy; a node typed wrong is refused; versions go back.
func TestSwarmStackTools(t *testing.T) {
	if testing.Short() {
		t.Skip("-short")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("sem docker CLI")
	}
	dir := t.TempDir()
	t.Setenv("DOCKERPILOT_DATA_DIR", dir)
	t.Setenv("DOCKERPILOT_HOSTS", "")
	t.Setenv("DOCKERPILOT_READONLY", "")
	pool, err := dockerclient.NewPoolFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	dc, err := pool.Get("")
	if err != nil {
		t.Skip(err)
	}
	cli := dc.CLI
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := swarm.Active(ctx, cli); err != nil {
		t.Skip(err)
	}
	if _, _, err := cli.ImageInspectWithRaw(ctx, "alpine:3.20"); err != nil {
		t.Skip("sem alpine:3.20")
	}
	nodes, err := cli.NodeList(ctx, types.NodeListOptions{})
	if err != nil || len(nodes) == 0 {
		t.Skip("sem nodes")
	}
	host := nodes[0].Description.Hostname
	const stack = "dpmcp"
	cleanup := func() {
		_ = exec.Command("docker", "stack", "rm", stack).Run()
		for i := 0; i < 30; i++ {
			if list, _ := swarm.StackServices(ctx, cli, stack); len(list) == 0 {
				break
			}
			time.Sleep(time.Second)
		}
	}
	cleanup()
	t.Cleanup(cleanup)

	orgs, err := org.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	aud, err := audit.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	res, err := resolved.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	c := mustClient(t, buildMCP(pool, orgs, aud, res, Services{}))
	call := func(ctx context.Context, name string, args map[string]any) (string, bool) {
		t.Helper()
		r, err := c.CallTool(ctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: name, Arguments: args}})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var out string
		for _, block := range r.Content {
			if tc, ok := block.(mcp.TextContent); ok {
				out += tc.Text
			}
		}
		return out, r.IsError
	}
	bg := context.Background()

	compose := `services:
  web:
    image: alpine:3.20
    command: sleep 3600
    deploy:
      replicas: 2
      placement:
        constraints: [node.hostname == ` + host + `]
`
	out, isErr := call(bg, "swarm_stack_deploy", map[string]any{"name": stack, "compose": compose})
	if isErr || !strings.Contains(out, "revision_id") {
		t.Fatalf("deploy: %s", out)
	}
	var first struct {
		ID string `json:"revision_id"`
	}
	if err := json.Unmarshal([]byte(out), &first); err != nil || first.ID == "" {
		t.Fatalf("resposta do deploy: %v %s", err, out)
	}

	out, isErr = call(bg, "swarm_stack_compose", map[string]any{"name": stack})
	if isErr || !strings.Contains(out, `"source": "dockpilot"`) || !strings.Contains(out, "node.hostname == "+host) {
		t.Fatalf("compose: %s", out)
	}

	typo := strings.Replace(compose, host, host+"-x", 1)
	out, isErr = call(bg, "swarm_stack_deploy", map[string]any{"name": stack, "compose": typo})
	if !isErr || !strings.Contains(out, "nenhum node atende") || !strings.Contains(out, "force=true") {
		t.Fatalf("placement errado deveria ser recusado: %s", out)
	}

	two := strings.Replace(compose, "replicas: 2", "replicas: 1", 1)
	if out, isErr = call(bg, "swarm_stack_deploy", map[string]any{"name": stack, "compose": two}); isErr {
		t.Fatalf("versão 2: %s", out)
	}
	out, isErr = call(bg, "swarm_stack_revisions", map[string]any{"name": stack})
	if isErr || strings.Count(out, `"id"`) != 2 {
		t.Fatalf("versões: %s", out)
	}
	if out, isErr = call(bg, "swarm_stack_rollback", map[string]any{"name": stack, "revision_id": first.ID}); isErr {
		t.Fatalf("rollback: %s", out)
	}
	svc, _, err := cli.ServiceInspectWithRaw(ctx, stack+"_web", types.ServiceInspectOptions{})
	if err != nil || svc.Spec.Mode.Replicated == nil || *svc.Spec.Mode.Replicated.Replicas != 2 {
		t.Fatalf("réplicas depois do rollback: %v", err)
	}

	// The compose of a Swarm stack is not a compose project revision.
	if out, isErr = call(bg, "rollback_stack", map[string]any{"revision_id": first.ID}); !isErr || !strings.Contains(out, "swarm_stack_rollback") {
		t.Fatalf("rollback_stack com versão do Swarm: %s", out)
	}

	// Keys: a viewer does not read the compose (it carries env values); a key
	// limited to another stack does not touch this one.
	viewer := apikey.WithPrincipal(bg, apikey.Principal{KeyID: "k1", UserID: "v@org.dev", Role: "viewer"})
	if out, isErr = call(viewer, "swarm_stack_compose", map[string]any{"name": stack}); !isErr || !strings.Contains(out, "operador") {
		t.Fatalf("viewer abriu o compose: %s", out)
	}
	if out, isErr = call(viewer, "swarm_stack_revisions", map[string]any{"name": stack}); isErr {
		t.Fatalf("viewer deveria ver as versões: %s", out)
	}
	other := apikey.WithPrincipal(bg, apikey.Principal{KeyID: "k2", UserID: "o@org.dev", Role: "operator", Stacks: []string{"loja"}})
	if out, isErr = call(other, "swarm_stack_compose", map[string]any{"name": stack}); !isErr {
		t.Fatalf("chave de outra stack abriu esta: %s", out)
	}
	if out, isErr = call(other, "swarm_stack_deploy", map[string]any{"name": stack, "compose": compose}); !isErr {
		t.Fatalf("chave de outra stack subiu esta: %s", out)
	}
}
