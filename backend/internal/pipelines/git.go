package pipelines

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// gitAuth prepares the environment for one git command: an askpass script
// for tokens or a key file for SSH, both in a private temp dir. The secret
// never appears in argv or in the mirror's config.
type gitAuth struct {
	env     []string
	cleanup func()
	secret  string
}

func (s *store) auth(r Repo) (*gitAuth, error) {
	a := &gitAuth{cleanup: func() {}}
	a.env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=/bin/false",
		"SSH_ASKPASS=/bin/false",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_SSH_COMMAND=ssh -o BatchMode=yes -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile="+filepath.Join(s.dir, "known_hosts"),
	)
	if r.Credential == "" {
		return a, nil
	}
	cred, err := s.open("repo|"+r.ID, r.Credential)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "dockpilot-gitauth-*")
	if err != nil {
		return nil, err
	}
	a.cleanup = func() { _ = os.RemoveAll(dir) }
	a.secret = strings.TrimSpace(cred)
	if strings.Contains(cred, "PRIVATE KEY") {
		key := filepath.Join(dir, "id")
		if err := os.WriteFile(key, []byte(cred), 0o600); err != nil {
			a.cleanup()
			return nil, err
		}
		a.env = append(a.env, "GIT_SSH_COMMAND=ssh -i "+key+" -o IdentitiesOnly=yes -o BatchMode=yes -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile="+filepath.Join(s.dir, "known_hosts"))
		return a, nil
	}
	script := filepath.Join(dir, "askpass.sh")
	body := "#!/bin/sh\ncase \"$1\" in\n  Username*) printf '%s\\n' \"$DOCKPILOT_GIT_USER\" ;;\n  *) printf '%s\\n' \"$DOCKPILOT_GIT_PASS\" ;;\nesac\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		a.cleanup()
		return nil, err
	}
	user := r.Username
	if user == "" {
		user = defaultUsername(r.Provider)
	}
	a.env = append(a.env, "GIT_ASKPASS="+script, "DOCKPILOT_GIT_USER="+user, "DOCKPILOT_GIT_PASS="+a.secret)
	return a, nil
}

func defaultUsername(provider string) string {
	switch provider {
	case "gitlab":
		return "oauth2"
	default:
		return "x-access-token"
	}
}

// runGit runs git with the repo's auth and a hard timeout. Output with the
// secret in it is masked before it is returned.
func (s *store) runGit(ctx context.Context, r Repo, dir string, timeout time.Duration, args ...string) ([]byte, error) {
	a, err := s.auth(r)
	if err != nil {
		return nil, err
	}
	defer a.cleanup()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	full := append([]string{"-c", "protocol.ext.allow=never", "-c", "credential.helper=", "-c", "core.hooksPath=/dev/null"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = a.env
	cmd.Dir = dir
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	runErr := cmd.Run()
	if runErr != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = runErr.Error()
		}
		if ctx.Err() == context.DeadlineExceeded {
			msg = "tempo esgotado: " + msg
		}
		if a.secret != "" {
			msg = strings.ReplaceAll(msg, a.secret, "***")
		}
		return out.Bytes(), fmt.Errorf("git %s: %s", args[0], clip(lastLines(msg, 6), 600))
	}
	return out.Bytes(), nil
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func gitAvailable() error {
	if _, err := exec.LookPath("git"); err != nil {
		return errors.New("git não está instalado neste host")
	}
	return nil
}

// RemoteRef is a branch or tag on the remote.
type RemoteRef struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Commit string `json:"commit"`
}

// LsRemote lists branches and tags without cloning. It is also the
// connection test.
func (s *store) LsRemote(ctx context.Context, r Repo) ([]RemoteRef, error) {
	if err := gitAvailable(); err != nil {
		return nil, err
	}
	out, err := s.runGit(ctx, r, "", 60*time.Second, "ls-remote", "--heads", "--tags", "--", r.URL)
	if err != nil {
		return nil, err
	}
	return parseLsRemote(out), nil
}

func parseLsRemote(out []byte) []RemoteRef {
	tags := map[string]string{}
	peeled := map[string]string{}
	var refs []RemoteRef
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		parts := strings.SplitN(sc.Text(), "\t", 2)
		if len(parts) != 2 {
			continue
		}
		sha, ref := parts[0], parts[1]
		switch {
		case strings.HasPrefix(ref, "refs/heads/"):
			refs = append(refs, RemoteRef{Name: strings.TrimPrefix(ref, "refs/heads/"), Type: "branch", Commit: sha})
		case strings.HasPrefix(ref, "refs/tags/") && strings.HasSuffix(ref, "^{}"):
			peeled[strings.TrimSuffix(strings.TrimPrefix(ref, "refs/tags/"), "^{}")] = sha
		case strings.HasPrefix(ref, "refs/tags/"):
			tags[strings.TrimPrefix(ref, "refs/tags/")] = sha
		}
	}
	for name, sha := range tags {
		if p, ok := peeled[name]; ok {
			sha = p
		}
		refs = append(refs, RemoteRef{Name: name, Type: "tag", Commit: sha})
	}
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].Type != refs[j].Type {
			return refs[i].Type == "branch"
		}
		return refs[i].Name < refs[j].Name
	})
	return refs
}

func (s *store) mirrorPath(id string) string {
	return filepath.Join(s.dir, "mirrors", id+".git")
}

// Mirror keeps a bare mirror of the repository fresh. maxAge skips the
// fetch when the last one is recent enough (browsing); 0 always fetches.
func (s *store) Mirror(ctx context.Context, r Repo, maxAge time.Duration) (string, error) {
	if err := gitAvailable(); err != nil {
		return "", err
	}
	path := s.mirrorPath(r.ID)
	unlock, err := lockFile(path+".lock", 5*time.Minute)
	if err != nil {
		return "", err
	}
	defer unlock()
	if _, err := os.Stat(filepath.Join(path, "HEAD")); err != nil {
		_ = os.RemoveAll(path)
		_, err := s.runGit(ctx, r, "", 15*time.Minute, "clone", "--mirror", "--quiet", "--", r.URL, path)
		s.noteFetch(r.ID, err)
		if err != nil {
			_ = os.RemoveAll(path)
			return "", err
		}
		return path, nil
	}
	if maxAge > 0 && !r.LastFetchAt.IsZero() && time.Since(r.LastFetchAt) < maxAge && r.LastError == "" {
		return path, nil
	}
	if _, err := s.runGit(ctx, r, path, time.Minute, "remote", "set-url", "origin", "--", r.URL); err != nil {
		return "", err
	}
	_, err = s.runGit(ctx, r, path, 15*time.Minute, "fetch", "--prune", "--quiet", "origin")
	s.noteFetch(r.ID, err)
	if err != nil {
		return "", err
	}
	return path, nil
}

// Resolve turns a ref (branch, tag) or a commit id into a full commit id.
func (s *store) Resolve(ctx context.Context, r Repo, mirror, ref, refType, commit string) (string, error) {
	if commit != "" {
		if !ValidCommit(commit) {
			return "", errors.New("commit inválido")
		}
		if out, err := s.runGit(ctx, r, mirror, time.Minute, "rev-parse", "--verify", "--quiet", commit+"^{commit}"); err == nil {
			return strings.TrimSpace(string(out)), nil
		}
		// Fetch it directly: a PR head from a fork, or a commit pushed
		// after the last fetch.
		if _, err := s.runGit(ctx, r, mirror, 5*time.Minute, "fetch", "--quiet", "origin", commit); err != nil {
			return "", fmt.Errorf("commit %s não encontrado no repositório", shortSHA(commit))
		}
		out, err := s.runGit(ctx, r, mirror, time.Minute, "rev-parse", "--verify", "--quiet", commit+"^{commit}")
		if err != nil {
			return "", fmt.Errorf("commit %s não encontrado", shortSHA(commit))
		}
		return strings.TrimSpace(string(out)), nil
	}
	if !ValidRefName(ref) {
		return "", errors.New("ref inválida")
	}
	var candidates []string
	switch refType {
	case "tag":
		candidates = []string{"refs/tags/" + ref}
	case "branch":
		candidates = []string{"refs/heads/" + ref}
	default:
		candidates = []string{"refs/heads/" + ref, "refs/tags/" + ref}
	}
	for _, c := range candidates {
		if out, err := s.runGit(ctx, r, mirror, time.Minute, "rev-parse", "--verify", "--quiet", c+"^{commit}"); err == nil {
			return strings.TrimSpace(string(out)), nil
		}
	}
	return "", fmt.Errorf("ref %s não existe no repositório", ref)
}

// Commit describes one commit.
type Commit struct {
	SHA     string    `json:"sha"`
	Short   string    `json:"short"`
	Author  string    `json:"author"`
	Email   string    `json:"email,omitempty"`
	Date    time.Time `json:"date"`
	Subject string    `json:"subject"`
	Parents []string  `json:"parents,omitempty"`
}

const logFormat = "%H%x1f%an%x1f%ae%x1f%aI%x1f%s%x1f%P%x1e"

func parseLog(out []byte) []Commit {
	var list []Commit
	for _, rec := range strings.Split(string(out), "\x1e") {
		rec = strings.Trim(rec, "\n")
		if rec == "" {
			continue
		}
		f := strings.Split(rec, "\x1f")
		if len(f) < 6 {
			continue
		}
		at, _ := time.Parse(time.RFC3339, f[3])
		c := Commit{SHA: f[0], Short: shortSHA(f[0]), Author: f[1], Email: f[2], Date: at, Subject: f[4]}
		if p := strings.TrimSpace(f[5]); p != "" {
			c.Parents = strings.Fields(p)
		}
		list = append(list, c)
	}
	return list
}

// Log lists commits reachable from rev, newest first.
func (s *store) Log(ctx context.Context, r Repo, mirror, rev string, limit, skip int) ([]Commit, error) {
	if limit <= 0 || limit > 200 {
		limit = 30
	}
	if skip < 0 {
		skip = 0
	}
	out, err := s.runGit(ctx, r, mirror, time.Minute, "log", "--no-color", "--format="+logFormat,
		"-n", strconv.Itoa(limit), "--skip="+strconv.Itoa(skip), rev, "--")
	if err != nil {
		return nil, err
	}
	list := parseLog(out)
	if list == nil {
		list = []Commit{}
	}
	return list, nil
}

// CommitInfo returns one commit.
func (s *store) CommitInfo(ctx context.Context, r Repo, dir, sha string) (Commit, error) {
	out, err := s.runGit(ctx, r, dir, time.Minute, "log", "-1", "--no-color", "--format="+logFormat, sha, "--")
	if err != nil {
		return Commit{}, err
	}
	list := parseLog(out)
	if len(list) == 0 {
		return Commit{}, errors.New("commit não encontrado")
	}
	return list[0], nil
}

// TreeEntry is one file or folder at a commit.
type TreeEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Type string `json:"type"`
	Size int64  `json:"size,omitempty"`
}

// Tree lists a folder at rev.
func (s *store) Tree(ctx context.Context, r Repo, mirror, rev, dir string) ([]TreeEntry, error) {
	dir = strings.Trim(strings.TrimSpace(dir), "/")
	if dir != "" && !localPath(dir) {
		return nil, errors.New("caminho inválido")
	}
	spec := rev + ":"
	if dir != "" {
		spec = rev + ":" + dir
	}
	out, err := s.runGit(ctx, r, mirror, time.Minute, "ls-tree", "-l", spec)
	if err != nil {
		return nil, fmt.Errorf("pasta %q não existe em %s", dir, rev)
	}
	entries := []TreeEntry{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		tab := strings.IndexByte(line, '\t')
		if tab < 0 {
			continue
		}
		meta := strings.Fields(line[:tab])
		name := line[tab+1:]
		if len(meta) < 4 {
			continue
		}
		e := TreeEntry{Name: name, Path: strings.TrimPrefix(dir+"/"+name, "/")}
		switch meta[1] {
		case "tree":
			e.Type = "dir"
		case "commit":
			e.Type = "submodule"
		default:
			e.Type = "file"
			e.Size, _ = strconv.ParseInt(meta[3], 10, 64)
		}
		entries = append(entries, e)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if (entries[i].Type == "dir") != (entries[j].Type == "dir") {
			return entries[i].Type == "dir"
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	return entries, nil
}

const maxFileView = 512 * 1024

// File returns a file at rev (up to 512 KB).
func (s *store) File(ctx context.Context, r Repo, mirror, rev, path string) ([]byte, bool, error) {
	path = strings.Trim(strings.TrimSpace(path), "/")
	if path == "" || !localPath(path) {
		return nil, false, errors.New("caminho inválido")
	}
	sizeOut, err := s.runGit(ctx, r, mirror, time.Minute, "cat-file", "-s", rev+":"+path)
	if err != nil {
		return nil, false, fmt.Errorf("arquivo %s não existe em %s", path, rev)
	}
	size, _ := strconv.ParseInt(strings.TrimSpace(string(sizeOut)), 10, 64)
	out, err := s.runGit(ctx, r, mirror, time.Minute, "cat-file", "blob", rev+":"+path)
	if err != nil {
		return nil, false, err
	}
	truncated := false
	if size > maxFileView || len(out) > maxFileView {
		out = out[:maxFileView]
		truncated = true
	}
	return out, truncated, nil
}

// Compare lists the commits and changed files between two revisions.
func (s *store) Compare(ctx context.Context, r Repo, mirror, base, head string) ([]Commit, string, error) {
	out, err := s.runGit(ctx, r, mirror, time.Minute, "log", "--no-color", "--format="+logFormat, "-n", "100", base+".."+head, "--")
	if err != nil {
		return nil, "", err
	}
	stat, err := s.runGit(ctx, r, mirror, time.Minute, "diff", "--no-color", "--stat=200", base, head, "--")
	if err != nil {
		return nil, "", err
	}
	commits := parseLog(out)
	if commits == nil {
		commits = []Commit{}
	}
	return commits, string(stat), nil
}

// checkout makes a working copy of commit in dir, sharing the mirror's
// objects so it costs almost nothing.
func (s *store) checkout(ctx context.Context, r Repo, mirror, commit, dir string) error {
	if _, err := s.runGit(ctx, r, "", 10*time.Minute, "clone", "--quiet", "--shared", "--no-checkout", "--", mirror, dir); err != nil {
		return err
	}
	_, err := s.runGit(ctx, r, dir, 10*time.Minute, "checkout", "--quiet", "--detach", commit)
	return err
}

func shortSHA(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// DetectProvider guesses the git host from the repository URL.
func DetectProvider(raw string) string {
	host := strings.ToLower(repoHost(raw))
	switch {
	case host == "github.com" || strings.Contains(host, "github"):
		return "github"
	case host == "gitlab.com" || strings.Contains(host, "gitlab"):
		return "gitlab"
	case host == "codeberg.org" || strings.Contains(host, "gitea") || strings.Contains(host, "forgejo"):
		return "gitea"
	default:
		return "generic"
	}
}

func repoHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if scpLikeRE.MatchString(raw) {
		at := strings.Index(raw, "@")
		colon := strings.Index(raw, ":")
		return raw[at+1 : colon]
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// repoPath is "owner/name" (or "group/sub/name") from the URL.
func repoPath(raw string) string {
	raw = strings.TrimSpace(raw)
	var p string
	if scpLikeRE.MatchString(raw) {
		p = raw[strings.Index(raw, ":")+1:]
	} else if u, err := url.Parse(raw); err == nil {
		p = u.Path
	}
	p = strings.Trim(strings.TrimSuffix(strings.Trim(p, "/"), ".git"), "/")
	return p
}

func repoKey(raw string) string {
	return strings.ToLower(repoHost(raw) + "/" + repoPath(raw))
}

func sameRepoURL(a, b string) bool {
	ka, kb := repoKey(a), repoKey(b)
	return repoPath(a) != "" && ka == kb
}
