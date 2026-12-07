package cicd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"dockerpilot/internal/secrets"
)

// Cmd is a process the pipeline runs.
type Cmd struct {
	Name  string
	Args  []string
	Dir   string
	Env   []string
	Stdin io.Reader
}

func (c Cmd) String() string {
	return c.Name + " " + strings.Join(c.Args, " ")
}

// Exec runs processes. Tests replace it with a fake.
type Exec interface {
	// Run streams stdout and stderr to out.
	Run(ctx context.Context, c Cmd, out io.Writer) error
	// Output returns stdout; stderr goes into the error.
	Output(ctx context.Context, c Cmd) (string, error)
}

// OSExec runs real processes with a minimal environment.
type OSExec struct{}

func (OSExec) command(ctx context.Context, c Cmd) *exec.Cmd {
	cmd := exec.CommandContext(ctx, c.Name, c.Args...)
	cmd.Dir = c.Dir
	cmd.Env = append(BaseEnv(), c.Env...)
	cmd.Stdin = c.Stdin
	cmd.WaitDelay = 10 * time.Second
	killGroup(cmd)
	return cmd
}

func (e OSExec) Run(ctx context.Context, c Cmd, out io.Writer) error {
	cmd := e.command(ctx, c)
	cmd.Stdout = out
	cmd.Stderr = out
	return cmd.Run()
}

func (e OSExec) Output(ctx context.Context, c Cmd) (string, error) {
	cmd := e.command(ctx, c)
	var stdout bytes.Buffer
	stderr := &capped{max: 64 << 10}
	cmd.Stdout = &cappedWriter{buf: &stdout, max: 32 << 20}
	cmd.Stderr = stderr
	err := cmd.Run()
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if len(msg) > 2000 {
			msg = msg[len(msg)-2000:]
		}
		if msg != "" {
			return stdout.String(), fmt.Errorf("%w: %s", err, msg)
		}
	}
	return stdout.String(), err
}

type cappedWriter struct {
	buf *bytes.Buffer
	max int
}

func (w *cappedWriter) Write(p []byte) (int, error) {
	if room := w.max - w.buf.Len(); room > 0 {
		if len(p) > room {
			w.buf.Write(p[:room])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}

type capped struct {
	bytes.Buffer
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.Len(); room > 0 {
		if len(p) > room {
			c.Buffer.Write(p[:room])
		} else {
			c.Buffer.Write(p)
		}
	}
	return len(p), nil
}

// BaseEnv is the environment child processes start from: only what git,
// docker, ssh and trivy need. The panel's own variables (JWT secret, admin
// password, tokens) never reach them, and a compose file cannot interpolate
// them into a container.
func BaseEnv() []string {
	allowed := map[string]bool{
		"PATH": true, "HOME": true, "USER": true, "LOGNAME": true, "LANG": true, "LC_ALL": true, "TZ": true,
		"TMPDIR": true, "TMP": true, "TEMP": true, "XDG_RUNTIME_DIR": true, "SSH_AUTH_SOCK": true,
		"SSL_CERT_FILE": true, "SSL_CERT_DIR": true,
		"DOCKER_CONFIG": true, "DOCKER_CERT_PATH": true, "DOCKER_TLS_VERIFY": true,
		"HTTP_PROXY": true, "HTTPS_PROXY": true, "NO_PROXY": true, "http_proxy": true, "https_proxy": true, "no_proxy": true,
		// Windows needs these to start anything.
		"SystemRoot": true, "SYSTEMROOT": true, "windir": true, "WINDIR": true, "ComSpec": true, "COMSPEC": true,
		"PATHEXT": true, "APPDATA": true, "LOCALAPPDATA": true, "USERPROFILE": true, "ProgramData": true,
		"ProgramFiles": true, "ProgramW6432": true, "HOMEDRIVE": true, "HOMEPATH": true,
	}
	var out []string
	for _, kv := range os.Environ() {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if allowed[k] || strings.HasPrefix(k, "TRIVY_") {
			out = append(out, kv)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// Run log

const maxLogBytes = 5 << 20

// runLog writes a run's log to disk, line by line, with secret values and
// token-looking strings redacted, and fans it out to live viewers.
type runLog struct {
	mu        sync.Mutex
	f         *os.File
	written   int64
	truncated bool
	pending   []byte
	secrets   []string
	subs      map[int]chan []byte
	nextSub   int
	closed    bool
}

func openRunLog(path string) (*runLog, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	l := &runLog{f: f, subs: map[int]chan []byte{}}
	if fi, err := f.Stat(); err == nil {
		l.written = fi.Size()
	}
	return l, nil
}

// hide adds values that must never appear in the log.
func (l *runLog) hide(values ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, v := range values {
		v = strings.TrimSpace(v)
		if len(v) < 6 {
			continue // too short to redact without mangling ordinary words
		}
		l.secrets = append(l.secrets, v)
		for _, line := range strings.Split(v, "\n") {
			if line = strings.TrimSpace(line); len(line) >= 12 && line != v {
				l.secrets = append(l.secrets, line) // lines of keys and certificates
			}
		}
	}
	sort.Slice(l.secrets, func(i, j int) bool { return len(l.secrets[i]) > len(l.secrets[j]) })
}

func (l *runLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return len(p), nil
	}
	l.pending = append(l.pending, p...)
	for {
		i := bytes.IndexAny(l.pending, "\r\n")
		if i < 0 {
			break
		}
		line := string(l.pending[:i])
		// \r\n counts once; a bare \r (progress bars) ends a line too.
		j := i + 1
		if l.pending[i] == '\r' && j < len(l.pending) && l.pending[j] == '\n' {
			j++
		}
		l.pending = l.pending[j:]
		l.emitLocked(line + "\n")
	}
	if len(l.pending) > 16<<10 {
		l.emitLocked(string(l.pending) + "\n")
		l.pending = nil
	}
	return len(p), nil
}

// Printf writes a line of our own (step headers, results).
func (l *runLog) Printf(format string, args ...any) {
	_, _ = l.Write([]byte(fmt.Sprintf(format, args...) + "\n"))
}

func (l *runLog) redact(s string) string {
	for _, v := range l.secrets {
		if strings.Contains(s, v) {
			s = strings.ReplaceAll(s, v, "****")
		}
	}
	return secrets.Redact(s)
}

func (l *runLog) emitLocked(line string) {
	line = l.redact(line)
	if l.written+int64(len(line)) > maxLogBytes {
		if l.truncated {
			return
		}
		l.truncated = true
		line = "… log truncado em 5 MiB\n"
	}
	n, _ := l.f.WriteString(line)
	l.written += int64(n)
	chunk := []byte(line)
	for id, ch := range l.subs {
		select {
		case ch <- chunk:
		default:
			// A viewer that cannot keep up reconnects and rereads the file.
			close(ch)
			delete(l.subs, id)
		}
	}
}

// Subscribe returns how many bytes are already on disk and a channel with
// everything written after that. The channel closes when the run ends.
func (l *runLog) Subscribe() (int64, <-chan []byte, func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ch := make(chan []byte, 1024)
	if l.closed {
		close(ch)
		return l.written, ch, func() {}
	}
	id := l.nextSub
	l.nextSub++
	l.subs[id] = ch
	return l.written, ch, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if c, ok := l.subs[id]; ok {
			close(c)
			delete(l.subs, id)
		}
	}
}

func (l *runLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	if len(l.pending) > 0 {
		l.emitLocked(string(l.pending) + "\n")
		l.pending = nil
	}
	l.closed = true
	for id, ch := range l.subs {
		close(ch)
		delete(l.subs, id)
	}
	return l.f.Close()
}

// ReadLog returns up to max bytes from the end of a log file.
func ReadLog(path string, max int64) ([]byte, error) {
	if path == "" {
		return nil, errors.New("log inválido")
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []byte{}, nil
		}
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	start := int64(0)
	if max > 0 && fi.Size() > max {
		start = fi.Size() - max
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(f, fi.Size()-start))
}

// ReadLogRange returns bytes [0, end) of a log file, capped to the last max.
func ReadLogRange(path string, end, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []byte{}, nil
		}
		return nil, err
	}
	defer f.Close()
	start := int64(0)
	if max > 0 && end > max {
		start = end - max
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(f, end-start))
}
