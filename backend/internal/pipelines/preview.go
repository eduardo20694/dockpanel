package pipelines

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Preview is the environment of one pull request: its own compose project
// or stack, next to production and never in place of it.
type Preview struct {
	ID           string    `json:"id"`
	OrgID        string    `json:"orgId"`
	PipelineID   string    `json:"pipelineId"`
	PipelineName string    `json:"pipelineName"`
	RepoID       string    `json:"repoId"`
	PR           int       `json:"pr"`
	Title        string    `json:"title,omitempty"`
	Author       string    `json:"author,omitempty"`
	BaseRef      string    `json:"baseRef,omitempty"`
	Type         string    `json:"type"`   // compose or stack
	Target       string    `json:"target"` // project or stack name
	HostID       string    `json:"hostId,omitempty"`
	Commit       string    `json:"commit,omitempty"`
	RunID        string    `json:"runId,omitempty"`
	URLs         []string  `json:"urls,omitempty"`
	Images       []string  `json:"images,omitempty"`
	Status       string    `json:"status"` // active, failed, removed
	Error        string    `json:"error,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
	RemovedAt    time.Time `json:"removedAt,omitempty"`
	RemovedWhy   string    `json:"removedReason,omitempty"`
	// Dir and File locate the compose files kept for teardown; the API
	// clears them.
	Dir  string `json:"dir,omitempty"`
	File string `json:"file,omitempty"`
}

const (
	PreviewActive  = "active"
	PreviewFailed  = "failed"
	PreviewRemoved = "removed"

	defaultPreviewTTL = 7 * 24 // hours
	maxPreviewsPer    = 10     // active previews per pipeline
	keepRemoved       = 30     // removed previews kept for history, per org
)

// previewName is the compose project or stack of a pull request.
func previewName(base string, pr int) string {
	suffix := "-pr-" + strconv.Itoa(pr)
	base = strings.ToLower(base)
	if len(base)+len(suffix) > 63 {
		base = strings.TrimRight(base[:63-len(suffix)], "-_")
	}
	return base + suffix
}

// --- compose rewrite --------------------------------------------------------

var portRangeRE = regexp.MustCompile(`^[0-9]+(-[0-9]+)?(/(tcp|udp|sctp))?$`)

// previewCompose rewrites a compose file so a pull request runs beside
// production without touching it: fixed host ports become random ones,
// container_name and the top-level name go away, Traefik is switched off,
// host folders and external volumes become volumes of the preview, and
// Swarm services run one replica. Files that would reach into the host
// (docker.sock, privileged, host network or pid) are refused.
func previewCompose(raw []byte, swarmMode bool) ([]byte, []string, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, nil, fmt.Errorf("compose inválido: %w", err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, nil, errors.New("compose sem serviços")
	}
	root := doc.Content[0]
	var notes []string
	note := func(format string, a ...any) { notes = append(notes, fmt.Sprintf(format, a...)) }

	if mapKey(root, "name") != nil {
		deleteKey(root, "name")
	}
	services := mapValue(root, "services")
	if services == nil || services.Kind != yaml.MappingNode {
		return nil, nil, errors.New("compose sem services")
	}
	for i := 0; i+1 < len(services.Content); i += 2 {
		name, svc := services.Content[i].Value, services.Content[i+1]
		if svc.Kind != yaml.MappingNode {
			continue
		}
		if v := mapValue(svc, "privileged"); v != nil && v.Value == "true" {
			return nil, nil, fmt.Errorf("serviço %s usa privileged: preview recusado", name)
		}
		for _, k := range []string{"network_mode", "pid", "ipc", "userns_mode"} {
			if v := mapValue(svc, k); v != nil && v.Value == "host" {
				return nil, nil, fmt.Errorf("serviço %s usa %s: host: preview recusado", name, k)
			}
		}
		if mapKey(svc, "container_name") != nil {
			deleteKey(svc, "container_name")
			note("%s: container_name removido (o nome de produção ficaria em conflito)", name)
		}
		if ports := mapValue(svc, "ports"); ports != nil && ports.Kind == yaml.SequenceNode {
			changed := false
			for _, p := range ports.Content {
				switch p.Kind {
				case yaml.ScalarNode:
					if c := containerPort(p.Value); c != p.Value {
						p.Value, p.Style, changed = c, yaml.DoubleQuotedStyle, true
					}
				case yaml.MappingNode:
					for _, k := range []string{"published", "host_ip"} {
						if mapKey(p, k) != nil {
							deleteKey(p, k)
							changed = true
						}
					}
				}
			}
			if changed {
				note("%s: portas do host trocadas por portas aleatórias", name)
			}
		}
		if vols := mapValue(svc, "volumes"); vols != nil && vols.Kind == yaml.SequenceNode {
			for _, v := range vols.Content {
				src := ""
				switch v.Kind {
				case yaml.ScalarNode:
					src = strings.SplitN(v.Value, ":", 2)[0]
				case yaml.MappingNode:
					if s := mapValue(v, "source"); s != nil {
						src = s.Value
					}
				}
				if strings.Contains(src, "docker.sock") {
					return nil, nil, fmt.Errorf("serviço %s monta o socket do Docker: preview recusado", name)
				}
				if !strings.HasPrefix(src, "/") && !strings.HasPrefix(src, "~") {
					continue
				}
				// A host folder would be shared with production: an anonymous
				// volume of the preview takes its place.
				switch v.Kind {
				case yaml.ScalarNode:
					parts := strings.Split(v.Value, ":")
					if len(parts) >= 2 {
						target := parts[1]
						if len(parts) == 3 && parts[2] != "ro" && parts[2] != "rw" {
							target += ":" + parts[2]
						}
						v.Value = target
					}
				case yaml.MappingNode:
					setScalar(v, "type", "volume")
					deleteKey(v, "source")
					deleteKey(v, "bind")
				}
				note("%s: pasta do host %s virou volume do preview", name, src)
			}
		}
		disableTraefik(svc, name, note)
		if dep := mapValue(svc, "deploy"); dep != nil && dep.Kind == yaml.MappingNode {
			disableTraefik(dep, name, note)
			if swarmMode {
				if m := mapValue(dep, "mode"); m != nil && m.Value == "global" {
					m.Value = "replicated"
				}
				if r := mapValue(dep, "replicas"); r != nil && r.Value != "1" && r.Value != "0" {
					r.Value = "1"
					note("%s: uma réplica no preview", name)
				}
			}
		}
	}
	if vols := mapValue(root, "volumes"); vols != nil && vols.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(vols.Content); i += 2 {
			v := vols.Content[i+1]
			if v.Kind == yaml.MappingNode {
				if ext := mapValue(v, "external"); ext != nil && ext.Value == "true" {
					deleteKey(v, "external")
					deleteKey(v, "name")
					note("volume externo %s virou volume próprio do preview (sem os dados de produção)", vols.Content[i].Value)
				}
			}
		}
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, nil, err
	}
	return buf.Bytes(), notes, nil
}

// containerPort keeps only the container side of "8080:80", "127.0.0.1:80:80/udp".
func containerPort(spec string) string {
	s := strings.TrimSpace(spec)
	proto := ""
	if i := strings.LastIndex(s, "/"); i > 0 {
		proto, s = s[i:], s[:i]
	}
	if i := strings.LastIndex(s, ":"); i >= 0 {
		s = s[i+1:]
	}
	if !portRangeRE.MatchString(s + proto) {
		return spec
	}
	return s + proto
}

func disableTraefik(n *yaml.Node, service string, note func(string, ...any)) {
	labels := mapValue(n, "labels")
	if labels == nil {
		return
	}
	has := false
	switch labels.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(labels.Content); i += 2 {
			if strings.HasPrefix(labels.Content[i].Value, "traefik.") {
				has = true
			}
		}
		if has {
			setScalar(labels, "traefik.enable", "false")
		}
	case yaml.SequenceNode:
		out := labels.Content[:0]
		for _, l := range labels.Content {
			if strings.HasPrefix(l.Value, "traefik.") {
				has = true
				if strings.HasPrefix(l.Value, "traefik.enable=") {
					continue
				}
			}
			out = append(out, l)
		}
		labels.Content = out
		if has {
			labels.Content = append(labels.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "traefik.enable=false"})
		}
	}
	if has {
		note("%s: rotas do Traefik desligadas no preview (o domínio é o de produção)", service)
	}
}

func deleteKey(n *yaml.Node, key string) {
	if n == nil || n.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			n.Content = append(n.Content[:i], n.Content[i+2:]...)
			return
		}
	}
}

func setScalar(n *yaml.Node, key, value string) {
	if v := mapValue(n, key); v != nil {
		v.Kind, v.Tag, v.Value, v.Style, v.Content = yaml.ScalarNode, "!!str", value, yaml.DoubleQuotedStyle, nil
		return
	}
	n.Content = append(n.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value, Style: yaml.DoubleQuotedStyle})
}

// writePreviewCompose writes the rewritten file next to the original, so
// relative paths (build contexts, env files) keep working.
func (x *execution) writePreviewCompose(file string, swarmMode bool) (string, error) {
	raw, err := os.ReadFile(filepath.Join(x.ws, filepath.FromSlash(file)))
	if err != nil {
		return "", err
	}
	out, notes, err := previewCompose(raw, swarmMode)
	if err != nil {
		return "", err
	}
	for _, n := range notes {
		x.log.Sys("preview: %s", n)
	}
	rel := filepath.ToSlash(filepath.Join(filepath.Dir(filepath.FromSlash(file)), ".dockpilot-preview-"+filepath.Base(file)))
	rel = strings.TrimPrefix(rel, "./")
	if err := os.WriteFile(filepath.Join(x.ws, filepath.FromSlash(rel)), out, 0o600); err != nil {
		return "", err
	}
	return rel, nil
}

// --- endpoints --------------------------------------------------------------

// previewBase is what goes before ":port" in a preview link.
func (x *execution) previewBase() string {
	if b := strings.TrimRight(strings.TrimSpace(x.pipe.PreviewBaseURL), "/"); b != "" {
		return b
	}
	if u, err := url.Parse(x.dockerHost); err == nil && (u.Scheme == "tcp" || u.Scheme == "ssh") && u.Hostname() != "" {
		return "http://" + u.Hostname()
	}
	return "http://localhost"
}

type composePS struct {
	Service    string `json:"Service"`
	Publishers []struct {
		URL           string `json:"URL"`
		TargetPort    int    `json:"TargetPort"`
		PublishedPort int    `json:"PublishedPort"`
		Protocol      string `json:"Protocol"`
	} `json:"Publishers"`
}

// parseComposePS reads `docker compose ps --format json`: one object per
// line (Compose 2.21+) or a JSON array (older).
func parseComposePS(out string) []composePS {
	out = strings.TrimSpace(out)
	var list []composePS
	if strings.HasPrefix(out, "[") {
		_ = json.Unmarshal([]byte(out), &list)
		return list
	}
	for _, line := range strings.Split(out, "\n") {
		var c composePS
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &c) == nil {
			list = append(list, c)
		}
	}
	return list
}

func previewURLs(base string, list []composePS) []string {
	seen := map[string]bool{}
	var urls []string
	for _, c := range list {
		for _, p := range c.Publishers {
			if p.PublishedPort == 0 || (p.Protocol != "" && p.Protocol != "tcp") {
				continue
			}
			u := fmt.Sprintf("%s → %s:%d", c.Service, base, p.PublishedPort)
			if !seen[u] {
				seen[u] = true
				urls = append(urls, u)
			}
		}
	}
	sort.Strings(urls)
	return urls
}

func (x *execution) composeURLs(ctx context.Context, project string) []string {
	out, err := x.dockerQuiet(ctx, x.ws, nil, "compose", "-p", project, "ps", "--format", "json")
	if err != nil {
		return nil
	}
	return previewURLs(x.previewBase(), parseComposePS(out))
}

func (x *execution) stackURLs(ctx context.Context, stack string) []string {
	svcs, err := x.stackServices(ctx, stack)
	if err != nil {
		return nil
	}
	var list []composePS
	for _, s := range svcs {
		c := composePS{Service: strings.TrimPrefix(s.Spec.Name, stack+"_")}
		for _, p := range s.Endpoint.Ports {
			c.Publishers = append(c.Publishers, struct {
				URL           string `json:"URL"`
				TargetPort    int    `json:"TargetPort"`
				PublishedPort int    `json:"PublishedPort"`
				Protocol      string `json:"Protocol"`
			}{TargetPort: int(p.TargetPort), PublishedPort: int(p.PublishedPort), Protocol: string(p.Protocol)})
		}
		list = append(list, c)
	}
	return previewURLs(x.previewBase(), list)
}

// recordPreview keeps the environment of this pull request up to date.
func (x *execution) recordPreview(typ, target, dir, file string, urls []string, deployErr error) {
	run := x.snapshot()
	now := time.Now().UTC()
	_ = x.s.st.update(func(c *config) error {
		var p *Preview
		for i := range c.Previews {
			q := &c.Previews[i]
			if q.PipelineID == run.PipelineID && q.PR == run.PRNumber && q.Status != PreviewRemoved {
				p = q
			}
		}
		if p == nil {
			c.Previews = append(c.Previews, Preview{ID: newID("prv_"), CreatedAt: now})
			p = &c.Previews[len(c.Previews)-1]
		}
		p.OrgID, p.PipelineID, p.PipelineName, p.RepoID = run.OrgID, run.PipelineID, run.PipelineName, run.RepoID
		p.PR, p.Title, p.Author, p.BaseRef = run.PRNumber, run.CommitMessage, run.Author, run.BaseRef
		p.Type, p.Target, p.HostID, p.Commit, p.RunID = typ, target, run.HostID, run.Commit, run.ID
		p.Dir, p.File, p.UpdatedAt = dir, file, now
		for _, img := range run.Images {
			if !contains(p.Images, img) {
				p.Images = append(p.Images, img)
			}
		}
		if deployErr != nil {
			p.Status, p.Error = PreviewFailed, clip(deployErr.Error(), 300)
		} else {
			p.Status, p.Error, p.URLs = PreviewActive, "", urls
		}
		return nil
	})
	if deployErr == nil {
		x.update(func(r *Run) {
			if n := len(r.Deploys); n > 0 {
				r.Deploys[n-1].URLs = urls
			}
		})
	}
}

// activePreviews counts the live environments of a pipeline, except one PR.
func (s *store) activePreviews(pipelineID string, exceptPR int) int {
	c, err := s.load()
	if err != nil {
		return 0
	}
	n := 0
	for _, p := range c.Previews {
		if p.PipelineID == pipelineID && p.PR != exceptPR && p.Status != PreviewRemoved {
			n++
		}
	}
	return n
}

// --- service ----------------------------------------------------------------

// Previews lists the environments of pull requests, live ones first.
func (s *Service) Previews(orgID string) ([]Preview, error) {
	c, err := s.st.load()
	if err != nil {
		return nil, err
	}
	out := []Preview{}
	for _, p := range c.Previews {
		if sameOrg(orgID, p.OrgID) {
			p.Dir, p.File = "", ""
			out = append(out, p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Status == PreviewRemoved) != (out[j].Status == PreviewRemoved) {
			return out[j].Status == PreviewRemoved
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

// RemovePreview tears an environment down: containers, volumes, the
// stack and the images built for it.
func (s *Service) RemovePreview(ctx context.Context, orgID, id, actor, reason string) (Preview, error) {
	if err := readOnly(); err != nil {
		return Preview{}, err
	}
	c, err := s.st.load()
	if err != nil {
		return Preview{}, err
	}
	var p *Preview
	for i := range c.Previews {
		if c.Previews[i].ID == id && sameOrg(orgID, c.Previews[i].OrgID) {
			p = &c.Previews[i]
		}
	}
	if p == nil {
		return Preview{}, ErrNotFound
	}
	if p.Status == PreviewRemoved {
		return *p, nil
	}
	for _, r := range s.st.allRuns() {
		if r.PipelineID == p.PipelineID && r.PRNumber == p.PR && r.Preview && r.Active() {
			return Preview{}, errors.New("o preview tem execução em andamento: cancele antes")
		}
	}
	terr := s.teardown(ctx, *p)
	now := time.Now().UTC()
	var out Preview
	err = s.st.update(func(c *config) error {
		for i := range c.Previews {
			q := &c.Previews[i]
			if q.ID != id {
				continue
			}
			if terr != nil {
				q.Error = clip(terr.Error(), 300)
				out = *q
				return nil
			}
			q.Status, q.RemovedAt, q.RemovedWhy, q.UpdatedAt, q.URLs, q.Error = PreviewRemoved, now, reason, now, nil, ""
			out = *q
		}
		prunePreviews(c)
		return nil
	})
	if err != nil {
		return Preview{}, err
	}
	if terr != nil {
		return out, fmt.Errorf("remover preview: %w", terr)
	}
	if p.Dir != "" {
		// Dir is the "current" release; its parent also holds "previous".
		dir := p.Dir
		if filepath.Base(dir) == "current" {
			dir = filepath.Dir(dir)
		}
		_ = os.RemoveAll(dir)
	}
	out.Dir, out.File = "", ""
	s.audit(actor, p.OrgID, fmt.Sprintf("cicd preview do PR #%d de %s removido", p.PR, p.PipelineName), reason)
	return out, nil
}

func prunePreviews(c *config) {
	removed := map[string]int{}
	out := make([]Preview, 0, len(c.Previews))
	for i := len(c.Previews) - 1; i >= 0; i-- {
		p := c.Previews[i]
		if p.Status == PreviewRemoved {
			removed[p.OrgID]++
			if removed[p.OrgID] > keepRemoved {
				continue
			}
		}
		out = append(out, p)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	c.Previews = out
}

func (s *Service) teardown(ctx context.Context, p Preview) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	switch p.Type {
	case "compose":
		// By project name: Compose finds containers, networks and volumes
		// by their labels, without the file or the variables of the deploy.
		if _, err := s.hostDocker(ctx, p.HostID, "compose", "-p", p.Target, "down", "--volumes", "--remove-orphans", "--timeout", "10"); err != nil {
			return err
		}
	case "stack":
		if _, err := s.hostDocker(ctx, p.HostID, "stack", "rm", p.Target); err != nil && !strings.Contains(err.Error(), "Nothing found") {
			return err
		}
	default:
		return fmt.Errorf("tipo de preview desconhecido: %s", p.Type)
	}
	for _, img := range p.Images {
		_, _ = s.hostDocker(ctx, p.HostID, "image", "rm", img)
	}
	return nil
}

// hostDocker runs the docker CLI against a host of the pool.
func (s *Service) hostDocker(ctx context.Context, hostID string, args ...string) (string, error) {
	env := os.Environ()
	if s.Pool != nil {
		if hostID == "" {
			hostID = s.Pool.DefaultID()
		}
		for _, h := range s.Pool.List() {
			if h.ID == hostID && h.DockerHost != "" {
				env = append(env, "DOCKER_HOST="+h.DockerHost)
			}
		}
	}
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = append(env, "COMPOSE_ANSI=never", "NO_COLOR=1")
	cmd.WaitDelay = 10 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("docker %s: %s", args[0], clip(lastLines(strings.TrimSpace(string(out)), 3), 300))
	}
	return string(out), nil
}

// closePreviews removes the environments of a pull request that closed.
func (s *Service) closePreviews(repoID string, pr int, reason string) []string {
	c, err := s.st.load()
	if err != nil {
		return nil
	}
	var removed []string
	for _, p := range c.Previews {
		if p.RepoID != repoID || p.PR != pr || p.Status == PreviewRemoved {
			continue
		}
		// Cancel what is still running for this PR first.
		for _, r := range s.st.allRuns() {
			if r.PipelineID == p.PipelineID && r.PRNumber == pr && r.Active() {
				_, _ = s.Cancel(r.OrgID, r.ID, "webhook")
			}
		}
		if s.waitIdle(p.PipelineID, pr, 30*time.Second) {
			if _, err := s.RemovePreview(context.Background(), p.OrgID, p.ID, "webhook", reason); err == nil {
				removed = append(removed, p.ID)
			}
		}
	}
	return removed
}

func (s *Service) waitIdle(pipelineID string, pr int, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for {
		busy := false
		for _, r := range s.st.allRuns() {
			if r.PipelineID == pipelineID && r.PRNumber == pr && r.Active() {
				busy = true
			}
		}
		if !busy {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(time.Second)
	}
}

// expirePreviews removes environments nobody updated within the TTL.
func (s *Service) expirePreviews(c config) {
	ttl := map[string]time.Duration{}
	for _, p := range c.Pipelines {
		h := p.PreviewTTLHours
		if h <= 0 {
			h = defaultPreviewTTL
		}
		ttl[p.ID] = time.Duration(h) * time.Hour
	}
	for _, p := range c.Previews {
		if p.Status == PreviewRemoved {
			continue
		}
		limit, ok := ttl[p.PipelineID]
		if !ok {
			limit = defaultPreviewTTL * time.Hour
		}
		if time.Since(p.UpdatedAt) > limit {
			_, _ = s.RemovePreview(context.Background(), p.OrgID, p.ID, "dockpilot", fmt.Sprintf("sem atividade há mais de %s", limit))
		}
	}
}
