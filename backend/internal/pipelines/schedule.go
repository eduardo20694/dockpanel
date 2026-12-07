package pipelines

import (
	"errors"
	"fmt"
	"math/bits"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Schedule runs a pipeline on a cron expression: nightly builds, weekly
// image refreshes, periodic smoke tests.
type Schedule struct {
	ID          string            `json:"id"`
	Cron        string            `json:"cron"`
	Ref         string            `json:"ref,omitempty"`
	Timezone    string            `json:"timezone,omitempty"`
	Enabled     bool              `json:"enabled"`
	Description string            `json:"description,omitempty"`
	Vars        map[string]string `json:"vars,omitempty"`
	LastRunAt   time.Time         `json:"lastRunAt,omitempty"`
	LastRunID   string            `json:"lastRunId,omitempty"`
	LastError   string            `json:"lastError,omitempty"`
	CreatedAt   time.Time         `json:"createdAt"`
}

// ScheduleInput creates or edits a schedule. An empty ID creates one.
type ScheduleInput struct {
	ID          string            `json:"id,omitempty"`
	Cron        string            `json:"cron"`
	Ref         string            `json:"ref,omitempty"`
	Timezone    string            `json:"timezone,omitempty"`
	Enabled     *bool             `json:"enabled,omitempty"`
	Description string            `json:"description,omitempty"`
	Vars        map[string]string `json:"vars,omitempty"`
}

// ScheduleView is a schedule with its pipeline and next runs.
type ScheduleView struct {
	Schedule
	PipelineID   string      `json:"pipelineId"`
	PipelineName string      `json:"pipelineName"`
	Human        string      `json:"human"`
	Next         []time.Time `json:"next"`
	LastStatus   string      `json:"lastStatus,omitempty"`
}

const (
	maxSchedules = 20
	// minScheduleGap keeps a schedule from flooding the queue.
	minScheduleGap = 5 * time.Minute
	// scheduleGrace: a run missed by longer than this (panel down) is not
	// made up for; the schedule waits for its next time.
	scheduleGrace = 30 * time.Minute
)

// --- cron ----------------------------------------------------------------

// CronSpec is a parsed five-field cron expression (minute hour day month
// weekday) in a time zone.
type CronSpec struct {
	minute, hour, dom, month, dow uint64
	domAny, dowAny                bool
	loc                           *time.Location
	fields                        []string
}

var cronMacros = map[string]string{
	"@yearly": "0 0 1 1 *", "@annually": "0 0 1 1 *", "@monthly": "0 0 1 * *",
	"@weekly": "0 0 * * 0", "@daily": "0 0 * * *", "@midnight": "0 0 * * *",
	"@hourly": "0 * * * *",
}

var monthNames = map[string]int{"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6, "jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12}
var dayNames = map[string]int{"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6}

// ParseCron reads "m h dom mon dow" (or a macro like @daily) in tz, an IANA
// zone; empty tz is UTC.
func ParseCron(expr, tz string) (*CronSpec, error) {
	expr = strings.TrimSpace(expr)
	if m, ok := cronMacros[strings.ToLower(expr)]; ok {
		expr = m
	}
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return nil, errors.New("cron precisa de 5 campos: minuto hora dia mês dia-da-semana (ex.: 0 3 * * *)")
	}
	loc := time.UTC
	if tz = strings.TrimSpace(tz); tz != "" && !strings.EqualFold(tz, "UTC") {
		l, err := time.LoadLocation(tz)
		if err != nil {
			return nil, fmt.Errorf("fuso horário desconhecido: %s (use um nome IANA, ex.: America/Sao_Paulo)", tz)
		}
		loc = l
	}
	c := &CronSpec{loc: loc, fields: fields}
	var err error
	parts := []struct {
		name     string
		dst      *uint64
		min, max int
		names    map[string]int
	}{
		{"minuto", &c.minute, 0, 59, nil},
		{"hora", &c.hour, 0, 23, nil},
		{"dia", &c.dom, 1, 31, nil},
		{"mês", &c.month, 1, 12, monthNames},
		{"dia da semana", &c.dow, 0, 7, dayNames},
	}
	for i, p := range parts {
		if *p.dst, err = parseCronField(fields[i], p.min, p.max, p.names); err != nil {
			return nil, fmt.Errorf("cron, campo %s: %w", p.name, err)
		}
	}
	if c.dow&(1<<7) != 0 {
		c.dow |= 1
		c.dow &^= 1 << 7
	}
	c.domAny = fields[2] == "*" || fields[2] == "?"
	c.dowAny = fields[4] == "*" || fields[4] == "?"
	return c, nil
}

func parseCronField(f string, min, max int, names map[string]int) (uint64, error) {
	var set uint64
	for _, item := range strings.Split(f, ",") {
		if item == "" {
			return 0, errors.New("item vazio")
		}
		step := 1
		if i := strings.IndexByte(item, '/'); i >= 0 {
			n, err := strconv.Atoi(item[i+1:])
			if err != nil || n <= 0 || n > max {
				return 0, fmt.Errorf("passo inválido em %q", item)
			}
			step = n
			item = item[:i]
		}
		lo, hi := min, max
		switch {
		case item == "*" || item == "?":
		case strings.Contains(item, "-"):
			a, b, _ := strings.Cut(item, "-")
			var err error
			if lo, err = cronValue(a, min, max, names); err != nil {
				return 0, err
			}
			if hi, err = cronValue(b, min, max, names); err != nil {
				return 0, err
			}
			if lo > hi {
				return 0, fmt.Errorf("intervalo invertido %q", item)
			}
		default:
			v, err := cronValue(item, min, max, names)
			if err != nil {
				return 0, err
			}
			lo = v
			if step == 1 {
				hi = v
			}
		}
		for v := lo; v <= hi; v += step {
			set |= 1 << uint(v)
		}
	}
	return set, nil
}

func cronValue(s string, min, max int, names map[string]int) (int, error) {
	if v, ok := names[strings.ToLower(s)]; ok {
		return v, nil
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("valor inválido %q", s)
	}
	if v < min || v > max {
		return 0, fmt.Errorf("%d fora de %d–%d", v, min, max)
	}
	return v, nil
}

func (c *CronSpec) dayMatches(t time.Time) bool {
	dom := c.dom&(1<<uint(t.Day())) != 0
	dow := c.dow&(1<<uint(t.Weekday())) != 0
	switch {
	case c.domAny && c.dowAny:
		return true
	case c.domAny:
		return dow
	case c.dowAny:
		return dom
	}
	// Both restricted: classic cron fires when either matches.
	return dom || dow
}

// Next is the first time after t that the expression matches, or the zero
// time when there is none within five years.
func (c *CronSpec) Next(t time.Time) time.Time {
	t = t.In(c.loc).Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(5, 0, 0)
	for t.Before(limit) {
		if c.month&(1<<uint(t.Month())) == 0 {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, c.loc)
			continue
		}
		if !c.dayMatches(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, c.loc)
			continue
		}
		if c.hour&(1<<uint(t.Hour())) == 0 {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, c.loc)
			continue
		}
		if c.minute&(1<<uint(t.Minute())) == 0 {
			t = t.Add(time.Minute)
			continue
		}
		return t
	}
	return time.Time{}
}

// NextN lists the next n times after t.
func (c *CronSpec) NextN(t time.Time, n int) []time.Time {
	out := make([]time.Time, 0, n)
	for i := 0; i < n; i++ {
		t = c.Next(t)
		if t.IsZero() {
			break
		}
		out = append(out, t)
	}
	return out
}

// minGap is the shortest interval between runs over the next day.
func (c *CronSpec) minGap(from time.Time) time.Duration {
	gap := time.Duration(1<<62 - 1)
	prev := c.Next(from)
	for i := 0; i < 300 && !prev.IsZero(); i++ {
		next := c.Next(prev)
		if next.IsZero() {
			break
		}
		if d := next.Sub(prev); d < gap {
			gap = d
		}
		if next.Sub(from) > 48*time.Hour {
			break
		}
		prev = next
	}
	return gap
}

var weekdayPT = []string{"dom", "seg", "ter", "qua", "qui", "sex", "sáb"}

// Human says in Portuguese when the expression runs, for the common shapes;
// anything else gets the expression itself.
func (c *CronSpec) Human() string {
	f := c.fields
	single := func(set uint64) (int, bool) {
		if bits.OnesCount64(set) != 1 {
			return 0, false
		}
		return bits.TrailingZeros64(set), true
	}
	everyN := func(field string) (int, bool) {
		if strings.HasPrefix(field, "*/") {
			n, err := strconv.Atoi(field[2:])
			return n, err == nil
		}
		return 0, false
	}
	zone := ""
	if c.loc != time.UTC {
		zone = " (" + c.loc.String() + ")"
	}
	m, mOK := single(c.minute)
	h, hOK := single(c.hour)
	at := ""
	if mOK && hOK {
		at = fmt.Sprintf("às %02d:%02d", h, m)
	}
	allDays := f[2] == "*" && f[3] == "*" && f[4] == "*"
	switch {
	case f[0] == "*" && f[1] == "*" && allDays:
		return "a cada minuto"
	case allDays && f[1] == "*":
		if n, ok := everyN(f[0]); ok {
			return fmt.Sprintf("a cada %d min", n)
		}
		if mOK {
			return fmt.Sprintf("a cada hora, no minuto %d", m)
		}
	case allDays && mOK:
		if n, ok := everyN(f[1]); ok {
			return fmt.Sprintf("a cada %d h, no minuto %d", n, m) + zone
		}
		if hOK {
			return "todo dia " + at + zone
		}
	case at != "" && f[2] == "*" && f[3] == "*":
		if c.dow == 0b0111110 {
			return "dias úteis " + at + zone
		}
		if c.dow == 0b1000001 {
			return "fins de semana " + at + zone
		}
		var days []string
		for d := 0; d < 7; d++ {
			if c.dow&(1<<uint(d)) != 0 {
				days = append(days, weekdayPT[d])
			}
		}
		return "toda " + strings.Join(days, ", ") + " " + at + zone
	case at != "" && f[3] == "*" && f[4] == "*":
		if d, ok := single(c.dom); ok {
			return fmt.Sprintf("todo dia %d do mês %s", d, at) + zone
		}
	}
	return strings.Join(f, " ") + zone
}

// --- validation ----------------------------------------------------------

var varNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

// CleanVars checks run variables: shell-safe names, not the reserved
// DOCKPILOT_ ones, small values.
func CleanVars(in map[string]string) (map[string]string, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if len(in) > 50 {
		return nil, errors.New("no máximo 50 variáveis")
	}
	out := map[string]string{}
	total := 0
	for k, v := range in {
		k = strings.TrimSpace(k)
		if !varNameRE.MatchString(k) {
			return nil, fmt.Errorf("nome de variável inválido: %q (letras, números e _)", k)
		}
		if strings.HasPrefix(strings.ToUpper(k), "DOCKPILOT") || k == "CI" {
			return nil, fmt.Errorf("%s é reservada", k)
		}
		if len(v) > 4096 || strings.ContainsRune(v, 0) {
			return nil, fmt.Errorf("valor de %s longo demais", k)
		}
		total += len(k) + len(v)
		out[k] = v
	}
	if total > 64<<10 {
		return nil, errors.New("variáveis passam de 64 KB")
	}
	return out, nil
}

// ParseVars reads "A=1, B=two" or one per line into variables.
func ParseVars(s string) (map[string]string, error) {
	out := map[string]string{}
	sep := ","
	if strings.Contains(s, "\n") {
		sep = "\n"
	}
	for _, item := range strings.Split(s, sep) {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		k, v, ok := strings.Cut(item, "=")
		if !ok {
			return nil, fmt.Errorf("variável sem '=': %q", item)
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return CleanVars(out)
}

func normalizeSchedule(sc *Schedule, now time.Time) error {
	sc.Cron = strings.Join(strings.Fields(sc.Cron), " ")
	sc.Ref = strings.TrimSpace(sc.Ref)
	sc.Timezone = strings.TrimSpace(sc.Timezone)
	sc.Description = clip(strings.TrimSpace(sc.Description), 120)
	if sc.Ref != "" && !ValidRefName(sc.Ref) {
		return fmt.Errorf("agendamento: branch inválida %q", sc.Ref)
	}
	spec, err := ParseCron(sc.Cron, sc.Timezone)
	if err != nil {
		return err
	}
	if spec.Next(now).IsZero() {
		return errors.New("cron nunca dispara (data impossível)")
	}
	if gap := spec.minGap(now); gap < minScheduleGap {
		return fmt.Errorf("cron dispara a cada %s; o mínimo é %s", gap, minScheduleGap)
	}
	vars, err := CleanVars(sc.Vars)
	if err != nil {
		return err
	}
	sc.Vars = vars
	return nil
}

// applySchedules replaces a pipeline's schedules, keeping the history of
// the ones whose id is kept.
func applySchedules(p *Pipeline, in []ScheduleInput) error {
	if len(in) > maxSchedules {
		return fmt.Errorf("no máximo %d agendamentos por pipeline", maxSchedules)
	}
	now := time.Now().UTC()
	old := map[string]Schedule{}
	for _, sc := range p.Schedules {
		old[sc.ID] = sc
	}
	out := make([]Schedule, 0, len(in))
	for _, si := range in {
		sc, ok := old[si.ID]
		if !ok {
			sc = Schedule{ID: newID("sch_"), Enabled: true, CreatedAt: now}
		}
		if err := mergeSchedule(&sc, si, now); err != nil {
			return err
		}
		out = append(out, sc)
	}
	p.Schedules = out
	return nil
}

func mergeSchedule(sc *Schedule, si ScheduleInput, now time.Time) error {
	changed := sc.Cron != strings.Join(strings.Fields(si.Cron), " ") || sc.Timezone != strings.TrimSpace(si.Timezone)
	sc.Cron, sc.Ref, sc.Timezone, sc.Description, sc.Vars = si.Cron, si.Ref, si.Timezone, si.Description, si.Vars
	if si.Enabled != nil {
		if *si.Enabled && !sc.Enabled {
			changed = true
		}
		sc.Enabled = *si.Enabled
	}
	if err := normalizeSchedule(sc, now); err != nil {
		return err
	}
	if changed {
		// Count from now: a new time or a re-enabled schedule does not fire
		// for the slots it missed.
		sc.LastRunAt = time.Time{}
		sc.CreatedAt = now
	}
	return nil
}

// dueAt says when a schedule should have last fired, if it is due now.
func (sc Schedule) dueAt(now time.Time) (time.Time, bool) {
	if !sc.Enabled {
		return time.Time{}, false
	}
	spec, err := ParseCron(sc.Cron, sc.Timezone)
	if err != nil {
		return time.Time{}, false
	}
	from := sc.LastRunAt
	if from.IsZero() || from.Before(sc.CreatedAt) {
		from = sc.CreatedAt
	}
	// Long gone slots are missed either way; no need to walk them all.
	if floor := now.Add(-48 * time.Hour); from.Before(floor) {
		from = floor
	}
	var last time.Time
	for t, i := spec.Next(from), 0; !t.IsZero() && !t.After(now) && i < 20000; t, i = spec.Next(t), i+1 {
		last = t
	}
	if last.IsZero() {
		return time.Time{}, false
	}
	return last, true
}

// --- service -------------------------------------------------------------

// Schedules lists every schedule the caller can see, soonest first.
func (s *Service) Schedules(orgID string) ([]ScheduleView, error) {
	c, err := s.st.load()
	if err != nil {
		return nil, err
	}
	status := map[string]string{}
	for _, r := range s.st.allRuns() {
		status[r.ID] = r.Status
	}
	now := time.Now()
	out := []ScheduleView{}
	for _, p := range c.Pipelines {
		if !sameOrg(orgID, p.OrgID) {
			continue
		}
		for _, sc := range p.Schedules {
			v := ScheduleView{Schedule: sc, PipelineID: p.ID, PipelineName: p.Name, Next: []time.Time{}, LastStatus: status[sc.LastRunID]}
			if spec, err := ParseCron(sc.Cron, sc.Timezone); err == nil {
				v.Human = spec.Human()
				if sc.Enabled && p.Enabled {
					v.Next = spec.NextN(now, 3)
				}
			}
			out = append(out, v)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].Next, out[j].Next
		if len(a) == 0 || len(b) == 0 {
			return len(a) > len(b)
		}
		return a[0].Before(b[0])
	})
	return out, nil
}

// SaveSchedule creates (empty id) or edits one schedule of a pipeline.
func (s *Service) SaveSchedule(orgID, pipelineID string, in ScheduleInput) (Schedule, error) {
	var out Schedule
	err := s.st.update(func(c *config) error {
		for i := range c.Pipelines {
			p := &c.Pipelines[i]
			if p.ID != pipelineID || !sameOrg(orgID, p.OrgID) {
				continue
			}
			now := time.Now().UTC()
			for j := range p.Schedules {
				if p.Schedules[j].ID == in.ID && in.ID != "" {
					sc := p.Schedules[j]
					if err := mergeSchedule(&sc, in, now); err != nil {
						return err
					}
					p.Schedules[j] = sc
					out = sc
					return nil
				}
			}
			if in.ID != "" {
				return fmt.Errorf("%w: agendamento %s", ErrNotFound, in.ID)
			}
			if len(p.Schedules) >= maxSchedules {
				return fmt.Errorf("no máximo %d agendamentos por pipeline", maxSchedules)
			}
			sc := Schedule{ID: newID("sch_"), Enabled: true, CreatedAt: now}
			if err := mergeSchedule(&sc, in, now); err != nil {
				return err
			}
			p.Schedules = append(p.Schedules, sc)
			out = sc
			return nil
		}
		return ErrNotFound
	})
	return out, err
}

// DeleteSchedule removes one schedule.
func (s *Service) DeleteSchedule(orgID, pipelineID, id string) error {
	return s.st.update(func(c *config) error {
		for i := range c.Pipelines {
			p := &c.Pipelines[i]
			if p.ID != pipelineID || !sameOrg(orgID, p.OrgID) {
				continue
			}
			for j := range p.Schedules {
				if p.Schedules[j].ID == id {
					p.Schedules = append(p.Schedules[:j], p.Schedules[j+1:]...)
					return nil
				}
			}
		}
		return ErrNotFound
	})
}

type scheduledFire struct {
	pipelineID, scheduleID string
	t                      Trigger
}

// fireSchedules queues the schedules that are due. The time is claimed
// under the store lock, so two processes never fire the same slot.
func (s *Service) fireSchedules(now time.Time) {
	c, err := s.st.load()
	if err != nil {
		return
	}
	busy := map[string]bool{}
	for _, r := range s.st.allRuns() {
		if r.Active() && r.Trigger == "schedule" {
			busy[r.PipelineID+"/"+r.Actor] = true
		}
	}
	pending := false
	for _, p := range c.Pipelines {
		for _, sc := range p.Schedules {
			if _, ok := sc.dueAt(now); ok && p.Enabled {
				pending = true
			}
		}
	}
	if !pending {
		return
	}
	var fire []scheduledFire
	_ = s.st.update(func(c *config) error {
		for i := range c.Pipelines {
			p := &c.Pipelines[i]
			if !p.Enabled {
				continue
			}
			for j := range p.Schedules {
				sc := &p.Schedules[j]
				due, ok := sc.dueAt(now)
				if !ok {
					continue
				}
				sc.LastRunAt = due
				actor := "agendamento " + sc.ID
				switch {
				case now.Sub(due) > scheduleGrace:
					sc.LastError = fmt.Sprintf("horário de %s perdido (painel fora do ar); segue no próximo", due.Format("02/01 15:04"))
				case busy[p.ID+"/"+actor]:
					sc.LastError = fmt.Sprintf("%s pulado: a execução anterior deste agendamento ainda não terminou", due.Format("02/01 15:04"))
				default:
					sc.LastError = ""
					fire = append(fire, scheduledFire{p.ID, sc.ID, Trigger{
						PipelineID: p.ID, Ref: sc.Ref, RefType: "branch", Trigger: "schedule", Actor: actor, Vars: sc.Vars,
					}})
				}
			}
		}
		return nil
	})
	for _, f := range fire {
		run, _, err := s.Enqueue("", f.t)
		_ = s.st.update(func(c *config) error {
			for i := range c.Pipelines {
				if c.Pipelines[i].ID != f.pipelineID {
					continue
				}
				for j := range c.Pipelines[i].Schedules {
					sc := &c.Pipelines[i].Schedules[j]
					if sc.ID != f.scheduleID {
						continue
					}
					if err != nil {
						sc.LastError = clip(err.Error(), 200)
					} else {
						sc.LastRunID = run.ID
					}
				}
			}
			return nil
		})
	}
}
