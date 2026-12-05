package cicd

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
)

// ErrBadSignature means the webhook was not signed with the repo's secret.
var ErrBadSignature = errors.New("assinatura do webhook inválida")

// VerifyWebhook accepts GitHub/Gitea X-Hub-Signature-256, Gitea
// X-Gitea-Signature, GitLab X-Gitlab-Signature-256 and the GitLab secret
// token. All comparisons are constant time.
func VerifyWebhook(h http.Header, body []byte, secret string) error {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return errors.New("repositório sem segredo de webhook")
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	want := hex.EncodeToString(m.Sum(nil))
	for _, name := range []string{"X-Hub-Signature-256", "X-Gitea-Signature", "X-Gogs-Signature", "X-Gitlab-Signature-256"} {
		got := strings.TrimPrefix(strings.TrimSpace(h.Get(name)), "sha256=")
		if got != "" && hmac.Equal([]byte(strings.ToLower(got)), []byte(want)) {
			return nil
		}
	}
	if tok := h.Get("X-Gitlab-Token"); tok != "" && hmac.Equal([]byte(tok), []byte(secret)) {
		return nil
	}
	return ErrBadSignature
}

// HookEvent is what a push or pull request webhook means for CI.
type HookEvent struct {
	Kind     string // push, tag, pull_request, ping, ignored
	Ref      string // branch, tag or pr-N
	RefType  string // branch, tag, pr
	Commit   string
	Message  string
	Author   string
	PRNumber int
	Repos    []string
	Reason   string
}

// ParseWebhook reads GitHub, GitLab and Gitea push, tag and pull request
// payloads. Anything else comes back with Kind "ignored" and a reason.
func ParseWebhook(h http.Header, body []byte) HookEvent {
	event := strings.ToLower(firstHeader(h, "X-GitHub-Event", "X-Gitea-Event", "X-Gogs-Event", "X-Gitlab-Event"))
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		return HookEvent{Kind: "ignored", Reason: "corpo não é JSON"}
	}
	ev := HookEvent{Repos: hookRepos(raw)}
	switch {
	case event == "ping" || (raw["zen"] != nil && raw["hook_id"] != nil):
		ev.Kind = "ping"
		return ev
	case event == "pull_request" || event == "merge request hook" || str(raw["object_kind"]) == "merge_request":
		return parsePR(raw, ev)
	case event == "push" || event == "push hook" || event == "tag push hook" || event == "" || str(raw["object_kind"]) == "push" || str(raw["object_kind"]) == "tag_push":
		return parsePush(raw, ev)
	default:
		ev.Kind = "ignored"
		ev.Reason = "evento " + event + " não dispara pipeline"
		return ev
	}
}

func parsePush(raw map[string]any, ev HookEvent) HookEvent {
	ref := str(raw["ref"])
	after := str(raw["after"])
	if after == "" {
		after = str(raw["checkout_sha"])
	}
	if deleted, _ := raw["deleted"].(bool); deleted || after == "" || strings.Trim(after, "0") == "" {
		ev.Kind = "ignored"
		ev.Reason = "ref apagada"
		return ev
	}
	switch {
	case strings.HasPrefix(ref, "refs/heads/"):
		ev.Kind, ev.RefType, ev.Ref = "push", "branch", strings.TrimPrefix(ref, "refs/heads/")
	case strings.HasPrefix(ref, "refs/tags/"):
		ev.Kind, ev.RefType, ev.Ref = "tag", "tag", strings.TrimPrefix(ref, "refs/tags/")
	default:
		ev.Kind = "ignored"
		ev.Reason = "ref " + ref + " não é branch nem tag"
		return ev
	}
	ev.Commit = after
	if hc, ok := raw["head_commit"].(map[string]any); ok {
		ev.Message = firstLine(str(hc["message"]))
		if a, ok := hc["author"].(map[string]any); ok {
			ev.Author = str(a["name"])
		}
	}
	if ev.Message == "" {
		if commits, ok := raw["commits"].([]any); ok && len(commits) > 0 {
			if last, ok := commits[len(commits)-1].(map[string]any); ok {
				ev.Message = firstLine(str(last["message"]))
				if a, ok := last["author"].(map[string]any); ok && ev.Author == "" {
					ev.Author = str(a["name"])
				}
			}
		}
	}
	if ev.Author == "" {
		ev.Author = str(raw["user_name"])
	}
	if ev.Author == "" {
		if p, ok := raw["pusher"].(map[string]any); ok {
			ev.Author = firstNonEmpty(str(p["name"]), str(p["login"]), str(p["username"]))
		}
	}
	return ev
}

func parsePR(raw map[string]any, ev HookEvent) HookEvent {
	ev.Kind, ev.RefType = "pull_request", "pr"
	if pr, ok := raw["pull_request"].(map[string]any); ok { // GitHub, Gitea
		action := str(raw["action"])
		if action != "opened" && action != "synchronize" && action != "synchronized" && action != "reopened" {
			ev.Kind = "ignored"
			ev.Reason = "ação de PR " + action + " não dispara pipeline"
			return ev
		}
		ev.PRNumber = num(pr["number"])
		if ev.PRNumber == 0 {
			ev.PRNumber = num(raw["number"])
		}
		if head, ok := pr["head"].(map[string]any); ok {
			ev.Commit = str(head["sha"])
		}
		ev.Message = firstLine(str(pr["title"]))
		if u, ok := pr["user"].(map[string]any); ok {
			ev.Author = firstNonEmpty(str(u["login"]), str(u["username"]))
		}
	} else if attrs, ok := raw["object_attributes"].(map[string]any); ok { // GitLab
		action := str(attrs["action"])
		if action != "open" && action != "update" && action != "reopen" {
			ev.Kind = "ignored"
			ev.Reason = "ação de MR " + action + " não dispara pipeline"
			return ev
		}
		ev.PRNumber = num(attrs["iid"])
		if lc, ok := attrs["last_commit"].(map[string]any); ok {
			ev.Commit = str(lc["id"])
		}
		ev.Message = firstLine(str(attrs["title"]))
		if u, ok := raw["user"].(map[string]any); ok {
			ev.Author = firstNonEmpty(str(u["username"]), str(u["name"]))
		}
	}
	if ev.PRNumber == 0 || ev.Commit == "" {
		ev.Kind = "ignored"
		ev.Reason = "PR sem número ou commit"
		return ev
	}
	ev.Ref = "pr-" + strconv.Itoa(ev.PRNumber)
	return ev
}

func hookRepos(raw map[string]any) []string {
	var out []string
	for _, key := range []string{"repository", "project"} {
		m, ok := raw[key].(map[string]any)
		if !ok {
			continue
		}
		for _, k := range []string{"clone_url", "ssh_url", "html_url", "git_url", "git_http_url", "git_ssh_url", "http_url", "web_url", "url"} {
			if v := str(m[k]); v != "" {
				out = append(out, v)
			}
		}
	}
	return out
}

func firstHeader(h http.Header, names ...string) string {
	for _, n := range names {
		if v := strings.TrimSpace(h.Get(n)); v != "" {
			return v
		}
	}
	return ""
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func num(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case string:
		i, _ := strconv.Atoi(n)
		return i
	}
	return 0
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return clip(s, 200)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// Wants reports whether a pipeline runs for this event.
func (p Pipeline) Wants(ev HookEvent) bool {
	if !p.Enabled {
		return false
	}
	switch ev.RefType {
	case "branch":
		return MatchRef(p.Branches, ev.Ref)
	case "tag":
		return p.Tags != "" && MatchRef([]string{p.Tags}, ev.Ref)
	case "pr":
		return p.PullRequests
	}
	return false
}
