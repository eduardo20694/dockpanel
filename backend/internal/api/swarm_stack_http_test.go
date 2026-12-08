package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os/exec"
	"strings"
	"testing"
	"time"

	"dockerpilot/internal/dockerclient"
	"dockerpilot/internal/swarm"

	"github.com/docker/docker/api/types"
)

// The stack editor over HTTP: a viewer cannot open the compose nor deploy, a
// node typed wrong comes back as 422 with the service, force deploys anyway,
// and a version goes back.
func TestSwarmStackEditorHTTP(t *testing.T) {
	if testing.Short() {
		t.Skip("-short")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("sem docker CLI")
	}
	pool, err := dockerclient.NewPool([]dockerclient.HostConfig{{ID: "local", Label: "Local", DockerHost: "unix:///var/run/docker.sock"}}, "local")
	if err != nil {
		t.Fatal(err)
	}
	dc, err := pool.Get("local")
	if err != nil {
		t.Skip(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := swarm.Active(ctx, dc.CLI); err != nil {
		t.Skip(err)
	}
	if _, _, err := dc.CLI.ImageInspectWithRaw(ctx, "alpine:3.20"); err != nil {
		t.Skip("sem alpine:3.20")
	}
	nodes, err := dc.CLI.NodeList(ctx, types.NodeListOptions{})
	if err != nil || len(nodes) == 0 {
		t.Skip("sem nodes")
	}
	host := nodes[0].Description.Hostname
	const stack = "dphttp"
	t.Cleanup(func() { _ = exec.Command("docker", "stack", "rm", stack).Run() })

	s := testServer(t)
	s.Hosts = pool
	admin := login(t, s, "admin@dockpilot.dev", "secret-pass")
	if rr := do(s, http.MethodPost, "/api/users", `{"email":"view@dockpilot.dev","name":"V","password":"senha-forte","role":"viewer"}`, admin); rr.Code != 200 {
		t.Fatalf("viewer: %d %s", rr.Code, rr.Body.String())
	}
	viewer := login(t, s, "view@dockpilot.dev", "senha-forte")

	compose := "services:\n  web:\n    image: alpine:3.20\n    command: sleep 3600\n    environment:\n      API_TOKEN: ghp_abcdefghijklmnopqrstuvwxyz0123456789\n    deploy:\n      replicas: 1\n      placement:\n        constraints: [node.hostname == " + host + "]\n"
	body := func(v any) string {
		raw, _ := json.Marshal(v)
		return string(raw)
	}

	if rr := do(s, http.MethodPost, "/api/swarm/stacks?host=local", body(map[string]any{"name": stack, "compose": compose}), viewer); rr.Code != http.StatusForbidden {
		t.Fatalf("viewer subiu a stack: %d %s", rr.Code, rr.Body.String())
	}
	rr := do(s, http.MethodPost, "/api/swarm/stacks?host=local", body(map[string]any{"name": stack, "compose": compose}), admin)
	if rr.Code != 200 {
		t.Fatalf("deploy: %d %s", rr.Code, rr.Body.String())
	}
	var first struct {
		Revision struct {
			ID string `json:"id"`
		} `json:"revision"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &first); err != nil || first.Revision.ID == "" {
		t.Fatalf("resposta: %v %s", err, rr.Body.String())
	}

	if rr := do(s, http.MethodGet, "/api/swarm/stacks/"+stack+"/compose?host=local", "", viewer); rr.Code != http.StatusForbidden {
		t.Fatalf("viewer abriu o compose: %d", rr.Code)
	}
	rr = do(s, http.MethodGet, "/api/swarm/stacks/"+stack+"/compose?host=local", "", admin)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"source":"dockpilot"`) {
		t.Fatalf("compose: %d %s", rr.Code, rr.Body.String())
	}

	typo := strings.Replace(compose, host, host+"-x", 1)
	rr = do(s, http.MethodPost, "/api/swarm/stacks?host=local", body(map[string]any{"name": stack, "compose": typo}), admin)
	if rr.Code != http.StatusUnprocessableEntity || !strings.Contains(rr.Body.String(), `"code":"placement"`) || !strings.Contains(rr.Body.String(), `"service":"web"`) {
		t.Fatalf("placement errado: %d %s", rr.Code, rr.Body.String())
	}
	rr = do(s, http.MethodPost, "/api/swarm/stacks?host=local", body(map[string]any{"name": stack, "compose": typo, "force": true}), admin)
	if rr.Code != 200 {
		t.Fatalf("force: %d %s", rr.Code, rr.Body.String())
	}

	// Viewers see who deployed and when, not the compose; operators see it
	// with the tokens masked.
	rr = do(s, http.MethodGet, "/api/swarm/stacks/"+stack+"/revisions?host=local", "", viewer)
	if rr.Code != 200 || strings.Contains(rr.Body.String(), "alpine") || strings.Count(rr.Body.String(), `"id"`) != 2 {
		t.Fatalf("versões do viewer: %d %s", rr.Code, rr.Body.String())
	}
	rr = do(s, http.MethodGet, "/api/swarm/stacks/"+stack+"/revisions?host=local", "", admin)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "alpine") || strings.Contains(rr.Body.String(), "ghp_abcdefghijklmnopqrstuvwxyz0123456789") {
		t.Fatalf("versões do admin: %d %s", rr.Code, rr.Body.String())
	}

	if rr := do(s, http.MethodPost, "/api/swarm/stacks/"+stack+"/rollback?host=local", body(map[string]any{"revisionId": first.Revision.ID}), viewer); rr.Code != http.StatusForbidden {
		t.Fatalf("viewer voltou a versão: %d", rr.Code)
	}
	rr = do(s, http.MethodPost, "/api/swarm/stacks/"+stack+"/rollback?host=local", body(map[string]any{"revisionId": first.Revision.ID}), admin)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"action":"rollback"`) {
		t.Fatalf("rollback: %d %s", rr.Code, rr.Body.String())
	}
	svc, _, err := dc.CLI.ServiceInspectWithRaw(ctx, stack+"_web", types.ServiceInspectOptions{})
	if err != nil || !strings.Contains(strings.Join(svc.Spec.TaskTemplate.Placement.Constraints, ","), "== "+host) || strings.Contains(strings.Join(svc.Spec.TaskTemplate.Placement.Constraints, ","), host+"-x") {
		t.Fatalf("placement depois do rollback: %v %+v", err, svc.Spec.TaskTemplate.Placement)
	}

	// A Swarm version is not a compose project revision.
	if rr := do(s, http.MethodPost, "/api/stacks/rollback", body(map[string]any{"revisionId": first.Revision.ID}), admin); rr.Code != http.StatusBadRequest {
		t.Fatalf("rollback de compose com versão do Swarm: %d %s", rr.Code, rr.Body.String())
	}
}
