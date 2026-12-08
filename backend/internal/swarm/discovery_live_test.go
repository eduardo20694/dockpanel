package swarm

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"dockerpilot/internal/agent"
	"dockerpilot/internal/dockerclient"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/swarm"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
)

// A single-node Swarm stands in for a cluster: the node is treated as a
// remote one, its agent task is real, and the agent proxy runs here.
func TestLiveDiscoveryThroughAgent(t *testing.T) {
	if testing.Short() {
		t.Skip("-short")
	}
	if _, err := os.Stat("/var/run/docker.sock"); err != nil {
		t.Skip("sem docker")
	}
	cli, err := client.NewClientWithOpts(client.WithHost("unix:///var/run/docker.sock"), client.WithAPIVersionNegotiation())
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := Active(ctx, cli); err != nil {
		t.Skip(err)
	}
	if _, _, err := cli.ImageInspectWithRaw(ctx, "busybox:1.36"); err != nil {
		t.Skip("sem busybox:1.36")
	}

	key := "chave-do-agente-de-teste-0123456789"
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: agent.NewDockerProxy("/var/run/docker.sock", key)}
	go func() { _ = srv.Serve(l) }()
	defer srv.Close()
	port := l.Addr().(*net.TCPAddr).Port

	const svc, netName = "dpcitest_agent", "dpcitest_agentnet"
	_ = cli.ServiceRemove(ctx, svc)
	removeNetwork(ctx, cli, netName)
	if _, err := cli.NetworkCreate(ctx, netName, types.NetworkCreate{Driver: "overlay", Options: map[string]string{}}); err != nil {
		t.Fatal(err)
	}
	// Runs after the service is removed (defers run last-in, first-out).
	defer func() {
		_ = cli.ServiceRemove(context.Background(), svc)
		removeNetwork(context.Background(), cli, netName)
	}()
	spec := swarm.ServiceSpec{
		Annotations: swarm.Annotations{Name: svc},
		Mode:        swarm.ServiceMode{Global: &swarm.GlobalService{}},
		TaskTemplate: swarm.TaskSpec{
			ContainerSpec: &swarm.ContainerSpec{Image: "busybox:1.36", Command: []string{"sleep", "3600"}},
			Networks:      []swarm.NetworkAttachmentConfig{{Target: netName}},
		},
	}
	if _, err := cli.ServiceCreate(ctx, spec, types.ServiceCreateOptions{}); err != nil {
		t.Fatal(err)
	}
	removed := false
	defer func() {
		if !removed {
			_ = cli.ServiceRemove(context.Background(), svc)
		}
	}()

	pool, err := dockerclient.NewPool([]dockerclient.HostConfig{{ID: "local", Label: "manager"}}, "local")
	if err != nil {
		t.Fatal(err)
	}
	d := &Discovery{Pool: pool, Service: svc, Network: netName, Port: 9001, Key: key, ignoreSelf: true}
	d.state.Enabled = true
	var agentIP string
	d.dial = func(h string) string {
		u, _ := url.Parse(h)
		agentIP = u.Hostname()
		if u.Port() != "9001" || u.Path != "/"+key {
			t.Errorf("DOCKER_HOST do agente: %s", h)
		}
		u.Host = "127.0.0.1:" + strconv.Itoa(port)
		return u.String()
	}

	// A global task can take a while to start on a busy runner (other
	// packages run their live tests at the same time).
	var st DiscoveryState
	for i := 0; i < 120; i++ {
		if err := d.Scan(ctx); err != nil {
			t.Fatal(err)
		}
		st = d.State()
		if len(st.Nodes) == 1 && st.Nodes[0].Agent == "online" {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if !st.Manager || st.ManagerHost != "local" || !st.ServiceFound || len(st.Nodes) != 1 {
		t.Fatalf("%+v", st)
	}
	n := st.Nodes[0]
	if n.Agent != "online" || n.HostID == "" || n.Role != "manager" || n.Tasks < 1 || net.ParseIP(agentIP) == nil {
		t.Fatalf("node: %+v (ip %q)", n, agentIP)
	}
	var host dockerclient.HostConfig
	for _, h := range pool.List() {
		if h.ID == n.HostID {
			host = h
		}
	}
	if host.Source != "swarm" || host.NodeID != n.ID || host.Label != n.Hostname {
		t.Fatalf("host no pool: %+v", host)
	}
	if red := dockerclient.RedactHost(host.DockerHost); strings.Contains(red, key) || !strings.HasSuffix(red, "(agente)") {
		t.Fatalf("chave à mostra: %s", red)
	}

	// The node's Docker, through the agent: API, exec (an upgraded
	// connection) and the CLI, compose included.
	nc, err := pool.Get(n.HostID)
	if err != nil {
		t.Fatal(err)
	}
	info, err := nc.CLI.Info(ctx)
	if err != nil || info.Swarm.NodeID != n.ID {
		t.Fatalf("info pelo agente: %v %v", info.Swarm.NodeID, err)
	}
	tasks, _ := cli.TaskList(ctx, types.TaskListOptions{Filters: filters.NewArgs(filters.Arg("service", svc), filters.Arg("desired-state", "running"))})
	if len(tasks) == 0 || tasks[0].Status.ContainerStatus == nil {
		t.Fatalf("tarefas: %+v", tasks)
	}
	cid := tasks[0].Status.ContainerStatus.ContainerID
	list, err := nc.CLI.ContainerList(ctx, container.ListOptions{Filters: filters.NewArgs(filters.Arg("id", cid))})
	if err != nil || len(list) != 1 {
		t.Fatalf("containers pelo agente: %d %v", len(list), err)
	}
	ex, err := nc.CLI.ContainerExecCreate(ctx, cid, types.ExecConfig{Cmd: []string{"echo", "ola-do-node"}, AttachStdout: true, AttachStderr: true})
	if err != nil {
		t.Fatal(err)
	}
	att, err := nc.CLI.ContainerExecAttach(ctx, ex.ID, types.ExecStartCheck{})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	_, _ = stdcopy.StdCopy(&out, io.Discard, att.Reader)
	att.Close()
	if strings.TrimSpace(out.String()) != "ola-do-node" {
		t.Fatalf("exec pelo agente: %q", out.String())
	}
	if _, err := exec.LookPath("docker"); err == nil {
		env := append(os.Environ(), "DOCKER_HOST="+host.DockerHost)
		cmd := exec.Command("docker", "ps", "--filter", "id="+cid, "--format", "{{.ID}}")
		cmd.Env = env
		o, err := cmd.CombinedOutput()
		if err != nil || !strings.HasPrefix(cid, strings.TrimSpace(string(o))) || strings.TrimSpace(string(o)) == "" {
			t.Fatalf("docker CLI pelo agente: %v %s", err, o)
		}
		cmd = exec.Command("docker", "compose", "ls")
		cmd.Env = env
		if o, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("docker compose pelo agente: %v %s", err, o)
		}
	}
	// A wrong key gets nothing.
	bad, _ := client.NewClientWithOpts(client.WithHost("tcp://127.0.0.1:"+strconv.Itoa(port)+"/outra-chave-0123456789"), client.WithAPIVersionNegotiation())
	if _, err := bad.Ping(ctx); err == nil {
		t.Fatal("chave errada respondeu")
	}

	// The agent goes away: so does the host.
	if err := cli.ServiceRemove(ctx, svc); err != nil {
		t.Fatal(err)
	}
	removed = true
	if err := d.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	st = d.State()
	if st.ServiceFound || st.Nodes[0].Agent != "missing" {
		t.Fatalf("depois de remover o agente: %+v", st)
	}
	for _, h := range pool.List() {
		if h.ID == n.HostID {
			t.Fatalf("o host do node ficou: %+v", h)
		}
	}
}

// removeNetwork removes an overlay network and waits until it is gone: while
// the tasks of a removed service shut down, the network is still in use.
func removeNetwork(ctx context.Context, cli *client.Client, name string) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for ctx.Err() == nil {
		_ = cli.NetworkRemove(ctx, name)
		if _, err := cli.NetworkInspect(ctx, name, types.NetworkInspectOptions{}); err != nil && client.IsErrNotFound(err) {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}
