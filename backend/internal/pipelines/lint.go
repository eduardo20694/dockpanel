package pipelines

import (
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Issue is one problem of a pipeline file, with its line when known (1-based).
type Issue struct {
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

var (
	yamlLineRE  = regexp.MustCompile(`line (\d+): `)
	stepLabelRE = regexp.MustCompile(`^passo (\d+) `)
	dotFieldRE  = regexp.MustCompile(`\b(build|deploy)\.([A-Za-z]+)`)
	quotedRE    = regexp.MustCompile(`"([^"]+)"`)
)

// Lint checks a pipeline like ParseSpec and points each problem at its line,
// so an editor can underline it.
func Lint(raw []byte) []Issue {
	if strings.TrimSpace(string(raw)) == "" {
		return []Issue{{Message: "pipeline vazia"}}
	}
	if len(raw) > 256*1024 {
		return []Issue{{Message: "pipeline maior que 256 KB"}}
	}
	var root yaml.Node
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return yamlIssues(err)
	}
	var sp Spec
	dec := yaml.NewDecoder(strings.NewReader(string(raw)))
	dec.KnownFields(true)
	if err := dec.Decode(&sp); err != nil {
		return yamlIssues(err)
	}
	errs := sp.Validate()
	if len(errs) == 0 {
		return nil
	}
	doc := &root
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		doc = doc.Content[0]
	}
	var steps []*yaml.Node
	if seq := mapValue(doc, "steps"); seq != nil && seq.Kind == yaml.SequenceNode {
		steps = seq.Content
	}
	out := make([]Issue, 0, len(errs))
	for _, msg := range errs {
		is := Issue{Message: msg}
		switch {
		case strings.HasPrefix(msg, "env:"):
			is.Line = fieldLine(doc, msg, "env")
		case strings.HasPrefix(msg, "nenhum passo"), strings.HasPrefix(msg, "no máximo"):
			if k := mapKey(doc, "steps"); k != nil {
				is.Line = k.Line
			}
		default:
			if m := stepLabelRE.FindStringSubmatch(msg); m != nil {
				if i, _ := strconv.Atoi(m[1]); i >= 1 && i <= len(steps) {
					is.Line = stepIssueLine(steps[i-1], msg)
				}
			}
		}
		out = append(out, is)
	}
	return out
}

// yamlIssues splits a yaml error ("line 3: …\n  line 7: …") into issues.
func yamlIssues(err error) []Issue {
	var parts []string
	if te, ok := err.(*yaml.TypeError); ok {
		parts = te.Errors
	} else {
		parts = []string{err.Error()}
	}
	var out []Issue
	for _, p := range parts {
		p = strings.TrimPrefix(strings.TrimSpace(p), "yaml: ")
		is := Issue{Message: "YAML inválido: " + cleanYAMLErr(&plainErr{p})}
		if m := yamlLineRE.FindStringSubmatch(p); m != nil {
			is.Line, _ = strconv.Atoi(m[1])
			is.Message = "YAML inválido: " + cleanYAMLErr(&plainErr{yamlLineRE.ReplaceAllString(p, "")})
		}
		out = append(out, is)
	}
	return out
}

type plainErr struct{ s string }

func (e *plainErr) Error() string { return e.s }

// stepIssueLine finds the field a step message talks about.
func stepIssueLine(step *yaml.Node, msg string) int {
	var paths [][]string
	switch {
	case strings.Contains(msg, "não usa image nem artifacts"):
		paths = [][]string{{"image"}, {"artifacts"}}
	case dotFieldRE.MatchString(msg):
		m := dotFieldRE.FindStringSubmatch(msg)
		paths = [][]string{{m[1], m[2]}, {m[1]}}
	case strings.Contains(msg, "timeout"):
		paths = [][]string{{"timeout"}}
	case strings.Contains(msg, ": env"):
		paths = [][]string{{"env"}}
	case strings.Contains(msg, "only"):
		paths = [][]string{{"only"}}
	case strings.Contains(msg, "artefato"):
		paths = [][]string{{"artifacts"}}
	case strings.Contains(msg, "image"):
		paths = [][]string{{"image"}, {"run"}}
	case strings.Contains(msg, "nome"):
		paths = [][]string{{"name"}}
	}
	for _, p := range paths {
		n := step
		var key *yaml.Node
		for _, k := range p {
			key = mapKey(n, k)
			n = mapValue(n, k)
			if n == nil {
				break
			}
		}
		if n == nil || key == nil {
			continue
		}
		// env: nome inválido "x-y" → the line of x-y itself.
		if q := quotedRE.FindStringSubmatch(msg); q != nil && n.Kind == yaml.MappingNode {
			if k := mapKey(n, q[1]); k != nil {
				return k.Line
			}
		}
		if n.Kind == yaml.SequenceNode {
			for _, item := range n.Content {
				if strings.TrimSpace(item.Value) == "" || (len(msg) > 0 && strings.Contains(msg, strconv.Quote(item.Value))) {
					return item.Line
				}
			}
		}
		return key.Line
	}
	return step.Line
}

func fieldLine(doc *yaml.Node, msg, key string) int {
	n := mapValue(doc, key)
	if q := quotedRE.FindStringSubmatch(msg); q != nil && n != nil {
		if k := mapKey(n, q[1]); k != nil {
			return k.Line
		}
	}
	if k := mapKey(doc, key); k != nil {
		return k.Line
	}
	return 0
}

func mapKey(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i]
		}
	}
	return nil
}

func mapValue(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}
