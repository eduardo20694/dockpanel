package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"

	"dockerpilot/internal/envx"

	"github.com/golang-jwt/jwt/v5"
)

// SSOInfo is the public configuration for the login screen.
type SSOInfo struct {
	Enabled  bool   `json:"enabled"`
	Issuer   string `json:"issuer,omitempty"`
	ClientID string `json:"clientId,omitempty"`
	Mode     string `json:"mode,omitempty"`
}

// SSOConfig reports whether an external identity provider is configured.
// Mode "hmac" is the built-in verifier (tests and simple shared-secret IdPs).
// Mode "oidc" means an issuer is set and tokens are expected to be HS256 with
// DOCKERPILOT_OIDC_HMAC_SECRET, or the deployment documents a JWKS verifier later.
func SSOConfig() SSOInfo {
	info := SSOInfo{
		Issuer:   envx.Get("OIDC_ISSUER"),
		ClientID: envx.Get("OIDC_CLIENT_ID"),
	}
	info.Enabled = info.Issuer != "" && info.ClientID != ""
	if envx.GetRaw("OIDC_HMAC_SECRET") != "" {
		info.Mode = "hmac"
	} else if info.Enabled {
		info.Mode = "oidc"
	}
	return info
}

// ssoMaxAge bounds how old an ID token may be when it is exchanged.
const ssoMaxAge = 10 * time.Minute

var usedSSO = struct {
	sync.Mutex
	ids map[string]time.Time
}{ids: map[string]time.Time{}}

// rememberSSO refuses a token id seen before; ids are kept until they expire.
func rememberSSO(id string, exp time.Time) bool {
	usedSSO.Lock()
	defer usedSSO.Unlock()
	now := time.Now()
	for k, until := range usedSSO.ids {
		if now.After(until) {
			delete(usedSSO.ids, k)
		}
	}
	if _, seen := usedSSO.ids[id]; seen {
		return false
	}
	usedSSO.ids[id] = exp
	return true
}

// ExchangeSSO verifies an ID token and maps it to a Dockpilot user.
// HS256 with DOCKERPILOT_OIDC_HMAC_SECRET is implemented so organizations can
// plug a gateway that signs tokens without bundling a JWKS client.
// The token must carry iss, aud, exp and iat, be at most 10 minutes old and
// is accepted once.
func (s *Service) ExchangeSSO(idToken string) (User, error) {
	if s == nil || !s.Enabled {
		return User{}, ErrAuthDisabled
	}
	cfg := SSOConfig()
	if !cfg.Enabled {
		return User{}, errors.New("SSO não configurado")
	}
	secret := envx.GetRaw("OIDC_HMAC_SECRET")
	if secret == "" {
		return User{}, errors.New("defina DOCKERPILOT_OIDC_HMAC_SECRET para validar o ID token (SSO pronto para o gateway da organização)")
	}
	if len(secret) < minSecretLen {
		return User{}, errors.New("DOCKERPILOT_OIDC_HMAC_SECRET precisa ter pelo menos 32 caracteres")
	}
	parsed, err := jwt.Parse(idToken, func(t *jwt.Token) (interface{}, error) {
		return []byte(secret), nil
	},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(cfg.Issuer),
		jwt.WithAudience(cfg.ClientID),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(30*time.Second),
	)
	if err != nil || !parsed.Valid {
		return User{}, errors.New("ID token inválido")
	}
	claims, ok := parsed.Claims.(jwt.MapClaims)
	if !ok {
		return User{}, errors.New("claims inválidas")
	}
	iat, err := claims.GetIssuedAt()
	if err != nil || iat == nil || time.Since(iat.Time) > ssoMaxAge {
		return User{}, errors.New("ID token antigo demais (iat obrigatório, até 10 minutos)")
	}
	exp, _ := claims.GetExpirationTime()
	replayID := firstClaim(claims, "jti", "nonce")
	if replayID == "" {
		sum := sha256.Sum256([]byte(idToken))
		replayID = hex.EncodeToString(sum[:])
	}
	if !rememberSSO(replayID, exp.Time) {
		return User{}, errors.New("ID token já usado")
	}
	if v, present := claims["email_verified"]; present {
		if b, ok := v.(bool); !ok || !b {
			return User{}, errors.New("email não verificado no provedor")
		}
	}
	email := strings.ToLower(firstClaim(claims, "email"))
	if email == "" && envx.Bool("OIDC_ALLOW_USERNAME") {
		email = strings.ToLower(firstClaim(claims, "preferred_username", "upn"))
	}
	if email == "" || !strings.Contains(email, "@") {
		return User{}, errors.New("token sem email")
	}
	name := firstClaim(claims, "name")
	if name == "" {
		name = email
	}
	roleClaim := ""
	if envx.Bool("OIDC_TRUST_ROLE_CLAIM") {
		roleClaim = firstClaim(claims, "role")
	}
	role := mapRole(roleClaim, claimGroups(claims["groups"]))
	orgID := envx.Get("OIDC_ORG")
	if orgID == "" {
		orgID = "default"
	}
	return User{
		ID:    "sso:" + email,
		Email: email,
		Name:  name,
		Role:  role,
		OrgID: orgID,
		Src:   SrcSSO,
	}, nil
}

// mapRole turns the gateway's groups into a role. Only groups named in
// DOCKERPILOT_OIDC_ADMIN_GROUP, _OPERATOR_GROUP and _AUDITOR_GROUP grant
// anything; everyone else is a viewer. The role claim counts only when
// DOCKERPILOT_OIDC_TRUST_ROLE_CLAIM is on.
func mapRole(role string, groups []string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "admin", "operator", "auditor", "viewer":
		return strings.ToLower(strings.TrimSpace(role))
	}
	best := "viewer"
	rank := map[string]int{"viewer": 1, "auditor": 2, "operator": 3, "admin": 4}
	for _, pair := range [][2]string{
		{envx.Get("OIDC_ADMIN_GROUP"), "admin"},
		{envx.Get("OIDC_OPERATOR_GROUP"), "operator"},
		{envx.Get("OIDC_AUDITOR_GROUP"), "auditor"},
	} {
		if pair[0] == "" {
			continue
		}
		for _, g := range groups {
			if strings.TrimSpace(g) == pair[0] && rank[pair[1]] > rank[best] {
				best = pair[1]
			}
		}
	}
	return best
}

func firstClaim(c jwt.MapClaims, keys ...string) string {
	for _, k := range keys {
		if s, ok := c[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func claimString(v interface{}) string {
	switch t := v.(type) {
	case string:
		return t
	case []interface{}:
		var parts []string
		for _, p := range t {
			if s, ok := p.(string); ok {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, " ")
	default:
		return ""
	}
}

func claimGroups(v interface{}) []string {
	switch t := v.(type) {
	case string:
		if t == "" {
			return nil
		}
		return strings.Split(t, ",")
	case []interface{}:
		var out []string
		for _, p := range t {
			if s, ok := p.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}
