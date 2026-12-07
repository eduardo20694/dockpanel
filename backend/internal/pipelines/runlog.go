package pipelines

import (
	"bytes"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

const maxLogBytes = 20 << 20

// runLog appends a run's output to its log file. It buffers by line so a
// secret split across two writes is still masked, and stops at 20 MB.
type runLog struct {
	mu        sync.Mutex
	f         *os.File
	secrets   []string
	partial   []byte
	size      int64
	truncated bool
	// notify is called after text reaches the file.
	notify func()
}

func openRunLog(path string) (*runLog, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	info, _ := f.Stat()
	l := &runLog{f: f}
	if info != nil {
		l.size = info.Size()
	}
	return l, nil
}

// mask registers values that must never reach the log.
func (l *runLog) mask(values ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, v := range values {
		v = strings.TrimSpace(v)
		if len(v) < 4 {
			continue
		}
		l.secrets = append(l.secrets, v)
		for _, line := range strings.Split(v, "\n") {
			if line = strings.TrimSpace(line); len(line) >= 8 {
				l.secrets = append(l.secrets, line)
			}
		}
	}
	sort.Slice(l.secrets, func(i, j int) bool { return len(l.secrets[i]) > len(l.secrets[j]) })
}

func (l *runLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.partial = append(l.partial, p...)
	for {
		i := bytes.IndexByte(l.partial, '\n')
		if i < 0 {
			break
		}
		l.emit(l.partial[:i+1])
		l.partial = l.partial[i+1:]
	}
	if len(l.partial) > 8192 {
		l.emit(l.partial)
		l.partial = nil
	}
	return len(p), nil
}

func (l *runLog) emit(chunk []byte) {
	if l.truncated || l.f == nil {
		return
	}
	text := string(chunk)
	for _, s := range l.secrets {
		text = strings.ReplaceAll(text, s, "***")
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if l.size+int64(len(text)) > maxLogBytes {
		_, _ = l.f.WriteString("\n…(log truncado em 20 MB)\n")
		l.truncated = true
		return
	}
	n, _ := l.f.WriteString(text)
	l.size += int64(n)
	if l.notify != nil {
		l.notify()
	}
}

// Flush writes a pending partial line.
func (l *runLog) Flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.partial) > 0 {
		l.emit(append(l.partial, '\n'))
		l.partial = nil
	}
}

// Sys writes a Dockpilot line (not command output).
func (l *runLog) Sys(format string, args ...any) {
	l.Flush()
	msg := fmt.Sprintf(format, args...)
	_, _ = l.Write([]byte(fmt.Sprintf("[%s] ▸ %s\n", time.Now().Format("15:04:05"), msg)))
}

func (l *runLog) Close() {
	l.Flush()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		_ = l.f.Close()
		l.f = nil
	}
}
