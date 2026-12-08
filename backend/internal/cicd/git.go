package cicd

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"dockerpilot/internal/gitops"
)

type checkoutOpts struct {
	URL        string
	Credential string
	// Ref is a branch name or a full ref (refs/pull/12/head).
	Ref string
	// Commit pins the checkout; it must be one of the last 50 commits of Ref.
	Commit     string
	KnownHosts string
}

type checkoutInfo struct {
	Commit  string
	Message string
	Author  string
}

var fullRefRE = regexp.MustCompile(`^refs/(heads|pull|merge-requests)/[A-Za-z0-9._/-]{1,200}$`)

const pinDepth = "50"

func refspecFor(ref string) (string, error) {
	if strings.HasPrefix(ref, "refs/") {
		if !fullRefRE.MatchString(ref) || strings.Contains(ref, "..") {
			return "", errors.New("ref inválida")
		}
		return ref, nil
	}
	if err := gitops.ValidateBranch(ref); err != nil {
		return "", err
	}
	return "refs/heads/" + ref, nil
}

// shq quotes a path for GIT_SSH_COMMAND, which git runs through a shell.
func shq(s string) string {
	return "'" + strings.ReplaceAll(filepath.ToSlash(s), "'", `'\''`) + "'"
}

// basicUser is the user name a token goes with when the credential is not user:token.
func basicUser(host string) string {
	host = strings.ToLower(host)
	switch {
	case strings.Contains(host, "gitlab"):
		return "oauth2"
	case strings.Contains(host, "bitbucket"):
		return "x-token-auth"
	default:
		return "x-access-token"
	}
}

// gitEnv builds the environment for git: no system or global config, no
// prompts, and the credential passed through GIT_CONFIG_* (never argv, where
// any local user could read it in the process list). It returns values the
// log must hide and a cleanup function.
func gitEnv(o checkoutOpts) (env []string, hide []string, cleanup func(), err error) {
	cleanup = func() {}
	env = []string{"GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_LFS_SKIP_SMUDGE=1"}
	cred := strings.TrimSpace(o.Credential)
	sshOpts := " -o BatchMode=yes -o StrictHostKeyChecking=accept-new"
	if o.KnownHosts != "" {
		sshOpts += " -o UserKnownHostsFile=" + shq(o.KnownHosts)
	}
	if strings.Contains(cred, "BEGIN") {
		dir, err := os.MkdirTemp("", "dockpilot-key-*")
		if err != nil {
			return nil, nil, cleanup, err
		}
		cleanup = func() { _ = os.RemoveAll(dir) }
		key := filepath.Join(dir, "id")
		if err := os.WriteFile(key, []byte(cred+"\n"), 0o600); err != nil {
			cleanup()
			return nil, nil, func() {}, err
		}
		env = append(env, "GIT_SSH_COMMAND=ssh -i "+shq(key)+" -o IdentitiesOnly=yes"+sshOpts)
		return env, []string{cred}, cleanup, nil
	}
	env = append(env, "GIT_SSH_COMMAND=ssh"+sshOpts)
	if cred == "" {
		return env, nil, cleanup, nil
	}
	u, perr := url.Parse(o.URL)
	if perr != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, nil, cleanup, errors.New("token só vale para repositórios https://; para ssh use uma deploy key")
	}
	user, token := basicUser(u.Hostname()), cred
	if i := strings.Index(cred, ":"); i > 0 {
		user, token = cred[:i], cred[i+1:]
	}
	basic := base64.StdEncoding.EncodeToString([]byte(user + ":" + token))
	// Scoped to the repository's origin: the header goes nowhere else.
	origin := u.Scheme + "://" + u.Host + "/"
	env = append(env,
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=http."+origin+".extraHeader",
		"GIT_CONFIG_VALUE_0=Authorization: Basic "+basic,
	)
	return env, []string{cred, token, basic}, cleanup, nil
}

func gitArgs(args ...string) []string {
	return append([]string{
		"-c", "core.symlinks=false", // links become plain files: nothing in the repo points outside it
		"-c", "protocol.file.allow=never",
		"-c", "protocol.ext.allow=never",
		"-c", "advice.detachedHead=false",
		"-c", "init.defaultBranch=main",
	}, args...)
}

// gitCheckout fetches o.Ref into dst (an empty folder) and checks it out.
func gitCheckout(ctx context.Context, ex Exec, dst string, o checkoutOpts, log io.Writer, hide func(...string)) (checkoutInfo, error) {
	if err := gitops.ValidateRepoURL(o.URL); err != nil {
		return checkoutInfo{}, err
	}
	refspec, err := refspecFor(o.Ref)
	if err != nil {
		return checkoutInfo{}, err
	}
	if o.Commit != "" && !ValidCommit(o.Commit) {
		return checkoutInfo{}, errors.New("commit inválido")
	}
	env, secretVals, cleanup, err := gitEnv(o)
	if err != nil {
		return checkoutInfo{}, err
	}
	defer cleanup()
	hide(secretVals...)
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return checkoutInfo{}, err
	}
	run := func(args ...string) error {
		return ex.Run(ctx, Cmd{Name: "git", Args: gitArgs(args...), Dir: dst, Env: env}, log)
	}
	// Compose apps keep one checkout and update it in place, so relative bind
	// mounts (./data) survive deploys.
	if fi, err := os.Lstat(filepath.Join(dst, ".git")); err == nil && fi.IsDir() {
		if err := run("remote", "set-url", "--", "origin", o.URL); err != nil {
			return checkoutInfo{}, fmt.Errorf("git remote: %w", err)
		}
	} else {
		if err := run("init", "-q"); err != nil {
			return checkoutInfo{}, fmt.Errorf("git init: %w", err)
		}
		if err := run("remote", "add", "--", "origin", o.URL); err != nil {
			return checkoutInfo{}, fmt.Errorf("git remote: %w", err)
		}
	}
	depth := "1"
	if o.Commit != "" {
		depth = pinDepth
	}
	fmt.Fprintf(log, "$ git fetch --depth %s %s %s\n", depth, gitops.PublicURL(o.URL), refspec)
	const local = "refs/remotes/origin/dockpilot"
	if err := run("fetch", "--no-tags", "--depth", depth, "--", "origin", "+"+refspec+":"+local); err != nil {
		return checkoutInfo{}, fmt.Errorf("não foi possível baixar %s: %w", o.Ref, err)
	}
	target := local
	if o.Commit != "" {
		if err := run("cat-file", "-e", o.Commit+"^{commit}"); err != nil {
			return checkoutInfo{}, fmt.Errorf("o commit %s não está entre os últimos %s de %s", o.Commit, pinDepth, o.Ref)
		}
		if err := run("merge-base", "--is-ancestor", o.Commit, local); err != nil {
			return checkoutInfo{}, fmt.Errorf("o commit %s não pertence a %s", o.Commit, o.Ref)
		}
		target = o.Commit
	}
	if err := run("checkout", "-q", "-f", "--detach", target); err != nil {
		return checkoutInfo{}, fmt.Errorf("git checkout: %w", err)
	}
	out, err := ex.Output(ctx, Cmd{Name: "git", Args: gitArgs("log", "-1", "--format=%H%x1f%an%x1f%s"), Dir: dst, Env: env})
	if err != nil {
		return checkoutInfo{}, fmt.Errorf("git log: %w", err)
	}
	parts := strings.SplitN(strings.TrimSpace(out), "\x1f", 3)
	info := checkoutInfo{Commit: parts[0]}
	if len(parts) > 1 {
		info.Author = parts[1]
	}
	if len(parts) > 2 {
		info.Message = parts[2]
	}
	if !ValidCommit(info.Commit) {
		return checkoutInfo{}, errors.New("git log devolveu um commit inválido")
	}
	return info, nil
}
