package cicd

import (
	"fmt"
	"regexp"
	"strings"
)

const (
	maxWatchPaths = 20
	// maxPushFiles caps the changed files read from one push.
	maxPushFiles = 5000
	// GitHub lists at most 3000 files per commit in a push.
	maxCommitFiles = 3000
)

var watchPathRE = regexp.MustCompile(`^[A-Za-z0-9._/@+*?-]{1,200}$`)

// normalizeWatchPaths trims the patterns, drops empty and repeated ones and
// checks the rest. A leading / is the repository root, as it is anyway.
func normalizeWatchPaths(in []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, raw := range in {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		neg := strings.HasPrefix(p, "!")
		body := strings.TrimPrefix(strings.TrimPrefix(p, "!"), "/")
		for strings.HasPrefix(body, "./") {
			body = body[2:]
		}
		if body == "" || !watchPathRE.MatchString(body) || strings.Contains(body, "..") ||
			strings.Contains(body, "//") || strings.Contains(body, "***") {
			return nil, fmt.Errorf("caminho observado inválido: %s (ex.: apps/web/**, !**/*.md)", raw)
		}
		if neg {
			body = "!" + body
		}
		if !seen[body] {
			seen[body] = true
			out = append(out, body)
		}
	}
	if len(out) > maxWatchPaths {
		return nil, fmt.Errorf("no máximo %d caminhos observados", maxWatchPaths)
	}
	return out, nil
}

// watchRE turns a pattern (without its !) into a regular expression, the
// .gitignore way: * stays inside a folder, ** crosses folders, a pattern
// names a file or a whole folder, and one without a slash matches at any
// depth. A trailing slash only matches folders.
func watchRE(p string) *regexp.Regexp {
	dirOnly := strings.HasSuffix(p, "/")
	p = strings.TrimSuffix(p, "/")
	var b strings.Builder
	if strings.Contains(p, "/") {
		b.WriteString("^")
	} else {
		b.WriteString("^(?:.*/)?")
	}
	for i := 0; i < len(p); {
		switch {
		case strings.HasPrefix(p[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 3
		case p[i:] == "/**":
			b.WriteString("(?:/.*)?")
			i += 3
		case strings.HasPrefix(p[i:], "**"):
			b.WriteString(".*")
			i += 2
		case p[i] == '*':
			b.WriteString("[^/]*")
			i++
		case p[i] == '?':
			b.WriteString("[^/]")
			i++
		default:
			b.WriteString(regexp.QuoteMeta(p[i : i+1]))
			i++
		}
	}
	if dirOnly {
		b.WriteString("/.*$")
	} else {
		b.WriteString("(?:/.*)?$")
	}
	return regexp.MustCompile(b.String())
}

// watchHit returns the first changed file the watch paths cover. The last
// pattern that matches a file decides and !pattern leaves it out; with
// nothing but exclusions, every other file counts.
func watchHit(patterns, files []string) (string, bool) {
	type rule struct {
		re  *regexp.Regexp
		neg bool
	}
	rules := make([]rule, 0, len(patterns))
	onlyNeg := true
	for _, p := range patterns {
		neg := strings.HasPrefix(p, "!")
		if !neg {
			onlyNeg = false
		}
		rules = append(rules, rule{watchRE(strings.TrimPrefix(p, "!")), neg})
	}
	for _, f := range files {
		in := onlyNeg
		for _, r := range rules {
			if r.re.MatchString(f) {
				in = !r.neg
			}
		}
		if in {
			return f, true
		}
	}
	return "", false
}

// pushFiles lists the files a push changed, from the commits in its payload.
// complete is false when the list may miss some: no commits listed, fewer
// than the push had (total, or the host's cap maxCommits), or a commit
// without file lists or with more files than the host reports.
func pushFiles(raw jmap, total, maxCommits int) (files []string, complete bool) {
	commits, _ := raw["commits"].([]any)
	if len(commits) == 0 || len(commits) < total || (maxCommits > 0 && len(commits) >= maxCommits) {
		return nil, false
	}
	seen := map[string]bool{}
	for _, c := range commits {
		cm, ok := c.(map[string]any)
		if !ok {
			return nil, false
		}
		listed, count := false, 0
		for _, k := range []string{"added", "modified", "removed"} {
			arr, ok := cm[k].([]any)
			if !ok {
				continue
			}
			listed = true
			count += len(arr)
			for _, v := range arr {
				f, _ := v.(string)
				f = strings.TrimPrefix(f, "/")
				if f == "" || seen[f] {
					continue
				}
				if len(seen) >= maxPushFiles {
					return nil, false
				}
				seen[f] = true
				files = append(files, f)
			}
		}
		if !listed || count >= maxCommitFiles {
			return nil, false
		}
	}
	return files, true
}

// watchReason says which change made a push deploy, for the delivery history.
func watchReason(hit string, total int) string {
	r := "mudou " + truncateRunes(hit, 120)
	if total > 1 {
		r += fmt.Sprintf(" (%d arquivos no push)", total)
	}
	return r
}
