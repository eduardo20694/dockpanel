package pipelines

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// --- logs by step --------------------------------------------------------

var stepMarkRE = regexp.MustCompile(`▸ ━━ passo (\d+)/(\d+) · (.+) \((\w+)\) ━━`)

// LogLine is one numbered line of a run log.
type LogLine struct {
	N    int    `json:"n"`
	Text string `json:"text"`
}

// LogView is part of a run log: one step, a search, or the tail.
type LogView struct {
	RunID     string    `json:"runId"`
	Step      string    `json:"step,omitempty"`
	Lines     []LogLine `json:"lines"`
	Total     int       `json:"totalLines"`
	Matches   int       `json:"matches,omitempty"`
	Truncated bool      `json:"truncated,omitempty"`
}

// readRunLog reads up to the last 8 MB of a run's log.
func (s *Service) readRunLog(id string) (string, error) {
	f, err := os.Open(s.st.logPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	const max = 8 << 20
	if info, err := f.Stat(); err == nil && info.Size() > max {
		_, _ = f.Seek(info.Size()-max, io.SeekStart)
	}
	b, err := io.ReadAll(io.LimitReader(f, max))
	return string(b), err
}

// stepSections splits a log into the checkout part (index 0) and one
// section per step, by the markers the executor writes.
func stepSections(log string) map[int][]LogLine {
	out := map[int][]LogLine{}
	cur := 0
	for i, line := range strings.Split(strings.TrimRight(log, "\n"), "\n") {
		if m := stepMarkRE.FindStringSubmatch(line); m != nil {
			cur, _ = strconv.Atoi(m[1])
		}
		out[cur] = append(out[cur], LogLine{N: i + 1, Text: line})
	}
	return out
}

func findStep(run Run, step string) (int, error) {
	step = strings.TrimSpace(step)
	if step == "" {
		return -1, nil
	}
	if n, err := strconv.Atoi(step); err == nil && n >= 0 && n < len(run.Steps) {
		return n, nil
	}
	for i, st := range run.Steps {
		if strings.EqualFold(st.Name, step) {
			return i, nil
		}
	}
	names := make([]string, 0, len(run.Steps))
	for _, st := range run.Steps {
		names = append(names, st.Name)
	}
	return -1, fmt.Errorf("passo %q não existe nesta execução (passos: %s)", step, strings.Join(names, ", "))
}

// RunLog returns the log of one step (name or index; empty is the whole
// run), filtered by a case-insensitive regexp when grep is set, keeping
// the last tail lines (default 200, max 2000).
func (s *Service) RunLog(orgID, id, step, grep string, around, tail int) (LogView, error) {
	run, err := s.Run(orgID, id)
	if err != nil {
		return LogView{}, err
	}
	idx, err := findStep(run, step)
	if err != nil {
		return LogView{}, err
	}
	if tail <= 0 {
		tail = 200
	}
	if tail > 2000 {
		tail = 2000
	}
	if around < 0 || around > 20 {
		around = 0
	}
	text, err := s.readRunLog(run.ID)
	if err != nil {
		return LogView{}, err
	}
	var lines []LogLine
	if idx < 0 {
		for i, l := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
			if l != "" || i > 0 {
				lines = append(lines, LogLine{N: i + 1, Text: l})
			}
		}
	} else {
		lines = stepSections(text)[idx]
	}
	view := LogView{RunID: run.ID, Total: len(lines)}
	if idx >= 0 {
		view.Step = run.Steps[idx].Name
	}
	if g := strings.TrimSpace(grep); g != "" {
		re, err := regexp.Compile("(?i)" + g)
		if err != nil {
			return LogView{}, fmt.Errorf("grep inválido: %w", err)
		}
		keep := make([]bool, len(lines))
		for i, l := range lines {
			if re.MatchString(l.Text) {
				view.Matches++
				for j := i - around; j <= i+around; j++ {
					if j >= 0 && j < len(lines) {
						keep[j] = true
					}
				}
			}
		}
		var out []LogLine
		for i, l := range lines {
			if keep[i] {
				out = append(out, l)
			}
		}
		lines = out
	}
	if len(lines) > tail {
		lines = lines[len(lines)-tail:]
		view.Truncated = true
	}
	if lines == nil {
		lines = []LogLine{}
	}
	view.Lines = lines
	return view, nil
}

// --- diagnosis -----------------------------------------------------------

// RunRef points at another run.
type RunRef struct {
	ID         string    `json:"id"`
	Number     int       `json:"number"`
	Commit     string    `json:"commit"`
	Ref        string    `json:"ref"`
	Status     string    `json:"status"`
	FinishedAt time.Time `json:"finishedAt,omitempty"`
}

// Diagnosis explains why a run failed and what to do next.
type Diagnosis struct {
	RunID        string     `json:"runId"`
	Number       int        `json:"number"`
	PipelineID   string     `json:"pipelineId"`
	PipelineName string     `json:"pipelineName"`
	Status       string     `json:"status"`
	Failed       bool       `json:"failed"`
	Step         *StepState `json:"step,omitempty"`
	StepIndex    int        `json:"stepIndex"`
	Category     string     `json:"category,omitempty"`
	Summary      string     `json:"summary"`
	Hints        []string   `json:"hints"`
	ErrorLines   []LogLine  `json:"errorLines"`
	Tail         []LogLine  `json:"tail"`
	// Flaky: the same commit passed in another run.
	Flaky       bool     `json:"flaky"`
	PassedRun   *RunRef  `json:"passedRun,omitempty"`
	LastSuccess *RunRef  `json:"lastSuccess,omitempty"`
	Changes     []Commit `json:"changes"`
	ChangesNote string   `json:"changesNote,omitempty"`
	RolledBack  bool     `json:"rolledBack"`
	Next        []string `json:"next"`
}

type failurePattern struct {
	category string
	re       *regexp.Regexp
	hint     string
}

// failurePatterns map log text to a likely cause, most specific first.
var failurePatterns = []failurePattern{
	{"disco", regexp.MustCompile(`(?i)no space left on device|disk quota exceeded`),
		"Disco cheio no host: limpe imagens paradas e o cache de build (tela Limpeza ou docker system prune) ou aumente o disco."},
	{"memória", regexp.MustCompile(`(?i)exit code 137|oomkilled|out of memory|heap out of memory|cannot allocate memory|\bENOMEM\b|\bKilled\b`),
		"O processo ficou sem memória (código 137). Dê mais memória ao passo ou reduza o paralelismo (ex.: NODE_OPTIONS=--max-old-space-size=2048, GOMAXPROCS, -j)."},
	{"tempo", regexp.MustCompile(`(?i)passou do tempo limite|context deadline exceeded|\bETIMEDOUT\b|timed out after|operation timed out`),
		"O passo estourou o tempo. Aumente timeout no passo do .dockpilot.yml ou veja o que travou (teste esperando rede, prompt interativo)."},
	{"registry", regexp.MustCompile(`(?i)unauthorized|authentication required|no basic auth credentials|denied: requested access|insufficient_scope|incorrect username or password`),
		"O registry recusou as credenciais: confira REGISTRY_USER e REGISTRY_PASSWORD no cofre da pipeline e se o nome da imagem aponta para um repositório seu."},
	{"imagem", regexp.MustCompile(`(?i)manifest unknown|manifest for .* not found|pull access denied|repository does not exist|failed to resolve source metadata|not found: manifest`),
		"A imagem ou a tag não existe (ou é privada sem login). Confira o FROM do Dockerfile e a tag que o deploy usa."},
	{"rede", regexp.MustCompile(`(?i)could not resolve host|temporary failure in name resolution|\bENOTFOUND\b|\bEAI_AGAIN\b|network is unreachable|tls handshake timeout|i/o timeout|connection reset by peer|\bECONNRESET\b`),
		"Falha de rede ou DNS a partir do host: o build não alcançou um registry ou servidor de pacotes. Tente de novo; se repetir, confira DNS, proxy e firewall do host."},
	{"porta", regexp.MustCompile(`(?i)port is already allocated|address already in use|bind: address`),
		"A porta publicada já está em uso no host por outro container ou serviço. Mude a porta no compose ou pare quem a ocupa."},
	{"build", regexp.MustCompile(`(?i)failed to solve|dockerfile parse error|failed to compute cache key|COPY failed|unknown instruction`),
		"O docker build falhou numa instrução do Dockerfile: a linha com ERROR no log mostra qual (arquivo ausente no contexto, comando que saiu com erro)."},
	{"dependência", regexp.MustCompile(`(?i)npm ERR!|\bERESOLVE\b|cannot find module|modulenotfounderror|no module named|could not find artifact|unable to locate package|go: .*(missing|not found|unknown revision)|no matching version|could not resolve dependencies|lockfile.*(out of date|outdated)|frozen-lockfile`),
		"Dependência ausente ou lockfile desatualizado: rode a instalação localmente, comite o lockfile e confira versões privadas (token do registry de pacotes no cofre)."},
	{"compilação", regexp.MustCompile(`(?i)syntax ?error|error TS\d+|undefined: |cannot use .* as|compilation failed|build failed|expected .*, found|error\[E\d+\]`),
		"O código não compila neste commit. Veja as linhas de erro abaixo: arquivo e linha estão nelas."},
	{"testes", regexp.MustCompile(`(?i)--- FAIL|^FAIL\b|\bFAILED\b|assertionerror|tests?:\s+\d+ failed|\d+ failing|✕|expected .* (to|but|got|received)`),
		"Testes falharam. As linhas com FAIL mostram quais; se passarem ao repetir no mesmo commit, o teste é instável (flaky)."},
	{"saúde", regexp.MustCompile(`(?i)não ficou saudável|unhealthy|healthcheck|health check|voltou à versão anterior|rollback`),
		"O deploy subiu mas não ficou saudável a tempo: veja os logs do container no host, o healthcheck da imagem e deploy.health_timeout."},
	{"permissão", regexp.MustCompile(`(?i)permission denied|\bEACCES\b|operation not permitted`),
		"Permissão negada: arquivo sem permissão de execução (chmod +x no repositório), usuário do container ou volume montado só leitura."},
	{"configuração", regexp.MustCompile(`(?i)variable is not set|required variable|invalid compose project|is not a valid|yaml: |no such file or directory|não existe no commit`),
		"Configuração incompleta: variável ou arquivo que o passo espera não existe neste commit ou no cofre."},
}

var errorLineRE = regexp.MustCompile(`(?i)\berror\b|\berr!|\bfail(ed|ure)?\b|panic:|exception|traceback|\bfatal\b|cannot |could not|not found|denied|refused|timed? ?out|✖|exit (code|status) [1-9]|--- FAIL|assertion|\bkilled\b|no space left|unhealthy`)
var errorNoiseRE = regexp.MustCompile(`(?i)\b0 (errors?|failed|failures)\b|failed=0|errors?: 0\b|fail_fast|--fail-|onerror|error_reporting|stderr`)

var categoryLabel = map[string]string{
	"disco": "disco cheio", "memória": "sem memória", "tempo": "tempo esgotado", "registry": "login no registry",
	"imagem": "imagem inexistente", "rede": "rede ou DNS", "porta": "porta ocupada", "build": "docker build",
	"dependência": "dependências", "compilação": "compilação", "testes": "testes", "saúde": "deploy não saudável",
	"permissão": "permissão", "configuração": "configuração",
}

// Diagnose explains a failed run: the step that broke, the error lines, the
// likely cause and fix, whether it is flaky, and what changed since the
// last green run of the same branch.
func (s *Service) Diagnose(ctx context.Context, orgID, id string) (Diagnosis, error) {
	run, err := s.Run(orgID, id)
	if err != nil {
		return Diagnosis{}, err
	}
	d := Diagnosis{
		RunID: run.ID, Number: run.Number, PipelineID: run.PipelineID, PipelineName: run.PipelineName, Status: run.Status,
		StepIndex: -1, Hints: []string{}, ErrorLines: []LogLine{}, Tail: []LogLine{}, Changes: []Commit{}, Next: []string{},
		RolledBack: run.Status == StatusRolledBack,
	}
	switch run.Status {
	case StatusSuccess:
		d.Summary = "A execução terminou com sucesso; nada a diagnosticar."
		return d, nil
	case StatusQueued, StatusRunning, StatusWaiting:
		d.Summary = "A execução ainda não terminou (" + run.Status + "). Use cicd_wait para esperar o fim."
		return d, nil
	case StatusCancelled:
		d.Summary = "A execução foi cancelada" + actorSuffix(run.CancelledBy) + "."
		return d, nil
	}
	d.Failed = true
	for i := range run.Steps {
		if run.Steps[i].Status == StepFailed {
			st := run.Steps[i]
			d.Step, d.StepIndex = &st, i
			break
		}
	}
	text, _ := s.readRunLog(run.ID)
	var lines []LogLine
	if d.StepIndex >= 0 {
		lines = stepSections(text)[d.StepIndex]
	} else {
		for i, l := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
			lines = append(lines, LogLine{N: i + 1, Text: l})
		}
	}
	if n := len(lines); n > 40 {
		d.Tail = lines[n-40:]
	} else if n > 0 {
		d.Tail = lines
	}
	seen := map[string]bool{}
	for _, l := range lines {
		t := strings.TrimSpace(l.Text)
		if t == "" || !errorLineRE.MatchString(t) || errorNoiseRE.MatchString(t) || seen[t] {
			continue
		}
		seen[t] = true
		d.ErrorLines = append(d.ErrorLines, LogLine{N: l.N, Text: clip(t, 400)})
	}
	if len(d.ErrorLines) > 25 {
		d.ErrorLines = append(d.ErrorLines[:10], d.ErrorLines[len(d.ErrorLines)-15:]...)
	}

	// The cause: match the error lines first, then the step and run errors,
	// then the whole step log.
	var probe strings.Builder
	for _, l := range d.ErrorLines {
		probe.WriteString(l.Text + "\n")
	}
	if d.Step != nil {
		probe.WriteString(d.Step.Detail + "\n")
	}
	probe.WriteString(run.Error + "\n")
	sources := []string{probe.String()}
	var all strings.Builder
	for _, l := range lines {
		all.WriteString(l.Text + "\n")
	}
	sources = append(sources, all.String())
	for _, src := range sources {
		for _, p := range failurePatterns {
			if !p.re.MatchString(src) {
				continue
			}
			if d.Category == "" {
				d.Category = p.category
			}
			if len(d.Hints) < 3 && !contains(d.Hints, p.hint) {
				d.Hints = append(d.Hints, p.hint)
			}
		}
		if d.Category != "" {
			break
		}
	}
	if d.Step != nil && d.Step.Kind == "deploy" && d.Category == "" {
		d.Category = "saúde"
	}

	// Summary in one sentence.
	var sum strings.Builder
	if d.Step != nil {
		fmt.Fprintf(&sum, "O passo %s (%s) falhou", d.Step.Name, d.Step.Kind)
		if d.Step.ExitCode != nil {
			fmt.Fprintf(&sum, " com código %d", *d.Step.ExitCode)
		}
		if !d.Step.StartedAt.IsZero() && d.Step.FinishedAt.After(d.Step.StartedAt) {
			fmt.Fprintf(&sum, " depois de %s", humanDuration(d.Step.FinishedAt.Sub(d.Step.StartedAt).Seconds()))
		}
	} else {
		sum.WriteString("A execução falhou antes dos passos")
	}
	if d.Category != "" {
		sum.WriteString(": " + categoryLabel[d.Category])
	}
	sum.WriteString(".")
	if d.RolledBack {
		sum.WriteString(" Produção voltou sozinha à versão anterior.")
	}
	d.Summary = sum.String()

	// Flaky? The same commit passed in another run of this pipeline.
	var lastOK *Run
	for _, r := range s.st.allRuns() {
		if r.PipelineID != run.PipelineID || r.ID == run.ID || r.DeployOnly || r.Status != StatusSuccess {
			continue
		}
		if run.Commit != "" && r.Commit == run.Commit && maps.Equal(r.Vars, run.Vars) && d.PassedRun == nil {
			d.Flaky = true
			d.PassedRun = &RunRef{ID: r.ID, Number: r.Number, Commit: r.Commit, Ref: r.Ref, Status: r.Status, FinishedAt: r.FinishedAt}
		}
		if lastOK == nil && r.Ref == run.Ref && r.RefType == run.RefType && r.CreatedAt.Before(run.CreatedAt) && r.Commit != run.Commit {
			rr := r
			lastOK = &rr
		}
	}
	if d.Flaky {
		d.Hints = append([]string{fmt.Sprintf("O mesmo commit passou na execução #%d: é instabilidade (teste flaky, rede, recurso do host), não o código.", d.PassedRun.Number)}, d.Hints...)
	}
	if lastOK != nil {
		d.LastSuccess = &RunRef{ID: lastOK.ID, Number: lastOK.Number, Commit: lastOK.Commit, Ref: lastOK.Ref, Status: lastOK.Status, FinishedAt: lastOK.FinishedAt}
		if run.Commit != "" && !d.Flaky {
			cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
			commits, _, err := s.Compare(cctx, orgID, run.RepoID, lastOK.Commit, run.Commit)
			cancel()
			switch {
			case err != nil:
				d.ChangesNote = "não deu para comparar com o último sucesso: " + clip(err.Error(), 160)
			case len(commits) > 20:
				d.Changes = commits[:20]
				d.ChangesNote = fmt.Sprintf("%d commits desde o último sucesso (mostrando 20)", len(commits))
			default:
				d.Changes = commits
				d.ChangesNote = fmt.Sprintf("%d commit(s) desde o último sucesso (#%d)", len(commits), lastOK.Number)
			}
		}
	} else if !d.Flaky {
		d.ChangesNote = "não há execução de sucesso anterior nesta branch para comparar"
	}
	if len(d.Hints) == 0 {
		d.Hints = append(d.Hints, "Sem causa conhecida: leia as linhas de erro e o fim do log do passo.")
	}

	// What to do next.
	if d.Flaky {
		d.Next = append(d.Next, "cicd_retry run_id="+run.ID+" (passou antes no mesmo commit)")
	}
	if d.Step != nil {
		d.Next = append(d.Next, fmt.Sprintf("cicd_logs run_id=%s step=%s para o log completo do passo", run.ID, d.Step.Name))
	}
	if len(d.Changes) > 0 && d.LastSuccess != nil {
		d.Next = append(d.Next, fmt.Sprintf("git_compare base=%s head=%s para ver o diff", shortSHA(d.LastSuccess.Commit), shortSHA(run.Commit)))
	}
	if d.Step != nil && d.Step.Kind == "deploy" && !d.RolledBack {
		d.Next = append(d.Next, "cicd_rollback pipeline="+run.PipelineName+" volta produção à última versão boa")
	}
	if !d.Flaky && d.Category != "testes" && d.Category != "compilação" && d.Category != "dependência" {
		d.Next = append(d.Next, "cicd_retry run_id="+run.ID+" depois de corrigir o ambiente")
	}
	return d, nil
}
