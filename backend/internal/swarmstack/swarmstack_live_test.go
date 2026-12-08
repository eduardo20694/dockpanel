package swarmstack

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"dockerpilot/internal/swarm"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/client"
)

// The stack comes from outside (as Portainer or the CLI would deploy it),
// with the node in deploy.placement: the panel opens it, deploys it back
// without changing what runs, keeps versions and goes back to one.
func TestLiveStackFromOutside(t *testing.T) {
	if testing.Short() {
		t.Skip("-short")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("sem docker CLI")
	}
	cli, err := client.NewClientWithOpts(client.WithHost("unix:///var/run/docker.sock"), client.WithAPIVersionNegotiation())
	if err != nil {
		t.Skip(err)
	}
	defer cli.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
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
	const stack = "dpteste"
	cleanup := func() {
		_ = exec.Command("docker", "stack", "rm", stack).Run()
		deadline := time.Now().Add(40 * time.Second)
		for time.Now().Before(deadline) {
			list, _ := swarm.StackServices(ctx, cli, stack)
			nets, _ := cli.NetworkInspect(ctx, stack+"_front", types.NetworkInspectOptions{})
			if len(list) == 0 && nets.ID == "" {
				break
			}
			time.Sleep(time.Second)
		}
		_ = cli.SecretRemove(ctx, stack+"_token")
		_ = cli.VolumeRemove(ctx, stack+"_data", true)
	}
	cleanup()
	t.Cleanup(cleanup)

	dir := t.TempDir()
	original := `version: "3.8"
services:
  web:
    image: alpine:3.20
    command: ["sh", "-c", "echo $$HOME; sleep 3600"]
    environment:
      MODE: prod
      PRICE: "US$$5"
    ports:
      - "18081:80"
    networks: [front]
    volumes:
      - data:/data
      - /tmp:/host-tmp:ro
    secrets:
      - source: token
        target: api_token
    healthcheck:
      test: ["CMD", "true"]
      interval: 30s
      retries: 3
    deploy:
      replicas: 2
      placement:
        constraints:
          - node.hostname == ` + host + `
          - node.role == manager
      resources:
        limits: {cpus: "0.5", memory: 64M}
      update_config: {parallelism: 1, delay: 5s, order: start-first}
      restart_policy: {condition: on-failure, max_attempts: 3}
      labels: {traefik.enable: "true"}
  worker:
    image: alpine:3.20
    command: sleep 3600
    deploy:
      mode: global
networks:
  front:
    driver: overlay
    attachable: true
volumes:
  data:
secrets:
  token:
    file: ./token.txt
`
	if err := os.WriteFile(filepath.Join(dir, "token.txt"), []byte("s3cr3t"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "compose.yml"), []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("docker", "stack", "deploy", "-c", "compose.yml", stack)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("deploy de fora: %v\n%s", err, out)
	}
	before := specs(t, ctx, cli, stack)

	target := Target{CLI: cli, DataDir: t.TempDir()}
	cur, err := Open(ctx, target, stack)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("compose gerado:\n%s", cur.Compose)
	if cur.Source != SourceGenerated || len(cur.Notes) < 2 {
		t.Fatalf("stack de fora deveria vir gerada, com avisos: %+v", cur)
	}
	for _, want := range []string{"node.hostname == " + host, "node.role == manager", "US$$5", "$$HOME", "external: true", "start-first", "traefik.enable", "18081", "/tmp:/host-tmp:ro", "data:/data", "mode: global"} {
		if !strings.Contains(cur.Compose, want) {
			t.Errorf("o compose gerado não tem %q:\n%s", want, cur.Compose)
		}
	}
	if problems, err := swarm.CheckPlacement(ctx, cli, []byte(cur.Compose)); err != nil || len(problems) > 0 {
		t.Fatalf("placement do compose gerado: %v %+v", err, problems)
	}

	// Deployed back from the panel, nothing that runs changes.
	res, err := Deploy(ctx, target, stack, cur.Compose, "ana@org.dev", "", false)
	if err != nil {
		t.Fatalf("deploy do compose gerado: %v\n%s\n%s", err, res.Output, cur.Compose)
	}
	after := specs(t, ctx, cli, stack)
	for name, b := range before {
		if a := after[name]; a != b {
			t.Errorf("%s mudou ao reaplicar o compose gerado:\nantes  %s\ndepois %s", name, b, a)
		}
	}
	first := res.Revision

	cur, err = Open(ctx, target, stack)
	if err != nil || cur.Source != SourceSaved || cur.Drift || cur.Revision == nil || cur.Revision.ID != first.ID {
		t.Fatalf("depois do deploy daqui: %v %+v", err, cur)
	}

	// A node typed wrong is caught before the tasks hang pending.
	typo := strings.Replace(cur.Compose, "node.hostname == "+host, "node.hostname == "+host+"-x", 1)
	_, err = Deploy(ctx, target, stack, typo, "ana@org.dev", "", false)
	var pe *PlacementError
	if !errors.As(err, &pe) || len(pe.Problems) != 1 || pe.Problems[0].Service != "web" || !strings.Contains(err.Error(), host) {
		t.Fatalf("placement impossível deveria ser recusado: %v", err)
	}

	// A new version, then back to the first one.
	two := strings.Replace(cur.Compose, "replicas: 2", "replicas: 1", 1)
	if _, err := Deploy(ctx, target, stack, two, "ana@org.dev", "", false); err != nil {
		t.Fatal(err)
	}
	if got := replicas(t, ctx, cli, stack+"_web"); got != 1 {
		t.Fatalf("réplicas depois da versão 2: %d", got)
	}
	revs, err := Revisions(ctx, target, stack)
	if err != nil || len(revs) != 2 || revs[0].Compose != two {
		t.Fatalf("versões: %v %d", err, len(revs))
	}
	back, err := Rollback(ctx, target, stack, first.ID, "ana@org.dev", false)
	if err != nil || back.Revision.Action != "rollback" {
		t.Fatalf("rollback: %v %+v", err, back)
	}
	if got := replicas(t, ctx, cli, stack+"_web"); got != 2 {
		t.Fatalf("réplicas depois do rollback: %d", got)
	}
	if _, err := Rollback(ctx, target, "outra", first.ID, "x", false); err == nil {
		t.Fatal("versão de outra stack não deveria valer")
	}

	// Someone changes the stack from elsewhere: the editor says so.
	if out, err := exec.Command("docker", "service", "update", "--detach", "--image", "nginx:alpine", stack+"_worker").CombinedOutput(); err != nil {
		t.Fatalf("update por fora: %v %s", err, out)
	}
	cur, err = Open(ctx, target, stack)
	if err != nil || !cur.Drift || !strings.Contains(cur.Generated, "nginx:alpine") {
		t.Fatalf("mudança por fora deveria aparecer: %v drift=%v", err, cur.Drift)
	}
}

// specs sums up what matters in each service of the stack.
func specs(t *testing.T, ctx context.Context, cli *client.Client, stack string) map[string]string {
	t.Helper()
	list, err := swarm.StackServices(ctx, cli, stack)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, s := range list {
		sp := s.Spec
		cs := sp.TaskTemplate.ContainerSpec
		env := append([]string(nil), cs.Env...)
		sort.Strings(env)
		var parts []string
		parts = append(parts, strings.Split(cs.Image, "@")[0], strings.Join(cs.Command, " "), strings.Join(cs.Args, " "), strings.Join(env, ","))
		if p := sp.TaskTemplate.Placement; p != nil {
			c := append([]string(nil), p.Constraints...)
			sort.Strings(c)
			parts = append(parts, strings.Join(c, ","))
		}
		if m := sp.Mode.Replicated; m != nil && m.Replicas != nil {
			parts = append(parts, "replicas="+itoa(*m.Replicas))
		}
		if sp.Mode.Global != nil {
			parts = append(parts, "global")
		}
		if ep := sp.EndpointSpec; ep != nil {
			for _, p := range ep.Ports {
				parts = append(parts, "port="+itoa(uint64(p.PublishedPort))+":"+itoa(uint64(p.TargetPort)))
			}
		}
		for _, m := range cs.Mounts {
			parts = append(parts, "mount="+m.Source+":"+m.Target)
		}
		for _, sec := range cs.Secrets {
			parts = append(parts, "secret="+sec.SecretName+">"+sec.File.Name)
		}
		parts = append(parts, "nets="+itoa(uint64(len(sp.TaskTemplate.Networks))))
		if r := sp.TaskTemplate.Resources; r != nil && r.Limits != nil {
			parts = append(parts, "cpu="+itoa(uint64(r.Limits.NanoCPUs)), "mem="+itoa(uint64(r.Limits.MemoryBytes)))
		}
		if u := sp.UpdateConfig; u != nil {
			parts = append(parts, "update="+u.Order+"/"+u.Delay.String())
		}
		if rp := sp.TaskTemplate.RestartPolicy; rp != nil {
			parts = append(parts, "restart="+string(rp.Condition))
		}
		if h := cs.Healthcheck; h != nil {
			parts = append(parts, "health="+strings.Join(h.Test, " ")+"/"+h.Interval.String())
		}
		parts = append(parts, "labels="+sp.Labels["traefik.enable"])
		out[sp.Name] = strings.Join(parts, " | ")
	}
	return out
}

func replicas(t *testing.T, ctx context.Context, cli *client.Client, name string) uint64 {
	t.Helper()
	s, _, err := cli.ServiceInspectWithRaw(ctx, name, types.ServiceInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if m := s.Spec.Mode.Replicated; m != nil && m.Replicas != nil {
		return *m.Replicas
	}
	return 0
}

func itoa(n uint64) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
