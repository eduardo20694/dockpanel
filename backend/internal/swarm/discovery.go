package swarm

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"dockerpilot/internal/dockerclient"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/swarm"
	"github.com/docker/docker/api/types/system"
	"github.com/docker/docker/client"
)

// Discovery runs on a Swarm manager and keeps one Dockpilot host per node
// of the cluster. Each node runs the Dockpilot agent as a global service;
// the manager's task list says which node each agent is on and its address
// on the overlay network, so no node is configured by hand. Nodes that
// join appear on the next scan; nodes that leave, drain or lose their
// agent go away.
type Discovery struct {
	Pool     *dockerclient.Pool
	Service  string // agent service, e.g. dockpilot_agent
	Network  string // overlay network of the agent; empty takes the first that is not ingress
	Port     int
	Key      string
	Interval time.Duration

	// Tests: dial rewrites an agent's DOCKER_HOST; ignoreSelf treats the
	// manager's own node like any other.
	dial       func(dockerHost string) string
	ignoreSelf bool

	scanMu sync.Mutex
	mu     sync.RWMutex
	state  DiscoveryState
	owned  map[string]string // host id -> node id, hosts this discovery added
	kick   chan struct{}
}

type DiscoveryState struct {
	Enabled      bool             `json:"enabled"`
	Manager      bool             `json:"manager"`
	ManagerHost  string           `json:"managerHost,omitempty"`
	Cluster      string           `json:"cluster,omitempty"`
	Service      string           `json:"service"`
	ServiceFound bool             `json:"serviceFound"`
	Keyed        bool             `json:"keyed"`
	Nodes        []DiscoveredNode `json:"nodes"`
	LastScan     time.Time        `json:"lastScan,omitempty"`
	Error        string           `json:"error,omitempty"`
}

type DiscoveredNode struct {
	ID           string            `json:"id"`
	Hostname     string            `json:"hostname"`
	Role         string            `json:"role"`
	Leader       bool              `json:"leader"`
	Reachability string            `json:"reachability,omitempty"`
	State        string            `json:"state"`
	Availability string            `json:"availability"`
	Addr         string            `json:"addr,omitempty"`
	Engine       string            `json:"engine,omitempty"`
	OS           string            `json:"os,omitempty"`
	Arch         string            `json:"arch,omitempty"`
	CPUs         float64           `json:"cpus,omitempty"`
	MemoryBytes  int64             `json:"memoryBytes,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
	Tasks        int               `json:"tasks"`
	// Agent: self (this manager, through its own socket), online, offline
	// (task running, no answer), starting, missing (no agent task).
	Agent     string `json:"agent"`
	AgentAddr string `json:"agentAddr,omitempty"`
	AgentErr  string `json:"agentError,omitempty"`
	HostID    string `json:"hostId,omitempty"`
}

// DiscoveryFromEnv: DOCKERPILOT_SWARM_DISCOVERY=0 turns it off;
// DOCKERPILOT_SWARM_AGENT names the agent service (default
// dockpilot_agent, the service "agent" of a stack "dockpilot").
func DiscoveryFromEnv(pool *dockerclient.Pool, key string) *Discovery {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("DOCKERPILOT_SWARM_DISCOVERY")))
	d := &Discovery{
		Pool:     pool,
		Service:  envOr("DOCKERPILOT_SWARM_AGENT", "dockpilot_agent"),
		Network:  strings.TrimSpace(os.Getenv("DOCKERPILOT_SWARM_AGENT_NETWORK")),
		Port:     9001,
		Key:      key,
		Interval: 20 * time.Second,
	}
	if p, err := strconv.Atoi(os.Getenv("DOCKERPILOT_SWARM_AGENT_PORT")); err == nil && p > 0 && p < 65536 {
		d.Port = p
	}
	d.state.Enabled = v != "0" && v != "false" && v != "off" && v != "nao" && v != "não"
	d.state.Service = d.Service
	d.state.Keyed = key != ""
	return d
}

func envOr(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

// Run scans now and then every Interval until ctx ends.
func (d *Discovery) Run(ctx context.Context) {
	if d == nil || !d.Enabled() {
		return
	}
	d.mu.Lock()
	if d.kick == nil {
		d.kick = make(chan struct{}, 1)
	}
	kick := d.kick
	d.mu.Unlock()
	interval := d.Interval
	if interval <= 0 {
		interval = 20 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		sctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		if err := d.Scan(sctx); err != nil && ctx.Err() == nil {
			log.Printf("swarm: descoberta de nodes: %v", err)
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-kick:
		}
	}
}

// Rescan asks the loop for a scan now.
func (d *Discovery) Rescan() {
	d.mu.RLock()
	k := d.kick
	d.mu.RUnlock()
	if k != nil {
		select {
		case k <- struct{}{}:
		default:
		}
	}
}

func (d *Discovery) Enabled() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.state.Enabled
}

// State is the last scan.
func (d *Discovery) State() DiscoveryState {
	d.mu.RLock()
	defer d.mu.RUnlock()
	st := d.state
	st.Nodes = append([]DiscoveredNode(nil), d.state.Nodes...)
	if st.Nodes == nil {
		st.Nodes = []DiscoveredNode{}
	}
	return st
}

func (d *Discovery) fail(err error) error {
	d.mu.Lock()
	d.state.Error = err.Error()
	d.state.LastScan = time.Now().UTC()
	d.mu.Unlock()
	return err
}

// manager finds a host of the pool that is a Swarm manager, the default
// one first. Hosts this discovery added are not candidates.
func (d *Discovery) manager(ctx context.Context) (string, *client.Client, system.Info, error) {
	hosts := d.Pool.List()
	def := d.Pool.DefaultID()
	sort.SliceStable(hosts, func(i, j int) bool { return hosts[i].ID == def && hosts[j].ID != def })
	var last error
	for _, h := range hosts {
		if h.Source == "swarm" {
			continue
		}
		c, err := d.Pool.Get(h.ID)
		if err != nil {
			continue
		}
		ictx, cancel := context.WithTimeout(ctx, 5*time.Second)
		info, err := c.CLI.Info(ictx)
		cancel()
		if err != nil {
			last = err
			continue
		}
		if info.Swarm.LocalNodeState == swarm.LocalNodeStateActive && info.Swarm.ControlAvailable {
			return h.ID, c.CLI, info, nil
		}
	}
	if last != nil {
		return "", nil, system.Info{}, fmt.Errorf("nenhum host respondeu como manager do Swarm: %w", last)
	}
	return "", nil, system.Info{}, nil
}

// Scan reads the cluster once and brings the pool in line with it.
func (d *Discovery) Scan(ctx context.Context) error {
	d.scanMu.Lock()
	defer d.scanMu.Unlock()
	hostID, cli, info, err := d.manager(ctx)
	if err != nil {
		return d.fail(err)
	}
	if cli == nil {
		// Not in a Swarm (or a worker): nothing to discover, and hosts
		// added before go away.
		d.apply(nil)
		d.mu.Lock()
		d.state.Manager, d.state.ManagerHost, d.state.Cluster, d.state.ServiceFound = false, "", "", false
		d.state.Nodes, d.state.Error, d.state.LastScan = nil, "", time.Now().UTC()
		d.mu.Unlock()
		return nil
	}
	nodes, err := cli.NodeList(ctx, types.NodeListOptions{})
	if err != nil {
		return d.fail(fmt.Errorf("listar nodes: %w", err))
	}
	serviceFound := true
	var agentTasks []swarm.Task
	if _, _, err := cli.ServiceInspectWithRaw(ctx, d.Service, types.ServiceInspectOptions{}); err != nil {
		if !client.IsErrNotFound(err) {
			return d.fail(fmt.Errorf("serviço %s: %w", d.Service, err))
		}
		serviceFound = false
	} else {
		agentTasks, err = cli.TaskList(ctx, types.TaskListOptions{Filters: filters.NewArgs(
			filters.Arg("service", d.Service), filters.Arg("desired-state", "running"))})
		if err != nil {
			return d.fail(fmt.Errorf("tarefas de %s: %w", d.Service, err))
		}
	}
	all, _ := cli.TaskList(ctx, types.TaskListOptions{Filters: filters.NewArgs(filters.Arg("desired-state", "running"))})
	perNode := map[string]int{}
	for _, t := range all {
		perNode[t.NodeID]++
	}

	self := info.Swarm.NodeID
	if d.ignoreSelf {
		self = ""
	}
	p := planDiscovery(nodes, agentTasks, self, hostID, d.Network, d.Port, d.Key, d.Pool.IsBaseline)
	for i := range p.nodes {
		p.nodes[i].Tasks = perNode[p.nodes[i].ID]
	}
	d.apply(p.hosts)

	// Ask each agent: a running task does not mean the node answers.
	var wg sync.WaitGroup
	for i := range p.nodes {
		n := &p.nodes[i]
		if n.Agent != "online" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := d.Pool.Get(n.HostID)
			if err == nil {
				pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
				_, err = c.CLI.Ping(pctx)
				cancel()
			}
			if err != nil {
				n.Agent, n.AgentErr = "offline", clip(err.Error(), 200)
			}
		}()
	}
	wg.Wait()

	d.mu.Lock()
	d.state.Manager, d.state.ManagerHost, d.state.Cluster = true, hostID, info.Swarm.Cluster.ID
	d.state.ServiceFound, d.state.Nodes, d.state.Error = serviceFound, p.nodes, ""
	d.state.LastScan = time.Now().UTC()
	d.mu.Unlock()
	return nil
}

// apply upserts the hosts of this scan and removes the ones it added
// before that are no longer in the cluster.
func (d *Discovery) apply(hosts []dockerclient.HostConfig) {
	d.mu.Lock()
	if d.owned == nil {
		d.owned = map[string]string{}
	}
	prev := d.owned
	d.owned = map[string]string{}
	d.mu.Unlock()

	current := map[string]dockerclient.HostConfig{}
	for _, h := range d.Pool.List() {
		current[h.ID] = h
	}
	keep := map[string]bool{}
	for _, h := range hosts {
		if d.dial != nil {
			h.DockerHost = d.dial(h.DockerHost)
		}
		keep[h.ID] = true
		if cur, ok := current[h.ID]; !ok || cur.DockerHost != h.DockerHost || cur.Label != h.Label || cur.NodeID != h.NodeID {
			if err := d.Pool.UpsertHost(h); err != nil {
				log.Printf("swarm: node %s: %v", h.Label, err)
				continue
			}
			if !ok {
				log.Printf("swarm: node %s entrou (%s)", h.Label, dockerclient.RedactHost(h.DockerHost))
			}
		}
		d.mu.Lock()
		d.owned[h.ID] = h.NodeID
		d.mu.Unlock()
	}
	for id := range prev {
		if !keep[id] {
			label := id
			if h, ok := current[id]; ok && h.Label != "" {
				label = h.Label
			}
			d.Pool.RemoveHost(id)
			log.Printf("swarm: node %s saiu", label)
		}
	}
	// Hosts from an earlier run of the server (none today: the pool is not
	// persisted with them) would carry Source swarm too.
	for id, h := range current {
		if h.Source == "swarm" && !keep[id] && prev[id] == "" {
			d.Pool.RemoveHost(id)
		}
	}
}

type discoveryPlan struct {
	nodes []DiscoveredNode
	hosts []dockerclient.HostConfig
}

var hostIDUnsafe = regexp.MustCompile(`[^a-z0-9-]+`)

// NodeHostID is the pool id of a node: node-<hostname>.
func NodeHostID(hostname, nodeID string) string {
	h := strings.Trim(hostIDUnsafe.ReplaceAllString(strings.ToLower(hostname), "-"), "-")
	if h == "" {
		h = strings.ToLower(nodeID)
		if len(h) > 12 {
			h = h[:12]
		}
	}
	if len(h) > 48 {
		h = strings.TrimRight(h[:48], "-")
	}
	return "node-" + h
}

// planDiscovery decides, from the manager's view, what each node is and
// which hosts the pool should have. Pure, so it is tested without a
// cluster.
func planDiscovery(nodes []swarm.Node, agentTasks []swarm.Task, selfID, selfHost, network string, port int, key string, taken func(string) bool) discoveryPlan {
	type agentInfo struct {
		addr  string
		state swarm.TaskState
	}
	agents := map[string]agentInfo{}
	for _, t := range agentTasks {
		if t.NodeID == "" {
			continue
		}
		a := agentInfo{state: t.Status.State, addr: taskAddr(t, network)}
		// Prefer the running task when a node has more than one (update).
		if cur, ok := agents[t.NodeID]; ok && cur.state == swarm.TaskStateRunning && a.state != swarm.TaskStateRunning {
			continue
		}
		agents[t.NodeID] = a
	}
	nodes = append([]swarm.Node(nil), nodes...)
	sort.Slice(nodes, func(i, j int) bool {
		ri, rj := nodes[i].Spec.Role == swarm.NodeRoleManager, nodes[j].Spec.Role == swarm.NodeRoleManager
		if ri != rj {
			return ri
		}
		return nodes[i].Description.Hostname < nodes[j].Description.Hostname
	})
	used := map[string]bool{}
	var out discoveryPlan
	for _, n := range nodes {
		v := DiscoveredNode{
			ID: n.ID, Hostname: n.Description.Hostname, Role: string(n.Spec.Role),
			State: string(n.Status.State), Availability: string(n.Spec.Availability), Addr: n.Status.Addr,
			Engine: n.Description.Engine.EngineVersion, OS: n.Description.Platform.OS, Arch: n.Description.Platform.Architecture,
			CPUs: float64(n.Description.Resources.NanoCPUs) / 1e9, MemoryBytes: n.Description.Resources.MemoryBytes,
			Labels: n.Spec.Labels,
		}
		if n.ManagerStatus != nil {
			v.Leader = n.ManagerStatus.Leader
			v.Reachability = string(n.ManagerStatus.Reachability)
			if v.Addr == "" || v.Addr == "0.0.0.0" {
				if h, _, err := net.SplitHostPort(n.ManagerStatus.Addr); err == nil {
					v.Addr = h
				}
			}
		}
		a, hasAgent := agents[n.ID]
		switch {
		case n.ID == selfID:
			v.Agent, v.HostID = "self", selfHost
		case !hasAgent:
			v.Agent = "missing"
		case a.state != swarm.TaskStateRunning:
			v.Agent = "starting"
			v.AgentErr = "tarefa do agente em " + string(a.state)
		case a.addr == "":
			v.Agent = "offline"
			v.AgentErr = "a tarefa do agente não tem endereço na rede overlay"
		case n.Status.State != swarm.NodeStateReady:
			v.Agent = "offline"
			v.AgentErr = "node " + string(n.Status.State)
		default:
			id := NodeHostID(n.Description.Hostname, n.ID)
			if used[id] || (taken != nil && taken(id)) {
				short := n.ID
				if len(short) > 6 {
					short = short[:6]
				}
				id += "-" + strings.ToLower(short)
			}
			used[id] = true
			v.Agent, v.AgentAddr, v.HostID = "online", a.addr, id
			dockerHost := "tcp://" + net.JoinHostPort(a.addr, strconv.Itoa(port))
			if key != "" {
				dockerHost += "/" + key
			}
			label := n.Description.Hostname
			if label == "" {
				label = n.ID
			}
			out.hosts = append(out.hosts, dockerclient.HostConfig{
				ID: id, Label: label, Kind: "auto", DockerHost: dockerHost, Source: "swarm", NodeID: n.ID,
			})
		}
		out.nodes = append(out.nodes, v)
	}
	return out
}

// taskAddr is the task's address on the agent network (never ingress).
func taskAddr(t swarm.Task, network string) string {
	for _, att := range t.NetworksAttachments {
		if att.Network.Spec.Ingress || att.Network.Spec.Name == "ingress" {
			continue
		}
		if network != "" && att.Network.Spec.Name != network && att.Network.ID != network {
			continue
		}
		for _, a := range att.Addresses {
			ip := a
			if i := strings.IndexByte(ip, '/'); i >= 0 {
				ip = ip[:i]
			}
			if net.ParseIP(ip) != nil {
				return ip
			}
		}
	}
	return ""
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
