package cicd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"dockerpilot/internal/envx"
)

func projectName(a *App) string { return "dp-" + a.Name }

func bindRoots() []string {
	var out []string
	for _, r := range strings.Split(envx.Get("CICD_BIND_ROOTS"), ",") {
		if r = strings.TrimSpace(r); r != "" && r != "/" {
			out = append(out, r)
		}
	}
	return out
}

func envList(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+m[k])
	}
	return out
}

// composeCmd runs docker compose for the app project. Interpolation sees
// only the app's variables (BaseEnv keeps the panel's own out).
func (p *pipeline) composeCmd(env map[string]string, files []string, args ...string) Cmd {
	full := []string{"compose", "--project-name", projectName(p.app)}
	for _, f := range files {
		full = append(full, "-f", filepath.Join(p.ctxDir, filepath.FromSlash(f)))
	}
	full = append(full, args...)
	return Cmd{Name: "docker", Args: full, Env: append(dockerEnvFor(p.host), envList(env)...), Dir: p.ctxDir}
}

func (p *pipeline) overridePath() string {
	dir := path.Dir(p.compose)
	if dir == "." {
		return overrideFile
	}
	return dir + "/" + overrideFile
}

func (p *pipeline) composePipeline(ctx context.Context) error {
	a := p.app
	base := filepath.Join(p.e.Store.SrcDir(), a.ID)
	if err := os.MkdirAll(base, 0o700); err != nil {
		return err
	}
	p.src = filepath.Join(base, "repo")
	if a.Current != nil {
		p.prevCommit = a.Current.Commit
	}
	if err := p.step("checkout", func() (string, error) { return p.checkout(ctx, p.src) }); err != nil {
		return err
	}
	var env map[string]string
	var rawCompose []byte
	if err := p.step("guard", func() (string, error) {
		ctxDir, err := safeDir(p.src, a.Repo.Path)
		if err != nil {
			return "", err
		}
		p.ctxDir = ctxDir
		file, err := FindCompose(ctxDir, a.Build.ComposeFile)
		if err != nil {
			return "", err
		}
		p.compose = file
		rawCompose, err = readInside(ctxDir, file, maxComposeBytes)
		if err != nil {
			return "", err
		}
		allow := envx.Bool("CICD_ALLOW_PRIVILEGED")
		if bad := precheckCompose(rawCompose, allow); len(bad) > 0 {
			return "", guardError(p, bad)
		}
		var files map[string][]byte
		env, files, err = p.appEnv()
		if err != nil {
			return "", err
		}
		for target, data := range files {
			t := strings.TrimPrefix(filepath.ToSlash(target), "./")
			if !validRelPath(t) {
				return "", fmt.Errorf("segredo de arquivo %s: caminho inválido para compose", target)
			}
			if err := writeInside(ctxDir, t, data, 0o644); err != nil {
				return "", err
			}
		}
		cfg, raw, err := p.composeConfig(ctx, env)
		if err != nil {
			return "", err
		}
		if bad := guardResolved(raw, guardOpts{Dir: p.src, Local: isLocalHost(p.host), BindRoots: bindRoots(), AllowPrivileged: allow}); len(bad) > 0 {
			return "", guardError(p, bad)
		}
		if isLocalHost(p.host) && bindsInto(cfg, p.src) && !p.e.checkoutVisible(ctx, p) {
			return "", fmt.Errorf("o compose monta arquivos do repositório, mas o Docker não enxerga %s no mesmo caminho "+
				"(o painel roda em container?): monte DOCKERPILOT_CICD_SRC_DIR no mesmo caminho no host e no container", p.e.Store.SrcDir())
		}
		p.cfg = cfg
		if len(a.Deploy.Domains) > 0 {
			if a.Deploy.Port == 0 {
				return "", errors.New("defina a porta do serviço que recebe o domínio")
			}
			if _, err := routedService(cfg, a.Deploy.Service); err != nil {
				return "", err
			}
		}
		names := make([]string, 0, len(cfg.Services))
		for n := range cfg.Services {
			names = append(names, n)
		}
		sort.Strings(names)
		return fmt.Sprintf("%s: %s", file, strings.Join(names, ", ")), nil
	}); err != nil {
		return err
	}
	if err := p.step("deploy", func() (string, error) {
		if err := p.ensureNetwork(ctx); err != nil {
			return "", err
		}
		files := []string{p.compose}
		p.log.Printf("$ docker compose pull")
		if err := p.e.Exec.Run(ctx, p.composeCmd(env, files, "pull", "--ignore-buildable"), p.log); err != nil {
			return "", fmt.Errorf("docker compose pull: %w", err)
		}
		p.log.Printf("$ docker compose build")
		if err := p.e.Exec.Run(ctx, p.composeCmd(env, files, "build"), p.log); err != nil {
			return "", fmt.Errorf("docker compose build: %w", err)
		}
		if err := p.checkComposeImages(ctx, env); err != nil {
			return "", err
		}
		labels := p.ownLabels()
		if err := p.composeUp(ctx, env, rawCompose, labels, true); err != nil {
			return "", err
		}
		return projectName(a), nil
	}); err != nil {
		p.revertCompose(env)
		return err
	}
	if err := p.step("healthcheck", func() (string, error) { return p.composeHealth(ctx, env) }); err != nil {
		p.revertCompose(env)
		return err
	}
	p.run.URL = p.publicURL()
	p.save()
	_ = p.e.Store.SetRelease(a.ID, 0, &Release{RunID: p.run.ID, Number: p.run.Number, Commit: p.run.Commit, URL: p.run.URL, At: time.Now().UTC()})
	_ = p.step("cleanup", func() (string, error) {
		_, _ = p.dockerOut(ctx, "image", "prune", "-f", "--filter", "label=com.docker.compose.project="+projectName(a))
		return "imagens órfãs removidas", nil
	})
	return nil
}

func guardError(p *pipeline, bad []string) error {
	for _, b := range bad {
		p.log.Printf("  ✖ %s", b)
	}
	return fmt.Errorf("o compose foi recusado (%d problema(s)): %s", len(bad), strings.Join(bad, "; "))
}

// composeConfig renders the compose model as compose itself sees it.
func (p *pipeline) composeConfig(ctx context.Context, env map[string]string) (*ccConfig, []byte, error) {
	out, err := p.e.Exec.Output(ctx, p.composeCmd(env, []string{p.compose}, "config", "--format", "json"))
	if err != nil {
		return nil, nil, fmt.Errorf("docker compose config: %w", err)
	}
	var cfg ccConfig
	if err := json.Unmarshal([]byte(out), &cfg); err != nil {
		return nil, nil, fmt.Errorf("compose resolvido ilegível: %w", err)
	}
	return &cfg, []byte(out), nil
}

// checkComposeImages refuses images that carry proxy or ownership labels.
func (p *pipeline) checkComposeImages(ctx context.Context, env map[string]string) error {
	out, err := p.e.Exec.Output(ctx, p.composeCmd(env, []string{p.compose}, "config", "--images"))
	if err != nil {
		return fmt.Errorf("docker compose config --images: %w", err)
	}
	for _, img := range strings.Fields(out) {
		raw, err := p.dockerOut(ctx, "image", "inspect", "--format", "{{json .Config.Labels}}", "--", img)
		if err != nil {
			continue // pulled lazily by up
		}
		var labels map[string]string
		_ = json.Unmarshal([]byte(strings.TrimSpace(raw)), &labels)
		for k := range labels {
			lk := strings.ToLower(k)
			if strings.HasPrefix(lk, "traefik.") || strings.HasPrefix(lk, "dockpilot.") {
				return fmt.Errorf("a imagem %s traz o rótulo reservado %s", img, k)
			}
		}
	}
	return nil
}

func (p *pipeline) composeUp(ctx context.Context, env map[string]string, raw []byte, labels map[string]string, wait bool) error {
	cfg, _, err := p.composeConfig(ctx, env)
	if err != nil {
		return err
	}
	routed := ""
	var route map[string]string
	if len(p.app.Deploy.Domains) > 0 {
		if routed, err = routedService(cfg, p.app.Deploy.Service); err != nil {
			return err
		}
		route = traefikLabels(p.router(), p.app.Deploy.Domains, p.app.Deploy.Port, p.e.proxyFor(p.app.HostID).HTTPS, guardFor(p.app, false))
	}
	override, err := composeOverride(cfg, routed, routed != "" && hasExplicitNetworks(raw, routed), labels, route, p.alias())
	if err != nil {
		return err
	}
	if err := writeInside(p.ctxDir, p.overridePath(), override, 0o644); err != nil {
		return err
	}
	args := []string{"up", "-d", "--remove-orphans"}
	if wait {
		args = append(args, "--wait", "--wait-timeout", strconv.Itoa(p.app.Deploy.HealthTimeout))
	}
	p.log.Printf("$ docker compose %s", strings.Join(args, " "))
	if err := p.e.Exec.Run(ctx, p.composeCmd(env, []string{p.compose, p.overridePath()}, args...), p.log); err != nil {
		return fmt.Errorf("docker compose up: %w", err)
	}
	return nil
}

type psEntry struct {
	Name     string `json:"Name"`
	Service  string `json:"Service"`
	State    string `json:"State"`
	Health   string `json:"Health"`
	ExitCode int    `json:"ExitCode"`
}

// parsePS reads `docker compose ps --format json` (an array or one object per line).
func parsePS(out string) []psEntry {
	out = strings.TrimSpace(out)
	var list []psEntry
	if strings.HasPrefix(out, "[") {
		_ = json.Unmarshal([]byte(out), &list)
		return list
	}
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		var e psEntry
		if json.Unmarshal([]byte(strings.TrimSpace(sc.Text())), &e) == nil && e.Name != "" {
			list = append(list, e)
		}
	}
	return list
}

func (p *pipeline) composeHealth(ctx context.Context, env map[string]string) (string, error) {
	out, err := p.e.Exec.Output(ctx, p.composeCmd(env, []string{p.compose, p.overridePath()}, "ps", "-a", "--format", "json"))
	if err != nil {
		return "", fmt.Errorf("docker compose ps: %w", err)
	}
	list := parsePS(out)
	if len(list) == 0 {
		return "", errors.New("nenhum container do projeto está rodando")
	}
	var bad, ok []string
	for _, c := range list {
		desc := c.Service + ": " + c.State
		if c.Health != "" {
			desc += " (" + c.Health + ")"
		}
		switch {
		case c.State == "exited" && c.ExitCode == 0:
			ok = append(ok, desc) // one-shot jobs (migrations)
		case c.State != "running" || c.Health == "unhealthy" || c.Health == "starting":
			bad = append(bad, fmt.Sprintf("%s (código %d)", desc, c.ExitCode))
		default:
			ok = append(ok, desc)
		}
	}
	sort.Strings(ok)
	for _, line := range ok {
		p.log.Printf("  ✔ %s", line)
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		for _, line := range bad {
			p.log.Printf("  ✖ %s", line)
		}
		return "", fmt.Errorf("serviços com problema: %s", strings.Join(bad, ", "))
	}
	return strings.Join(ok, ", "), nil
}

// revertCompose puts the previous commit back up after a failed release.
func (p *pipeline) revertCompose(env map[string]string) {
	if p.ctxDir == "" || p.compose == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	_ = p.e.Exec.Run(ctx, p.composeCmd(env, []string{p.compose, p.overridePath()}, "logs", "--tail", "40", "--no-color"), p.log)
	if p.prevCommit == "" || p.app.Current == nil {
		p.log.Printf("• primeira versão: não há release anterior para restaurar")
		return
	}
	p.log.Printf("\n↩ rollback automático para %s", short(p.prevCommit))
	gitEnv := []string{"GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}
	if err := p.e.Exec.Run(ctx, Cmd{Name: "git", Args: gitArgs("checkout", "-q", "-f", "--detach", p.prevCommit), Dir: p.src, Env: gitEnv}, p.log); err != nil {
		p.log.Printf("✖ não foi possível voltar o código: %v", err)
		return
	}
	file, err := FindCompose(p.ctxDir, p.app.Build.ComposeFile)
	if err != nil {
		p.log.Printf("✖ %v", err)
		return
	}
	p.compose = file
	raw, _ := readInside(p.ctxDir, file, maxComposeBytes)
	labels := p.ownLabels()
	labels["dockpilot.run"] = p.app.Current.RunID
	labels["dockpilot.release"] = strconv.Itoa(p.app.Current.Number)
	labels["dockpilot.commit"] = p.prevCommit
	labels["dockpilot.trigger"] = "rollback"
	if err := p.composeUp(ctx, env, raw, labels, false); err != nil {
		p.log.Printf("✖ rollback falhou: %v", err)
		return
	}
	p.log.Printf("✔ versão %s de volta no ar", short(p.prevCommit))
}
