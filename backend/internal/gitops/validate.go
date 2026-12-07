package gitops

import (
	"errors"
	"net/url"
	"path"
	"regexp"
	"strings"

	"dockerpilot/internal/envx"
)

var (
	branchRE    = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)
	scpLikeRE   = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+:[A-Za-z0-9._/~-]+$`)
	stackNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)
)

// ValidateRepoURL accepts https://, ssh:// and git@host:path remotes. Local
// paths, file://, ext:: and option-looking values are refused, and so is a
// password embedded in the URL: it belongs in the credential field, which is
// never returned.
func ValidateRepoURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "-") || strings.ContainsAny(raw, " \t\r\n") {
		return errors.New("URL do repositório inválida")
	}
	if scpLikeRE.MatchString(raw) {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || strings.HasPrefix(u.Host, "-") {
		return errors.New("URL do repositório inválida")
	}
	switch u.Scheme {
	case "https", "ssh":
	case "http":
		if !envx.Bool("GITOPS_ALLOW_HTTP") {
			return errors.New("use https:// (http só com DOCKERPILOT_GITOPS_ALLOW_HTTP=1)")
		}
	default:
		return errors.New("protocolo não permitido: use https:// ou ssh://")
	}
	if _, hasPass := u.User.Password(); hasPass {
		return errors.New("não coloque senha ou token na URL: use o campo de credencial")
	}
	return nil
}

// ValidateBranch refuses names git would read as options or that climb paths.
func ValidateBranch(b string) error {
	if !branchRE.MatchString(b) || strings.HasPrefix(b, "-") || strings.Contains(b, "..") {
		return errors.New("branch inválida")
	}
	return nil
}

// ValidateComposePath keeps the compose file inside the checkout.
func ValidateComposePath(p string) error {
	if p == "" || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "-") || strings.Contains(p, "\\") ||
		strings.Contains(p, "..") || path.Clean(p) != p {
		return errors.New("caminho do compose inválido: use um caminho relativo dentro do repositório")
	}
	return nil
}

// ValidStack checks a stack name before it becomes a folder name.
func ValidStack(s string) error {
	if !stackNameRE.MatchString(s) || strings.Contains(s, "..") {
		return errors.New("nome de stack inválido")
	}
	return nil
}

// PublicURL removes any userinfo before a URL is shown.
func PublicURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil || u.Scheme == "" {
		return raw
	}
	u.User = nil
	return u.String()
}
