package cicd

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dockerpilot/internal/gitops"
)

// ErrBadSignature: the webhook was not signed with the app's secret.
var ErrBadSignature = errors.New("assinatura do webhook inválida")

// HookEvent is a push or pull request, whatever the Git host.
type HookEvent struct {
	Provider string   `json:"provider"`
	Kind     string   `json:"kind"` // push, pr, ping, other
	Branch   string   `json:"branch,omitempty"`
	Commit   string   `json:"commit,omitempty"`
	Message  string   `json:"message,omitempty"`
	Author   string   `json:"author,omitempty"`
	Repos    []string `json:"repos,omitempty"`
	Deleted  bool     `json:"deleted,omitempty"`
	Tag      bool     `json:"tag,omitempty"`
	// Files are the paths a push changed; FilesKnown is false when the
	// payload may not list them all (see pushFiles).
	Files      []string `json:"-"`
	FilesKnown bool     `json:"-"`

	PR       int    `json:"pr,omitempty"`
	PRAction string `json:"prAction,omitempty"` // opened, updated, closed
	PRTitle  string `json:"prTitle,omitempty"`
	PRBranch string `json:"prBranch,omitempty"`
	PRBase   string `json:"prBase,omitempty"`
	PRFork   bool   `json:"prFork,omitempty"`
	PRRef    string `json:"prRef,omitempty"`
}

// VerifyWebhook accepts HMAC-SHA256 signatures (GitHub, Gitea, Forgejo,
// Gogs, Bitbucket) and the GitLab secret token.
func VerifyWebhook(h http.Header, body []byte, secret string) error {
	if strings.TrimSpace(secret) == "" {
		return ErrBadSignature
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	want := hex.EncodeToString(m.Sum(nil))
	for _, name := range []string{"X-Hub-Signature-256", "X-Gitea-Signature", "X-Forgejo-Signature", "X-Gogs-Signature", "X-Hub-Signature"} {
		got := strings.ToLower(strings.TrimSpace(h.Get(name)))
		got = strings.TrimPrefix(got, "sha256=")
		if got != "" && hmac.Equal([]byte(got), []byte(want)) {
			return nil
		}
	}
	if tok := h.Get("X-Gitlab-Token"); tok != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(secret)) == 1 {
		return nil
	}
	return ErrBadSignature
}

type jmap = map[string]any

func jget(v any, path ...string) any {
	for _, p := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[p]
	}
	return v
}

func jstr(v any, path ...string) string {
	s, _ := jget(v, path...).(string)
	return s
}

func jint(v any, path ...string) int {
	switch n := jget(v, path...).(type) {
	case float64:
		return int(n)
	case string:
		i, _ := strconv.Atoi(n)
		return i
	}
	return 0
}

func repoURLs(v any) []string {
	var out []string
	for _, k := range []string{"clone_url", "ssh_url", "html_url", "git_url", "git_http_url", "git_ssh_url", "http_url", "web_url"} {
		if s := jstr(v, k); s != "" {
			out = append(out, s)
		}
	}
	if s := jstr(v, "links", "html", "href"); s != "" {
		out = append(out, s)
	}
	return out
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return truncate(s, 200)
}

// ParseWebhook reads a delivery from GitHub, GitLab, Gitea/Forgejo or Bitbucket.
func ParseWebhook(h http.Header, body []byte) (HookEvent, error) {
	var raw jmap
	if err := json.Unmarshal(body, &raw); err != nil {
		return HookEvent{}, errors.New("corpo do webhook não é JSON")
	}
	gitea := h.Get("X-Gitea-Event") + h.Get("X-Forgejo-Event") + h.Get("X-Gogs-Event")
	switch {
	case gitea != "":
		return parseGitHubLike("gitea", gitea, raw), nil
	case h.Get("X-GitHub-Event") != "":
		return parseGitHubLike("github", h.Get("X-GitHub-Event"), raw), nil
	case h.Get("X-Gitlab-Event") != "":
		return parseGitLab(raw), nil
	case h.Get("X-Event-Key") != "":
		return parseBitbucket(h.Get("X-Event-Key"), raw), nil
	}
	return HookEvent{}, errors.New("provedor de webhook não reconhecido")
}

func parseGitHubLike(provider, event string, raw jmap) HookEvent {
	ev := HookEvent{Provider: provider, Kind: "other", Repos: repoURLs(raw["repository"])}
	switch event {
	case "ping":
		ev.Kind = "ping"
	case "push":
		ev.Kind = "push"
		ref := jstr(raw, "ref")
		ev.Tag = strings.HasPrefix(ref, "refs/tags/")
		ev.Branch = strings.TrimPrefix(ref, "refs/heads/")
		ev.Commit = jstr(raw, "after")
		deleted, _ := raw["deleted"].(bool)
		ev.Deleted = deleted || strings.Trim(ev.Commit, "0") == ""
		ev.Message = firstLine(jstr(raw, "head_commit", "message"))
		if ev.Message == "" {
			if commits, ok := raw["commits"].([]any); ok && len(commits) > 0 {
				ev.Message = firstLine(jstr(commits[len(commits)-1], "message"))
			}
		}
		ev.Author = jstr(raw, "pusher", "name")
		if ev.Author == "" {
			ev.Author = jstr(raw, "sender", "login")
		}
		// A new branch or a force push lists commits that do not say what
		// changed since the last deploy. GitHub lists at most 2048 commits;
		// Gitea says how many the push had.
		created, _ := raw["created"].(bool)
		forced, _ := raw["forced"].(bool)
		if !created && !forced && !ev.Deleted && strings.Trim(jstr(raw, "before"), "0") != "" {
			ev.Files, ev.FilesKnown = pushFiles(raw, jint(raw, "total_commits"), 2048)
		}
	case "pull_request":
		ev.Kind = "pr"
		pr := raw["pull_request"]
		ev.PR = jint(raw, "number")
		if ev.PR == 0 {
			ev.PR = jint(pr, "number")
		}
		ev.PRTitle = truncate(jstr(pr, "title"), 200)
		ev.PRBranch = jstr(pr, "head", "ref")
		ev.PRBase = jstr(pr, "base", "ref")
		ev.Commit = jstr(pr, "head", "sha")
		ev.Author = jstr(raw, "sender", "login")
		head, base := jstr(pr, "head", "repo", "full_name"), jstr(pr, "base", "repo", "full_name")
		ev.PRFork = head == "" || !strings.EqualFold(head, base)
		switch jstr(raw, "action") {
		case "opened", "reopened", "ready_for_review":
			ev.PRAction = "opened"
		case "synchronize", "synchronized", "edited":
			ev.PRAction = "updated"
		case "closed":
			ev.PRAction = "closed"
		}
		if ev.PRFork {
			ev.PRRef = "refs/pull/" + strconv.Itoa(ev.PR) + "/head"
		} else {
			ev.PRRef = "refs/heads/" + ev.PRBranch
		}
	}
	return ev
}

func parseGitLab(raw jmap) HookEvent {
	ev := HookEvent{Provider: "gitlab", Kind: "other", Repos: repoURLs(raw["project"])}
	switch jstr(raw, "object_kind") {
	case "push":
		ev.Kind = "push"
		ev.Branch = strings.TrimPrefix(jstr(raw, "ref"), "refs/heads/")
		ev.Commit = jstr(raw, "after")
		if c := jstr(raw, "checkout_sha"); c != "" {
			ev.Commit = c
		}
		ev.Deleted = strings.Trim(jstr(raw, "after"), "0") == ""
		if commits, ok := raw["commits"].([]any); ok && len(commits) > 0 {
			ev.Message = firstLine(jstr(commits[len(commits)-1], "message"))
		}
		ev.Author = jstr(raw, "user_username")
		// GitLab sends at most 20 commits and says how many there were.
		if !ev.Deleted && strings.Trim(jstr(raw, "before"), "0") != "" {
			ev.Files, ev.FilesKnown = pushFiles(raw, jint(raw, "total_commits_count"), 0)
		}
	case "tag_push":
		ev.Kind, ev.Tag = "push", true
	case "merge_request":
		ev.Kind = "pr"
		attr := raw["object_attributes"]
		ev.PR = jint(attr, "iid")
		ev.PRTitle = truncate(jstr(attr, "title"), 200)
		ev.PRBranch = jstr(attr, "source_branch")
		ev.PRBase = jstr(attr, "target_branch")
		ev.Commit = jstr(attr, "last_commit", "id")
		ev.Author = jstr(raw, "user", "username")
		ev.PRFork = jint(attr, "source_project_id") != jint(attr, "target_project_id")
		switch jstr(attr, "action") {
		case "open", "reopen":
			ev.PRAction = "opened"
		case "update":
			ev.PRAction = "updated"
		case "close", "merge":
			ev.PRAction = "closed"
		}
		if ev.PRFork {
			ev.PRRef = "refs/merge-requests/" + strconv.Itoa(ev.PR) + "/head"
		} else {
			ev.PRRef = "refs/heads/" + ev.PRBranch
		}
	}
	return ev
}

func parseBitbucket(key string, raw jmap) HookEvent {
	ev := HookEvent{Provider: "bitbucket", Kind: "other", Repos: repoURLs(raw["repository"])}
	switch {
	case key == "repo:push":
		ev.Kind = "push"
		changes, _ := jget(raw, "push", "changes").([]any)
		if len(changes) == 0 {
			return ev
		}
		ch := changes[len(changes)-1]
		nw := jget(ch, "new")
		if nw == nil {
			ev.Deleted = true
			return ev
		}
		ev.Tag = jstr(nw, "type") == "tag"
		ev.Branch = jstr(nw, "name")
		ev.Commit = jstr(nw, "target", "hash")
		ev.Message = firstLine(jstr(nw, "target", "message"))
		ev.Author = jstr(raw, "actor", "display_name")
	case strings.HasPrefix(key, "pullrequest:"):
		ev.Kind = "pr"
		pr := raw["pullrequest"]
		ev.PR = jint(pr, "id")
		ev.PRTitle = truncate(jstr(pr, "title"), 200)
		ev.PRBranch = jstr(pr, "source", "branch", "name")
		ev.PRBase = jstr(pr, "destination", "branch", "name")
		ev.Commit = jstr(pr, "source", "commit", "hash")
		ev.Author = jstr(raw, "actor", "display_name")
		src, dst := jstr(pr, "source", "repository", "full_name"), jstr(pr, "destination", "repository", "full_name")
		ev.PRFork = src == "" || !strings.EqualFold(src, dst)
		switch key {
		case "pullrequest:created":
			ev.PRAction = "opened"
		case "pullrequest:updated":
			ev.PRAction = "updated"
		case "pullrequest:fulfilled", "pullrequest:rejected":
			ev.PRAction = "closed"
		}
		ev.PRRef = "refs/heads/" + ev.PRBranch // Bitbucket has no ref for fork PRs
	}
	return ev
}

// HookResult says what a webhook delivery did.
type HookResult struct {
	Action string `json:"action"` // deploy, preview, preview-removed, ignored, pong
	RunID  string `json:"runId,omitempty"`
	Number int    `json:"number,omitempty"`
	Reason string `json:"reason,omitempty"`
}

func ignored(reason string) HookResult { return HookResult{Action: "ignored", Reason: reason} }

// HookSource names the Git host a call claims to come from, by its headers
// alone: it labels calls that failed the signature check.
func HookSource(h http.Header) string {
	switch {
	case h.Get("X-Gitea-Event") != "" || h.Get("X-Forgejo-Event") != "" || h.Get("X-Gogs-Event") != "":
		return ProviderGitea
	case h.Get("X-GitHub-Event") != "":
		return ProviderGitHub
	case h.Get("X-Gitlab-Event") != "":
		return ProviderGitLab
	case h.Get("X-Event-Key") != "":
		return ProviderBitbucket
	}
	return "desconhecido"
}

var prActionWords = map[string]string{"opened": "aberto", "updated": "atualizado", "closed": "fechado"}

// DeliveryOf sums up what a verified webhook did, for the app's history.
func DeliveryOf(ev HookEvent, res HookResult, err error) Delivery {
	d := Delivery{Source: ev.Provider, Event: ev.Kind, Commit: ev.Commit, Action: res.Action, Reason: res.Reason,
		RunID: res.RunID, Number: res.Number}
	switch {
	case ev.Kind == "pr" && ev.PR > 0:
		d.Ref = fmt.Sprintf("PR #%d", ev.PR)
		if w := prActionWords[ev.PRAction]; w != "" {
			d.Ref += " " + w
		}
	case strings.HasPrefix(ev.Branch, "refs/tags/"):
		d.Ref = "tag " + strings.TrimPrefix(ev.Branch, "refs/tags/")
	default:
		d.Ref = ev.Branch
	}
	if err != nil {
		d.Action, d.Reason = "error", err.Error()
	}
	return d
}

// HandleEvent applies a verified webhook to an app.
func (e *Engine) HandleEvent(a *App, ev HookEvent) (HookResult, error) {
	e.init()
	same := len(ev.Repos) == 0 || a.Repo.URL == ""
	for _, r := range ev.Repos {
		if gitops.SameRepo(r, a.Repo.URL) {
			same = true
			break
		}
	}
	if same {
		// Commit statuses need to know the Git host; its webhook tells.
		e.Store.LearnProvider(a.ID, ev.Provider)
	}
	if ev.Kind == "ping" {
		return HookResult{Action: "pong"}, nil
	}
	if !same {
		return ignored("o webhook veio de outro repositório"), nil
	}
	actor := ev.Provider
	if ev.Author != "" {
		actor += ":" + truncate(ev.Author, 60)
	}
	switch ev.Kind {
	case "push":
		switch {
		case a.Build.Type == BuildImage:
			return ignored("app de imagem: use o deploy hook depois de publicar a imagem"), nil
		case ev.Tag:
			return ignored("push de tag"), nil
		case ev.Deleted:
			return ignored("branch removida"), nil
		case ev.Branch != a.Repo.Branch:
			return ignored(fmt.Sprintf("push em %s; a app publica %s", ev.Branch, a.Repo.Branch)), nil
		case !a.AutoDeploy:
			return ignored("deploy automático desligado"), nil
		}
		reason := ""
		if len(a.Repo.WatchPaths) > 0 {
			hit, ok := watchHit(a.Repo.WatchPaths, ev.Files)
			switch {
			case !ev.FilesKnown && ev.Provider == ProviderBitbucket:
				reason = "o Bitbucket não lista os arquivos do push: deploy por garantia"
			case !ev.FilesKnown:
				reason = "o push não listou todos os arquivos (branch nova, push forçado ou commits demais): deploy por garantia"
			case !ok:
				return ignored(fmt.Sprintf("nenhum dos %d arquivo(s) do push está nos caminhos observados", len(ev.Files))), nil
			default:
				reason = watchReason(hit, len(ev.Files))
			}
		}
		run, err := e.Trigger(a.ID, Trigger{Kind: "webhook", Actor: actor, Message: ev.Message, Author: ev.Author})
		if err != nil {
			return HookResult{}, err
		}
		return HookResult{Action: "deploy", RunID: run.ID, Number: run.Number, Reason: reason}, nil
	case "pr":
		switch {
		case !a.Preview.Enabled:
			return ignored("previews desligados"), nil
		case ev.PR <= 0 || ev.PR > 1_000_000:
			return ignored("pull request sem número"), nil
		case ev.PRBase != a.Repo.Branch:
			return ignored(fmt.Sprintf("PR para %s; a app publica %s", ev.PRBase, a.Repo.Branch)), nil
		}
		if ev.PRAction == "closed" {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
				defer cancel()
				_ = e.RemovePreview(ctx, a.ID, ev.PR, actor)
			}()
			return HookResult{Action: "preview-removed"}, nil
		}
		if ev.PRAction == "" {
			return ignored("ação de PR sem efeito"), nil
		}
		if ev.PRFork && (!a.Preview.AllowForks || ev.Provider == "bitbucket") {
			return ignored("PR de fork: previews de forks estão desligados"), nil
		}
		if _, err := refspecFor(ev.PRRef); err != nil {
			return ignored("branch do PR inválida"), nil
		}
		commit := strings.ToLower(ev.Commit)
		if !ValidCommit(commit) {
			commit = ""
		}
		run, err := e.Trigger(a.ID, Trigger{Kind: "webhook", Actor: actor, Preview: ev.PR, PreviewRef: ev.PRRef,
			Commit: commit, Branch: ev.PRBranch, Title: ev.PRTitle, Author: ev.Author})
		if err != nil {
			return HookResult{}, err
		}
		return HookResult{Action: "preview", RunID: run.ID, Number: run.Number}, nil
	}
	return ignored("evento ignorado"), nil
}
