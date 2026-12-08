// Package swarm opera um Docker Swarm pela Engine API: serviços, stacks,
// nós, secrets, configs, escala, rolling update, rollback, tasks e logs.
package swarm

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/docker/docker/api/types/swarm"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
	"gopkg.in/yaml.v3"
)

type NodeView struct {
	ID           string `json:"id"`
	Hostname     string `json:"hostname"`
	Role         string `json:"role"`
	State        string `json:"state"`
	Availability string `json:"availability"`
	Leader       bool   `json:"leader"`
	Engine       string `json:"engine"`
}

type ServiceView struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Image     string   `json:"image"`
	Stack     string   `json:"stack,omitempty"`
	Mode      string   `json:"mode"`
	Replicas  uint64   `json:"replicas"`
	Running   uint64   `json:"running"`
	Ports     []string `json:"ports"`
	UpdatedAt string   `json:"updatedAt,omitempty"`
}

type TaskView struct {
	ID      string `json:"id"`
	Slot    int    `json:"slot"`
	NodeID  string `json:"nodeId"`
	State   string `json:"state"`
	Desired string `json:"desired"`
	Error   string `json:"error,omitempty"`
	Image   string `json:"image,omitempty"`
}

type Named struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	CreatedAt string `json:"createdAt,omitempty"`
}

type StackView struct {
	Name     string   `json:"name"`
	Services []string `json:"services"`
}

func Active(ctx context.Context, cli *client.Client) error {
	info, err := cli.Info(ctx)
	if err != nil {
		return err
	}
	state := info.Swarm.LocalNodeState
	if state != swarm.LocalNodeStateActive {
		return fmt.Errorf("este ambiente não tem Swarm ativo")
	}
	if !info.Swarm.ControlAvailable {
		return fmt.Errorf("este nó é worker: a gestão do Swarm fica no manager")
	}
	return nil
}

func ListNodes(ctx context.Context, cli *client.Client) ([]NodeView, error) {
	nodes, err := cli.NodeList(ctx, types.NodeListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]NodeView, 0, len(nodes))
	for _, n := range nodes {
		v := NodeView{
			ID: n.ID, Hostname: n.Description.Hostname, Role: string(n.Spec.Role),
			State: string(n.Status.State), Availability: string(n.Spec.Availability),
			Engine: n.Description.Engine.EngineVersion,
		}
		if n.ManagerStatus != nil {
			v.Leader = n.ManagerStatus.Leader
		}
		out = append(out, v)
	}
	return out, nil
}

func ListServices(ctx context.Context, cli *client.Client) ([]ServiceView, error) {
	list, err := cli.ServiceList(ctx, types.ServiceListOptions{Status: true})
	if err != nil {
		return nil, err
	}
	out := make([]ServiceView, 0, len(list))
	for _, s := range list {
		out = append(out, serviceView(s))
	}
	return out, nil
}

func serviceView(s swarm.Service) ServiceView {
	v := ServiceView{
		ID: s.ID, Name: s.Spec.Name, UpdatedAt: s.UpdatedAt.UTC().Format(time.RFC3339),
		Stack: s.Spec.Labels["com.docker.stack.namespace"],
	}
	if s.Spec.TaskTemplate.ContainerSpec != nil {
		v.Image = s.Spec.TaskTemplate.ContainerSpec.Image
	}
	if s.Spec.Mode.Replicated != nil && s.Spec.Mode.Replicated.Replicas != nil {
		v.Mode = "replicated"
		v.Replicas = *s.Spec.Mode.Replicated.Replicas
	} else if s.Spec.Mode.Global != nil {
		v.Mode = "global"
	} else {
		v.Mode = "job"
	}
	if s.ServiceStatus != nil {
		v.Running = s.ServiceStatus.RunningTasks
		if s.ServiceStatus.DesiredTasks > 0 {
			v.Replicas = s.ServiceStatus.DesiredTasks
		}
	}
	if s.Endpoint.Spec.Ports != nil {
		for _, p := range s.Endpoint.Spec.Ports {
			v.Ports = append(v.Ports, fmt.Sprintf("%d->%d/%s", p.PublishedPort, p.TargetPort, p.Protocol))
		}
	}
	if v.Ports == nil {
		v.Ports = []string{}
	}
	return v
}

func inspect(ctx context.Context, cli *client.Client, name string) (swarm.Service, error) {
	svc, _, err := cli.ServiceInspectWithRaw(ctx, name, types.ServiceInspectOptions{})
	return svc, err
}

func Scale(ctx context.Context, cli *client.Client, name string, replicas uint64) error {
	return update(ctx, cli, name, types.ServiceUpdateOptions{}, func(svc *swarm.Service) error {
		if svc.Spec.Mode.Replicated == nil {
			return fmt.Errorf("serviço %s não é replicated", name)
		}
		svc.Spec.Mode.Replicated.Replicas = &replicas
		return nil
	})
}

func UpdateImage(ctx context.Context, cli *client.Client, name, image string) error {
	return update(ctx, cli, name, types.ServiceUpdateOptions{QueryRegistry: true}, func(svc *swarm.Service) error {
		if svc.Spec.TaskTemplate.ContainerSpec == nil {
			return fmt.Errorf("serviço sem container")
		}
		svc.Spec.TaskTemplate.ContainerSpec.Image = image
		svc.Spec.TaskTemplate.ForceUpdate++
		if svc.Spec.UpdateConfig == nil {
			svc.Spec.UpdateConfig = &swarm.UpdateConfig{Parallelism: 1, Order: "start-first"}
		}
		if svc.Spec.RollbackConfig == nil {
			svc.Spec.RollbackConfig = &swarm.UpdateConfig{Parallelism: 1, Order: "stop-first"}
		}
		return nil
	})
}

func Rollback(ctx context.Context, cli *client.Client, name string) error {
	return update(ctx, cli, name, types.ServiceUpdateOptions{Rollback: "previous"}, func(*swarm.Service) error { return nil })
}

// update reads the service, applies change and sends it with the version it
// read. The manager bumps that version on its own while a rollout moves, so
// "update out of sequence" means the read went stale: read again and retry.
func update(ctx context.Context, cli *client.Client, name string, opt types.ServiceUpdateOptions, change func(*swarm.Service) error) error {
	var err error
	for attempt := 1; attempt <= 5; attempt++ {
		var svc swarm.Service
		if svc, err = inspect(ctx, cli, name); err != nil {
			return err
		}
		if err = change(&svc); err != nil {
			return err
		}
		var resp swarm.ServiceUpdateResponse
		resp, err = cli.ServiceUpdate(ctx, svc.ID, svc.Version, svc.Spec, opt)
		if err == nil {
			if len(resp.Warnings) > 0 {
				return fmt.Errorf("%s", strings.Join(resp.Warnings, "; "))
			}
			return nil
		}
		if !strings.Contains(err.Error(), "update out of sequence") {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt) * 150 * time.Millisecond):
		}
	}
	return err
}

func Tasks(ctx context.Context, cli *client.Client, name string) ([]TaskView, error) {
	f := filters.NewArgs()
	f.Add("service", name)
	list, err := cli.TaskList(ctx, types.TaskListOptions{Filters: f})
	if err != nil {
		return nil, err
	}
	out := make([]TaskView, 0, len(list))
	for _, t := range list {
		v := TaskView{ID: t.ID, Slot: t.Slot, NodeID: t.NodeID, State: string(t.Status.State), Desired: string(t.DesiredState), Error: t.Status.Err}
		if t.Spec.ContainerSpec != nil {
			v.Image = t.Spec.ContainerSpec.Image
		}
		out = append(out, v)
	}
	return out, nil
}

// maxServiceLogBytes bounds what one service-logs call reads into memory.
const maxServiceLogBytes = 4 << 20

func Logs(ctx context.Context, cli *client.Client, name, tail string) (string, error) {
	n, err := strconv.Atoi(strings.TrimSpace(tail))
	if err != nil || n <= 0 {
		n = 100
	}
	if n > 5000 {
		n = 5000
	}
	rc, err := cli.ServiceLogs(ctx, name, container.LogsOptions{ShowStdout: true, ShowStderr: true, Tail: strconv.Itoa(n), Timestamps: true})
	if err != nil {
		return "", err
	}
	defer rc.Close()
	limited := io.LimitReader(rc, maxServiceLogBytes)
	var buf bytes.Buffer
	if _, err := stdcopy.StdCopy(&buf, &buf, limited); err != nil && err != io.EOF {
		raw, _ := io.ReadAll(limited)
		if buf.Len() == 0 && len(raw) > 0 {
			return string(raw), nil
		}
	}
	return buf.String(), nil
}

func ListSecrets(ctx context.Context, cli *client.Client) ([]Named, error) {
	list, err := cli.SecretList(ctx, types.SecretListOptions{})
	if err != nil {
		return nil, err
	}
	return namedSecrets(list), nil
}

func CreateSecret(ctx context.Context, cli *client.Client, name string, data []byte) (string, error) {
	res, err := cli.SecretCreate(ctx, swarm.SecretSpec{Annotations: swarm.Annotations{Name: name}, Data: data})
	if err != nil {
		return "", err
	}
	return res.ID, nil
}

func RemoveSecret(ctx context.Context, cli *client.Client, id string) error {
	return cli.SecretRemove(ctx, id)
}

func ListConfigs(ctx context.Context, cli *client.Client) ([]Named, error) {
	list, err := cli.ConfigList(ctx, types.ConfigListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]Named, 0, len(list))
	for _, c := range list {
		out = append(out, Named{ID: c.ID, Name: c.Spec.Name, CreatedAt: c.CreatedAt.UTC().Format(time.RFC3339)})
	}
	return out, nil
}

func CreateConfig(ctx context.Context, cli *client.Client, name string, data []byte) (string, error) {
	res, err := cli.ConfigCreate(ctx, swarm.ConfigSpec{Annotations: swarm.Annotations{Name: name}, Data: data})
	if err != nil {
		return "", err
	}
	return res.ID, nil
}

func RemoveConfig(ctx context.Context, cli *client.Client, id string) error {
	return cli.ConfigRemove(ctx, id)
}

func namedSecrets(list []swarm.Secret) []Named {
	out := make([]Named, 0, len(list))
	for _, s := range list {
		out = append(out, Named{ID: s.ID, Name: s.Spec.Name, CreatedAt: s.CreatedAt.UTC().Format(time.RFC3339)})
	}
	return out
}

func ListStacks(ctx context.Context, cli *client.Client) ([]StackView, error) {
	svcs, err := ListServices(ctx, cli)
	if err != nil {
		return nil, err
	}
	by := map[string][]string{}
	for _, s := range svcs {
		if s.Stack == "" {
			continue
		}
		by[s.Stack] = append(by[s.Stack], s.Name)
	}
	out := make([]StackView, 0, len(by))
	for name, services := range by {
		out = append(out, StackView{Name: name, Services: services})
	}
	return out, nil
}

type composeFile struct {
	Services map[string]composeService `yaml:"services"`
}

type composeService struct {
	Image  string        `yaml:"image"`
	Ports  []string      `yaml:"ports"`
	Deploy composeDeploy `yaml:"deploy"`
}

type composeDeploy struct {
	Replicas int `yaml:"replicas"`
}

// DeployStack sobe um compose no Swarm. Usa `docker stack deploy` quando o
// CLI existe; senão cria os serviços pela API com o rótulo de stack.
// stackNameRE is what docker stack accepts as a namespace. Checking it here
// also keeps a name from being read as a CLI flag ("--help").
var stackNameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}$`)

// ValidStackName reports whether name can be used as a Swarm stack name.
func ValidStackName(name string) bool { return stackNameRE.MatchString(name) }

func DeployStack(ctx context.Context, cli *client.Client, dockerHost, name string, compose []byte) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("nome da stack obrigatório")
	}
	if !ValidStackName(name) {
		return "", fmt.Errorf("nome de stack inválido: use letras, números, - e _")
	}
	if _, err := exec.LookPath("docker"); err == nil {
		dir, err := os.MkdirTemp("", "dockpilot-stack-*")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(dir)
		path := filepath.Join(dir, "compose.yml")
		if err := os.WriteFile(path, compose, 0o644); err != nil {
			return "", err
		}
		var out string
		for attempt := 0; ; attempt++ {
			cmd := exec.CommandContext(ctx, "docker", "stack", "deploy", "-c", path, "--", name)
			if dockerHost != "" {
				cmd.Env = append(os.Environ(), "DOCKER_HOST="+dockerHost)
			}
			raw, err := cmd.CombinedOutput()
			out = cliOutput(raw)
			if err == nil {
				return out, nil
			}
			// A stack removed a moment ago still has its network on the way
			// out: the CLI skips creating it and the service fails. Deploying
			// again once it is gone works, as it would by hand.
			if attempt < 5 && networkGoing(out, name) && ctx.Err() == nil {
				select {
				case <-ctx.Done():
				case <-time.After(2 * time.Second):
				}
				continue
			}
			return out, fmt.Errorf("docker stack deploy: %s", out)
		}
	}
	return deployStackAPI(ctx, cli, name, compose)
}

// cliOutput drops the notices the docker CLI prints on every deploy.
func cliOutput(raw []byte) string {
	var keep []string
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, "--detach=false") {
			continue
		}
		keep = append(keep, line)
	}
	return strings.TrimSpace(strings.Join(keep, "\n"))
}

func networkGoing(out, stack string) bool {
	return strings.Contains(out, "network "+stack+"_") && strings.Contains(out, "not found")
}

func deployStackAPI(ctx context.Context, cli *client.Client, name string, compose []byte) (string, error) {
	var file composeFile
	if err := yaml.Unmarshal(compose, &file); err != nil {
		return "", err
	}
	// Without the CLI only image, ports and replicas are created: refuse a
	// compose that asks for more (a node in deploy.placement, env, networks…)
	// instead of deploying something else than what was written.
	if extra := apiUnsupported(compose); len(extra) > 0 {
		return "", fmt.Errorf("sem o docker CLI neste servidor, o Dockpilot só cria image, ports e deploy.replicas; este compose usa %s. Instale o docker CLI (a imagem oficial do Dockpilot já traz)", strings.Join(extra, ", "))
	}
	if len(file.Services) == 0 {
		return "", fmt.Errorf("compose sem services")
	}
	var created []string
	for svcName, svc := range file.Services {
		if svc.Image == "" {
			return "", fmt.Errorf("serviço %s sem image", svcName)
		}
		replicas := uint64(1)
		if svc.Deploy.Replicas > 0 {
			replicas = uint64(svc.Deploy.Replicas)
		}
		spec := swarm.ServiceSpec{
			Annotations: swarm.Annotations{
				Name:   name + "_" + svcName,
				Labels: map[string]string{"com.docker.stack.namespace": name},
			},
			TaskTemplate: swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: svc.Image}},
			Mode:         swarm.ServiceMode{Replicated: &swarm.ReplicatedService{Replicas: &replicas}},
			EndpointSpec: portsOf(svc.Ports),
		}
		res, err := cli.ServiceCreate(ctx, spec, types.ServiceCreateOptions{})
		if err != nil {
			return "", err
		}
		created = append(created, res.ID)
	}
	return "criados " + strings.Join(created, ","), nil
}

// apiUnsupported names what deployStackAPI would leave out of a compose.
func apiUnsupported(compose []byte) []string {
	var raw map[string]any
	if yaml.Unmarshal(compose, &raw) != nil {
		return nil
	}
	var out []string
	for key := range raw {
		if key != "version" && key != "services" {
			out = append(out, key)
		}
	}
	services, _ := raw["services"].(map[string]any)
	for svcName, v := range services {
		svc, _ := v.(map[string]any)
		for key, val := range svc {
			switch key {
			case "image", "ports":
			case "deploy":
				d, _ := val.(map[string]any)
				for dk := range d {
					if dk != "replicas" {
						out = append(out, svcName+".deploy."+dk)
					}
				}
			default:
				out = append(out, svcName+"."+key)
			}
		}
	}
	sort.Strings(out)
	return out
}

func portsOf(raw []string) *swarm.EndpointSpec {
	if len(raw) == 0 {
		return nil
	}
	var ports []swarm.PortConfig
	for _, p := range raw {
		pub, tgt, ok := splitPort(p)
		if !ok {
			continue
		}
		ports = append(ports, swarm.PortConfig{Protocol: "tcp", PublishedPort: pub, TargetPort: tgt, PublishMode: "ingress"})
	}
	if len(ports) == 0 {
		return nil
	}
	return &swarm.EndpointSpec{Ports: ports}
}

func splitPort(raw string) (uint32, uint32, bool) {
	raw = strings.Split(raw, "/")[0]
	parts := strings.Split(raw, ":")
	if len(parts) == 1 {
		n, err := strconv.Atoi(parts[0])
		if err != nil {
			return 0, 0, false
		}
		return uint32(n), uint32(n), true
	}
	pub, err1 := strconv.Atoi(parts[len(parts)-2])
	tgt, err2 := strconv.Atoi(parts[len(parts)-1])
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return uint32(pub), uint32(tgt), true
}

func RemoveStack(ctx context.Context, cli *client.Client, dockerHost, name string) error {
	if !ValidStackName(name) {
		return fmt.Errorf("nome de stack inválido: use letras, números, - e _")
	}
	if _, err := exec.LookPath("docker"); err == nil {
		cmd := exec.CommandContext(ctx, "docker", "stack", "rm", "--", name)
		if dockerHost != "" {
			cmd.Env = append(os.Environ(), "DOCKER_HOST="+dockerHost)
		}
		out, err := cmd.CombinedOutput()
		if err == nil {
			return nil
		}
		if !strings.Contains(string(out), "not found") && !strings.Contains(strings.ToLower(string(out)), "nothing found") {
			// fall through to API if the CLI failed for another reason only when no services exist
			_ = out
		}
	}
	svcs, err := ListServices(ctx, cli)
	if err != nil {
		return err
	}
	for _, s := range svcs {
		if s.Stack == name || strings.HasPrefix(s.Name, name+"_") {
			if err := cli.ServiceRemove(ctx, s.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// CreateService cria um serviço replicated solto, fora de uma stack.
func CreateService(ctx context.Context, cli *client.Client, name, image string, replicas uint64) (string, error) {
	if replicas == 0 {
		replicas = 1
	}
	res, err := cli.ServiceCreate(ctx, swarm.ServiceSpec{
		Annotations:    swarm.Annotations{Name: name},
		TaskTemplate:   swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: image}},
		Mode:           swarm.ServiceMode{Replicated: &swarm.ReplicatedService{Replicas: &replicas}},
		UpdateConfig:   &swarm.UpdateConfig{Parallelism: 1, Order: "start-first"},
		RollbackConfig: &swarm.UpdateConfig{Parallelism: 1, Order: "stop-first"},
	}, types.ServiceCreateOptions{})
	if err != nil {
		return "", err
	}
	return res.ID, nil
}

func RemoveService(ctx context.Context, cli *client.Client, name string) error {
	return cli.ServiceRemove(ctx, name)
}
