package cicd

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Access protection happens at the proxy: an IP allowlist and HTTP basic
// auth middlewares on the app's router. The app never sees a request that
// did not pass them, and the panel keeps the only copy of the password.

const (
	maxAllowIPs = 20
	// accessCost is low on purpose: the proxy checks the hash on every
	// request, and the password is 24 random characters (about 139 bits),
	// so the cost adds no strength against guessing.
	accessCost     = 6
	accessAlphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

var accessUserRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`)

// ErrAccessOff: the app has no password to show or replace.
var ErrAccessOff = errors.New("a proteção por senha está desligada nesta app")

func accessAAD(id string) string { return "cicd|" + id + "|access" }

func normalizeAccess(a *App) error {
	ac := &a.Access
	ac.Password = strings.ToLower(strings.TrimSpace(ac.Password))
	switch ac.Password {
	case "", "previews", "all":
	default:
		return errors.New("proteção por senha: previews, all ou vazio")
	}
	ac.User = strings.TrimSpace(ac.User)
	switch {
	case ac.Password == "":
		ac.User = ""
	case ac.User == "":
		ac.User = "dockpilot"
	case !accessUserRE.MatchString(ac.User):
		return errors.New("usuário de acesso inválido: até 32 letras, números, ponto, hífen ou sublinhado")
	}
	if len(ac.AllowIPs) > maxAllowIPs {
		return fmt.Errorf("no máximo %d IPs ou faixas liberados", maxAllowIPs)
	}
	var out []string
	seen := map[string]bool{}
	for _, raw := range ac.AllowIPs {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		norm, err := normalizeSource(v)
		if err != nil {
			return err
		}
		if !seen[norm] {
			seen[norm] = true
			out = append(out, norm)
		}
	}
	ac.AllowIPs = out
	// A port published on the host bypasses the proxy, and with it the door.
	if (ac.Password == "all" || len(out) > 0) && a.Deploy.PublishPort > 0 && a.Build.Type != BuildCompose {
		return errors.New("a proteção de acesso vale para os domínios, e a porta publicada no host não passa pelo proxy: remova a porta publicada para proteger a app")
	}
	return nil
}

// normalizeSource accepts an address or a CIDR range and writes it the way
// Traefik reads it.
func normalizeSource(v string) (string, error) {
	if strings.Contains(v, "/") {
		p, err := netip.ParsePrefix(v)
		if err != nil {
			return "", fmt.Errorf("faixa inválida: %q (ex.: 10.0.0.0/8)", v)
		}
		return p.Masked().String(), nil
	}
	ip, err := netip.ParseAddr(v)
	if err != nil || ip.Zone() != "" {
		return "", fmt.Errorf("IP inválido: %q (ex.: 203.0.113.7)", v)
	}
	return ip.Unmap().String(), nil
}

func newAccessPassword() string {
	b := make([]byte, 24)
	size := big.NewInt(int64(len(accessAlphabet)))
	for i := range b {
		n, err := rand.Int(rand.Reader, size)
		if err != nil {
			panic(err) // crypto/rand does not fail on supported systems
		}
		b[i] = accessAlphabet[n.Int64()]
	}
	return string(b)
}

// ensureAccessSecret makes the password the first time protection is turned
// on. Turning it off keeps it, so turning it back on asks for the same one.
func (s *Store) ensureAccessSecret(a *App) error {
	if a.Access.Password == "" || a.AccessSecret != "" {
		return nil
	}
	return s.setAccessPassword(a, newAccessPassword())
}

func (s *Store) setAccessPassword(a *App, pw string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), accessCost)
	if err != nil {
		return err
	}
	a.AccessSecret = s.sealValue(accessAAD(a.ID), pw)
	a.AccessHash = string(hash)
	return nil
}

// AccessPassword returns the user and password that open the app.
func (s *Store) AccessPassword(org, id string) (user, password string, err error) {
	a, err := s.Get(org, id)
	if err != nil {
		return "", "", err
	}
	if a.Access.Password == "" || a.AccessSecret == "" {
		return "", "", ErrAccessOff
	}
	pw, err := s.openValue(accessAAD(a.ID), a.AccessSecret)
	if err != nil {
		return "", "", errors.New("a senha está cifrada com outra chave do cofre: gere uma nova")
	}
	return a.Access.User, pw, nil
}

// RotateAccessPassword replaces the password. The containers keep asking for
// the old one until the configuration is applied.
func (s *Store) RotateAccessPassword(org, id string) (user, password string, err error) {
	pw := newAccessPassword()
	err = s.mutate(org, id, func(a *App) error {
		if a.Access.Password == "" {
			return ErrAccessOff
		}
		if err := s.setAccessPassword(a, pw); err != nil {
			return err
		}
		user = a.Access.User
		now := time.Now().UTC()
		a.UpdatedAt, a.ConfigAt = now, &now
		return nil
	})
	if err != nil {
		return "", "", err
	}
	return user, pw, nil
}

// accessGuard is what the proxy checks before a request reaches a slot.
type accessGuard struct {
	users    string   // user:bcrypt for basic auth; "" = no password
	allowIPs []string // source ranges; empty = everyone
}

func guardFor(a *App, preview bool) accessGuard {
	g := accessGuard{allowIPs: a.Access.AllowIPs}
	if a.AccessHash != "" && (a.Access.Password == "all" || (a.Access.Password == "previews" && preview)) {
		g.users = a.Access.User + ":" + a.AccessHash
	}
	return g
}

// labels adds the middlewares to router.
func (g accessGuard) labels(router string, l map[string]string) {
	var chain []string
	if len(g.allowIPs) > 0 {
		l["traefik.http.middlewares."+router+"-ips.ipallowlist.sourcerange"] = strings.Join(g.allowIPs, ",")
		chain = append(chain, router+"-ips")
	}
	if g.users != "" {
		l["traefik.http.middlewares."+router+"-auth.basicauth.users"] = g.users
		l["traefik.http.middlewares."+router+"-auth.basicauth.realm"] = "Dockpilot"
		// The app does not get the password in the Authorization header.
		l["traefik.http.middlewares."+router+"-auth.basicauth.removeheader"] = "true"
		chain = append(chain, router+"-auth")
	}
	if len(chain) > 0 {
		l["traefik.http.routers."+router+".middlewares"] = strings.Join(chain, ",")
	}
}
