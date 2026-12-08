package api

import (
	"dockerpilot/internal/secrets"

	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/go-chi/chi/v5"
)

type ContainerSummary struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Image   string            `json:"image"`
	Status  string            `json:"status"`
	State   string            `json:"state"`
	Created int64             `json:"created"`
	Ports   []types.Port      `json:"ports"`
	Labels  map[string]string `json:"labels"`
}

func (s *Server) listContainers(w http.ResponseWriter, r *http.Request) {
	dc, err := s.dockerClient(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	ctx := r.Context()
	list, err := dc.CLI.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		writeErr(w, err)
		return
	}

	u := userFromContext(r)
	hide := belowOperator(r)
	out := make([]ContainerSummary, 0, len(list))
	for _, c := range list {
		if !scopeAllowsLabels(u, c.Labels) {
			continue
		}
		if hide {
			c.Labels = secrets.RedactLabels(c.Labels)
		}
		name := ""
		if len(c.Names) > 0 {
			name = c.Names[0][1:]
		}
		out = append(out, ContainerSummary{
			ID: c.ID, Name: name, Image: c.Image, Status: c.Status,
			State: c.State, Created: c.Created, Ports: c.Ports, Labels: c.Labels,
		})
	}
	writeJSON(w, out)
}

func (s *Server) inspectContainer(w http.ResponseWriter, r *http.Request) {
	dc, err := s.dockerClient(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	id := chi.URLParam(r, "id")
	info, err := dc.CLI.ContainerInspect(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	if belowOperator(r) {
		// Environment values are where compose and the vault put passwords.
		// Read-only roles see the variable names, not the values.
		if info.Config != nil {
			info.Config.Env = secrets.RedactEnv(info.Config.Env)
			info.Config.Cmd = nil
			info.Config.Entrypoint = nil
			info.Config.Labels = secrets.RedactLabels(info.Config.Labels)
		}
		info.Args = nil
	}
	writeJSON(w, info)
}

func (s *Server) startContainer(w http.ResponseWriter, r *http.Request) {
	dc, err := s.dockerClient(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	id := chi.URLParam(r, "id")
	if err := dc.CLI.ContainerStart(r.Context(), id, container.StartOptions{}); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]string{"status": "started"})
}

func (s *Server) stopContainer(w http.ResponseWriter, r *http.Request) {
	dc, err := s.dockerClient(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	id := chi.URLParam(r, "id")
	if err := dc.CLI.ContainerStop(r.Context(), id, container.StopOptions{}); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]string{"status": "stopped"})
}

func (s *Server) restartContainer(w http.ResponseWriter, r *http.Request) {
	dc, err := s.dockerClient(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	id := chi.URLParam(r, "id")
	if err := dc.CLI.ContainerRestart(r.Context(), id, container.StopOptions{}); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]string{"status": "restarted"})
}

func (s *Server) removeContainer(w http.ResponseWriter, r *http.Request) {
	dc, err := s.dockerClient(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	id := chi.URLParam(r, "id")
	force := r.URL.Query().Get("force") == "true"
	if err := dc.CLI.ContainerRemove(r.Context(), id, container.RemoveOptions{Force: force}); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]string{"status": "removed"})
}

func (s *Server) logsContainer(w http.ResponseWriter, r *http.Request) {
	dc, err := s.dockerClient(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	id := chi.URLParam(r, "id")
	follow := r.URL.Query().Get("follow") == "true"

	// A container without a TTY sends stdout/stderr multiplexed, each frame
	// behind an 8-byte header. Those bytes must be stripped, or they show up as
	// stray characters at the start of every log line.
	info, err := dc.CLI.ContainerInspect(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	tty := info.Config != nil && info.Config.Tty

	reader, err := dc.CLI.ContainerLogs(r.Context(), info.ID, container.LogsOptions{
		ShowStdout: true, ShowStderr: true, Follow: follow, Tail: logTail(r.URL.Query().Get("tail")), Timestamps: true,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	defer reader.Close()

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	out := io.Writer(w)
	if f, ok := w.(http.Flusher); ok {
		out = flushWriter{w: w, f: f}
	}
	if tty {
		_, _ = io.Copy(out, reader)
		return
	}
	_, _ = stdcopy.StdCopy(out, out, reader)
}

// logTail validates ?tail=: a positive line count up to 5000, default 300.
func logTail(raw string) string {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return "300"
	}
	if n > 5000 {
		n = 5000
	}
	return strconv.Itoa(n)
}

type flushWriter struct {
	w io.Writer
	f http.Flusher
}

func (fw flushWriter) Write(p []byte) (int, error) {
	n, err := fw.w.Write(p)
	fw.f.Flush()
	return n, err
}

func (s *Server) execCreate(w http.ResponseWriter, r *http.Request) {
	dc, err := s.dockerClient(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	id := chi.URLParam(r, "id")
	var body struct {
		Cmd []string `json:"cmd"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "corpo inválido", http.StatusBadRequest)
		return
	}
	if len(body.Cmd) == 0 {
		body.Cmd = []string{"/bin/sh"}
	}
	execID, err := dc.CLI.ContainerExecCreate(r.Context(), id, types.ExecConfig{
		Cmd: body.Cmd, AttachStdin: true, AttachStdout: true, AttachStderr: true, Tty: true,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, map[string]string{"execId": execID.ID})
}

func (s *Server) liveContainerStats(w http.ResponseWriter, r *http.Request) {
	dc, err := s.dockerClient(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	ctx := r.Context()
	list, err := dc.CLI.ContainerList(ctx, container.ListOptions{})
	if err != nil {
		writeErr(w, err)
		return
	}

	var ids []string
	for _, c := range list {
		if c.State == "running" {
			ids = append(ids, c.ID)
		}
	}

	out := make([]StatFrame, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			stats, err := dc.CLI.ContainerStats(ctx, id, false)
			if err != nil {
				return
			}
			var raw dockerStatsRaw
			if err := json.NewDecoder(stats.Body).Decode(&raw); err != nil {
				stats.Body.Close()
				return
			}
			stats.Body.Close()
			out[i] = toStatFrame(id, raw)
		}(i, id)
	}
	wg.Wait()

	result := make([]StatFrame, 0, len(ids))
	for _, f := range out {
		if f.ID != "" {
			result = append(result, f)
		}
	}
	writeJSON(w, result)
}
