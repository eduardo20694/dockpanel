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
	userID := strings.TrimSpace(body.UserID)
	role := strings.ToLower(strings.TrimSpace(body.Role))
	actor := ""
	if u := userFromContext(r); u != nil {
		actor = u.Role
		if userID == "" {
			userID = u.ID
		}
		// Only an admin issues keys on behalf of someone else.
		if userID != u.ID && rbac.Rank(u.Role) < rbac.Rank(rbac.RoleAdmin) {
			writeForbidden(w, "só um admin cria chave para outra pessoa")
			return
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
	if !rbac.CanGrant(actor, role) {
		writeForbidden(w, "a chave não pode ter papel acima do seu")
		return
	}
	if body.TTLDays < 0 || body.TTLDays > 3650 {
		http.Error(w, `{"error":"ttlDays entre 0 e 3650"}`, http.StatusBadRequest)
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
	id := chi.URLParam(r, "id")
	if err := s.canManageKey(r, id); err != nil {
		writeForbidden(w, err.Error())
		return
	}
	if err := s.Keys.Revoke(orgFrom(r), id); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// canManageKey lets admins revoke any key of their organization. Everyone else
// revokes only keys they own or keys that do not outrank them.
func (s *Server) canManageKey(r *http.Request, id string) error {
	u := userFromContext(r)
	if u == nil || rbac.Rank(u.Role) >= rbac.Rank(rbac.RoleAdmin) {
		return nil
	}
	k, err := s.Keys.Get(orgFrom(r), id)
	if err != nil {
		return nil // Revoke answers "não encontrada".
	}
	if k.UserID == u.ID || rbac.Rank(k.Role) <= rbac.Rank(u.Role) {
		return nil
	}
	return simpleError("permissão insuficiente para revogar esta chave")
}

func orgFrom(r *http.Request) string {
	if u := userFromContext(r); u != nil && u.OrgID != "" {
		return u.OrgID
	}
	return "default"
}
