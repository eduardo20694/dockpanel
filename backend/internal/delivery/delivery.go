// Package delivery keeps which CI/CD the panel offers: Apps (a repository
// becomes an app with domain, HTTPS and rollback), Pipelines (YAML steps
// that deploy to compose, a Swarm stack or a service) or both. The choice is
// instance-wide, lives in DATA_DIR/delivery.json and is read by the panel
// and by the MCP server, so both offer the same thing.
package delivery

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dockerpilot/internal/envx"
)

// Mode is the CI/CD on offer.
type Mode string

const (
	Apps      Mode = "apps"
	Pipelines Mode = "pipelines"
	Both      Mode = "both"
)

// Where the mode came from.
const (
	SourceEnv   = "env"   // DOCKERPILOT_DELIVERY, which locks it
	SourceSaved = "saved" // chosen in the panel
	SourceAuto  = "auto"  // nothing chosen: guessed from the data
)

// ErrLocked is returned by Set while DOCKERPILOT_DELIVERY decides.
var ErrLocked = errors.New("o modo de entrega está fixado por DOCKERPILOT_DELIVERY")

// Parse reads a mode, accepting the Portuguese names people type in env files.
func Parse(s string) (Mode, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "apps", "app":
		return Apps, true
	case "pipelines", "pipeline":
		return Pipelines, true
	case "both", "ambos", "as duas", "all":
		return Both, true
	}
	return "", false
}

// Has reports whether the mode offers the given side (Apps or Pipelines).
func (m Mode) Has(side Mode) bool { return m == Both || m == side }

// State is what the API returns.
type State struct {
	Mode      Mode      `json:"mode"`
	Source    string    `json:"source"`
	Locked    bool      `json:"locked"`
	UpdatedAt time.Time `json:"updatedAt,omitempty"`
	UpdatedBy string    `json:"updatedBy,omitempty"`
}

type saved struct {
	Mode      Mode      `json:"mode"`
	UpdatedAt time.Time `json:"updatedAt"`
	UpdatedBy string    `json:"updatedBy,omitempty"`
}

// Settings reads and writes the choice. A nil *Settings offers both, so code
// and tests that never set it up keep everything on.
type Settings struct {
	path string
	auto func() Mode

	mu      sync.Mutex
	info    os.FileInfo // of the file read last; a rename (Set) makes a new one
	file    *saved
	guessed Mode
}

// Open uses dataDir/delivery.json. auto picks the mode while nothing was
// chosen; it runs once, on first use.
func Open(dataDir string, auto func() Mode) *Settings {
	return &Settings{path: filepath.Join(dataDir, "delivery.json"), auto: auto}
}

// Current returns the mode in force. The file is read again when it
// changed, so the panel and the MCP server agree without a restart.
func (s *Settings) Current() State {
	if s == nil {
		return State{Mode: Both, Source: SourceAuto}
	}
	if raw := envx.Get("DELIVERY"); raw != "" {
		if m, ok := Parse(raw); ok {
			return State{Mode: m, Source: SourceEnv, Locked: true}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reload()
	if s.file != nil {
		return State{Mode: s.file.Mode, Source: SourceSaved, UpdatedAt: s.file.UpdatedAt, UpdatedBy: s.file.UpdatedBy}
	}
	if s.guessed == "" {
		s.guessed = Apps
		if s.auto != nil {
			if m := s.auto(); m != "" {
				s.guessed = m
			}
		}
	}
	return State{Mode: s.guessed, Source: SourceAuto}
}

// Apps reports whether the Apps CI/CD is on.
func (s *Settings) Apps() bool { return s.Current().Mode.Has(Apps) }

// Pipelines reports whether the Pipelines CI/CD is on.
func (s *Settings) Pipelines() bool { return s.Current().Mode.Has(Pipelines) }

// Set saves the choice of an admin.
func (s *Settings) Set(m Mode, actor string) (State, error) {
	if s == nil {
		return State{}, errors.New("configuração de entrega indisponível")
	}
	if _, ok := Parse(string(m)); !ok {
		return State{}, fmt.Errorf("modo inválido: use apps, pipelines ou both")
	}
	if s.Current().Locked {
		return State{}, ErrLocked
	}
	rec := saved{Mode: m, UpdatedAt: time.Now().UTC(), UpdatedBy: actor}
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return State{}, err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return State{}, err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return State{}, err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return State{}, err
	}
	s.mu.Lock()
	s.info, s.file = nil, nil
	s.mu.Unlock()
	return s.Current(), nil
}

// reload reads the file again when it was replaced or changed; under mu.
func (s *Settings) reload() {
	info, err := os.Stat(s.path)
	if err != nil {
		s.file, s.info = nil, nil
		return
	}
	if s.file != nil && s.info != nil && os.SameFile(s.info, info) && info.ModTime().Equal(s.info.ModTime()) && info.Size() == s.info.Size() {
		return
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var rec saved
	if json.Unmarshal(raw, &rec) != nil {
		return
	}
	if m, ok := Parse(string(rec.Mode)); ok {
		rec.Mode = m
		s.file, s.info = &rec, info
	}
}

// Guess picks the mode while nothing was chosen, from what already exists:
// the side that holds something, both when both do, and Apps on a fresh
// install. An upgrade never hides what people were using.
func Guess(hasApps, hasPipelines bool) Mode {
	switch {
	case hasApps && hasPipelines:
		return Both
	case hasPipelines:
		return Pipelines
	}
	return Apps
}
