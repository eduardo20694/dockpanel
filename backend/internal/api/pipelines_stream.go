package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
)

// sse writes Server-Sent Events. X-Accel-Buffering keeps nginx from holding
// the stream back; the write deadline is lifted for the life of the stream.
type sse struct {
	w  http.ResponseWriter
	rc *http.ResponseController
}

func startSSE(w http.ResponseWriter) *sse {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	w.WriteHeader(http.StatusOK)
	s := &sse{w: w, rc: rc}
	_, _ = fmt.Fprint(w, "retry: 3000\n\n")
	_ = rc.Flush()
	return s
}

func (s *sse) send(event string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.sendRaw(event, raw)
}

func (s *sse) sendRaw(event string, raw []byte) error {
	if _, err := fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", event, raw); err != nil {
		return err
	}
	return s.rc.Flush()
}

func (s *sse) ping() error {
	if _, err := fmt.Fprint(s.w, ": ping\n\n"); err != nil {
		return err
	}
	return s.rc.Flush()
}

const (
	sseFallback = 2 * time.Second  // runs executed by another process
	ssePing     = 15 * time.Second // keeps proxies from closing an idle stream
)

// cicdRunEvents streams one run: "run" when its state changes, "log" with
// the new text from offset, and "done" once it finished and the log is sent.
func (s *Server) cicdRunEvents(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	org, id := orgOf(r), chi.URLParam(r, "id")
	if _, err := s.Pipelines.Run(org, id); err != nil {
		cicdErr(w, err)
		return
	}
	offset, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	changed, stop := s.Pipelines.Watch(id)
	defer stop()
	out := startSSE(w)
	fallback, ping := time.NewTicker(sseFallback), time.NewTicker(ssePing)
	defer fallback.Stop()
	defer ping.Stop()
	var last []byte
	for {
		run, err := s.Pipelines.Run(org, id)
		if err != nil {
			_ = out.send("error", map[string]string{"error": err.Error()})
			return
		}
		if raw, _ := json.Marshal(run); !bytes.Equal(raw, last) {
			if out.sendRaw("run", raw) != nil {
				return
			}
			last = raw
		}
		size := offset
		for {
			c, err := s.Pipelines.Log(org, id, offset)
			if err != nil {
				break
			}
			size = c.Size
			if c.Text != "" {
				if out.send("log", map[string]any{"text": c.Text, "offset": c.Offset, "next": c.Next}) != nil {
					return
				}
			}
			offset = c.Next
			if c.Next >= c.Size || c.Text == "" {
				break
			}
		}
		if run.Finished() && offset >= size {
			_ = out.send("done", map[string]string{"status": run.Status})
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		case <-fallback.C:
		case <-ping.C:
			if out.ping() != nil {
				return
			}
			continue
		}
		// Let a burst of log lines land before reading again.
		select {
		case <-r.Context().Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
	}
}

// cicdEvents streams the CI/CD overview whenever a run of the org changes.
func (s *Server) cicdEvents(w http.ResponseWriter, r *http.Request) {
	if !s.pipelinesReady(w) {
		return
	}
	org := orgOf(r)
	changed, stop := s.Pipelines.Watch("")
	defer stop()
	out := startSSE(w)
	fallback, ping := time.NewTicker(5*time.Second), time.NewTicker(ssePing)
	defer fallback.Stop()
	defer ping.Stop()
	var last []byte
	for {
		raw, _ := json.Marshal(s.Pipelines.Overview(org))
		if !bytes.Equal(raw, last) {
			if out.sendRaw("overview", raw) != nil {
				return
			}
			last = raw
		}
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		case <-fallback.C:
		case <-ping.C:
			if out.ping() != nil {
				return
			}
			continue
		}
		// At most about one overview a second.
		select {
		case <-r.Context().Done():
			return
		case <-time.After(time.Second):
		}
	}
}
