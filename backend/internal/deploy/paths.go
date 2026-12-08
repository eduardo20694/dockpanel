package deploy

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"dockerpilot/internal/envx"
)

var (
	ErrPathOutsideRoots = errors.New("pasta fora das raízes de projeto (DOCKERPILOT_PROJECT_ROOTS ou DOCKERPILOT_COMPOSE_PATH)")
	ErrBadName          = errors.New("nome inválido: use letras, números, ponto, hífen ou sublinhado (até 63)")
)

var nameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)

// ValidName checks a stack, project or release name before it becomes a
// folder, a CLI argument or a compose project.
func ValidName(name string) error {
	if !nameRE.MatchString(name) || strings.Contains(name, "..") {
		return ErrBadName
	}
	return nil
}

// ProjectRoots are the local folders compose projects may live in: every
// entry of DOCKERPILOT_PROJECT_ROOTS (comma separated), DOCKERPILOT_COMPOSE_PATH
// and <data dir>/stacks, where templates and GitOps write.
func ProjectRoots() []string {
	var roots []string
	for _, p := range strings.Split(envx.Get("PROJECT_ROOTS"), ",") {
		if p = strings.TrimSpace(p); p != "" {
			roots = append(roots, p)
		}
	}
	if p := strings.TrimSpace(envx.Get("COMPOSE_PATH")); p != "" {
		roots = append(roots, p)
	}
	roots = append(roots, filepath.Join(envx.DataDir(), "stacks"))
	return roots
}

// resolve returns an absolute, cleaned path with symlinks followed as far as
// the path exists, so a link inside a root cannot point outside it.
func resolve(p string) (string, error) {
	abs, err := filepath.Abs(filepath.Clean(p))
	if err != nil {
		return "", err
	}
	// Follow symlinks on the longest existing prefix.
	cur := abs
	var rest []string
	for {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{real}, rest...)
			return filepath.Join(parts...), nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs, nil
		}
		rest = append([]string{filepath.Base(cur)}, rest...)
		cur = parent
	}
}

func within(child, root string) bool {
	if strings.EqualFold(child, root) {
		return true
	}
	sep := string(filepath.Separator)
	r := strings.TrimSuffix(root, sep) + sep
	if filepath.Separator == '\\' {
		return strings.HasPrefix(strings.ToLower(child), strings.ToLower(r))
	}
	return strings.HasPrefix(child, r)
}

// CheckProjectPath accepts a local project folder only inside ProjectRoots and
// returns its resolved form. An empty path stays empty (callers use a default).
func CheckProjectPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", nil
	}
	if strings.HasPrefix(p, "-") {
		return "", ErrPathOutsideRoots
	}
	got, err := resolve(p)
	if err != nil {
		return "", ErrPathOutsideRoots
	}
	for _, root := range ProjectRoots() {
		rr, err := resolve(root)
		if err != nil {
			continue
		}
		if within(got, rr) {
			return got, nil
		}
	}
	return "", ErrPathOutsideRoots
}

// CheckRemoteProjectPath validates a folder on an SSH host. It cannot be
// resolved locally, so it must be absolute, free of "..", and inside
// DOCKERPILOT_COMPOSE_PATH_REMOTE or a DOCKERPILOT_PROJECT_ROOTS entry.
func CheckRemoteProjectPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", nil
	}
	if !strings.HasPrefix(p, "/") || strings.Contains(p, "..") || strings.ContainsAny(p, "\n\r\x00") {
		return "", ErrPathOutsideRoots
	}
	clean := path.Clean(p)
	roots := []string{RemoteComposePath()}
	roots = append(roots, strings.Split(envx.Get("PROJECT_ROOTS"), ",")...)
	for _, root := range roots {
		root = strings.TrimSpace(root)
		if !strings.HasPrefix(root, "/") {
			continue
		}
		root = path.Clean(root)
		if clean == root || strings.HasPrefix(clean, strings.TrimSuffix(root, "/")+"/") {
			return clean, nil
		}
	}
	return "", ErrPathOutsideRoots
}

// CheckPathFor picks the local or remote check depending on the Docker host.
func CheckPathFor(dockerHost, p string) (string, error) {
	if IsSSHHost(dockerHost) {
		return CheckRemoteProjectPath(p)
	}
	return CheckProjectPath(p)
}

// rejectSymlink refuses to write through a symlink that a checkout or a
// container could have planted.
func rejectSymlink(p string) error {
	if fi, err := os.Lstat(p); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return errors.New("recusado: " + filepath.Base(p) + " é um link simbólico")
	}
	return nil
}

// SafeDockerHost rejects DOCKER_HOST values that ssh or the docker CLI would
// read as options (ssh://-oProxyCommand=...) or that carry control characters.
func SafeDockerHost(h string) bool {
	h = strings.TrimSpace(h)
	if h == "" {
		return true
	}
	if strings.ContainsAny(h, " \t\n\r\x00'\"`$;|&<>(){}") {
		return false
	}
	// ssh://-oProxyCommand=... or ssh://user@-o... would reach ssh as an option.
	if strings.Contains(h, "@-") || strings.Contains(h, ":-") {
		return false
	}
	for _, prefix := range []string{"unix://", "npipe://", "tcp://", "ssh://"} {
		if strings.HasPrefix(h, prefix) {
			rest := strings.TrimPrefix(h, prefix)
			return rest != "" && !strings.HasPrefix(rest, "-")
		}
	}
	return false
}
