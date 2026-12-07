package auth

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type factor struct {
	Secret   string    `json:"secret,omitempty"`
	Passkeys []Passkey `json:"passkeys,omitempty"`
	// LastCounter is the TOTP time step last accepted; a code is never accepted twice.
	LastCounter int64 `json:"lastCounter,omitempty"`
}

func mfaKey(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

type MFAStore struct {
	mu   sync.Mutex
	path string
	docs map[string]factor
}

func OpenMFA(dir string) (*MFAStore, error) {
	if dir == "" {
		dir = "data"
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &MFAStore{path: filepath.Join(dir, "mfa.json"), docs: map[string]factor{}}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}
	if len(raw) > 0 {
		var docs map[string]factor
		if err := json.Unmarshal(raw, &docs); err != nil {
			// A corrupt file must not silently turn MFA off for everyone.
			return nil, err
		}
		for k, v := range docs {
			s.docs[mfaKey(k)] = v
		}
	}
	return s, nil
}

func (s *MFAStore) HasTOTP(email string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.docs[mfaKey(email)].Secret != ""
}

func (s *MFAStore) ConfirmTOTP(email, secret, code string, at time.Time) error {
	if !VerifyTOTP(secret, code, at) {
		return errMFA
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.docs[mfaKey(email)]
	cur.Secret = secret
	cur.LastCounter = at.Unix() / 30
	s.docs[mfaKey(email)] = cur
	return s.flush()
}

// CheckTOTP is true when the account has no TOTP or the code is valid and was
// not used before. A valid code is consumed.
func (s *MFAStore) CheckTOTP(email, code string, at time.Time) bool {
	if s == nil || !s.HasTOTP(email) {
		return true
	}
	return s.UseTOTP(email, code, at)
}

// UseTOTP accepts a code once: a replayed or older code is refused.
func (s *MFAStore) UseTOTP(email, code string, at time.Time) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.docs[mfaKey(email)]
	if !ok || cur.Secret == "" {
		return false
	}
	counter, ok := matchTOTP(cur.Secret, code, at)
	if !ok || counter <= cur.LastCounter {
		return false
	}
	cur.LastCounter = counter
	s.docs[mfaKey(email)] = cur
	_ = s.flush()
	return true
}

func (s *MFAStore) AddPasskey(email string, key Passkey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.docs[mfaKey(email)]
	cur.Passkeys = append(cur.Passkeys, key)
	s.docs[mfaKey(email)] = cur
	return s.flush()
}

func (s *MFAStore) Passkeys(email string) []Passkey {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Passkey{}, s.docs[mfaKey(email)].Passkeys...)
}

func (s *MFAStore) flush() error {
	raw, err := json.MarshalIndent(s.docs, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

var errMFA = mfaError("código TOTP inválido")

type mfaError string

func (e mfaError) Error() string { return string(e) }
