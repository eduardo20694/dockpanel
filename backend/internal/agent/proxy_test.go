package agent

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeDocker answers on a unix socket like the Docker API would.
func fakeDocker(t *testing.T) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "docker.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Skip("sem socket unix:", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/_ping", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("OK")) })
	mux.HandleFunc("/v1.45/containers/json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"Id":"abc","Query":"` + r.URL.RawQuery + `"}]`))
	})
	mux.HandleFunc("/v1.45/events", func(w http.ResponseWriter, r *http.Request) {
		f := w.(http.Flusher)
		for i := 0; i < 3; i++ {
			_, _ = w.Write([]byte(`{"n":1}` + "\n"))
			f.Flush()
			time.Sleep(30 * time.Millisecond)
		}
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

func TestDockerProxyKey(t *testing.T) {
	sock := fakeDocker(t)
	key := "k3y-de-teste-com-32-caracteres-ok"
	ts := httptest.NewServer(NewDockerProxy(sock, key))
	defer ts.Close()
	get := func(path string) (int, string) {
		resp, err := http.Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, body := get("/" + key + "/v1.45/containers/json?all=1"); code != 200 || !strings.Contains(body, `"Query":"all=1"`) {
		t.Fatalf("%d %s", code, body)
	}
	if code, body := get("/" + key + "/_ping"); code != 200 || body != "OK" {
		t.Fatalf("%d %s", code, body)
	}
	for _, bad := range []string{"/_ping", "/v1.45/containers/json", "/errada/_ping", "/" + key + "x/_ping", "/" + key[:10] + "/_ping"} {
		if code, _ := get(bad); code != http.StatusNotFound {
			t.Errorf("%s: %d", bad, code)
		}
	}
	if code, body := get(HealthPath); code != 200 || body != "ok\n" {
		t.Fatalf("health: %d %s", code, body)
	}

	// Streams arrive as they are written, not at the end.
	resp, err := http.Get(ts.URL + "/" + key + "/v1.45/events")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	start := time.Now()
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || line != `{"n":1}`+"\n" || time.Since(start) > 50*time.Millisecond {
		t.Fatalf("stream: %q %v %s", line, err, time.Since(start))
	}
}

func TestDockerProxyWithoutKeyAndDown(t *testing.T) {
	ts := httptest.NewServer(NewDockerProxy(filepath.Join(t.TempDir(), "nada.sock"), ""))
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/_ping")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("%d", resp.StatusCode)
	}
}

func TestValidKey(t *testing.T) {
	for k, want := range map[string]bool{
		"0123456789abcdef":         true,
		"curta":                    false,
		"com espaço 0123456789":    false,
		"com/barra/0123456789abcd": false,
		strings.Repeat("a", 129):   false,
		"Abc-def_0123456789":       true,
	} {
		if ValidKey(k) != want {
			t.Errorf("%q", k)
		}
	}
}
