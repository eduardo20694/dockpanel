// Package swarmstack is the day-to-day of a Swarm stack, shared by the panel
// and the MCP server: open the compose of a stack that is running (the one
// deployed from here, or one written from its services when it came from
// Portainer or the CLI), check that some node meets each placement before
// deploying, deploy, keep every version and go back to one.
package swarmstack

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"dockerpilot/internal/deploy"
	"dockerpilot/internal/swarm"

	"github.com/docker/docker/client"
	"gopkg.in/yaml.v3"
)

// Source says where the compose of a stack came from.
const (
	SourceSaved     = "dockpilot" // the last deploy made from Dockpilot
	SourceGenerated = "generated" // written from the running services
)

// PlacementError lists services no node can run; Force deploys anyway.
type PlacementError struct {
	Problems []swarm.PlacementProblem
}

func (e *PlacementError) Error() string {
	parts := make([]string, 0, len(e.Problems))
	for _, p := range e.Problems {
		parts = append(parts, p.Service+": "+p.Reason)
	}
	return "as tarefas ficariam pendentes: " + strings.Join(parts, "; ")
}

// Target is the Swarm a call acts on.
type Target struct {
	CLI        *client.Client
	DockerHost string // for the docker CLI; "" uses the local daemon
	DataDir    string
}

// Current is what the editor opens.
type Current struct {
	Stack    string           `json:"stack"`
	Compose  string           `json:"compose"`
	Source   string           `json:"source"`
	Revision *deploy.Revision `json:"revision,omitempty"`
	// Drift is set when the services running differ from the saved compose
	// (someone deployed from elsewhere since): Generated holds what runs.
	Drift     bool     `json:"drift,omitempty"`
	Generated string   `json:"generated,omitempty"`
	Notes     []string `json:"notes,omitempty"`
	Services  []string `json:"services"`
}

// Result of a deploy or rollback.
type Result struct {
	Output   string          `json:"output"`
	Revision deploy.Revision `json:"revision"`
}

// ClusterID names the Swarm, so versions follow the cluster whatever manager
// was used to reach it.
func ClusterID(ctx context.Context, cli *client.Client) (string, error) {
	sw, err := cli.SwarmInspect(ctx)
	if err != nil {
		return "", fmt.Errorf("este host não é manager de um Swarm: %w", err)
	}
	return sw.ID, nil
}

// Open returns the compose to edit a stack that is running.
func Open(ctx context.Context, t Target, stack string) (Current, error) {
	if !swarm.ValidStackName(stack) {
		return Current{}, errors.New("nome de stack inválido")
	}
	svcs, err := swarm.StackServices(ctx, t.CLI, stack)
	if err != nil {
		return Current{}, err
	}
	running := map[string]string{}
	cur := Current{Stack: stack, Services: []string{}}
	for _, s := range svcs {
		name := strings.TrimPrefix(s.Spec.Name, stack+"_")
		image := ""
		if cs := s.Spec.TaskTemplate.ContainerSpec; cs != nil {
			image = cs.Image
		}
		running[name] = stripDigest(image)
		cur.Services = append(cur.Services, name)
	}
	sort.Strings(cur.Services)
	cluster, err := ClusterID(ctx, t.CLI)
	if err != nil {
		return Current{}, err
	}
	revs, err := deploy.ListRevisionsOf(t.DataDir, deploy.KindSwarm, cluster, stack)
	if err != nil {
		return Current{}, err
	}
	if len(revs) > 0 {
		rev := revs[0]
		cur.Compose, cur.Source, cur.Revision = rev.Compose, SourceSaved, &rev
		if len(running) > 0 && !sameServices(rev.Compose, running) {
			cur.Drift = true
			cur.Notes = append(cur.Notes, "Os serviços rodando mudaram desde o último deploy feito daqui (outro deploy por fora?). O compose gerado do que roda está ao lado.")
			if gen, _, err := swarm.ComposeFromServices(ctx, t.CLI, stack); err == nil {
				cur.Generated = gen
			}
		}
		return cur, nil
	}
	if len(svcs) == 0 {
		return Current{}, fmt.Errorf("a stack %s não existe neste Swarm", stack)
	}
	gen, notes, err := swarm.ComposeFromServices(ctx, t.CLI, stack)
	if err != nil {
		return Current{}, err
	}
	cur.Compose, cur.Source, cur.Notes = gen, SourceGenerated, notes
	return cur, nil
}

// Deploy checks placement (unless force), deploys and saves the version.
func Deploy(ctx context.Context, t Target, stack, compose, actor, action string, force bool) (Result, error) {
	if !swarm.ValidStackName(stack) {
		return Result{}, errors.New("nome de stack inválido: use letras, números, - e _")
	}
	if strings.TrimSpace(compose) == "" {
		return Result{}, errors.New("compose vazio")
	}
	cluster, err := ClusterID(ctx, t.CLI)
	if err != nil {
		return Result{}, err
	}
	if !force {
		problems, err := swarm.CheckPlacement(ctx, t.CLI, []byte(compose))
		if err != nil {
			return Result{}, err
		}
		if len(problems) > 0 {
			return Result{}, &PlacementError{Problems: problems}
		}
	}
	out, err := swarm.DeployStack(ctx, t.CLI, t.DockerHost, stack, []byte(compose))
	if err != nil {
		return Result{Output: out}, err
	}
	if action == "" {
		action = "deploy"
	}
	rev, err := deploy.SaveRevision(t.DataDir, deploy.Revision{
		Project: stack, Compose: compose, Actor: actor, Action: action, Kind: deploy.KindSwarm, Host: cluster,
	})
	if err != nil {
		return Result{Output: out}, fmt.Errorf("a stack subiu, mas a versão não foi guardada: %w", err)
	}
	return Result{Output: out, Revision: rev}, nil
}

// Revisions lists the versions of a stack on this Swarm, newest first.
func Revisions(ctx context.Context, t Target, stack string) ([]deploy.Revision, error) {
	cluster, err := ClusterID(ctx, t.CLI)
	if err != nil {
		return nil, err
	}
	return deploy.ListRevisionsOf(t.DataDir, deploy.KindSwarm, cluster, stack)
}

// Rollback deploys a saved version of the stack again.
func Rollback(ctx context.Context, t Target, stack, revisionID, actor string, force bool) (Result, error) {
	rev, err := deploy.LoadRevision(t.DataDir, revisionID)
	if err != nil {
		return Result{}, fmt.Errorf("versão não encontrada: %w", err)
	}
	cluster, err := ClusterID(ctx, t.CLI)
	if err != nil {
		return Result{}, err
	}
	if rev.Kind != deploy.KindSwarm || rev.Project != stack || rev.Host != cluster {
		return Result{}, errors.New("essa versão não é desta stack neste Swarm")
	}
	return Deploy(ctx, t, stack, rev.Compose, actor, "rollback", force)
}

func stripDigest(image string) string {
	if i := strings.Index(image, "@sha256:"); i > 0 {
		return image[:i]
	}
	return image
}

// sameServices compares the services and images of a compose with what runs.
func sameServices(compose string, running map[string]string) bool {
	var file struct {
		Services map[string]struct {
			Image string `yaml:"image"`
		} `yaml:"services"`
	}
	if yaml.Unmarshal([]byte(compose), &file) != nil || len(file.Services) != len(running) {
		return false
	}
	for name, svc := range file.Services {
		image, ok := running[name]
		if !ok {
			return false
		}
		// Images with ${TAG} are judged by Docker: only literal ones are compared.
		if !strings.Contains(svc.Image, "$") && normalize(svc.Image) != normalize(image) {
			return false
		}
	}
	return true
}

// normalize drops what docker stack deploy adds to an image reference.
func normalize(image string) string {
	image = strings.TrimPrefix(image, "docker.io/")
	image = strings.TrimPrefix(image, "library/")
	if !strings.Contains(image[strings.LastIndex(image, "/")+1:], ":") {
		image += ":latest"
	}
	return image
}
