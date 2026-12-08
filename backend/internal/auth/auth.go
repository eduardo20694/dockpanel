package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"dockerpilot/internal/envx"

	"github.com/golang-jwt/jwt/v5"
)

const (
	cookieName       = "dockerpilot_token"
	legacyCookieName = "dockpanel_token"
	defaultExpiry    = 24 * time.Hour
	tokenIssuer      = "dockpilot"
	minSecretLen     = 32
)

// Token sources. The middleware treats each one differently: env admin tokens
// must still match the configured admin, directory tokens are reloaded from
// the directory on every request, SSO tokens live until they expire.
const (
	SrcEnv       = "env"
	SrcDirectory = "dir"
	SrcSSO       = "sso"
)

var (
	ErrInvalidCredentials = errors.New("email ou senha inválidos")
	ErrAuthDisabled       = errors.New("autenticação desabilitada")
	ErrWeakSecret         = errors.New("DOCKERPILOT_JWT_SECRET precisa ter pelo menos 32 caracteres")
	ErrExampleSecret      = errors.New("DOCKERPILOT_JWT_SECRET ou DOCKERPILOT_ADMIN_PASSWORD ainda tem o valor de exemplo do repositório: troque antes de subir")
)

// exampleValues are the placeholders shipped in .env.example and the README.
// Anyone can read them, so a deployment that kept one is open to the world.
var exampleValues = map[string]bool{
	"troque-este-segredo-em-producao-min-32": true,
	"<segredo-com-32-ou-mais>":               true,
	"troque-esta-senha":                      true,
	"senha-forte":                            true,
}

// User is an authenticated principal (env admin, directory user, or SSO).
type User struct {
	ID     string   `json:"id"`
	Email  string   `json:"email"`
	Name   string   `json:"name"`
	Role   string   `json:"role"`
	OrgID  string   `json:"orgId,omitempty"`
	Src    string   `json:"-"`
	KeyID  string   `json:"-"`
	Stacks []string `json:"-"`
	Hosts  []string `json:"-"`
	Guest  bool     `json:"-"`
}

type Claims struct {
	UserID string `json:"uid"`
	Email  string `json:"email"`
	Name   string `json:"name"`
	Role   string `json:"role"`
	OrgID  string `json:"org,omitempty"`
	Src    string `json:"src"`
	jwt.RegisteredClaims
}

type Service struct {
	Enabled bool
	// Revoked, when set, holds tokens ended by logout before they expire.
	Revoked  *Revocations
	secret   []byte
	email    string
	passHash [32]byte
	name     string
}

// NewService builds env-based break-glass admin auth.
// Requires DOCKERPILOT_ADMIN_EMAIL + DOCKERPILOT_ADMIN_PASSWORD
// (DOCKPANEL_* remains accepted). Otherwise Enabled=false.
func NewService() (*Service, error) {
	email := strings.TrimSpace(strings.ToLower(envx.Get("ADMIN_EMAIL")))
	pass := envx.GetRaw("ADMIN_PASSWORD")
	if email == "" || pass == "" {
		return &Service{Enabled: false}, nil
	}
	secret := envx.GetRaw("JWT_SECRET")
	if exampleValues[strings.TrimSpace(secret)] || exampleValues[pass] {
		return nil, ErrExampleSecret
	}
	if secret == "" {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		secret = base64.RawURLEncoding.EncodeToString(b)
		fmt.Println("aviso: DOCKERPILOT_JWT_SECRET não definido — usando segredo efêmero (reiniciar invalida sessões)")
	} else if len(secret) < minSecretLen {
		return nil, ErrWeakSecret
	}
	name := strings.TrimSpace(envx.Get("ADMIN_NAME"))
	if name == "" {
		name = "Administrador"
	}
	return &Service{
		Enabled:  true,
		secret:   []byte(secret),
		email:    email,
		passHash: sha256.Sum256([]byte(pass)),
		name:     name,
	}, nil
}

func (s *Service) AdminUser() User {
	return User{ID: "admin", Email: s.email, Name: s.name, Role: "admin", OrgID: "default", Src: SrcEnv}
}

// Issue signs a token for a directory or SSO user. The service must be enabled
// so a stable JWT secret exists.
func (s *Service) Issue(u User) (string, error) {
	if !s.Enabled {
		return "", ErrAuthDisabled
	}
	if u.Role == "" {
		u.Role = "viewer"
	}
	if u.OrgID == "" {
		u.OrgID = "default"
	}
	if u.Src == "" {
		u.Src = SrcDirectory
	}
	return s.sign(u)
}

type LoginResult struct {
	AccessToken string
	User        User
}

// CheckAdmin compares the env admin credentials in constant time. Both sides
// are hashed first so the comparison does not leak the password length.
func (s *Service) CheckAdmin(email, password string) (User, bool) {
	if !s.Enabled {
		return User{}, false
	}
	email = strings.TrimSpace(strings.ToLower(email))
	got := sha256.Sum256([]byte(password))
	emailOK := subtle.ConstantTimeCompare([]byte(email), []byte(s.email)) == 1
	passOK := subtle.ConstantTimeCompare(got[:], s.passHash[:]) == 1
	if !emailOK || !passOK {
		return User{}, false
	}
	return s.AdminUser(), true
}

func (s *Service) Login(email, password string) (LoginResult, error) {
	if !s.Enabled {
		return LoginResult{}, ErrAuthDisabled
	}
	u, ok := s.CheckAdmin(email, password)
	if !ok {
		return LoginResult{}, ErrInvalidCredentials
	}
	access, err := s.sign(u)
	if err != nil {
		return LoginResult{}, err
	}
	return LoginResult{AccessToken: access, User: u}, nil
}

func newTokenID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (s *Service) sign(u User) (string, error) {
	now := time.Now()
	jti, err := newTokenID()
	if err != nil {
		return "", err
	}
	claims := Claims{
		UserID: u.ID,
		Email:  u.Email,
		Name:   u.Name,
		Role:   u.Role,
		OrgID:  u.OrgID,
		Src:    u.Src,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        jti,
			Issuer:    tokenIssuer,
			Subject:   u.ID,
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now.Add(-time.Second)),
			ExpiresAt: jwt.NewNumericDate(now.Add(defaultExpiry)),
		},
	}
	t := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return t.SignedString(s.secret)
}

// ParseToken verifies signature, issuer, expiry and revocation. Tokens signed
// before these claims existed (no jti or source) are refused, which asks
// everyone to log in once after the upgrade.
func (s *Service) ParseToken(token string) (*Claims, error) {
	if !s.Enabled || token == "" {
		return nil, errors.New("unauthorized")
	}
	parsed, err := jwt.ParseWithClaims(token, &Claims{}, func(t *jwt.Token) (interface{}, error) {
		return s.secret, nil
	},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(tokenIssuer),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(30*time.Second),
	)
	if err != nil {
		return nil, err
	}
	claims, ok := parsed.Claims.(*Claims)
	if !ok || !parsed.Valid {
		return nil, errors.New("invalid token")
	}
	if claims.ID == "" || claims.UserID == "" {
		return nil, errors.New("token sem identificador")
	}
	switch claims.Src {
	case SrcEnv, SrcDirectory, SrcSSO:
	default:
		return nil, errors.New("token de origem desconhecida")
	}
	if s.Revoked.Has(claims.ID) {
		return nil, errors.New("sessão encerrada")
	}
	return claims, nil
}

// Revoke ends the session behind token until it would have expired.
func (s *Service) Revoke(token string) error {
	claims, err := s.ParseToken(token)
	if err != nil {
		return err
	}
	exp := time.Now().Add(defaultExpiry)
	if claims.ExpiresAt != nil {
		exp = claims.ExpiresAt.Time
	}
	return s.Revoked.Add(claims.ID, exp)
}

// IsAdminClaims reports whether an env-admin token still names the admin
// configured now. Changing DOCKERPILOT_ADMIN_EMAIL ends the old sessions.
func (s *Service) IsAdminClaims(c *Claims) bool {
	return c != nil && c.Src == SrcEnv && c.UserID == "admin" &&
		subtle.ConstantTimeCompare([]byte(strings.ToLower(c.Email)), []byte(s.email)) == 1
}

func (s *Service) UserFromClaims(c *Claims) User {
	return User{ID: c.UserID, Email: c.Email, Name: c.Name, Role: c.Role, OrgID: c.OrgID, Src: c.Src}
}

func CookieName() string       { return cookieName }
func LegacyCookieName() string { return legacyCookieName }
func TokenExpiry() time.Time   { return time.Now().Add(defaultExpiry) }
