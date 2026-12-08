package secrets

import (
	"regexp"
	"strconv"
	"strings"
)

// Finding is a plaintext secret left in a compose file.
type Finding struct {
	Line       int    `json:"line"`
	Key        string `json:"key"`
	Suggestion string `json:"suggestion"`
}

var secretLine = regexp.MustCompile(`(?i)(password|passwd|secret|token|api[_-]?key|private[_-]?key)(['"\s]*[:=]['"\s]*)([^#\s"']+)`)

// ScanCompose flags literal secrets and ignores ${VAR} references.
func ScanCompose(text string) []Finding {
	var out []Finding
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		m := secretLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		val := strings.Trim(m[3], `"'`)
		if val == "" || strings.HasPrefix(val, "${") || strings.HasPrefix(val, "{{") {
			continue
		}
		key := m[1]
		out = append(out, Finding{
			Line:       i + 1,
			Key:        key,
			Suggestion: "A linha " + strconv.Itoa(i+1) + " tem " + key + " em texto. Grave no cofre e troque por ${" + strings.ToUpper(key) + "}.",
		})
	}
	if out == nil {
		out = []Finding{}
	}
	return out
}

// secretKey matches identifiers that name a credential: DB_PASSWORD,
// AWS_SECRET_ACCESS_KEY, x-auth-token, --api-key, pwd, MYSQL_ROOT_PASSWORD...
const secretKey = `[A-Za-z0-9_.-]*(?i:password|passwd|passphrase|pwd|pass|secret|token|api[_-]?key|apikey|access[_-]?key|private[_-]?key|credential|auth|cookie|session[_-]?id|dsn)[A-Za-z0-9_.-]*`

var (
	privateKeyRE = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?(-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`)
	// "password": "x" (JSON or YAML with quoted key)
	quotedKeyRE = regexp.MustCompile(`(["']` + secretKey + `["']\s*:\s*)("(?:[^"\\]|\\.)*"|'[^']*')`)
	// KEY=value, key: value, --key=value
	plainKeyRE = regexp.MustCompile(`(` + secretKey + `)(\s*[:=]\s*)([^\s"'\\]+)`)
	// --password value, -token value
	flagKeyRE = regexp.MustCompile(`((?:^|\s)--?` + secretKey + `)(\s+)([^\s"'\\-][^\s"'\\]*)`)
	// mysql -pS3cret
	mysqlPassRE = regexp.MustCompile(`(\s-p)([^\s"'\\]{4,})`)
	bearerRE    = regexp.MustCompile(`(?i)\b(bearer|basic|token)\s+([A-Za-z0-9._~+/=-]{8,})`)
	userinfoRE  = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://[^/\s:@"'\\]+:)([^/\s@"'\\]+)(@)`)
	knownTokens = regexp.MustCompile(`\b(AKIA[0-9A-Z]{16}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|glpat-[A-Za-z0-9_-]{16,}|xox[abprs]-[A-Za-z0-9-]{10,}|dp_live_[0-9a-f]{16,}|sk-[A-Za-z0-9_-]{20,}|eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,})`)
)

// Redact masks secret-looking values in diffs, logs, audit text and terminal
// commands. It errs on the side of hiding: a few harmless values may become ***.
func Redact(s string) string {
	if s == "" {
		return s
	}
	s = privateKeyRE.ReplaceAllString(s, "[chave privada omitida]")
	s = quotedKeyRE.ReplaceAllStringFunc(s, func(m string) string {
		sub := quotedKeyRE.FindStringSubmatch(m)
		q := sub[2][:1]
		return sub[1] + q + "***" + q
	})
	s = userinfoRE.ReplaceAllString(s, "$1***$3")
	s = bearerRE.ReplaceAllString(s, "$1 ***")
	s = plainKeyRE.ReplaceAllString(s, "$1$2***")
	s = flagKeyRE.ReplaceAllString(s, "$1$2***")
	s = mysqlPassRE.ReplaceAllString(s, "$1***")
	s = knownTokens.ReplaceAllString(s, "***")
	return s
}

// RedactJSONText applies Redact to an encoded JSON document. Every pattern
// stops at quotes and backslashes, so the document stays valid JSON.
func RedactJSONText(s string) string {
	return Redact(s)
}

// RedactEnv masks the value of every KEY=value entry. Used for container
// environments shown to read-only roles, where any variable may be a secret.
// secretLabelWords mark label keys whose values are credentials, such as
// traefik.http.middlewares.x.basicauth.users or a backup tool's password.
var secretLabelWords = []string{"password", "passwd", "secret", "token", "apikey", "api_key", "api-key", "credential", "basicauth", "digestauth", "private", "auth.users"}

// RedactLabels returns a copy of labels with credential-looking values masked.
func RedactLabels(labels map[string]string) map[string]string {
	if len(labels) == 0 {
		return labels
	}
	out := make(map[string]string, len(labels))
	for k, v := range labels {
		lk := strings.ToLower(k)
		masked := false
		for _, w := range secretLabelWords {
			if strings.Contains(lk, w) {
				masked = true
				break
			}
		}
		if masked {
			out[k] = "***"
		} else {
			out[k] = Redact(v)
		}
	}
	return out
}

func RedactEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if i := strings.IndexByte(kv, '='); i >= 0 {
			out = append(out, kv[:i+1]+"***")
		} else {
			out = append(out, kv)
		}
	}
	return out
}
