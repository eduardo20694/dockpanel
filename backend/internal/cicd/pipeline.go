package cicd

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"dockerpilot/internal/gitops"
	"dockerpilot/internal/scan"
)

type pipeline struct {
	e   *Engine
	app *App
	run *Run
	log *runLog

	host   string
	work   string
	src    string
	ctxDir string
	image  string
	port   int
	imgCfg *imageConfig

	newCtr     string
	old        []string
	stoppedOld bool

	prevCommit string
	compose    string
	cfg        *ccConfig

	// Commit status on the Git host (forge.go).
	forge      *forge
	forgeDone  chan struct{}
	forgeTried bool

	// env and files are read once: the pre-deploy command and the release
	// see the same values, and the vault read is audited once.
	env   map[string]string
	files map[string][]byte
}

// errSkip ends a step as skipped instead of failed.
type errSkip struct{ msg string }

func (e errSkip) Error() string { return e.msg }

var stepLabels = map[string]string{
	"checkout": "Checkout", "build": "Build", "test": "Testes", "scan": "Scan de CVEs", "pull": "Pull da imagem",
	"release": "Imagem da release", "promote": "Promoção", "guard": "Verificação do compose", "predeploy": "Pré-deploy", "deploy": "Deploy",
	"healthcheck": "Healthcheck", "cleanup": "Limpeza",
}

func (p *pipeline) save() { _ = p.e.Store.SaveRun(p.run) }

func (p *pipeline) step(name string, fn func() (string, error)) error {
	idx := -1
	for i := range p.run.Steps {
		if p.run.Steps[i].Name == name {
			idx = i
			break
		}
	}
	if idx < 0 {
		p.run.Steps = append(p.run.Steps, Step{Name: name})
		idx = len(p.run.Steps) - 1
	}
	start := time.Now().UTC()
	p.run.Steps[idx].Status = StatusRunning
	p.run.Steps[idx].StartedAt = &start
	p.save()
	label := stepLabels[name]
	if label == "" {
		label = name
	}
	p.log.Printf("\n▶ %s", label)
	detail, err := fn()
	end := time.Now().UTC()
	p.run.Steps[idx].EndedAt = &end
	p.run.Steps[idx].Detail = p.log.redact(detail)
	var skip errSkip
	switch {
	case err == nil:
		p.run.Steps[idx].Status = StatusSuccess
		p.log.Printf("✔ %s (%s)", label, end.Sub(start).Round(100*time.Millisecond))
	case errors.As(err, &skip):
		p.run.Steps[idx].Status = StatusSkipped
		p.run.Steps[idx].Detail = skip.msg
		p.log.Printf("↷ %s: %s", label, skip.msg)
		err = nil
	default:
		p.run.Steps[idx].Status = StatusFailed
		if p.run.Steps[idx].Detail == "" {
			p.run.Steps[idx].Detail = p.log.redact(err.Error())
		}
	}
	p.save()
	return err
}

func (p *pipeline) cleanupWork() {
	if p.work != "" {
		_ = os.RemoveAll(p.work) // holds the env file with secrets
	}
}

func (p *pipeline) docker(ctx context.Context, args ...string) error {
	return p.e.Exec.Run(ctx, Cmd{Name: "docker", Args: args, Env: dockerEnvFor(p.host)}, p.log)
}

func (p *pipeline) dockerOut(ctx context.Context, args ...string) (string, error) {
	return p.e.Exec.Output(ctx, Cmd{Name: "docker", Args: args, Env: dockerEnvFor(p.host)})
}

func (p *pipeline) execute(ctx context.Context) error {
	a, run := p.app, p.run
	host, err := p.e.hostFor(a)
	if err != nil {
		return err
	}
	p.host = host
	p.work = filepath.Join(p.e.Store.Dir(), "work", run.ID)
	if err := os.MkdirAll(p.work, 0o700); err != nil {
		return err
	}
	p.port = a.Deploy.Port
	if a.EnvSealed != "" {
		return ErrEnvLocked
	}
	// Values that look like secrets never reach the run log, which viewers
	// can read (redacted, but the redactor only knows common formats).
	for _, vars := range []map[string]string{a.Build.Args, a.Env} {
		for k, v := range vars {
			if sensitiveEnv(k, v) {
				p.log.hide(v)
			}
		}
	}
	if a.Build.Type == BuildCompose {
		return p.composePipeline(ctx)
	}
	switch {
	case run.Trigger == "config":
		if err := p.step("release", func() (string, error) { return p.reapply(ctx) }); err != nil {
			return err
		}
	case run.RollbackOf != "":
		if err := p.step("release", func() (string, error) { return p.release(ctx) }); err != nil {
			return err
		}
	case a.Build.Type == BuildImage:
		if err := p.step("pull", func() (string, error) { return p.pull(ctx, run.Image) }); err != nil {
			return err
		}
	case run.Promoted != nil:
		if err := p.step("promote", func() (string, error) { return p.promoteImage(ctx) }); err != nil {
			return err
		}
	default:
		p.src = filepath.Join(p.work, "src")
		if err := p.step("checkout", func() (string, error) { return p.checkout(ctx, p.src) }); err != nil {
			return err
		}
		if err := p.step("build", func() (string, error) { return p.build(ctx) }); err != nil {
			return err
		}
		if a.Build.TestCmd != "" {
			if err := p.step("test", func() (string, error) { return p.test(ctx) }); err != nil {
				return err
			}
		}
		if a.Build.Scan != "" {
			if err := p.step("scan", func() (string, error) { return p.scan(ctx) }); err != nil {
				return err
			}
		}
	}
	if a.Deploy.PreDeployCmd != "" {
		switch {
		case run.Trigger == "config":
			p.log.Printf("\n• mesma versão no ar: o comando de pré-deploy não roda de novo")
		case run.RollbackOf != "":
			p.log.Printf("\n• rollback: o comando de pré-deploy não roda de novo (essa versão já passou por ele)")
		case run.Preview > 0:
			p.log.Printf("\n• previews não rodam o comando de pré-deploy: eles usam as variáveis da produção")
		default:
			if err := p.step("predeploy", func() (string, error) { return p.preDeploy(ctx) }); err != nil {
				return err
			}
		}
	}
	if err := p.step("deploy", func() (string, error) { return p.deployContainer(ctx) }); err != nil {
		p.revert()
		return err
	}
	if err := p.step("healthcheck", func() (string, error) { return p.healthcheck(ctx) }); err != nil {
		p.revert()
		return err
	}
	p.promote()
	if contains(run.Steps, "cleanup") {
		_ = p.step("cleanup", func() (string, error) { return p.cleanupImages(ctx) })
	}
	return nil
}

func contains(steps []Step, name string) bool {
	for _, s := range steps {
		if s.Name == name {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Source

func (p *pipeline) checkout(ctx context.Context, dst string) (string, error) {
	cred, err := p.e.Store.Credential(p.app)
	if err != nil {
		return "", fmt.Errorf("credencial do repositório: %w", err)
	}
	ref := p.app.Repo.Branch
	if p.run.PreviewRef != "" {
		ref = p.run.PreviewRef
	}
	commit := ""
	if p.run.PinCommit {
		commit = p.run.Commit
	}
	info, err := gitCheckout(ctx, p.e.Exec, dst, checkoutOpts{
		URL: p.app.Repo.URL, Credential: cred, Ref: ref, Commit: commit,
		KnownHosts: filepath.Join(p.e.Store.Dir(), "known_hosts"),
	}, p.log, p.log.hide)
	if err != nil {
		return "", err
	}
	p.run.Commit = info.Commit
	if p.run.Message == "" || p.run.Trigger == "manual" || p.run.Trigger == "mcp" {
		p.run.Message = truncate(info.Message, 300)
	}
	if p.run.Author == "" {
		p.run.Author = truncate(info.Author, 120)
	}
	p.save()
	p.forgeStart()
	return short(info.Commit) + " " + truncate(info.Message, 80), nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// ---------------------------------------------------------------------------
// Build

func imageName(a *App) string { return "dockpilot/" + a.Name }

func (p *pipeline) tag() string {
	t := strconv.Itoa(p.run.Number)
	if p.run.Preview > 0 {
		t = "pr" + strconv.Itoa(p.run.Preview) + "-" + t
	}
	if c := short(p.run.Commit); c != "" {
		t += "-" + c
	}
	return imageName(p.app) + ":" + t
}

func (p *pipeline) ownLabels() map[string]string {
	return map[string]string{
		"dockpilot.managed": "true",
		"dockpilot.app":     p.app.Name,
		"dockpilot.app.id":  p.app.ID,
		"dockpilot.org":     p.app.OrgID,
		"dockpilot.run":     p.run.ID,
		"dockpilot.release": strconv.Itoa(p.run.Number),
		"dockpilot.commit":  p.run.Commit,
		"dockpilot.slot":    p.run.Slot(),
		"dockpilot.preview": strconv.Itoa(p.run.Preview),
		"dockpilot.trigger": p.run.Trigger,
	}
}

func labelArgs(labels map[string]string) []string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []string
	for _, k := range keys {
		out = append(out, "--label", k+"="+labels[k])
	}
	return out
}

func (p *pipeline) build(ctx context.Context) (string, error) {
	a := p.app
	ctxDir, err := safeDir(p.src, a.Repo.Path)
	if err != nil {
		return "", err
	}
	p.ctxDir = ctxDir
	plan, err := Detect(ctxDir, a.Build, a.Deploy)
	if err != nil {
		return "", err
	}
	if plan.BuildType == BuildCompose {
		return "", errors.New("o repositório usa compose: mude o tipo de build para compose")
	}
	for _, n := range plan.Notes {
		p.log.Printf("• %s", n)
	}
	if len(plan.Files) > 0 {
		if err := writePlan(ctxDir, plan); err != nil {
			return "", err
		}
		p.log.Printf("• Dockerfile gerado (%s):", generatedDockerfile)
		for _, line := range strings.Split(strings.TrimRight(plan.Files[generatedDockerfile], "\n"), "\n") {
			p.log.Printf("    %s", line)
		}
	}
	if p.port == 0 && plan.Port > 0 {
		p.port = plan.Port
		p.e.Store.SetDetectedPort(a.ID, plan.Port)
	}
	tag := p.tag()
	labels := p.ownLabels()
	delete(labels, "dockpilot.trigger")
	labels["org.opencontainers.image.revision"] = p.run.Commit
	labels["org.opencontainers.image.source"] = gitops.PublicURL(a.Repo.URL)
	args := []string{"build", "--progress=plain", "-f", filepath.Join(ctxDir, filepath.FromSlash(plan.Dockerfile)), "-t", tag}
	args = append(args, labelArgs(labels)...)
	if a.Build.Target != "" {
		args = append(args, "--target", a.Build.Target)
	}
	keys := make([]string, 0, len(a.Build.Args))
	for k := range a.Build.Args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "--build-arg", k+"="+a.Build.Args[k])
	}
	args = append(args, "--", ctxDir)
	p.log.Printf("$ docker build -f %s -t %s .", plan.Dockerfile, tag)
	if err := p.docker(ctx, args...); err != nil {
		return "", fmt.Errorf("docker build falhou: %w", err)
	}
	p.image = tag
	p.run.Image = tag
	p.save()
	if err := p.loadImage(ctx, labels); err != nil {
		return "", err
	}
	return tag, nil
}

type imageConfig struct {
	Labels       map[string]string `json:"Labels"`
	ExposedPorts map[string]any    `json:"ExposedPorts"`
	Healthcheck  *struct {
		Test []string `json:"Test"`
	} `json:"Healthcheck"`
}

func (c *imageConfig) hasHealthcheck() bool {
	return c != nil && c.Healthcheck != nil && len(c.Healthcheck.Test) > 0 && c.Healthcheck.Test[0] != "NONE"
}

// loadImage reads the image config, refuses labels that would steer the
// proxy or fake ownership, and fills the port from EXPOSE when unset.
func (p *pipeline) loadImage(ctx context.Context, ours map[string]string) error {
	out, err := p.dockerOut(ctx, "image", "inspect", "--format", "{{json .Config}}", "--", p.image)
	if err != nil {
		return fmt.Errorf("docker image inspect: %w", err)
	}
	var cfg imageConfig
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &cfg); err != nil {
		return fmt.Errorf("configuração da imagem ilegível: %w", err)
	}
	for k, v := range cfg.Labels {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "traefik.") {
			return fmt.Errorf("a imagem traz o rótulo %s: rotas são configuradas no Dockpilot, não na imagem", k)
		}
		if strings.HasPrefix(lk, "dockpilot.") {
			if ov, ok := ours[k]; !ok || ov != v {
				return fmt.Errorf("a imagem traz o rótulo reservado %s", k)
			}
		}
	}
	p.imgCfg = &cfg
	if p.port == 0 && len(cfg.ExposedPorts) == 1 {
		for k := range cfg.ExposedPorts {
			if n, err := strconv.Atoi(strings.TrimSuffix(k, "/tcp")); err == nil && n > 0 && n < 65536 {
				p.port = n
				p.log.Printf("• porta %d (EXPOSE da imagem)", n)
			}
		}
	}
	return nil
}

func (p *pipeline) pull(ctx context.Context, ref string) (string, error) {
	if ref == "" {
		ref = p.app.Build.Image
	}
	if !scan.ValidImageRef(ref) {
		return "", errors.New("imagem inválida")
	}
	p.log.Printf("$ docker pull %s", ref)
	if err := p.docker(ctx, "pull", "--", ref); err != nil {
		return "", fmt.Errorf("docker pull falhou: %w", err)
	}
	// Pin the digest, so a rollback brings back exactly these bytes.
	pinned := ref
	if out, err := p.dockerOut(ctx, "image", "inspect", "--format", "{{if .RepoDigests}}{{index .RepoDigests 0}}{{end}}", "--", ref); err == nil {
		if d := strings.TrimSpace(out); d != "" && scan.ValidImageRef(d) {
			pinned = d
		}
	}
	p.image = pinned
	p.run.Image = pinned
	p.save()
	if err := p.loadImage(ctx, nil); err != nil {
		return "", err
	}
	return pinned, nil
}

// release brings back the image of an earlier run: from the local cache,
// the registry, or rebuilt from its commit.
func (p *pipeline) release(ctx context.Context) (string, error) {
	ref := p.run.Image
	if ref != "" {
		if _, err := p.dockerOut(ctx, "image", "inspect", "--format", "{{.Id}}", "--", ref); err == nil {
			p.image = ref
			p.log.Printf("• imagem %s ainda está no host", ref)
			if err := p.loadImage(ctx, p.ownLabelsFor(ref)); err != nil {
				return "", err
			}
			return ref, nil
		}
	}
	if p.app.Build.Type == BuildImage {
		return p.pull(ctx, ref)
	}
	if p.run.Commit == "" {
		return "", errors.New("a imagem dessa release foi removida e não há commit para reconstruir")
	}
	p.log.Printf("• a imagem não existe mais: reconstruindo o commit %s", short(p.run.Commit))
	p.src = filepath.Join(p.work, "src")
	if _, err := p.checkout(ctx, p.src); err != nil {
		return "", err
	}
	return p.build(ctx)
}

// ownLabelsFor accepts the dockpilot.* labels an earlier build of this app set.
func (p *pipeline) ownLabelsFor(ref string) map[string]string {
	out, err := p.dockerOut(context.Background(), "image", "inspect", "--format", "{{json .Config.Labels}}", "--", ref)
	if err != nil {
		return nil
	}
	var labels map[string]string
	if json.Unmarshal([]byte(strings.TrimSpace(out)), &labels) != nil || labels["dockpilot.app.id"] != p.app.ID {
		return nil
	}
	ours := map[string]string{}
	for k, v := range labels {
		if strings.HasPrefix(k, "dockpilot.") {
			ours[k] = v
		}
	}
	return ours
}

// ---------------------------------------------------------------------------
// Test and scan

func (p *pipeline) test(ctx context.Context) (string, error) {
	envFile := filepath.Join(p.work, "test.env")
	env := map[string]string{}
	for k, v := range p.app.Env {
		env[k] = v
	}
	if err := writeEnvFile(envFile, env); err != nil {
		return "", err
	}
	p.log.Printf("$ %s", p.app.Build.TestCmd)
	err := p.docker(ctx, "run", "--rm", "--network", "none", "--security-opt", "no-new-privileges",
		"--memory", "2g", "--pids-limit", "2048", "--env-file", envFile, "--label", "dockpilot.app.id="+p.app.ID,
		"--entrypoint", "sh", p.image, "-c", p.app.Build.TestCmd)
	if err != nil {
		return "", fmt.Errorf("os testes falharam: %w", err)
	}
	return "ok", nil
}

func (p *pipeline) scan(ctx context.Context) (string, error) {
	gate := p.app.Build.Scan
	bin := scan.TrivyBinary()
	if bin == "" {
		if gate == "high" || gate == "critical" {
			return "", errors.New("o Trivy não está instalado no painel: o bloqueio por CVE não pode ser verificado")
		}
		return "", errSkip{"Trivy não está instalado no painel"}
	}
	tarPath := filepath.Join(p.work, "image.tar")
	p.log.Printf("$ docker save %s", p.image)
	if err := p.docker(ctx, "save", "-o", tarPath, "--", p.image); err != nil {
		return "", fmt.Errorf("docker save: %w", err)
	}
	defer os.Remove(tarPath)
	cache := filepath.Join(p.e.Store.Dir(), "trivy-cache")
	_ = os.MkdirAll(cache, 0o700)
	p.log.Printf("$ trivy image --input image.tar")
	out, err := p.e.Exec.Output(ctx, Cmd{Name: bin, Args: []string{"image", "--input", tarPath, "--scanners", "vuln",
		"--format", "json", "--quiet", "--cache-dir", cache, "--timeout", "15m"}})
	if err != nil {
		return "", fmt.Errorf("trivy: %w", err)
	}
	rep, err := scan.ParseReport(p.image, out)
	if err != nil {
		return "", err
	}
	p.run.Scan = &ScanSummary{Critical: rep.CriticalCount, High: rep.HighCount, Total: rep.VulnCount}
	p.save()
	p.log.Printf("• %d CVEs: %d críticas, %d altas", rep.VulnCount, rep.CriticalCount, rep.HighCount)
	shown := 0
	for _, v := range rep.Vulnerabilities {
		if (v.Severity == "CRITICAL" || v.Severity == "HIGH") && shown < 15 {
			fix := v.Fixed
			if fix == "" {
				fix = "sem correção"
			}
			p.log.Printf("    %s %s %s %s → %s", v.Severity, v.ID, v.PkgName, v.Installed, fix)
			shown++
		}
	}
	detail := fmt.Sprintf("%d críticas, %d altas", rep.CriticalCount, rep.HighCount)
	switch {
	case gate == "critical" && rep.CriticalCount > 0:
		return detail, fmt.Errorf("bloqueado: %d CVEs críticas", rep.CriticalCount)
	case gate == "high" && rep.CriticalCount+rep.HighCount > 0:
		return detail, fmt.Errorf("bloqueado: %d CVEs críticas ou altas", rep.CriticalCount+rep.HighCount)
	}
	return detail, nil
}

// ---------------------------------------------------------------------------
// Environment

func writeEnvFile(path string, env map[string]string) error {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		if err := checkEnvValue(k, env[k]); err != nil {
			return err
		}
		// Always K=V: a bare K would make docker copy the panel's own variable.
		b.WriteString(k + "=" + env[k] + "\n")
	}
	return os.WriteFile(path, []byte(b.String()), 0o600)
}

var sensitiveEnvRE = regexp.MustCompile(`(?i)(PASS|PWD|SECRET|TOKEN|KEY|CREDENTIAL|PRIVATE|AUTH|DSN|SALT|CERT|COOKIE|SESSION)`)

// sensitiveEnv tells which app variables and build args are hidden from the
// run log: names that say secret, and URLs that carry a user and password.
func sensitiveEnv(name, value string) bool {
	if sensitiveEnvRE.MatchString(name) {
		return true
	}
	if u, err := url.Parse(strings.TrimSpace(value)); err == nil && u.User != nil {
		if _, has := u.User.Password(); has {
			return true
		}
	}
	return false
}

// appEnv merges plain variables, vault secrets and Dockpilot metadata. The
// first call reads them; later calls get a copy of the same values.
func (p *pipeline) appEnv() (map[string]string, map[string][]byte, error) {
	if p.env == nil {
		meta := map[string]string{
			"DOCKPILOT_APP":     p.app.Name,
			"DOCKPILOT_RELEASE": strconv.Itoa(p.run.Number),
			"DOCKPILOT_COMMIT":  p.run.Commit,
		}
		if p.run.Preview > 0 {
			meta["DOCKPILOT_PREVIEW"] = strconv.Itoa(p.run.Preview)
		}
		if u := p.publicURL(); u != "" {
			meta["DOCKPILOT_URL"] = u
		}
		env, files, err := p.e.releaseEnv(p.app, p.port, meta, p.log.hide, fmt.Sprintf("%s #%d", p.app.Name, p.run.Number))
		if err != nil {
			return nil, nil, err
		}
		p.env, p.files = env, files
	}
	env := make(map[string]string, len(p.env))
	for k, v := range p.env {
		env[k] = v
	}
	return env, p.files, nil
}

// secretTar packs vault file secrets as /run/secrets/<target>.
func secretTar(files map[string][]byte) (*bytes.Buffer, error) {
	buf := &bytes.Buffer{}
	tw := tar.NewWriter(buf)
	now := time.Now()
	dirs := map[string]bool{}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		rel := strings.TrimPrefix(filepath.ToSlash(n), "/")
		if rel == "" || strings.Contains(rel, "..") {
			return nil, fmt.Errorf("segredo de arquivo com caminho inválido: %s", n)
		}
		full := "run/secrets/" + rel
		parts := strings.Split(full, "/")
		for i := 1; i < len(parts); i++ {
			d := strings.Join(parts[:i], "/") + "/"
			if !dirs[d] {
				dirs[d] = true
				if err := tw.WriteHeader(&tar.Header{Name: d, Typeflag: tar.TypeDir, Mode: 0o755, ModTime: now}); err != nil {
					return nil, err
				}
			}
		}
		if err := tw.WriteHeader(&tar.Header{Name: full, Typeflag: tar.TypeReg, Mode: 0o444, Size: int64(len(files[n])), ModTime: now}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(files[n]); err != nil {
			return nil, err
		}
	}
	return buf, tw.Close()
}

// ---------------------------------------------------------------------------
// Deploy (single container)

func (p *pipeline) containerName() string {
	n := "dp-" + p.app.Name
	if p.run.Preview > 0 {
		n += "-pr" + strconv.Itoa(p.run.Preview)
	}
	return n + "-" + strconv.Itoa(p.run.Number)
}

func (p *pipeline) alias() string {
	if p.run.Preview > 0 {
		return p.app.Name + "-pr" + strconv.Itoa(p.run.Preview)
	}
	return p.app.Name
}

func (p *pipeline) router() string { return "dp-" + p.alias() }

func (p *pipeline) domains() []string {
	if p.run.Preview > 0 {
		if h := previewHost(p.app, p.run.Preview); h != "" {
			return []string{h}
		}
		return nil
	}
	return p.app.Deploy.Domains
}

func (p *pipeline) publicURL() string {
	if d := p.domains(); len(d) > 0 {
		scheme := "http"
		if p.e.proxyFor(p.app.HostID).HTTPS {
			scheme = "https"
		}
		return scheme + "://" + d[0]
	}
	if p.run.Preview == 0 && p.app.Deploy.PublishPort > 0 && p.app.Build.Type != BuildCompose {
		return "http://" + hostAddress(p.host) + ":" + strconv.Itoa(p.app.Deploy.PublishPort)
	}
	return ""
}

// hostAddress is the address people reach a Docker host by.
func hostAddress(dockerHost string) string {
	if dockerHost == "" || isLocalHost(dockerHost) {
		return "localhost"
	}
	if u, err := url.Parse(dockerHost); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	return "localhost"
}

// traefikLabels route the domains to the container through the proxy.
func traefikLabels(router string, domains []string, port int, https bool, guard accessGuard) map[string]string {
	if len(domains) == 0 || port == 0 {
		return nil
	}
	rules := make([]string, 0, len(domains))
	for _, d := range domains {
		rules = append(rules, "Host(`"+d+"`)")
	}
	l := map[string]string{
		"traefik.enable":                                                "true",
		"traefik.docker.network":                                        appNetwork,
		"traefik.http.routers." + router + ".rule":                      strings.Join(rules, " || "),
		"traefik.http.routers." + router + ".service":                   router,
		"traefik.http.services." + router + ".loadbalancer.server.port": strconv.Itoa(port),
	}
	if https {
		l["traefik.http.routers."+router+".entrypoints"] = "websecure"
		l["traefik.http.routers."+router+".tls.certresolver"] = "le"
	} else {
		l["traefik.http.routers."+router+".entrypoints"] = "web"
	}
	guard.labels(router, l)
	return l
}

func (p *pipeline) ensureNetwork(ctx context.Context) error { return p.e.ensureNetwork(ctx, p.host) }

// slotContainers lists the containers of this app slot except the new one.
func (p *pipeline) slotContainers(ctx context.Context) ([]string, error) {
	out, err := p.dockerOut(ctx, "ps", "-a", "--filter", "label=dockpilot.app.id="+p.app.ID,
		"--filter", "label=dockpilot.slot="+p.run.Slot(), "--format", "{{.Names}}")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, n := range strings.Fields(out) {
		if n != p.newCtr {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names, nil
}

func (p *pipeline) healthArgs(ctx context.Context) []string {
	d := p.app.Deploy
	if d.HealthPath == "" || p.port == 0 || p.imgCfg.hasHealthcheck() {
		return nil
	}
	out, _ := p.dockerOut(ctx, "run", "--rm", "--network", "none", "--entrypoint", "sh", p.image, "-c", "command -v wget || command -v curl || true")
	u := "'http://127.0.0.1:" + strconv.Itoa(p.port) + d.HealthPath + "'"
	var cmd string
	switch {
	case strings.Contains(out, "wget"):
		cmd = "wget -q -O /dev/null " + u + " || exit 1"
	case strings.Contains(out, "curl"):
		cmd = "curl -fsS -o /dev/null " + u + " || exit 1"
	default:
		p.log.Printf("• a imagem não tem wget nem curl: o healthcheck será feito de fora, e o proxy pode mandar tráfego antes do app ficar pronto")
		return nil
	}
	return []string{"--health-cmd", cmd, "--health-interval", "5s", "--health-timeout", "4s",
		"--health-retries", "3", "--health-start-period", strconv.Itoa(d.HealthTimeout) + "s"}
}

func (p *pipeline) deployContainer(ctx context.Context) (string, error) {
	a := p.app
	if p.image == "" {
		return "", errors.New("nenhuma imagem para publicar")
	}
	domains := p.domains()
	if len(domains) > 0 && p.port == 0 {
		return "", errors.New("defina a porta em que o app escuta para publicar o domínio")
	}
	if p.run.Preview == 0 && a.Deploy.PublishPort > 0 && p.port == 0 {
		return "", errors.New("defina a porta do container para publicar no host")
	}
	if err := p.ensureNetwork(ctx); err != nil {
		return "", err
	}
	proxy := p.e.proxyFor(a.HostID)
	if len(domains) > 0 && !proxy.Installed {
		p.log.Printf("• aviso: o proxy não está instalado neste host; o domínio passa a responder quando ele for instalado (Apps → Proxy de borda)")
	}
	env, files, err := p.appEnv()
	if err != nil {
		return "", err
	}
	envFile := filepath.Join(p.work, "app.env")
	if err := writeEnvFile(envFile, env); err != nil {
		return "", err
	}
	old, err := p.slotContainers(ctx)
	if err != nil {
		return "", err
	}
	p.old = old
	strategy := strategyFor(a)
	if p.run.Preview > 0 {
		strategy = "rolling"
	}
	if strategy == "recreate" && len(old) > 0 {
		p.log.Printf("• estratégia recreate: parando %s", strings.Join(old, ", "))
		for _, o := range old {
			if err := p.docker(ctx, "stop", "-t", "20", o); err != nil {
				return "", fmt.Errorf("parar %s: %w", o, err)
			}
		}
		p.stoppedOld = true
	}
	name := p.containerName()
	labels := p.ownLabels()
	for k, v := range traefikLabels(p.router(), domains, p.port, proxy.HTTPS, guardFor(a, p.run.Preview > 0)) {
		labels[k] = v
	}
	args := []string{"create", "--name", name, "--network", appNetwork, "--network-alias", p.alias(),
		"--restart", "unless-stopped", "--env-file", envFile, "--security-opt", "no-new-privileges"}
	args = append(args, labelArgs(labels)...)
	if p.run.Preview == 0 && a.Deploy.PublishPort > 0 {
		args = append(args, "-p", strconv.Itoa(a.Deploy.PublishPort)+":"+strconv.Itoa(p.port))
	}
	if a.Deploy.Memory != "" {
		args = append(args, "--memory", a.Deploy.Memory)
	}
	if a.Deploy.CPUs != "" {
		args = append(args, "--cpus", a.Deploy.CPUs)
	}
	if p.run.Preview == 0 {
		vols, err := p.e.appVolumes(ctx, p.host, a)
		if err != nil {
			return "", err
		}
		for _, v := range vols {
			args = append(args, "-v", v)
		}
	}
	if driver, err := p.dockerOut(ctx, "info", "--format", "{{.LoggingDriver}}"); err == nil {
		if d := strings.TrimSpace(driver); d == "json-file" || d == "local" {
			args = append(args, "--log-opt", "max-size=10m", "--log-opt", "max-file=3")
		}
	}
	args = append(args, p.healthArgs(ctx)...)
	args = append(args, p.image)
	p.log.Printf("$ docker create --name %s %s", name, p.image)
	if err := p.docker(ctx, args...); err != nil {
		return "", fmt.Errorf("docker create: %w", err)
	}
	p.newCtr = name
	if len(files) > 0 {
		buf, err := secretTar(files)
		if err != nil {
			return "", err
		}
		if err := p.e.Exec.Run(ctx, Cmd{Name: "docker", Args: []string{"cp", "-", name + ":/"}, Env: dockerEnvFor(p.host), Stdin: buf}, p.log); err != nil {
			return "", fmt.Errorf("copiar segredos de arquivo: %w", err)
		}
		p.log.Printf("• %d segredo(s) de arquivo em /run/secrets", len(files))
	}
	if err := p.docker(ctx, "start", name); err != nil {
		return "", fmt.Errorf("docker start: %w", err)
	}
	return name, nil
}

// preDeploy runs the app's pre-deploy command (a database migration, say) in
// a throwaway container of the new image, with the variables, secrets,
// network and volumes the release will have, before any traffic moves. The
// version still running keeps serving meanwhile, and stays if it fails.
func (p *pipeline) preDeploy(ctx context.Context) (string, error) {
	a := p.app
	if p.image == "" {
		return "", errors.New("nenhuma imagem para rodar o comando")
	}
	if err := p.ensureNetwork(ctx); err != nil {
		return "", err
	}
	env, files, err := p.appEnv()
	if err != nil {
		return "", err
	}
	env["DOCKPILOT_PHASE"] = "predeploy"
	envFile := filepath.Join(p.work, "predeploy.env")
	if err := writeEnvFile(envFile, env); err != nil {
		return "", err
	}
	vols, err := p.e.appVolumes(ctx, p.host, a)
	if err != nil {
		return "", err
	}
	labels := p.ownLabels()
	// Not part of the slot: deploys, restarts and the guard leave it alone.
	delete(labels, "dockpilot.slot")
	labels["dockpilot.oneoff"] = "predeploy"
	p.log.Printf("$ %s", a.Deploy.PreDeployCmd)
	err = p.e.runOneOff(ctx, p.host, oneOff{
		Name: "dp-" + a.Name + "-predeploy-" + strconv.Itoa(p.run.Number), Image: p.image, Command: a.Deploy.PreDeployCmd,
		EnvFile: envFile, Files: files, Labels: labels, Memory: a.Deploy.Memory, CPUs: a.Deploy.CPUs, Volumes: vols,
	}, p.log)
	switch {
	case err == nil:
		return "ok", nil
	case ctx.Err() != nil:
		return "", ctx.Err()
	case exitCode(err) >= 0:
		return "", fmt.Errorf("o comando de pré-deploy saiu com código %d; nada foi trocado no ar", exitCode(err))
	}
	return "", fmt.Errorf("o comando de pré-deploy falhou: %w", err)
}

type ctrState struct {
	Status       string `json:"Status"`
	Running      bool   `json:"Running"`
	ExitCode     int    `json:"ExitCode"`
	OOMKilled    bool   `json:"OOMKilled"`
	RestartCount int    `json:"-"`
	Health       *struct {
		Status string `json:"Status"`
	} `json:"Health"`
}

func (p *pipeline) inspectState(ctx context.Context, name string) (ctrState, error) {
	return inspectContainer(ctx, p.e.Exec, p.host, name)
}

func inspectContainer(ctx context.Context, x Exec, host, name string) (ctrState, error) {
	out, err := x.Output(ctx, Cmd{Name: "docker", Args: []string{"inspect", "--format", "{{json .State}}|{{.RestartCount}}", name}, Env: dockerEnvFor(host)})
	if err != nil {
		return ctrState{}, err
	}
	js, rc, _ := strings.Cut(strings.TrimSpace(out), "|")
	var st ctrState
	if err := json.Unmarshal([]byte(js), &st); err != nil {
		return ctrState{}, err
	}
	st.RestartCount, _ = strconv.Atoi(strings.TrimSpace(rc))
	return st, nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// probe asks the app over the app network from a throwaway container.
// Without a health path any HTTP answer counts.
func (p *pipeline) probe(ctx context.Context) bool {
	u := "http://" + p.newCtr + ":" + strconv.Itoa(p.port) + p.app.Deploy.HealthPath
	_, err := p.dockerOut(ctx, "run", "--rm", "--network", appNetwork, "--label", "dockpilot.probe=true", p.e.ProbeImage,
		"wget", "-q", "-T", "3", "-O", "/dev/null", u)
	if err == nil {
		return true
	}
	return p.app.Deploy.HealthPath == "" && strings.Contains(err.Error(), "server returned error")
}

func (p *pipeline) healthcheck(ctx context.Context) (string, error) {
	timeout := time.Duration(p.app.Deploy.HealthTimeout) * time.Second
	deadline := time.Now().Add(timeout)
	var runningSince time.Time
	external := !p.imgCfg.hasHealthcheck() && p.port > 0
	usesDocker := false
	for {
		st, err := p.inspectState(ctx, p.newCtr)
		if err != nil {
			return "", fmt.Errorf("inspect: %w", err)
		}
		switch {
		case st.OOMKilled:
			return "", errors.New("o container estourou a memória (OOM)")
		case !st.Running && st.Status != "created" && st.Status != "restarting":
			return "", fmt.Errorf("o container parou (código %d)", st.ExitCode)
		case st.RestartCount > 0 || st.Status == "restarting":
			return "", fmt.Errorf("o container reiniciou (código %d): veja o log abaixo", st.ExitCode)
		}
		if st.Health != nil {
			usesDocker = true
			switch st.Health.Status {
			case "healthy":
				return "healthcheck do container ok", nil
			case "unhealthy":
				return "", errors.New("o healthcheck do container falhou")
			}
		} else if st.Running {
			if runningSince.IsZero() {
				runningSince = time.Now()
			}
			if external {
				if p.probe(ctx) {
					return "respondendo em :" + strconv.Itoa(p.port) + p.app.Deploy.HealthPath, nil
				}
			} else if time.Since(runningSince) >= 10*time.Second {
				return "rodando estável há 10s", nil
			}
		}
		if time.Now().After(deadline) {
			if usesDocker {
				return "", fmt.Errorf("o container não ficou saudável em %s", timeout)
			}
			return "", fmt.Errorf("o app não respondeu em :%d%s em %s", p.port, p.app.Deploy.HealthPath, timeout)
		}
		if err := sleepCtx(ctx, 2*time.Second); err != nil {
			return "", err
		}
	}
}

// revert removes a release that did not come up and brings the old one back.
func (p *pipeline) revert() {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if p.newCtr != "" {
		p.log.Printf("\n— últimas linhas de %s —", p.newCtr)
		_ = p.docker(ctx, "logs", "--tail", "80", p.newCtr)
		_ = p.docker(ctx, "rm", "-f", p.newCtr)
	}
	if p.stoppedOld {
		for _, o := range p.old {
			_ = p.docker(ctx, "start", o)
		}
	}
	if len(p.old) > 0 {
		p.log.Printf("↩ rollback automático: a versão anterior continua no ar")
	}
}

// promote retires the old containers and records the new release.
func (p *pipeline) promote() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for _, o := range p.old {
		_ = p.docker(ctx, "stop", "-t", "20", o)
		_ = p.docker(ctx, "rm", o)
	}
	p.run.URL = p.publicURL()
	p.save()
	_ = p.e.Store.SetRelease(p.app.ID, p.run.Preview, &Release{
		RunID: p.run.ID, Number: p.run.Number, Commit: p.run.Commit, Image: p.image, Container: p.newCtr,
		URL: p.run.URL, Branch: p.run.Branch, Title: p.run.Title, At: time.Now().UTC(),
	})
}

// cleanupImages keeps the newest KeepImages release images.
func (p *pipeline) cleanupImages(ctx context.Context) (string, error) {
	if p.app.Build.Type == BuildImage || p.run.Preview > 0 {
		return "", errSkip{"nada a limpar"}
	}
	out, err := p.dockerOut(ctx, "image", "ls", "--filter", "label=dockpilot.app.id="+p.app.ID, "--format", "{{.Repository}}:{{.Tag}}")
	if err != nil {
		return "", errSkip{"não foi possível listar imagens"}
	}
	type img struct {
		ref string
		n   int
	}
	var list []img
	prefix := imageName(p.app) + ":"
	for _, ref := range strings.Fields(out) {
		if !strings.HasPrefix(ref, prefix) {
			continue
		}
		tag := strings.TrimPrefix(ref, prefix)
		if strings.HasPrefix(tag, "pr") {
			continue // previews go away with their pull request
		}
		num, _, _ := strings.Cut(tag, "-")
		n, err := strconv.Atoi(num)
		if err != nil {
			continue
		}
		list = append(list, img{ref, n})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].n > list[j].n })
	removed := 0
	for i, im := range list {
		if i < p.app.Deploy.KeepImages || im.ref == p.image {
			continue
		}
		if p.docker(ctx, "image", "rm", im.ref) == nil {
			removed++
		}
	}
	_, _ = p.dockerOut(ctx, "image", "prune", "-f", "--filter", "label=dockpilot.app.id="+p.app.ID)
	return fmt.Sprintf("%d imagem(ns) antiga(s) removida(s)", removed), nil
}
