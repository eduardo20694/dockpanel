// Package envx reads Dockpilot configuration with a legacy fallback.
// DOCKERPILOT_<SUFFIX> wins when it is non-empty; otherwise DOCKPANEL_<SUFFIX> is used.
package envx

import (
	"os"
	"regexp"
	"strings"
)

// Get returns a trimmed environment value.
func Get(suffix string) string {
	if v := strings.TrimSpace(os.Getenv("DOCKERPILOT_" + suffix)); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv("DOCKPANEL_" + suffix))
}

// GetRaw preserves whitespace. Use it for passwords, JWT secrets and JSON blobs.
func GetRaw(suffix string) string {
	if v, ok := os.LookupEnv("DOCKERPILOT_" + suffix); ok && v != "" {
		return v
	}
	return os.Getenv("DOCKPANEL_" + suffix)
}

// DataDir is the on-disk state directory (metrics, ships, audit, orgs).
func DataDir() string {
	if d := Get("DATA_DIR"); d != "" {
		return d
	}
	return "data"
}

// ReadOnly reports whether mutations must be rejected.
func ReadOnly() bool {
	switch strings.ToLower(Get("READONLY")) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// Bool reads DOCKERPILOT_<suffix> (or DOCKPANEL_<suffix>) as a flag.
func Bool(suffix string) bool {
	switch strings.ToLower(Get(suffix)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// InsecureNoAuth is the explicit opt-in to run the API without login. Without
// it the server refuses to start when no admin credentials are configured.
func InsecureNoAuth() bool {
	return Bool("INSECURE_NO_AUTH")
}

var envNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// SafeEnvName is false for variables that would change how docker, the
// dynamic loader or the shell behave instead of reaching the containers.
func SafeEnvName(name string) bool {
	if !envNameRE.MatchString(name) {
		return false
	}
	up := strings.ToUpper(name)
	for _, p := range []string{"LD_", "DOCKER_", "COMPOSE_", "BUILDKIT_", "GIT_", "SSH_", "DYLD_", "DOCKERPILOT_", "DOCKPANEL_"} {
		if strings.HasPrefix(up, p) {
			return false
		}
	}
	switch up {
	case "PATH", "HOME", "SHELL", "IFS", "ENV", "BASH_ENV", "TMPDIR", "GODEBUG", "GOTRACEBACK",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY":
		return false
	}
	return true
}
