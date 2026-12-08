package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"dockerpilot/internal/audit"
	"dockerpilot/internal/delivery"
)

// deliverySide says which CI/CD a request belongs to; "" for everything else.
func deliverySide(path string) delivery.Mode {
	under := func(prefix string) bool { return path == prefix || strings.HasPrefix(path, prefix+"/") }
	switch {
	case under("/api/apps"), under("/api/runs"), under("/api/edge"), strings.HasPrefix(path, "/api/cicd/hook/"):
		return delivery.Apps
	case strings.HasPrefix(path, "/api/cicd/webhook/"):
		// One URL for both: repositories of the Pipelines have repo_ IDs.
		if strings.HasPrefix(strings.TrimPrefix(path, "/api/cicd/webhook/"), "repo_") {
			return delivery.Pipelines
		}
		return delivery.Apps
	case strings.HasPrefix(path, "/api/cicd/"):
		return delivery.Pipelines
	}
	return ""
}

// deliveryMiddleware answers 409 for the CI/CD that is turned off, webhooks
// included, so nothing of it runs or changes until an admin turns it on.
func (s *Server) deliveryMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		side := deliverySide(r.URL.Path)
		if side == "" || s.Delivery.Current().Mode.Has(side) {
			next.ServeHTTP(w, r)
			return
		}
		msg := "As apps estão desligadas neste painel. Um admin liga em Organização → Entrega."
		if side == delivery.Pipelines {
			msg = "As pipelines estão desligadas neste painel. Um admin liga em Organização → Entrega."
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": msg, "code": "delivery_off", "side": string(side)})
	})
}

func writeJSONStatus(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type deliveryView struct {
	delivery.State
	Apps      int `json:"apps"`
	Pipelines int `json:"pipelines"`
}

func (s *Server) deliveryState(r *http.Request) deliveryView {
	v := deliveryView{State: s.Delivery.Current()}
	if s.CICD != nil && s.CICD.Store != nil {
		v.Apps = len(s.CICD.Store.List(orgOf(r)))
	}
	if s.Pipelines != nil {
		if list, err := s.Pipelines.Pipelines(orgOf(r)); err == nil {
			v.Pipelines = len(list)
		}
	}
	return v
}

// GET /api/delivery: the mode in force, where it came from and what each
// side holds. PUT (admin): {"mode": "apps" | "pipelines" | "both"}.
func (s *Server) deliveryHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPut {
		var body struct {
			Mode string `json:"mode"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "json inválido"})
			return
		}
		mode, ok := delivery.Parse(body.Mode)
		if !ok {
			writeJSONStatus(w, http.StatusBadRequest, map[string]string{"error": "modo inválido: use apps, pipelines ou both"})
			return
		}
		actor := ""
		if u := userFromContext(r); u != nil {
			actor = u.Email
		}
		before := s.Delivery.Current().Mode
		if _, err := s.Delivery.Set(mode, actor); err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, delivery.ErrLocked) {
				status = http.StatusConflict
			}
			writeJSONStatus(w, status, map[string]string{"error": err.Error()})
			return
		}
		if s.Audit != nil && before != mode {
			_ = s.Audit.Append(audit.Event{At: time.Now().UTC(), Actor: actor, OrgID: orgOf(r), Action: "delivery mode", Status: http.StatusOK,
				Detail: string(before) + " → " + string(mode)})
		}
	}
	writeJSON(w, s.deliveryState(r))
}
