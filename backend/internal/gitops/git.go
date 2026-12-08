package gitops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// maxComposeBytes bounds the compose file read from a repository.
const maxComposeBytes = 1 << 20

type GitCLI struct{}

func (GitCLI) Fetch(ctx context.Context, link Link) (Remote, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return Remote{}, fmt.Errorf("git não está instalado")
	}
	branch := link.Branch
	if branch == "" {
		branch = "main"
	}
	path := link.ComposePath
	if path == "" {
		path = "docker-compose.yml"
	}
	// Links saved before validation existed are checked again here.
	if err := ValidateRepoURL(link.RepoURL); err != nil {
		return Remote{}, err
	}
	if err := ValidateBranch(branch); err != nil {
		return Remote{}, err
	}
	if err := ValidateComposePath(path); err != nil {
		return Remote{}, err
	}
	dir, err := os.MkdirTemp("", "dockpilot-git-*")
	if err != nil {
		return Remote{}, err
	}
	defer os.RemoveAll(dir)
	url := link.RepoURL
	env := append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1")
	cred := link.Credential
	tok := strings.TrimSpace(cred)
	if strings.Contains(cred, "BEGIN") {
		key := filepath.Join(dir, "deploy_key")
		if err := os.WriteFile(key, []byte(cred), 0o600); err != nil {
			return Remote{}, err
		}
		env = append(env, "GIT_SSH_COMMAND=ssh -i "+key+" -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new")
	} else if tok != "" && strings.HasPrefix(url, "https://") {
		url = strings.Replace(url, "https://", "https://x-access-token:"+tok+"@", 1)
	} else if tok != "" && strings.HasPrefix(url, "http://") {
		url = strings.Replace(url, "http://", "http://x-access-token:"+tok+"@", 1)
	}
	src := filepath.Join(dir, "src")
	// core.symlinks=false checks links out as plain files, so a repository
	// cannot point the compose path at /data or /etc on this host.
	cmd := exec.CommandContext(ctx, "git",
		"-c", "core.symlinks=false",
		"-c", "protocol.file.allow=never",
		"-c", "protocol.ext.allow=never",
		"clone", "--depth", "1", "--single-branch", "--no-tags", "--branch", branch, "--", url, src)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return Remote{}, fmt.Errorf("git clone: %s", sanitizeErr(fmt.Errorf("%w %s", err, out), cred))
	}
	body, err := readInside(src, path)
	if err != nil {
		return Remote{}, fmt.Errorf("compose %s: %w", path, err)
	}
	rev := exec.CommandContext(ctx, "git", "rev-parse", "HEAD")
	rev.Dir = src
	rev.Env = env
	commit, err := rev.Output()
	if err != nil {
		return Remote{}, err
	}
	return Remote{Commit: strings.TrimSpace(string(commit)), Compose: body}, nil
}

// readInside reads rel under root, refusing symlinks anywhere on the way and
// anything that is not a small regular file.
func readInside(root, rel string) ([]byte, error) {
	cur := root
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil {
			return nil, err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("link simbólico recusado")
		}
	}
	fi, err := os.Lstat(cur)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, errors.New("não é um arquivo comum")
	}
	if fi.Size() > maxComposeBytes {
		return nil, errors.New("compose maior que 1 MiB")
	}
	f, err := os.Open(cur)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxComposeBytes))
}
