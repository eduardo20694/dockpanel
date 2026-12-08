package swarm

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/swarm"
	"github.com/docker/docker/client"
	"gopkg.in/yaml.v3"
)

// StackLabel is the label docker stack deploy puts on everything it creates.
const StackLabel = "com.docker.stack.namespace"

// The compose written here follows the fields docker stack deploy reads, in
// the order people write them, so a stack deployed elsewhere (Portainer, the
// CLI) can be opened, edited and deployed again from the panel.
type genFile struct {
	Version  string                `yaml:"version"`
	Services map[string]genService `yaml:"services"`
	Networks map[string]genTop     `yaml:"networks,omitempty"`
	Volumes  map[string]genTop     `yaml:"volumes,omitempty"`
	Secrets  map[string]genTop     `yaml:"secrets,omitempty"`
	Configs  map[string]genTop     `yaml:"configs,omitempty"`
}

type genTop struct {
	External   bool              `yaml:"external,omitempty"`
	Name       string            `yaml:"name,omitempty"`
	Driver     string            `yaml:"driver,omitempty"`
	Attachable bool              `yaml:"attachable,omitempty"`
	Internal   bool              `yaml:"internal,omitempty"`
	DriverOpts map[string]string `yaml:"driver_opts,omitempty"`
	Labels     map[string]string `yaml:"labels,omitempty"`
}

type genService struct {
	Image           string            `yaml:"image"`
	Hostname        string            `yaml:"hostname,omitempty"`
	Entrypoint      []string          `yaml:"entrypoint,omitempty"`
	Command         []string          `yaml:"command,omitempty"`
	WorkingDir      string            `yaml:"working_dir,omitempty"`
	User            string            `yaml:"user,omitempty"`
	Environment     map[string]string `yaml:"environment,omitempty"`
	Ports           []genPort         `yaml:"ports,omitempty"`
	Networks        any               `yaml:"networks,omitempty"`
	Volumes         []any             `yaml:"volumes,omitempty"`
	Secrets         []genRef          `yaml:"secrets,omitempty"`
	Configs         []genRef          `yaml:"configs,omitempty"`
	Healthcheck     *genHealth        `yaml:"healthcheck,omitempty"`
	Labels          map[string]string `yaml:"labels,omitempty"`
	ExtraHosts      []string          `yaml:"extra_hosts,omitempty"`
	DNS             []string          `yaml:"dns,omitempty"`
	DNSSearch       []string          `yaml:"dns_search,omitempty"`
	CapAdd          []string          `yaml:"cap_add,omitempty"`
	CapDrop         []string          `yaml:"cap_drop,omitempty"`
	Sysctls         map[string]string `yaml:"sysctls,omitempty"`
	Ulimits         map[string]any    `yaml:"ulimits,omitempty"`
	Init            *bool             `yaml:"init,omitempty"`
	ReadOnly        bool              `yaml:"read_only,omitempty"`
	TTY             bool              `yaml:"tty,omitempty"`
	StdinOpen       bool              `yaml:"stdin_open,omitempty"`
	StopSignal      string            `yaml:"stop_signal,omitempty"`
	StopGracePeriod string            `yaml:"stop_grace_period,omitempty"`
	Logging         *genLogging       `yaml:"logging,omitempty"`
	Deploy          genDeploy         `yaml:"deploy"`
}

type genPort struct {
	Target    uint32 `yaml:"target"`
	Published uint32 `yaml:"published,omitempty"`
	Protocol  string `yaml:"protocol,omitempty"`
	Mode      string `yaml:"mode,omitempty"`
}

type genRef struct {
	Source string `yaml:"source"`
	Target string `yaml:"target,omitempty"`
	UID    string `yaml:"uid,omitempty"`
	GID    string `yaml:"gid,omitempty"`
	Mode   *int   `yaml:"mode,omitempty"`
}

type genHealth struct {
	Test        []string `yaml:"test,omitempty"`
	Interval    string   `yaml:"interval,omitempty"`
	Timeout     string   `yaml:"timeout,omitempty"`
	Retries     int      `yaml:"retries,omitempty"`
	StartPeriod string   `yaml:"start_period,omitempty"`
	Disable     bool     `yaml:"disable,omitempty"`
}

type genLogging struct {
	Driver  string            `yaml:"driver,omitempty"`
	Options map[string]string `yaml:"options,omitempty"`
}

type genDeploy struct {
	Mode           string            `yaml:"mode,omitempty"`
	Replicas       *uint64           `yaml:"replicas,omitempty"`
	EndpointMode   string            `yaml:"endpoint_mode,omitempty"`
	Placement      *genPlacement     `yaml:"placement,omitempty"`
	Resources      *genResources     `yaml:"resources,omitempty"`
	RestartPolicy  *genRestart       `yaml:"restart_policy,omitempty"`
	UpdateConfig   *genUpdate        `yaml:"update_config,omitempty"`
	RollbackConfig *genUpdate        `yaml:"rollback_config,omitempty"`
	Labels         map[string]string `yaml:"labels,omitempty"`
}

type genPlacement struct {
	Constraints        []string            `yaml:"constraints,omitempty"`
	Preferences        []map[string]string `yaml:"preferences,omitempty"`
	MaxReplicasPerNode uint64              `yaml:"max_replicas_per_node,omitempty"`
}

type genResources struct {
	Limits       *genLimit `yaml:"limits,omitempty"`
	Reservations *genLimit `yaml:"reservations,omitempty"`
}

type genLimit struct {
	CPUs   string `yaml:"cpus,omitempty"`
	Memory string `yaml:"memory,omitempty"`
	Pids   int64  `yaml:"pids,omitempty"`
}

type genRestart struct {
	Condition   string  `yaml:"condition,omitempty"`
	Delay       string  `yaml:"delay,omitempty"`
	MaxAttempts *uint64 `yaml:"max_attempts,omitempty"`
	Window      string  `yaml:"window,omitempty"`
}

type genUpdate struct {
	Parallelism     uint64  `yaml:"parallelism"`
	Delay           string  `yaml:"delay,omitempty"`
	FailureAction   string  `yaml:"failure_action,omitempty"`
	Monitor         string  `yaml:"monitor,omitempty"`
	MaxFailureRatio float32 `yaml:"max_failure_ratio,omitempty"`
	Order           string  `yaml:"order,omitempty"`
}

// StackServices returns the services of a stack, by its label.
func StackServices(ctx context.Context, cli *client.Client, stack string) ([]swarm.Service, error) {
	f := filters.NewArgs(filters.Arg("label", StackLabel+"="+stack))
	return cli.ServiceList(ctx, types.ServiceListOptions{Filters: f})
}

// ComposeFromServices writes the compose of a running stack from its service
// specs. What cannot be read back is said in the notes: secret and config
// contents (they become external, by name) and ${VAR} that were already
// resolved when the stack was deployed.
func ComposeFromServices(ctx context.Context, cli *client.Client, stack string) (string, []string, error) {
	svcs, err := StackServices(ctx, cli, stack)
	if err != nil {
		return "", nil, err
	}
	if len(svcs) == 0 {
		return "", nil, fmt.Errorf("a stack %s não tem serviços neste Swarm", stack)
	}
	g := generator{ctx: ctx, cli: cli, stack: stack, prefix: stack + "_", nets: map[string]string{}}
	file := genFile{Version: "3.8", Services: map[string]genService{}}
	for _, s := range svcs {
		name := strings.TrimPrefix(s.Spec.Name, g.prefix)
		file.Services[name] = g.service(name, s.Spec, &file)
	}
	// Only on the stack's default network: that is what compose does by
	// itself, so it is left implicit as people write it.
	usesDefault := false
	for name, svc := range file.Services {
		if list, ok := svc.Networks.([]string); ok && len(list) == 1 && list[0] == "default" {
			svc.Networks = nil
			file.Services[name] = svc
			continue
		}
		switch n := svc.Networks.(type) {
		case []string:
			for _, k := range n {
				usesDefault = usesDefault || k == "default"
			}
		case map[string]any:
			_, has := n["default"]
			usesDefault = usesDefault || has
		}
	}
	if top, ok := file.Networks["default"]; ok && !usesDefault && !top.External {
		delete(file.Networks, "default")
	}
	var b strings.Builder
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(file); err != nil {
		return "", nil, err
	}
	_ = enc.Close()
	notes := []string{"Gerado a partir dos serviços que estão rodando: confira antes de aplicar."}
	if g.secrets {
		notes = append(notes, "Secrets e configs entram como external, pelo nome que já existe no Swarm: o conteúdo não é lido de volta.")
	}
	if g.env {
		notes = append(notes, "Variáveis aparecem com o valor em uso; um ${VAR} do compose original já veio resolvido.")
	}
	return b.String(), notes, nil
}

type generator struct {
	ctx     context.Context
	cli     *client.Client
	stack   string
	prefix  string
	nets    map[string]string // network ID → key in the compose
	secrets bool
	env     bool
}

// esc keeps a literal $ from being read as interpolation by docker stack deploy.
func esc(s string) string { return strings.ReplaceAll(s, "$", "$$") }

func escAll(list []string) []string {
	if len(list) == 0 {
		return nil
	}
	out := make([]string, len(list))
	for i, s := range list {
		out[i] = esc(s)
	}
	return out
}

func userLabels(in map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		if strings.HasPrefix(k, "com.docker.stack.") {
			continue
		}
		out[k] = esc(v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// imageRef drops the digest docker stack deploy pins, keeping the tag people wrote.
func imageRef(image string) string {
	if i := strings.Index(image, "@sha256:"); i > 0 {
		return image[:i]
	}
	return image
}

func dur(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	return d.String()
}

func durPtr(d *time.Duration) string {
	if d == nil {
		return ""
	}
	return dur(*d)
}

func cpus(nano int64) string {
	if nano <= 0 {
		return ""
	}
	return strconv.FormatFloat(float64(nano)/1e9, 'f', -1, 64)
}

func bytesOf(n int64) string {
	switch {
	case n <= 0:
		return ""
	case n%(1<<30) == 0:
		return fmt.Sprintf("%dG", n>>30)
	case n%(1<<20) == 0:
		return fmt.Sprintf("%dM", n>>20)
	case n%(1<<10) == 0:
		return fmt.Sprintf("%dK", n>>10)
	}
	return strconv.FormatInt(n, 10)
}

func (g *generator) service(short string, spec swarm.ServiceSpec, file *genFile) genService {
	ts := spec.TaskTemplate
	cs := ts.ContainerSpec
	if cs == nil {
		cs = &swarm.ContainerSpec{}
	}
	out := genService{
		Image:      imageRef(cs.Image),
		Hostname:   esc(cs.Hostname),
		Entrypoint: escAll(cs.Command),
		Command:    escAll(cs.Args),
		WorkingDir: esc(cs.Dir),
		User:       esc(cs.User),
		Labels:     userLabels(cs.Labels),
		CapAdd:     cs.CapabilityAdd,
		CapDrop:    cs.CapabilityDrop,
		Init:       cs.Init,
		ReadOnly:   cs.ReadOnly,
		TTY:        cs.TTY,
		StdinOpen:  cs.OpenStdin,
		StopSignal: cs.StopSignal,
	}
	out.StopGracePeriod = durPtr(cs.StopGracePeriod)
	if len(cs.Env) > 0 {
		g.env = true
		out.Environment = map[string]string{}
		for _, kv := range cs.Env {
			k, v, _ := strings.Cut(kv, "=")
			out.Environment[k] = esc(v)
		}
	}
	if len(cs.Sysctls) > 0 {
		out.Sysctls = cs.Sysctls
	}
	if len(cs.Ulimits) > 0 {
		out.Ulimits = map[string]any{}
		for _, u := range cs.Ulimits {
			if u.Soft == u.Hard {
				out.Ulimits[u.Name] = u.Soft
			} else {
				out.Ulimits[u.Name] = map[string]int64{"soft": u.Soft, "hard": u.Hard}
			}
		}
	}
	// The spec keeps extra hosts as "IP name [alias…]"; compose writes "name:IP".
	for _, h := range cs.Hosts {
		f := strings.Fields(h)
		for _, name := range f[1:] {
			out.ExtraHosts = append(out.ExtraHosts, name+":"+f[0])
		}
	}
	if d := cs.DNSConfig; d != nil {
		out.DNS, out.DNSSearch = d.Nameservers, d.Search
	}
	if h := cs.Healthcheck; h != nil {
		if len(h.Test) == 1 && h.Test[0] == "NONE" {
			out.Healthcheck = &genHealth{Disable: true}
		} else {
			out.Healthcheck = &genHealth{Test: escAll(h.Test), Interval: dur(h.Interval), Timeout: dur(h.Timeout), Retries: h.Retries, StartPeriod: dur(h.StartPeriod)}
		}
	}
	for _, m := range cs.Mounts {
		out.Volumes = append(out.Volumes, g.mount(m, file))
	}
	for _, s := range cs.Secrets {
		if s == nil {
			continue
		}
		g.secrets = true
		ref := g.ref(s.SecretName, &file.Secrets)
		if s.File != nil {
			ref = fileRef(ref, s.File.Name, s.File.UID, s.File.GID, uint32(s.File.Mode), 0o444)
		}
		out.Secrets = append(out.Secrets, ref)
	}
	for _, c := range cs.Configs {
		if c == nil {
			continue
		}
		g.secrets = true
		ref := g.ref(c.ConfigName, &file.Configs)
		if c.File != nil {
			ref = fileRef(ref, c.File.Name, c.File.UID, c.File.GID, uint32(c.File.Mode), 0o444)
		}
		out.Configs = append(out.Configs, ref)
	}
	out.Networks = g.networks(short, ts.Networks, file)
	if ld := ts.LogDriver; ld != nil && ld.Name != "" {
		out.Logging = &genLogging{Driver: ld.Name, Options: ld.Options}
	}
	if ep := spec.EndpointSpec; ep != nil {
		if ep.Mode == swarm.ResolutionModeDNSRR {
			out.Deploy.EndpointMode = "dnsrr"
		}
		for _, p := range ep.Ports {
			gp := genPort{Target: p.TargetPort, Published: p.PublishedPort}
			if p.Protocol != "" && p.Protocol != swarm.PortConfigProtocolTCP {
				gp.Protocol = string(p.Protocol)
			}
			if p.PublishMode == swarm.PortConfigPublishModeHost {
				gp.Mode = "host"
			}
			out.Ports = append(out.Ports, gp)
		}
	}
	d := &out.Deploy
	switch m := spec.Mode; {
	case m.Global != nil:
		d.Mode = "global"
	case m.ReplicatedJob != nil:
		d.Mode = "replicated-job"
	case m.GlobalJob != nil:
		d.Mode = "global-job"
	case m.Replicated != nil && m.Replicated.Replicas != nil:
		d.Replicas = m.Replicated.Replicas
	}
	if p := ts.Placement; p != nil && (len(p.Constraints) > 0 || len(p.Preferences) > 0 || p.MaxReplicas > 0) {
		gp := &genPlacement{Constraints: escAll(p.Constraints), MaxReplicasPerNode: p.MaxReplicas}
		for _, pref := range p.Preferences {
			if pref.Spread != nil {
				gp.Preferences = append(gp.Preferences, map[string]string{"spread": pref.Spread.SpreadDescriptor})
			}
		}
		d.Placement = gp
	}
	if r := ts.Resources; r != nil {
		res := &genResources{}
		if l := r.Limits; l != nil && (l.NanoCPUs > 0 || l.MemoryBytes > 0 || l.Pids > 0) {
			res.Limits = &genLimit{CPUs: cpus(l.NanoCPUs), Memory: bytesOf(l.MemoryBytes), Pids: l.Pids}
		}
		if l := r.Reservations; l != nil && (l.NanoCPUs > 0 || l.MemoryBytes > 0) {
			res.Reservations = &genLimit{CPUs: cpus(l.NanoCPUs), Memory: bytesOf(l.MemoryBytes)}
		}
		if res.Limits != nil || res.Reservations != nil {
			d.Resources = res
		}
	}
	if rp := ts.RestartPolicy; rp != nil {
		d.RestartPolicy = &genRestart{Condition: string(rp.Condition), Delay: durPtr(rp.Delay), MaxAttempts: rp.MaxAttempts, Window: durPtr(rp.Window)}
		if rp.MaxAttempts != nil && *rp.MaxAttempts == 0 {
			d.RestartPolicy.MaxAttempts = nil
		}
	}
	d.UpdateConfig = genUpdateOf(spec.UpdateConfig)
	d.RollbackConfig = genUpdateOf(spec.RollbackConfig)
	d.Labels = userLabels(spec.Labels)
	return out
}

func genUpdateOf(u *swarm.UpdateConfig) *genUpdate {
	if u == nil {
		return nil
	}
	return &genUpdate{Parallelism: u.Parallelism, Delay: dur(u.Delay), FailureAction: u.FailureAction, Monitor: dur(u.Monitor), MaxFailureRatio: u.MaxFailureRatio, Order: u.Order}
}

func fileRef(ref genRef, target, uid, gid string, mode, defaultMode uint32) genRef {
	if target != "" && target != ref.Source {
		ref.Target = target
	}
	if uid != "" && uid != "0" {
		ref.UID = uid
	}
	if gid != "" && gid != "0" {
		ref.GID = gid
	}
	if mode != 0 && mode != defaultMode {
		m := int(mode)
		ref.Mode = &m
	}
	return ref
}

// ref declares a secret or config as external under the name it has in the
// Swarm, keyed without the stack prefix as the original compose had it.
func (g *generator) ref(name string, top *map[string]genTop) genRef {
	key := strings.TrimPrefix(name, g.prefix)
	if *top == nil {
		*top = map[string]genTop{}
	}
	entry := genTop{External: true}
	if key != name {
		entry.Name = name
	}
	(*top)[key] = entry
	return genRef{Source: key}
}

func (g *generator) mount(m mount.Mount, file *genFile) any {
	ro := ""
	if m.ReadOnly {
		ro = ":ro"
	}
	switch m.Type {
	case mount.TypeBind:
		return esc(m.Source) + ":" + m.Target + ro
	case mount.TypeTmpfs:
		long := map[string]any{"type": "tmpfs", "target": m.Target}
		if m.TmpfsOptions != nil && m.TmpfsOptions.SizeBytes > 0 {
			long["tmpfs"] = map[string]int64{"size": m.TmpfsOptions.SizeBytes}
		}
		return long
	case mount.TypeVolume:
		if m.Source == "" {
			return m.Target
		}
		key := m.Source
		top := genTop{}
		if strings.HasPrefix(m.Source, g.prefix) {
			key = strings.TrimPrefix(m.Source, g.prefix)
			if o := m.VolumeOptions; o != nil {
				if o.DriverConfig != nil && o.DriverConfig.Name != "" && o.DriverConfig.Name != "local" {
					top.Driver = o.DriverConfig.Name
				}
				if o.DriverConfig != nil && len(o.DriverConfig.Options) > 0 {
					top.DriverOpts = o.DriverConfig.Options
				}
				top.Labels = userLabels(o.Labels)
			}
		} else {
			top.External = true
		}
		if file.Volumes == nil {
			file.Volumes = map[string]genTop{}
		}
		file.Volumes[key] = top
		if m.VolumeOptions != nil && m.VolumeOptions.NoCopy {
			return map[string]any{"type": "volume", "source": key, "target": m.Target, "read_only": m.ReadOnly, "volume": map[string]bool{"nocopy": true}}
		}
		return key + ":" + m.Target + ro
	}
	return map[string]any{"type": string(m.Type), "source": m.Source, "target": m.Target, "read_only": m.ReadOnly}
}

// networks names each attachment: networks of the stack keep their short
// name, the rest become external.
func (g *generator) networks(short string, list []swarm.NetworkAttachmentConfig, file *genFile) any {
	if len(list) == 0 {
		return nil
	}
	keys := []string{}
	aliases := map[string][]string{}
	for _, n := range list {
		key, ok := g.nets[n.Target]
		if !ok {
			key = g.network(n.Target, file)
			g.nets[n.Target] = key
		}
		keys = append(keys, key)
		var own []string
		for _, a := range n.Aliases {
			// docker stack deploy adds the service's short name as an alias itself.
			if a != "" && !strings.EqualFold(a, short) {
				own = append(own, a)
			}
		}
		if len(own) > 0 {
			aliases[key] = own
		}
	}
	sort.Strings(keys)
	if len(aliases) == 0 {
		return keys
	}
	long := map[string]any{}
	for _, k := range keys {
		if a, ok := aliases[k]; ok {
			long[k] = map[string][]string{"aliases": a}
		} else {
			long[k] = nil
		}
	}
	return long
}

func (g *generator) network(target string, file *genFile) string {
	if file.Networks == nil {
		file.Networks = map[string]genTop{}
	}
	nw, err := g.cli.NetworkInspect(g.ctx, target, types.NetworkInspectOptions{})
	if err != nil {
		file.Networks[target] = genTop{External: true}
		return target
	}
	if nw.Labels[StackLabel] == g.stack && strings.HasPrefix(nw.Name, g.prefix) {
		key := strings.TrimPrefix(nw.Name, g.prefix)
		top := genTop{Attachable: nw.Attachable, Internal: nw.Internal, Labels: userLabels(nw.Labels)}
		if nw.Driver != "" && nw.Driver != "overlay" {
			top.Driver = nw.Driver
		}
		if len(nw.Options) > 0 {
			opts := map[string]string{}
			for k, v := range nw.Options {
				// Set by the engine for every overlay network.
				if k == "com.docker.network.driver.overlay.vxlanid_list" {
					continue
				}
				opts[k] = v
			}
			if len(opts) > 0 {
				top.DriverOpts = opts
			}
		}
		file.Networks[key] = top
		return key
	}
	file.Networks[nw.Name] = genTop{External: true}
	return nw.Name
}
