package swarm

import (
	"strings"
	"testing"

	"github.com/docker/docker/api/types/swarm"
)

func placementNode(id, host, role string, labels map[string]string) swarm.Node {
	n := swarm.Node{ID: id}
	n.Description.Hostname = host
	n.Spec.Role = swarm.NodeRole(role)
	n.Spec.Labels = labels
	n.Description.Platform.OS = "linux"
	n.Description.Platform.Architecture = "x86_64"
	n.Status.State = swarm.NodeStateReady
	n.Spec.Availability = swarm.NodeAvailabilityActive
	return n
}

// A node that matches but is down or drained runs nothing new either.
func TestPlacementOnNodeThatTakesNoTasks(t *testing.T) {
	down := placementNode("n3", "worker-gpu", "worker", map[string]string{"gpu": "true"})
	down.Status.State = swarm.NodeStateDown
	drained := placementNode("n4", "worker-old", "worker", nil)
	drained.Spec.Availability = swarm.NodeAvailabilityDrain
	nodes := []swarm.Node{placementNode("n1", "manager-1", "manager", nil), down, drained}

	ok, why := anyNodeMeets(nodes, []string{"node.labels.gpu == true"})
	if ok || !strings.Contains(why, "worker-gpu (down)") {
		t.Fatalf("node down: %v %s", ok, why)
	}
	ok, why = anyNodeMeets(nodes, []string{"node.hostname == worker-old"})
	if ok || !strings.Contains(why, "worker-old (drain)") {
		t.Fatalf("node em drain: %v %s", ok, why)
	}
	// Another node that matches and is up is enough.
	if ok, why := anyNodeMeets(nodes, []string{"node.role == worker"}); ok || !strings.Contains(why, "worker-gpu (down), worker-old (drain)") {
		t.Fatalf("só workers fora: %v %s", ok, why)
	}
	nodes = append(nodes, placementNode("n5", "worker-new", "worker", nil))
	if ok, why := anyNodeMeets(nodes, []string{"node.role == worker"}); !ok {
		t.Fatalf("um worker ativo basta: %s", why)
	}
}

func TestPlacementAgainstNodes(t *testing.T) {
	nodes := []swarm.Node{
		placementNode("n1", "manager-1", "manager", nil),
		placementNode("n2", "worker-sp", "worker", map[string]string{"zona": "sp", "ssd": "true"}),
	}
	for _, c := range []struct {
		cons []string
		ok   bool
	}{
		{[]string{"node.hostname == worker-sp"}, true},
		{[]string{"node.hostname==WORKER-SP"}, true}, // Docker ignores case
		{[]string{"node.hostname == worker-rj"}, false},
		{[]string{"node.role == manager", "node.hostname == worker-sp"}, false},
		{[]string{"node.role != manager"}, true},
		{[]string{"node.labels.zona == sp", "node.labels.ssd == true"}, true},
		{[]string{"node.labels.zona == rj"}, false},
		{[]string{"node.labels.gpu != true"}, true}, // a missing label is never equal
		{[]string{"node.platform.os == windows"}, false},
		{[]string{"node.hostname == ${NODE}"}, true}, // Docker resolves it
		{[]string{"node.unknown.field == x"}, true},  // not judged here
		{[]string{"node.id == n1", "node.role == manager"}, true},
	} {
		ok, why := anyNodeMeets(nodes, c.cons)
		if ok != c.ok {
			t.Errorf("%v: %v (%s), quero %v", c.cons, ok, why, c.ok)
		}
		if !ok && (!strings.Contains(why, "manager-1") || !strings.Contains(why, "worker-sp")) {
			t.Errorf("%v: o motivo deveria citar os nodes: %s", c.cons, why)
		}
	}
}

func TestAPIPathRefusesWhatItWouldDrop(t *testing.T) {
	simple := []byte("version: '3.8'\nservices:\n  web:\n    image: nginx\n    ports: ['80:80']\n    deploy:\n      replicas: 2\n")
	if got := apiUnsupported(simple); len(got) != 0 {
		t.Fatalf("compose simples: %v", got)
	}
	pinned := []byte("services:\n  web:\n    image: nginx\n    environment: {A: b}\n    deploy:\n      replicas: 1\n      placement:\n        constraints: [node.hostname == sp-1]\nnetworks:\n  front: {}\n")
	got := strings.Join(apiUnsupported(pinned), ",")
	for _, want := range []string{"web.deploy.placement", "web.environment", "networks"} {
		if !strings.Contains(got, want) {
			t.Errorf("deveria citar %s: %s", want, got)
		}
	}
}
