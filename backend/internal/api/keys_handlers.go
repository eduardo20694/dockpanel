package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"dockerpilot/internal/rbac"

	"github.com/go-chi/chi/v5"
)

func writeForbidden(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func (s *Server) listAPIKeys(w http.ResponseWriter, r *http.Request) {
	if s.Keys == nil {
		writeJSON(w, map[string]any{"keys": []any{}})
		return
	}
	orgID := orgFrom(r)
	list, err := s.Keys.List(orgID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"keys": list})
}

func (s *Server) createAPIKey(w http.ResponseWriter, r *http.Request) {
	if s.Keys == nil {
		writeErr(w, simpleError("chaves indisponíveis"))
		return
	}
	var body struct {
		Name    string `json:"name"`
		UserID  string `json:"userId"`
		Role    string `json:"role"`
		TTLDays int    `json:"ttlDays"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"error":"json inválido"}`, http.StatusBadRequest)
		return
	}
	orgID := orgFrom(r)
	userID := body.UserID
	role := strings.ToLower(strings.TrimSpace(body.Role))
	callerRole := ""
	if u := userFromContext(r); u != nil {
		callerRole = u.Role
		if userID == "" {
			userID = u.ID
		}
		if role == "" {
			role = u.Role
		}
		// Only an admin may issue a key on behalf of someone else.
		if userID != u.ID && rbac.Rank(u.Role) < rbac.Rank(rbac.RoleAdmin) {
			writeForbidden(w, "só um admin emite chave para outra pessoa")
			return
		}
		// A scoped or guest key must not mint unscoped keys.
		if u.KeyID != "" && (u.Guest || len(u.Hosts) > 0 || len(u.Stacks) > 0) {
			writeForbidden(w, "chave com escopo não emite outras chaves")
			return
		}
	}
	if role == "" {
		role = "operator"
	}
	if !rbac.CanGrant(callerRole, role) {
		writeForbidden(w, "papel acima do seu: não é possível emitir chave "+role)
		return
	}
	ttl := time.Duration(body.TTLDays) * 24 * time.Hour
	token, key, err := s.Keys.Issue(orgID, userID, body.Name, role, ttl)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]any{"token": token, "key": key})
}

func (s *Server) revokeAPIKey(w http.ResponseWriter, r *http.Request) {
	if s.Keys == nil {
		writeErr(w, simpleError("chaves indisponíveis"))
		return
	}
	if err := s.Keys.Revoke(orgFrom(r), chi.URLParam(r, "id")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func orgFrom(r *http.Request) string {
	if u := userFromContext(r); u != nil && u.OrgID != "" {
		return u.OrgID
	}
	return "default"
}
