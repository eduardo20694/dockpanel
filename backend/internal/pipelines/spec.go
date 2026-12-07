package pipelines

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Spec is a pipeline: the steps in .dockpilot.yml or in the panel.
//
//	env:
//	  NODE_ENV: test
//	steps:
//	  - name: testes
//	    image: node:20-alpine
//	    run: npm ci && npm test
//	  - name: imagem
//	    build:
//	      image: ghcr.io/acme/api
//	      tags: ["{{short}}", "latest"]
//	      push: true
//	  - name: produção
//	    only: [main]
//	    deploy:
//	      type: compose
//	      file: docker-compose.yml
//	      project: api
type Spec struct {
	Env   map[string]string `yaml:"env" json:"env,omitempty"`
	Steps []Step            `yaml:"steps" json:"steps"`
}

// Step is one stage. Exactly one of Run, Build and Deploy is set.
type Step struct {
	Name      string            `yaml:"name" json:"name"`
	Image     string            `yaml:"image" json:"image,omitempty"`
	Run       string            `yaml:"run" json:"run,omitempty"`
	Env       map[string]string `yaml:"env" json:"env,omitempty"`
	Artifacts []string          `yaml:"artifacts" json:"artifacts,omitempty"`
	Build     *BuildStep        `yaml:"build" json:"build,omitempty"`
	Deploy    *DeployStep       `yaml:"deploy" json:"deploy,omitempty"`
	// Only lists globs matched against the ref (branch, tag or pr-N).
	Only    []string `yaml:"only" json:"only,omitempty"`
	Timeout string   `yaml:"timeout" json:"timeout,omitempty"`
}

// BuildStep builds (and optionally pushes) an image with docker build.
type BuildStep struct {
	Context    string            `yaml:"context" json:"context,omitempty"`
	Dockerfile string            `yaml:"dockerfile" json:"dockerfile,omitempty"`
	Image      string            `yaml:"image" json:"image,omitempty"`
	Tags       []string          `yaml:"tags" json:"tags,omitempty"`
	Args       map[string]string `yaml:"args" json:"args,omitempty"`
	Target     string            `yaml:"target" json:"target,omitempty"`
	Platform   string            `yaml:"platform" json:"platform,omitempty"`
	Push       bool              `yaml:"push" json:"push,omitempty"`
	NoCache    bool              `yaml:"noCache" json:"noCache,omitempty"`
}

// DeployStep ships to Docker (compose) or Docker Swarm (stack, service).
type DeployStep struct {
	Type          string  `yaml:"type" json:"type"`
	File          string  `yaml:"file" json:"file,omitempty"`
	Project       string  `yaml:"project" json:"project,omitempty"`
	Stack         string  `yaml:"stack" json:"stack,omitempty"`
	Service       string  `yaml:"service" json:"service,omitempty"`
	Image         string  `yaml:"image" json:"image,omitempty"`
	HealthTimeout Seconds `yaml:"healthTimeout" json:"healthTimeout,omitempty"`
}

// Seconds reads a plain number of seconds (60) or a duration (90s, 2m).
type Seconds int

func (s *Seconds) UnmarshalYAML(n *yaml.Node) error {
	v := strings.TrimSpace(n.Value)
	if n.Kind != yaml.ScalarNode {
		return fmt.Errorf("line %d: esperava segundos (60) ou duração (2m)", n.Line)
	}
	var i int
	if _, err := fmt.Sscanf(v, "%d", &i); err == nil && fmt.Sprint(i) == v {
		*s = Seconds(i)
		return nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fmt.Errorf("line %d: %q não é segundos (60) nem duração (2m)", n.Line, v)
	}
	*s = Seconds(d.Round(time.Second) / time.Second)
	return nil
}

// Kind is run, build or deploy.
func (st Step) Kind() string {
	switch {
	case st.Build != nil:
		return "build"
	case st.Deploy != nil:
		return "deploy"
	default:
		return "run"
	}
}

// StepTimeout is the step's limit: 30 minutes unless the spec says otherwise.
func (st Step) StepTimeout() time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(st.Timeout)); err == nil && d > 0 {
		if d > 6*time.Hour {
			return 6 * time.Hour
		}
		return d
	}
	return 30 * time.Minute
}

var (
	envNameRE     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	projectNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	serviceNameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,126}$`)
	platformRE    = regexp.MustCompile(`^[a-z0-9]+/[a-z0-9]+(/[a-z0-9]+)?(,[a-z0-9]+/[a-z0-9]+(/[a-z0-9]+)?)*$`)
	targetRE      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
)

// ParseSpec reads and checks a pipeline file.
func ParseSpec(raw []byte) (*Spec, error) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil, fmt.Errorf("pipeline vazia")
	}
	if len(raw) > 256*1024 {
		return nil, fmt.Errorf("pipeline maior que 256 KB")
	}
	var sp Spec
	dec := yaml.NewDecoder(strings.NewReader(string(raw)))
	dec.KnownFields(true)
	if err := dec.Decode(&sp); err != nil {
		return nil, fmt.Errorf("YAML inválido: %s", cleanYAMLErr(err))
	}
	if errs := sp.Validate(); len(errs) > 0 {
		return nil, fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return &sp, nil
}

func cleanYAMLErr(err error) string {
	msg := err.Error()
	msg = strings.TrimPrefix(msg, "yaml: ")
	msg = strings.ReplaceAll(msg, "unmarshal errors:\n  ", "")
	msg = strings.ReplaceAll(msg, "field ", "campo ")
	msg = strings.ReplaceAll(msg, " not found in type cicd.", " desconhecido em ")
	return msg
}

// Validate lists every problem in the spec, in Portuguese, step by step.
func (sp *Spec) Validate() []string {
	var errs []string
	if len(sp.Steps) == 0 {
		errs = append(errs, "nenhum passo em steps")
	}
	if len(sp.Steps) > 50 {
		errs = append(errs, "no máximo 50 passos")
	}
	for k := range sp.Env {
		if !envNameRE.MatchString(k) {
			errs = append(errs, fmt.Sprintf("env: nome inválido %q", k))
		}
	}
	seen := map[string]bool{}
	for i := range sp.Steps {
		st := &sp.Steps[i]
		label := fmt.Sprintf("passo %d", i+1)
		if strings.TrimSpace(st.Name) == "" {
			st.Name = fmt.Sprintf("%s-%d", st.Kind(), i+1)
		}
		st.Name = strings.TrimSpace(st.Name)
		label += " (" + st.Name + ")"
		if len(st.Name) > 80 {
			errs = append(errs, label+": nome longo demais")
		}
		if seen[st.Name] {
			errs = append(errs, label+": nome repetido")
		}
		seen[st.Name] = true
		set := 0
		if strings.TrimSpace(st.Run) != "" {
			set++
		}
		if st.Build != nil {
			set++
		}
		if st.Deploy != nil {
			set++
		}
		if set != 1 {
			errs = append(errs, label+": use exatamente um de run, build ou deploy")
			continue
		}
		if st.Timeout != "" {
			if d, err := time.ParseDuration(st.Timeout); err != nil || d <= 0 {
				errs = append(errs, label+": timeout inválido (ex.: 10m)")
			}
		}
		for k := range st.Env {
			if !envNameRE.MatchString(k) {
				errs = append(errs, fmt.Sprintf("%s: env com nome inválido %q", label, k))
			}
		}
		for _, g := range st.Only {
			if strings.TrimSpace(g) == "" {
				errs = append(errs, label+": only com item vazio")
			}
		}
		switch st.Kind() {
		case "run":
			if strings.TrimSpace(st.Image) == "" {
				errs = append(errs, label+": run precisa de image")
			} else if !validImageRef(st.Image) {
				errs = append(errs, label+": image inválida")
			}
			for _, a := range st.Artifacts {
				if !localPath(a) {
					errs = append(errs, fmt.Sprintf("%s: artefato fora do repositório %q", label, a))
				}
			}
		case "build":
			b := st.Build
			if len(st.Artifacts) > 0 || st.Image != "" {
				errs = append(errs, label+": build não usa image nem artifacts no passo (use build.image)")
			}
			if b.Context != "" && !localPath(b.Context) {
				errs = append(errs, label+": build.context fora do repositório")
			}
			if b.Dockerfile != "" && !localPath(b.Dockerfile) {
				errs = append(errs, label+": build.dockerfile fora do repositório")
			}
			if b.Image != "" && strings.Contains(b.Image, ":") && !strings.Contains(b.Image, "{{") && strings.LastIndex(b.Image, ":") > strings.LastIndex(b.Image, "/") {
				errs = append(errs, label+": build.image vai sem tag; use build.tags")
			}
			for k := range b.Args {
				if !envNameRE.MatchString(k) {
					errs = append(errs, fmt.Sprintf("%s: build.args com nome inválido %q", label, k))
				}
			}
			if b.Target != "" && !targetRE.MatchString(b.Target) {
				errs = append(errs, label+": build.target inválido")
			}
			if b.Platform != "" && !platformRE.MatchString(b.Platform) {
				errs = append(errs, label+": build.platform inválida (ex.: linux/amd64)")
			}
		case "deploy":
			d := st.Deploy
			if len(st.Artifacts) > 0 || st.Image != "" {
				errs = append(errs, label+": deploy não usa image nem artifacts no passo (use deploy.image)")
			}
			d.Type = strings.ToLower(strings.TrimSpace(d.Type))
			switch d.Type {
			case "compose":
				if d.File != "" && !localPath(d.File) {
					errs = append(errs, label+": deploy.file fora do repositório")
				}
				if d.Project != "" && !strings.Contains(d.Project, "{{") && !projectNameRE.MatchString(d.Project) {
					errs = append(errs, label+": deploy.project inválido (minúsculas, números, - e _)")
				}
			case "stack":
				if d.File != "" && !localPath(d.File) {
					errs = append(errs, label+": deploy.file fora do repositório")
				}
				if strings.TrimSpace(d.Stack) == "" {
					errs = append(errs, label+": deploy.stack obrigatório")
				} else if !strings.Contains(d.Stack, "{{") && !projectNameRE.MatchString(strings.ToLower(d.Stack)) {
					errs = append(errs, label+": deploy.stack inválido")
				}
			case "service":
				if strings.TrimSpace(d.Service) == "" {
					errs = append(errs, label+": deploy.service obrigatório")
				} else if !serviceNameRE.MatchString(d.Service) {
					errs = append(errs, label+": deploy.service inválido")
				}
			case "":
				errs = append(errs, label+": deploy.type obrigatório (compose, stack ou service)")
			default:
				errs = append(errs, label+": deploy.type deve ser compose, stack ou service")
			}
			if d.HealthTimeout < 0 || d.HealthTimeout > 3600 {
				errs = append(errs, label+": deploy.healthTimeout entre 0 e 3600 segundos")
			}
		}
	}
	return errs
}

// localPath accepts a relative path that stays inside the repository.
func localPath(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" || strings.HasPrefix(p, "-") {
		return false
	}
	p = strings.TrimPrefix(p, "./")
	if p == "." || p == "" {
		return true
	}
	return filepath.IsLocal(filepath.FromSlash(p))
}

var imageRefRE = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*(:[0-9]+)?(/[a-z0-9]+([._-]{1,2}[a-z0-9]+)*)*(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?(@sha256:[a-f0-9]{64})?$`)

// validImageRef accepts registry/name[:tag][@digest]; templates are checked
// again after expansion.
func validImageRef(ref string) bool {
	ref = strings.TrimSpace(ref)
	if ref == "" || len(ref) > 512 {
		return false
	}
	if strings.Contains(ref, "{{") {
		return !strings.ContainsAny(ref, " \t\n;&|$`")
	}
	return imageRefRE.MatchString(ref)
}

var tagRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)

// MatchRef reports whether ref matches any glob ("*" crosses "/"). An empty
// list matches everything.
func MatchRef(globs []string, ref string) bool {
	if len(globs) == 0 {
		return true
	}
	for _, g := range globs {
		if globMatch(strings.TrimSpace(g), ref) {
			return true
		}
	}
	return false
}

func globMatch(glob, s string) bool {
	if glob == "" {
		return false
	}
	var b strings.Builder
	b.WriteString("^")
	for _, r := range glob {
		switch r {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	return err == nil && re.MatchString(s)
}

// Vars are the {{...}} values a run exposes to its spec.
type Vars map[string]string

// Expand replaces {{name}} with its value. Unknown names stay as they are.
func (v Vars) Expand(s string) string {
	if !strings.Contains(s, "{{") {
		return s
	}
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	for _, k := range keys {
		s = strings.ReplaceAll(s, "{{"+k+"}}", v[k])
		s = strings.ReplaceAll(s, "{{ "+k+" }}", v[k])
	}
	return s
}

// safeTag turns a ref into something usable as an image tag.
func safeTag(ref string) string {
	var b strings.Builder
	for _, r := range ref {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '.', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	out := strings.Trim(b.String(), "-.")
	if out == "" {
		out = "ref"
	}
	if len(out) > 100 {
		out = out[:100]
	}
	return out
}

// slug turns a pipeline name into a compose project / image name.
func slug(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	out := strings.Trim(b.String(), "-_")
	for strings.Contains(out, "--") {
		out = strings.ReplaceAll(out, "--", "-")
	}
	if out == "" {
		out = "app"
	}
	if len(out) > 50 {
		out = out[:50]
	}
	return out
}

// ExampleSpec is offered by the panel when a pipeline has no steps yet.
const ExampleSpec = `# Dockpilot CI/CD: os passos rodam em ordem; o primeiro que falhar para a execução.
# Variáveis: {{sha}} {{short}} {{ref}} {{tag}} {{run}} {{pipeline}}
env:
  APP_ENV: production

steps:
  - name: testes
    image: alpine:3.20
    run: |
      echo "testando {{short}} em {{ref}}"
      test -f Dockerfile

  - name: imagem
    build:
      context: .
      dockerfile: Dockerfile
      image: registry.example.com/acme/app
      tags: ["{{short}}", "{{tag}}"]
      push: false

  - name: produção
    only: [main]
    deploy:
      type: compose          # compose (Docker) | stack ou service (Swarm)
      file: docker-compose.yml
      project: app
      healthTimeout: 60
`
