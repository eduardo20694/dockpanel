package cicd

import (
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const maxComposeBytes = 1 << 20

const overrideFile = ".dockpilot.compose.override.yml"

func yamlUnmarshal(raw []byte, v any) error { return yaml.Unmarshal(raw, v) }

// composePathOK accepts a plain relative path inside the checkout.
func composePathOK(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" || strings.Contains(p, "$") || strings.Contains(p, "\\") {
		return false
	}
	p = strings.TrimPrefix(p, "./")
	return validRelPath(path.Clean(p)) && !strings.Contains(p, "..")
}

// precheckCompose looks at the file as written, before compose reads any of
// the paths it names: include, extends, env_file and build options that
// would reach outside the checkout or into the panel's own SSH agent.
func precheckCompose(raw []byte, allowPrivileged bool) []string {
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return []string{"compose inválido: " + err.Error()}
	}
	var bad []string
	if _, ok := doc["include"]; ok && !allowPrivileged {
		bad = append(bad, "include não é permitido: junte os serviços em um arquivo")
	}
	services, _ := doc["services"].(map[string]any)
	if len(services) == 0 {
		bad = append(bad, "o compose não tem serviços")
	}
	names := make([]string, 0, len(services))
	for n := range services {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		svc, _ := services[name].(map[string]any)
		if svc == nil {
			continue
		}
		if ext, ok := svc["extends"].(map[string]any); ok {
			if f, ok := ext["file"]; ok {
				if s, _ := f.(string); !composePathOK(s) {
					bad = append(bad, name+": extends.file precisa ser um caminho relativo dentro do repositório")
				}
			}
		}
		for _, p := range envFilePaths(svc["env_file"]) {
			if !composePathOK(p) {
				bad = append(bad, name+": env_file precisa ser um caminho relativo dentro do repositório ("+p+")")
			}
		}
		if b, ok := svc["build"].(map[string]any); ok {
			for _, k := range []string{"ssh", "secrets", "privileged", "entitlements"} {
				if _, has := b[k]; has && !allowPrivileged {
					bad = append(bad, name+": build."+k+" não é permitido")
				}
			}
		}
		for _, k := range []string{"provider", "use_api_socket"} {
			if _, has := svc[k]; has && !allowPrivileged {
				bad = append(bad, name+": "+k+" não é permitido")
			}
		}
	}
	return bad
}

// hasExplicitNetworks reports whether service lists networks in the raw file.
func hasExplicitNetworks(raw []byte, service string) bool {
	var doc struct {
		Services map[string]map[string]any `yaml:"services"`
	}
	if yaml.Unmarshal(raw, &doc) != nil {
		return false
	}
	_, ok := doc.Services[service]["networks"]
	return ok
}

func envFilePaths(v any) []string {
	switch t := v.(type) {
	case string:
		return []string{t}
	case []any:
		var out []string
		for _, it := range t {
			switch e := it.(type) {
			case string:
				out = append(out, e)
			case map[string]any:
				s, _ := e["path"].(string)
				out = append(out, s)
			default:
				out = append(out, "?")
			}
		}
		return out
	case nil:
		return nil
	default:
		return []string{"?"}
	}
}

// Resolved compose (docker compose config --format json).
type ccVolume struct {
	Type   string `json:"type"`
	Source string `json:"source"`
	Target string `json:"target"`
}

type ccService struct {
	Image             string            `json:"image"`
	Build             json.RawMessage   `json:"build"`
	Privileged        bool              `json:"privileged"`
	CapAdd            []string          `json:"cap_add"`
	NetworkMode       string            `json:"network_mode"`
	Pid               string            `json:"pid"`
	Ipc               string            `json:"ipc"`
	Uts               string            `json:"uts"`
	UsernsMode        string            `json:"userns_mode"`
	Cgroup            string            `json:"cgroup"`
	CgroupParent      string            `json:"cgroup_parent"`
	Devices           []any             `json:"devices"`
	DeviceCgroupRules []string          `json:"device_cgroup_rules"`
	SecurityOpt       []string          `json:"security_opt"`
	Volumes           []ccVolume        `json:"volumes"`
	VolumesFrom       []string          `json:"volumes_from"`
	Labels            map[string]string `json:"labels"`
	Networks          map[string]any    `json:"networks"`
	Provider          json.RawMessage   `json:"provider"`
	UseAPISocket      bool              `json:"use_api_socket"`
}

type ccConfig struct {
	Name     string               `json:"name"`
	Services map[string]ccService `json:"services"`
	Volumes  map[string]struct {
		Name       string            `json:"name"`
		External   bool              `json:"external"`
		Driver     string            `json:"driver"`
		DriverOpts map[string]string `json:"driver_opts"`
	} `json:"volumes"`
	Networks map[string]struct {
		Name     string `json:"name"`
		External bool   `json:"external"`
		Driver   string `json:"driver"`
	} `json:"networks"`
	Secrets map[string]struct {
		File string `json:"file"`
	} `json:"secrets"`
	Configs map[string]struct {
		File string `json:"file"`
	} `json:"configs"`
}

// defaultCaps are the capabilities Docker grants anyway; cap_add may name them.
var defaultCaps = map[string]bool{
	"CHOWN": true, "DAC_OVERRIDE": true, "FOWNER": true, "FSETID": true, "KILL": true, "SETGID": true,
	"SETUID": true, "SETPCAP": true, "NET_BIND_SERVICE": true, "NET_RAW": true, "SYS_CHROOT": true,
	"MKNOD": true, "AUDIT_WRITE": true, "SETFCAP": true,
}

type guardOpts struct {
	Dir             string   // checkout folder (bind mounts may point inside it on a local host)
	Local           bool     // the Docker host shares this filesystem
	BindRoots       []string // host folders allowed as bind sources
	AllowPrivileged bool
}

func within(child, root string) bool {
	rel, err := filepath.Rel(root, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}

func (o guardOpts) bindOK(src string) bool {
	if src == "" {
		return false
	}
	if strings.HasSuffix(src, "docker.sock") || strings.Contains(src, "docker.sock") {
		return false
	}
	clean := filepath.Clean(src)
	if o.Local && o.Dir != "" && within(clean, filepath.Clean(o.Dir)) {
		return true
	}
	for _, root := range o.BindRoots {
		root = strings.TrimSpace(root)
		if root == "" || root == "/" {
			continue
		}
		if within(path.Clean(filepath.ToSlash(src)), path.Clean(filepath.ToSlash(root))) {
			return true
		}
	}
	return false
}

// guardResolved checks the compose model after interpolation, extends and
// path resolution. Without DOCKERPILOT_CICD_ALLOW_PRIVILEGED a repository
// cannot get root on the host, read the panel's data, or route someone
// else's domain.
func guardResolved(raw []byte, o guardOpts) []string {
	var cfg ccConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return []string{"não foi possível ler o compose resolvido: " + err.Error()}
	}
	var bad []string
	add := func(svc, msg string) { bad = append(bad, svc+": "+msg) }
	names := make([]string, 0, len(cfg.Services))
	for n := range cfg.Services {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		s := cfg.Services[name]
		// Labels are checked even in privileged mode: they would route other apps' domains.
		for k := range s.Labels {
			lk := strings.ToLower(k)
			if strings.HasPrefix(lk, "traefik.") || strings.HasPrefix(lk, "dockpilot.") {
				add(name, "o rótulo "+k+" é reservado: domínios e rotas são configurados no Dockpilot")
			}
		}
		for netName := range s.Networks {
			if n, ok := cfg.Networks[netName]; ok && (n.Name == socketNetwork || netName == socketNetwork) {
				add(name, "a rede "+socketNetwork+" é do proxy")
			}
		}
		if o.AllowPrivileged {
			continue
		}
		if s.Privileged {
			add(name, "privileged não é permitido")
		}
		for _, c := range s.CapAdd {
			c = strings.ToUpper(strings.TrimPrefix(strings.ToUpper(c), "CAP_"))
			if !defaultCaps[c] {
				add(name, "cap_add "+c+" não é permitido")
			}
		}
		for field, v := range map[string]string{"network_mode": s.NetworkMode, "pid": s.Pid, "ipc": s.Ipc, "uts": s.Uts, "userns_mode": s.UsernsMode, "cgroup": s.Cgroup} {
			lv := strings.ToLower(v)
			if lv == "host" || strings.HasPrefix(lv, "container:") {
				add(name, field+": "+v+" não é permitido")
			}
		}
		if s.CgroupParent != "" {
			add(name, "cgroup_parent não é permitido")
		}
		if len(s.Devices) > 0 || len(s.DeviceCgroupRules) > 0 {
			add(name, "devices não é permitido")
		}
		for _, opt := range s.SecurityOpt {
			lo := strings.ToLower(opt)
			if strings.Contains(lo, "unconfined") || strings.Contains(lo, "label=disable") || strings.Contains(lo, "label:disable") {
				add(name, "security_opt "+opt+" não é permitido")
			}
		}
		if len(s.VolumesFrom) > 0 {
			add(name, "volumes_from não é permitido: use volumes nomeados")
		}
		if len(s.Provider) > 0 && string(s.Provider) != "null" {
			add(name, "provider não é permitido")
		}
		if s.UseAPISocket {
			add(name, "use_api_socket não é permitido")
		}
		for _, v := range s.Volumes {
			switch v.Type {
			case "bind":
				if !o.bindOK(v.Source) {
					if o.Local {
						add(name, "bind mount "+v.Source+" fora do repositório: use um volume nomeado ou DOCKERPILOT_CICD_BIND_ROOTS")
					} else {
						add(name, "bind mount "+v.Source+" em host remoto: use um volume nomeado ou DOCKERPILOT_CICD_BIND_ROOTS")
					}
				}
			case "volume":
				if vol, ok := cfg.Volumes[v.Source]; ok {
					if vol.External {
						add(name, "volume externo "+v.Source+" não é permitido: ele pode ser de outra app ou do painel")
					}
					for k := range vol.DriverOpts {
						if k == "device" || k == "o" || k == "type" {
							add(name, "volume "+v.Source+" com driver_opts de bind não é permitido")
							break
						}
					}
				}
			case "npipe":
				add(name, "npipe não é permitido")
			}
		}
	}
	for n, net := range cfg.Networks {
		if strings.EqualFold(net.Driver, "host") && !o.AllowPrivileged {
			bad = append(bad, "rede "+n+": driver host não é permitido")
		}
	}
	for kind, files := range map[string][]string{"secrets": fileSources(cfg.Secrets), "configs": fileSources(cfg.Configs)} {
		for _, f := range files {
			if !o.AllowPrivileged && !o.bindOK(f) {
				bad = append(bad, kind+": "+f+" fora do repositório não é permitido")
			}
		}
	}
	sort.Strings(bad)
	return bad
}

// bindsInto reports whether a service mounts, or a secret or config reads,
// something inside dir: those paths go to the Docker daemon as they are.
func bindsInto(cfg *ccConfig, dir string) bool {
	if cfg == nil || dir == "" {
		return false
	}
	root := filepath.Clean(dir)
	for _, s := range cfg.Services {
		for _, v := range s.Volumes {
			if v.Type == "bind" && v.Source != "" && within(filepath.Clean(v.Source), root) {
				return true
			}
		}
	}
	for _, f := range append(fileSources(cfg.Secrets), fileSources(cfg.Configs)...) {
		if within(filepath.Clean(f), root) {
			return true
		}
	}
	return false
}

func fileSources(m map[string]struct {
	File string `json:"file"`
}) []string {
	var out []string
	for _, v := range m {
		if v.File != "" {
			out = append(out, v.File)
		}
	}
	sort.Strings(out)
	return out
}

// routedService picks the service that receives the domains.
func routedService(cfg *ccConfig, want string) (string, error) {
	if want != "" {
		if _, ok := cfg.Services[want]; !ok {
			return "", fmt.Errorf("o serviço %s não existe no compose", want)
		}
		return want, nil
	}
	if len(cfg.Services) == 1 {
		for n := range cfg.Services {
			return n, nil
		}
	}
	names := make([]string, 0, len(cfg.Services))
	for n := range cfg.Services {
		names = append(names, n)
	}
	sort.Strings(names)
	return "", fmt.Errorf("o compose tem vários serviços (%s): escolha qual recebe o domínio", strings.Join(names, ", "))
}

// composeOverride labels every service as owned by the app and puts the
// routed service on the proxy network with the Traefik labels.
// explicitNets says whether the routed service lists its networks in the
// file: if it does, adding one keeps them; if not, it was only on "default",
// which has to be named again or the service would leave it.
func composeOverride(cfg *ccConfig, routed string, explicitNets bool, labels map[string]string, routeLabels map[string]string, alias string) ([]byte, error) {
	services := map[string]any{}
	for name, s := range cfg.Services {
		// Compose reads $ as a variable in every file, the override too: a
		// bcrypt hash in a label has to reach Docker as written.
		l := map[string]string{}
		for k, v := range labels {
			l[k] = strings.ReplaceAll(v, "$", "$$")
		}
		svc := map[string]any{}
		if name == routed && s.NetworkMode == "" {
			for k, v := range routeLabels {
				l[k] = strings.ReplaceAll(v, "$", "$$")
			}
			nets := map[string]any{appNetwork: map[string]any{"aliases": []string{alias}}}
			if !explicitNets {
				nets["default"] = nil
			}
			svc["networks"] = nets
		}
		svc["labels"] = l
		services[name] = svc
	}
	doc := map[string]any{"services": services}
	if routed != "" {
		doc["networks"] = map[string]any{appNetwork: map[string]any{"external": true, "name": appNetwork}}
	}
	return yaml.Marshal(doc)
}
