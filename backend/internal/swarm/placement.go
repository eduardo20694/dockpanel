package swarm

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/swarm"
	"github.com/docker/docker/client"
	"gopkg.in/yaml.v3"
)

// PlacementProblem is a service whose constraints no node of the cluster meets:
// docker stack deploy accepts it and the tasks stay pending, with no error.
type PlacementProblem struct {
	Service     string   `json:"service"`
	Constraints []string `json:"constraints"`
	Reason      string   `json:"reason"`
}

type placementFile struct {
	Services map[string]struct {
		Deploy struct {
			Placement struct {
				Constraints []string `yaml:"constraints"`
			} `yaml:"placement"`
		} `yaml:"deploy"`
	} `yaml:"services"`
}

// CheckPlacement reads deploy.placement.constraints of each service and tells
// which ones no node meets, such as a hostname typed wrong. Constraints with
// ${VAR} or a syntax it does not know are left for Docker to judge.
func CheckPlacement(ctx context.Context, cli *client.Client, compose []byte) ([]PlacementProblem, error) {
	var file placementFile
	if err := yaml.Unmarshal(compose, &file); err != nil {
		return nil, fmt.Errorf("compose inválido: %w", err)
	}
	var nodes []swarm.Node
	loaded := false
	var out []PlacementProblem
	names := make([]string, 0, len(file.Services))
	for name := range file.Services {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		cons := file.Services[name].Deploy.Placement.Constraints
		if len(cons) == 0 {
			continue
		}
		if !loaded {
			list, err := cli.NodeList(ctx, types.NodeListOptions{})
			if err != nil {
				return nil, err
			}
			nodes, loaded = list, true
		}
		if ok, why := anyNodeMeets(nodes, cons); !ok {
			out = append(out, PlacementProblem{Service: name, Constraints: cons, Reason: why})
		}
	}
	return out, nil
}

func anyNodeMeets(nodes []swarm.Node, cons []string) (bool, string) {
	var known, idle []string
	for _, n := range nodes {
		known = append(known, n.Description.Hostname)
		meets := true
		for _, c := range cons {
			ok, judged := nodeMeets(n, c)
			if !judged {
				return true, "" // something only Docker can judge
			}
			if !ok {
				meets = false
				break
			}
		}
		if !meets {
			continue
		}
		// A node that is down, drained or paused gets no new tasks: pinning
		// a service to it leaves the tasks pending just the same.
		if why := unavailable(n); why != "" {
			idle = append(idle, n.Description.Hostname+" ("+why+")")
			continue
		}
		return true, ""
	}
	sort.Strings(known)
	if len(idle) > 0 {
		sort.Strings(idle)
		return false, fmt.Sprintf("só %s atende %s, e não recebe tarefas agora", strings.Join(idle, ", "), strings.Join(cons, " e "))
	}
	return false, fmt.Sprintf("nenhum node atende %s (nodes: %s)", strings.Join(cons, " e "), strings.Join(known, ", "))
}

// unavailable says why a node takes no new tasks, or "" when it does.
func unavailable(n swarm.Node) string {
	if n.Status.State != swarm.NodeStateReady {
		return string(n.Status.State)
	}
	if n.Spec.Availability != "" && n.Spec.Availability != swarm.NodeAvailabilityActive {
		return string(n.Spec.Availability)
	}
	return ""
}

// nodeMeets evaluates one constraint ("node.hostname == web-1"). judged is
// false when the constraint uses something it does not evaluate.
func nodeMeets(n swarm.Node, c string) (ok, judged bool) {
	if strings.Contains(c, "$") {
		return true, false
	}
	op := "=="
	i := strings.Index(c, "==")
	if j := strings.Index(c, "!="); j >= 0 && (i < 0 || j < i) {
		op, i = "!=", j
	}
	if i < 0 {
		return true, false
	}
	key := strings.TrimSpace(c[:i])
	want := strings.TrimSpace(c[i+2:])
	var have string
	var found bool
	switch {
	case key == "node.id":
		have, found = n.ID, true
	case key == "node.hostname":
		have, found = n.Description.Hostname, true
	case key == "node.role":
		have, found = string(n.Spec.Role), true
	case key == "node.platform.os":
		have, found = n.Description.Platform.OS, true
	case key == "node.platform.arch":
		have, found = n.Description.Platform.Architecture, true
	case strings.HasPrefix(key, "node.labels."):
		have, found = n.Spec.Labels[strings.TrimPrefix(key, "node.labels.")]
	case strings.HasPrefix(key, "engine.labels."):
		have, found = n.Description.Engine.Labels[strings.TrimPrefix(key, "engine.labels.")]
	default:
		return true, false
	}
	// Docker compares names without case, and a missing label is never equal.
	eq := found && strings.EqualFold(have, want)
	if op == "==" {
		return eq, true
	}
	return !eq, true
}
