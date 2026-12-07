package cicd

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"

	"dockerpilot/internal/envx"
	"dockerpilot/internal/gitops"
	"dockerpilot/internal/scan"
)

var (
	// App names become container names, network aliases, image names and
	// Traefik router names: lowercase DNS labels only.
	appNameRE  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)
	hostnameRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
	relPathRE  = regexp.MustCompile(`^[A-Za-z0-9._/@+-]{1,200}$`)
	targetRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	argNameRE  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	healthRE   = regexp.MustCompile(`^/[A-Za-z0-9._~/?=&%:+-]{0,200}$`)
	memoryRE   = regexp.MustCompile(`^[0-9]{1,6}[bkmgBKMG]?$`)
	cpusRE     = regexp.MustCompile(`^[0-9]{1,3}(\.[0-9]{1,2})?$`)
	volNameRE  = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,62}$`)
	ctrPathRE  = regexp.MustCompile(`^/[A-Za-z0-9._/@-]{1,200}$`)
	serviceRE  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)
	commitRE   = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
)

const (
	maxDomains   = 10
	maxEnvVars   = 200
	maxEnvValue  = 32 << 10
	maxBuildArgs = 50
	maxCmdLen    = 2000
	maxVolumes   = 10
	maxPreviews  = 10
)

// ValidAppName reports whether name can be an app name.
func ValidAppName(name string) bool {
	return appNameRE.MatchString(name) && !strings.HasPrefix(name, "dockpilot") && !strings.HasPrefix(name, "dp-")
}

// ValidCommit reports whether s looks like a commit id.
func ValidCommit(s string) bool { return commitRE.MatchString(s) }

// ValidHostname reports whether d is a plain DNS name (no wildcard, no port).
func ValidHostname(d string) bool {
	return len(d) <= 253 && hostnameRE.MatchString(d)
}

// validRelPath keeps a path inside the checkout.
func validRelPath(p string) bool {
	if p == "" {
		return true
	}
	return relPathRE.MatchString(p) && !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "-") &&
		!strings.Contains(p, "..") && path.Clean(p) == p
}

func validCmd(c string) bool {
	return len(c) <= maxCmdLen && !strings.ContainsAny(c, "\x00\r\n")
}

// Normalize fills defaults and validates. It does not check that names and
// domains are unique: the store does that under its lock.
func Normalize(a *App) error {
	a.Name = strings.TrimSpace(a.Name)
	if !ValidAppName(a.Name) {
		return errors.New("nome inválido: use 1 a 40 letras minúsculas, números ou hífen (sem começar com dockpilot ou dp-)")
	}
	a.Description = strings.TrimSpace(a.Description)
	if len(a.Description) > 500 {
		return errors.New("descrição muito longa")
	}
	if a.Build.Type == "" {
		a.Build.Type = BuildAuto
	}
	switch a.Build.Type {
	case BuildAuto, BuildDockerfile, BuildCompose, BuildImage:
	default:
		return errors.New("tipo de build inválido: auto, dockerfile, compose ou image")
	}
	if err := normalizeRepo(a); err != nil {
		return err
	}
	if err := normalizeBuild(&a.Build); err != nil {
		return err
	}
	if err := normalizeDeploy(a); err != nil {
		return err
	}
	if err := normalizePreview(a); err != nil {
		return err
	}
	if err := normalizeAccess(a); err != nil {
		return err
	}
	if err := normalizeJobs(a); err != nil {
		return err
	}
	if len(a.Env) > maxEnvVars {
		return fmt.Errorf("no máximo %d variáveis", maxEnvVars)
	}
	for k, v := range a.Env {
		if !envx.SafeEnvName(k) {
			return fmt.Errorf("variável %q inválida ou reservada (LD_*, DOCKER_*, PATH...)", k)
		}
		if err := checkEnvValue(k, v); err != nil {
			return err
		}
	}
	return nil
}

func checkEnvValue(k, v string) error {
	if len(v) > maxEnvValue {
		return fmt.Errorf("valor de %s maior que 32 KiB", k)
	}
	if strings.ContainsAny(v, "\x00\r\n") {
		return fmt.Errorf("valor de %s tem quebra de linha: guarde-o no cofre como arquivo", k)
	}
	return nil
}

func normalizeRepo(a *App) error {
	r := &a.Repo
	r.URL = strings.TrimSpace(r.URL)
	r.Branch = strings.TrimSpace(r.Branch)
	r.Path = strings.Trim(strings.TrimSpace(r.Path), "/")
	if r.Path == "." {
		r.Path = ""
	}
	r.Provider = strings.ToLower(strings.TrimSpace(r.Provider))
	switch r.Provider {
	case "", ProviderGitHub, ProviderGitLab, ProviderGitea, ProviderBitbucket:
	default:
		return errors.New("provedor inválido: github, gitlab, gitea ou bitbucket")
	}
	paths, err := normalizeWatchPaths(r.WatchPaths)
	if err != nil {
		return err
	}
	r.WatchPaths = paths
	if a.Build.Type == BuildImage {
		if r.ReportStatus {
			return errors.New("o status no commit vale para apps com build do repositório, não para imagem pronta")
		}
		if len(r.WatchPaths) > 0 {
			return errors.New("caminhos observados valem para apps com build do repositório: apps de imagem fazem deploy pelo deploy hook")
		}
		// An image app may keep a repository for reference, but it is not cloned.
		if r.URL != "" {
			if err := gitops.ValidateRepoURL(r.URL); err != nil {
				return err
			}
		}
		return nil
	}
	if r.URL == "" {
		return errors.New("informe a URL do repositório")
	}
	if err := gitops.ValidateRepoURL(r.URL); err != nil {
		return err
	}
	if r.Branch == "" {
		r.Branch = "main"
	}
	if err := gitops.ValidateBranch(r.Branch); err != nil {
		return err
	}
	if !validRelPath(r.Path) {
		return errors.New("pasta do app inválida: use um caminho relativo dentro do repositório")
	}
	return nil
}

func normalizeBuild(b *BuildSpec) error {
	b.Dockerfile = strings.TrimSpace(b.Dockerfile)
	b.ComposeFile = strings.TrimSpace(b.ComposeFile)
	b.Image = strings.TrimSpace(b.Image)
	b.Target = strings.TrimSpace(b.Target)
	if b.Type == BuildDockerfile && b.Dockerfile == "" {
		b.Dockerfile = "Dockerfile"
	}
	if !validRelPath(b.Dockerfile) || !validRelPath(b.ComposeFile) {
		return errors.New("caminho de Dockerfile ou compose inválido")
	}
	if b.Type == BuildImage {
		if b.Image == "" || !scan.ValidImageRef(b.Image) {
			return errors.New("imagem inválida (ex.: ghcr.io/acme/api:1.4)")
		}
	} else if b.Image != "" && !scan.ValidImageRef(b.Image) {
		return errors.New("imagem inválida")
	}
	if b.Target != "" && !targetRE.MatchString(b.Target) {
		return errors.New("target inválido")
	}
	if len(b.Args) > maxBuildArgs {
		return fmt.Errorf("no máximo %d build args", maxBuildArgs)
	}
	for k, v := range b.Args {
		if !argNameRE.MatchString(k) {
			return fmt.Errorf("build arg %q inválido", k)
		}
		if err := checkEnvValue(k, v); err != nil {
			return err
		}
	}
	for _, c := range []string{b.InstallCmd, b.BuildCmd, b.StartCmd, b.TestCmd} {
		if !validCmd(c) {
			return errors.New("comandos não podem ter quebra de linha nem passar de 2000 caracteres")
		}
	}
	switch b.Scan {
	case "", "report", "high", "critical":
	default:
		return errors.New("scan inválido: report, high ou critical")
	}
	if b.Type == BuildCompose && (b.TestCmd != "" || b.Scan != "") {
		return errors.New("teste e scan valem para apps com imagem própria; em compose, rode-os no seu CI")
	}
	return nil
}

func normalizeDeploy(a *App) error {
	d := &a.Deploy
	if d.Port < 0 || d.Port > 65535 || d.PublishPort < 0 || d.PublishPort > 65535 {
		return errors.New("porta inválida")
	}
	if len(d.Domains) > maxDomains {
		return fmt.Errorf("no máximo %d domínios", maxDomains)
	}
	seen := map[string]bool{}
	var domains []string
	for _, raw := range d.Domains {
		dom := strings.ToLower(strings.TrimSpace(raw))
		dom = strings.TrimPrefix(strings.TrimPrefix(dom, "https://"), "http://")
		dom = strings.TrimSuffix(dom, "/")
		if dom == "" {
			continue
		}
		if !ValidHostname(dom) {
			return fmt.Errorf("domínio inválido: %s", raw)
		}
		if !seen[dom] {
			seen[dom] = true
			domains = append(domains, dom)
		}
	}
	d.Domains = domains
	d.HealthPath = strings.TrimSpace(d.HealthPath)
	if d.HealthPath != "" && !healthRE.MatchString(d.HealthPath) {
		return errors.New("caminho de healthcheck inválido (ex.: /health)")
	}
	switch {
	case d.HealthTimeout == 0:
		d.HealthTimeout = 90
	case d.HealthTimeout < 10:
		d.HealthTimeout = 10
	case d.HealthTimeout > 900:
		d.HealthTimeout = 900
	}
	switch d.Strategy {
	case "", "rolling", "recreate":
	default:
		return errors.New("estratégia inválida: rolling ou recreate")
	}
	d.Memory = strings.TrimSpace(d.Memory)
	d.CPUs = strings.TrimSpace(d.CPUs)
	if d.Memory != "" && !memoryRE.MatchString(d.Memory) {
		return errors.New("memória inválida (ex.: 512m, 1g)")
	}
	if d.CPUs != "" && (!cpusRE.MatchString(d.CPUs) || d.CPUs == "0") {
		return errors.New("CPUs inválido (ex.: 0.5, 2)")
	}
	if len(d.Volumes) > maxVolumes {
		return fmt.Errorf("no máximo %d volumes", maxVolumes)
	}
	paths := map[string]bool{}
	names := map[string]bool{}
	for i := range d.Volumes {
		v := &d.Volumes[i]
		v.Name = strings.TrimSpace(v.Name)
		v.Path = strings.TrimSpace(v.Path)
		if !volNameRE.MatchString(v.Name) {
			return fmt.Errorf("nome de volume inválido: %s", v.Name)
		}
		if !ctrPathRE.MatchString(v.Path) || strings.Contains(v.Path, "..") || path.Clean(v.Path) != v.Path || v.Path == "/" {
			return fmt.Errorf("caminho de volume inválido: %s", v.Path)
		}
		if paths[v.Path] || names[v.Name] {
			return errors.New("volumes repetidos")
		}
		paths[v.Path], names[v.Name] = true, true
	}
	switch {
	case d.KeepImages == 0:
		d.KeepImages = 5
	case d.KeepImages < 1:
		d.KeepImages = 1
	case d.KeepImages > 50:
		d.KeepImages = 50
	}
	switch {
	case d.WatchSeconds == 0, d.WatchSeconds == -1:
	case d.WatchSeconds < -1:
		d.WatchSeconds = -1
	case d.WatchSeconds < minWatch:
		d.WatchSeconds = minWatch
	case d.WatchSeconds > maxWatch:
		d.WatchSeconds = maxWatch
	}
	d.Service = strings.TrimSpace(d.Service)
	if d.Service != "" && !serviceRE.MatchString(d.Service) {
		return errors.New("serviço inválido")
	}
	d.PreDeployCmd = strings.TrimSpace(d.PreDeployCmd)
	if !validCmd(d.PreDeployCmd) {
		return errors.New("o comando de pré-deploy não pode ter quebra de linha nem passar de 2000 caracteres")
	}
	if a.Build.Type == BuildCompose {
		if len(d.Volumes) > 0 || d.PublishPort != 0 || d.Memory != "" || d.CPUs != "" {
			return errors.New("em apps compose, volumes, portas e limites ficam no próprio compose")
		}
		if d.PreDeployCmd != "" {
			return errors.New("em apps compose, rode a migração como um serviço do compose (depends_on com condition: service_completed_successfully)")
		}
	}
	return nil
}

func normalizePreview(a *App) error {
	p := &a.Preview
	p.Domain = strings.ToLower(strings.TrimSpace(p.Domain))
	if p.Domain != "" && !ValidHostname(p.Domain) {
		return errors.New("domínio de preview inválido (ex.: preview.example.com)")
	}
	if !p.Enabled {
		return nil
	}
	if a.Build.Type == BuildCompose || a.Build.Type == BuildImage {
		return errors.New("previews por pull request valem para apps construídas do repositório (auto ou dockerfile)")
	}
	if p.Domain == "" {
		return errors.New("previews precisam de um domínio base com DNS curinga (ex.: preview.example.com)")
	}
	return nil
}

// strategyFor picks rolling or recreate.
func strategyFor(a *App) string {
	if a.Deploy.Strategy != "" {
		return a.Deploy.Strategy
	}
	if len(a.Deploy.Volumes) > 0 || a.Deploy.PublishPort != 0 {
		return "recreate"
	}
	return "rolling"
}

func slotFor(pr int) string { return "pr-" + strconv.Itoa(pr) }

// previewHost is where preview n answers.
func previewHost(a *App, n int) string {
	if a.Preview.Domain == "" {
		return ""
	}
	return "pr-" + strconv.Itoa(n) + "." + a.Preview.Domain
}
