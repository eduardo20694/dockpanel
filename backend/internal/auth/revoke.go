package auth

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Revocations keeps the ids of tokens ended before their expiry (logout).
// Entries drop out once the token would have expired anyway, so the file stays
// small. A nil *Revocations revokes nothing and reports nothing revoked.
type Revocations struct {
	mu   sync.Mutex
	path string
	ids  map[string]int64 // jti -> expiry (unix seconds)
}

// OpenRevocations loads revoked_tokens.json from dir, creating it on first use.
func OpenRevocations(dir string) (*Revocations, error) {
	if dir == "" {
		dir = "data"
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	r := &Revocations{path: filepath.Join(dir, "revoked_tokens.json"), ids: map[string]int64{}}
	raw, err := os.ReadFile(r.path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &r.ids); err != nil {
			return nil, err
		}
	}
	if r.ids == nil {
		r.ids = map[string]int64{}
	}
	r.mu.Lock()
	r.pruneLocked(time.Now())
	r.mu.Unlock()
	return r, nil
}

// Add revokes jti until exp.
func (r *Revocations) Add(jti string, exp time.Time) error {
	if r == nil || jti == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(time.Now())
	r.ids[jti] = exp.Unix()
	return r.flushLocked()
}

// Has reports whether jti was revoked and has not expired yet.
func (r *Revocations) Has(jti string) bool {
	if r == nil || jti == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	exp, ok := r.ids[jti]
	return ok && time.Now().Unix() <= exp+60
}

func (r *Revocations) pruneLocked(now time.Time) {
	for id, exp := range r.ids {
		if now.Unix() > exp+60 {
			delete(r.ids, id)
		}
	}
}

func (r *Revocations) flushLocked() error {
	raw, err := json.Marshal(r.ids)
	if err != nil {
		return err
	}
	tmp := r.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, r.path)
}
