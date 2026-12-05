package swarm

import (
	"strings"
	"testing"

	"github.com/docker/docker/api/types/swarm"
)

func node(id, host string, role swarm.NodeRole, state swarm.NodeState) swarm.Node {
	n := swarm.Node{ID: id}
	n.Description.Hostname = host
	n.Description.Engine.EngineVersion = "27.3.1"
	n.Description.Platform.OS, n.Description.Platform.Architecture = "linux", "x86_64"
	n.Description.Resources.NanoCPUs = 4e9
	n.Description.Resources.MemoryBytes = 8 << 30
	n.Spec.Role = role
	n.Spec.Availability = swarm.NodeAvailabilityActive
	n.Status.State = state
	n.Status.Addr = "192.168.10." + id[len(id)-1:]
	if role == swarm.NodeRoleManager {
		n.ManagerStatus = &swarm.ManagerStatus{Leader: id == "n1", Reachability: swarm.ReachabilityReachable, Addr: "192.168.10.1:2377"}
	}
	return n
}

func agentTask(nodeID string, state swarm.TaskState, addrs ...string) swarm.Task {
	t := swarm.Task{NodeID: nodeID}
	t.Status.State = state
	ingress := swarm.NetworkAttachment{Addresses: []string{"10.0.0.9/24"}}
	ingress.Network.Spec.Name, ingress.Network.Spec.Ingress = "ingress", true
	agent := swarm.NetworkAttachment{Addresses: addrs}
	agent.Network.ID = "net1"
	agent.Network.Spec.Name = "dockpilot_agent"
	t.NetworksAttachments = []swarm.NetworkAttachment{ingress, agent}
	return t
}

func TestPlanDiscovery(t *testing.T) {
	nodes := []swarm.Node{
		node("n4", "worker-b", swarm.NodeRoleWorker, swarm.NodeStateReady),
		node("n1", "manager-1", swarm.NodeRoleManager, swarm.NodeStateReady),
		node("n2", "Worker A.prod", swarm.NodeRoleWorker, swarm.NodeStateReady),
		node("n3", "worker-c", swarm.NodeRoleWorker, swarm.NodeStateDown),
		node("n5", "worker-d", swarm.NodeRoleWorker, swarm.NodeStateReady),
		node("n6", "worker-b", swarm.NodeRoleWorker, swarm.NodeStateReady),
		node("n7", "local", swarm.NodeRoleWorker, swarm.NodeStateReady),
	}
	tasks := []swarm.Task{
		agentTask("n1", swarm.TaskStateRunning, "10.0.1.2/24"),
		agentTask("n2", swarm.TaskStateRunning, "10.0.1.3/24"),
		agentTask("n3", swarm.TaskStateRunning, "10.0.1.4/24"),
		agentTask("n4", swarm.TaskStateRunning, "10.0.1.5/24"),
		agentTask("n4", swarm.TaskStatePreparing, "10.0.1.15/24"),
		agentTask("n6", swarm.TaskStateRunning, "10.0.1.6/24"),
		agentTask("n5", swarm.TaskStateStarting),
		agentTask("n7", swarm.TaskStateRunning, "10.0.1.7/24"),
	}
	taken := func(id string) bool { return id == "node-local" }
	p := planDiscovery(nodes, tasks, "n1", "local", "", 9001, "chave-secreta-123456", taken)

	by := map[string]DiscoveredNode{}
	order := []string{}
	for _, n := range p.nodes {
		by[n.ID] = n
		order = append(order, n.Hostname)
	}
	if order[0] != "manager-1" {
		t.Fatalf("managers primeiro: %v", order)
	}
	if n := by["n1"]; n.Agent != "self" || n.HostID != "local" || !n.Leader || n.CPUs != 4 || n.MemoryBytes != 8<<30 {
		t.Fatalf("manager: %+v", n)
	}
	if n := by["n2"]; n.Agent != "online" || n.HostID != "node-worker-a-prod" || n.AgentAddr != "10.0.1.3" {
		t.Fatalf("worker a: %+v", n)
	}
	if n := by["n3"]; n.Agent != "offline" || n.HostID != "" || !strings.Contains(n.AgentErr, "down") {
		t.Fatalf("node down: %+v", n)
	}
	if n := by["n4"]; n.Agent != "online" || n.AgentAddr != "10.0.1.5" {
		t.Fatalf("tarefa em execução vence a nova: %+v", n)
	}
	if n := by["n5"]; n.Agent != "starting" {
		t.Fatalf("agente subindo: %+v", n)
	}
	if by["n4"].HostID == by["n6"].HostID || !strings.HasPrefix(by["n6"].HostID, "node-worker-b-") {
		t.Fatalf("hostname repetido: %s %s", by["n4"].HostID, by["n6"].HostID)
	}
	if n := by["n7"]; n.HostID != "node-local-n7" {
		t.Fatalf("id de host já usado: %+v", n)
	}
	hosts := map[string]string{}
	for _, h := range p.hosts {
		if h.Source != "swarm" || h.Kind != "auto" || h.NodeID == "" {
			t.Fatalf("%+v", h)
		}
		hosts[h.ID] = h.DockerHost
	}
	if len(p.hosts) != 4 || hosts["node-worker-a-prod"] != "tcp://10.0.1.3:9001/chave-secreta-123456" {
		t.Fatalf("hosts: %v", hosts)
	}

	// Without a key, without the agent service at all.
	p = planDiscovery(nodes[:3], nil, "n1", "local", "", 9001, "", nil)
	for _, n := range p.nodes {
		if n.ID != "n1" && n.Agent != "missing" {
			t.Fatalf("sem agente: %+v", n)
		}
	}
	if len(p.hosts) != 0 {
		t.Fatalf("%+v", p.hosts)
	}
	p = planDiscovery(nodes[2:3], tasks[1:2], "", "", "", 9002, "", nil)
	if len(p.hosts) != 1 || p.hosts[0].DockerHost != "tcp://10.0.1.3:9002" {
		t.Fatalf("%+v", p.hosts)
	}
}

func TestTaskAddr(t *testing.T) {
	task := agentTask("n1", swarm.TaskStateRunning, "fd00::5/64")
	if got := taskAddr(task, ""); got != "fd00::5" {
		t.Fatal(got)
	}
	if got := taskAddr(task, "outra"); got != "" {
		t.Fatal(got)
	}
	if got := taskAddr(task, "net1"); got != "fd00::5" {
		t.Fatal(got)
	}
	if got := taskAddr(agentTask("n1", swarm.TaskStateRunning), ""); got != "" {
		t.Fatal(got)
	}
}

func TestNodeHostID(t *testing.T) {
	for in, want := range map[string]string{
		"ip-10-0-0-5.ec2.internal": "node-ip-10-0-0-5-ec2-internal",
		"WORKER_01":                "node-worker-01",
		"":                         "node-abcdefghijkl",
		strings.Repeat("x", 80):    "node-" + strings.Repeat("x", 48),
	} {
		if got := NodeHostID(in, "ABCDEFGHIJKLMNOP"); got != want {
			t.Errorf("%q: %s", in, got)
		}
	}
}
