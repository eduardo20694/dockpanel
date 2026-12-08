package cicd

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // job time zones work in images without /usr/share/zoneinfo
)

// Schedule is a cron expression: minute, hour, day of month, month and day
// of week, as in crontab(5), plus the @hourly, @daily, @weekly, @monthly and
// @yearly shortcuts.
type Schedule struct {
	minute, hour, dom, month, dow uint64
	// When day of month and day of week are both restricted (neither starts
	// with *), a day matches either one, as in Vixie cron.
	domStar, dowStar bool
}

type cronField struct {
	name     string
	min, max int
	names    map[string]int
}

var (
	monthNames = map[string]int{"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
		"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12}
	dayNames   = map[string]int{"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6}
	cronFields = [5]cronField{
		{"minuto", 0, 59, nil},
		{"hora", 0, 23, nil},
		{"dia do mês", 1, 31, nil},
		{"mês", 1, 12, monthNames},
		{"dia da semana", 0, 7, dayNames},
	}
	cronMacros = map[string]string{
		"@yearly": "0 0 1 1 *", "@annually": "0 0 1 1 *", "@monthly": "0 0 1 * *",
		"@weekly": "0 0 * * 0", "@daily": "0 0 * * *", "@midnight": "0 0 * * *", "@hourly": "0 * * * *",
	}
	digitsRE = regexp.MustCompile(`^[0-9]{1,2}$`)
	tzRE     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+/-]{0,63}$`)
)

const maxScheduleLen = 120

// ParseSchedule reads a cron expression.
func ParseSchedule(spec string) (*Schedule, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, errors.New("informe quando a tarefa roda (ex.: */15 * * * *, @daily)")
	}
	if len(spec) > maxScheduleLen {
		return nil, errors.New("agendamento muito longo")
	}
	if strings.HasPrefix(spec, "@") {
		m, ok := cronMacros[strings.ToLower(spec)]
		if !ok {
			return nil, fmt.Errorf("atalho %s não suportado: use @hourly, @daily, @weekly, @monthly ou @yearly", spec)
		}
		spec = m
	}
	parts := strings.Fields(spec)
	if len(parts) != 5 {
		return nil, errors.New("use 5 campos: minuto hora dia-do-mês mês dia-da-semana (ex.: 0 3 * * *)")
	}
	s := &Schedule{}
	dst := [5]*uint64{&s.minute, &s.hour, &s.dom, &s.month, &s.dow}
	for i, p := range parts {
		bits, err := parseCronField(p, cronFields[i])
		if err != nil {
			return nil, err
		}
		*dst[i] = bits
	}
	if s.dow&(1<<7) != 0 { // 7 is Sunday too
		s.dow = s.dow&^(1<<7) | 1
	}
	s.domStar = strings.HasPrefix(parts[2], "*")
	s.dowStar = strings.HasPrefix(parts[4], "*")
	return s, nil
}

func parseCronField(expr string, f cronField) (uint64, error) {
	var bits uint64
	for _, item := range strings.Split(expr, ",") {
		b, err := parseCronItem(item, f)
		if err != nil {
			return 0, err
		}
		bits |= b
	}
	return bits, nil
}

// parseCronItem reads *, n, a-b, */s, a-b/s or a/s (from a to the end).
func parseCronItem(item string, f cronField) (uint64, error) {
	bad := func() (uint64, error) { return 0, fmt.Errorf("%s inválido: %q", f.name, item) }
	rng, stepStr, hasStep := strings.Cut(item, "/")
	step := 1
	if hasStep {
		if !digitsRE.MatchString(stepStr) {
			return bad()
		}
		step, _ = strconv.Atoi(stepStr)
		if step < 1 || step > f.max {
			return bad()
		}
	}
	lo, hi := f.min, f.max
	if rng != "*" {
		a, b, isRange := strings.Cut(rng, "-")
		var ok bool
		if lo, ok = cronValue(a, f); !ok {
			return bad()
		}
		hi = lo
		switch {
		case isRange:
			if hi, ok = cronValue(b, f); !ok || hi < lo {
				return bad()
			}
		case hasStep:
			hi = f.max
		}
	}
	var bits uint64
	for v := lo; v <= hi; v += step {
		bits |= 1 << uint(v)
	}
	return bits, nil
}

func cronValue(s string, f cronField) (int, bool) {
	if n, ok := f.names[strings.ToLower(s)]; ok {
		return n, true
	}
	if !digitsRE.MatchString(s) {
		return 0, false
	}
	n, _ := strconv.Atoi(s)
	return n, n >= f.min && n <= f.max
}

// Matches reports whether the minute of t, read in t's location, is due.
func (s *Schedule) Matches(t time.Time) bool {
	return s.minute&(1<<uint(t.Minute())) != 0 && s.hour&(1<<uint(t.Hour())) != 0 &&
		s.month&(1<<uint(t.Month())) != 0 && s.dayMatches(t)
}

func (s *Schedule) dayMatches(t time.Time) bool {
	dom := s.dom&(1<<uint(t.Day())) != 0
	dow := s.dow&(1<<uint(t.Weekday())) != 0
	if s.domStar || s.dowStar {
		return dom && dow
	}
	return dom || dow
}

// Next is the first due minute after t, in t's location; zero when none
// comes in the next five years (the 30th of February, say).
func (s *Schedule) Next(t time.Time) time.Time {
	loc := t.Location()
	// Truncate counts absolute time: every zone in use has whole-minute offsets,
	// and unlike time.Date it never lands back in an hour a clock change repeats.
	t = t.Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(5, 0, 0)
	for t.Before(limit) {
		switch {
		case s.month&(1<<uint(t.Month())) == 0:
			t = advance(t, time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, loc))
		case !s.dayMatches(t):
			t = advance(t, time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc))
		case s.hour&(1<<uint(t.Hour())) == 0:
			t = advance(t, time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, loc))
		case s.minute&(1<<uint(t.Minute())) == 0:
			t = t.Add(time.Minute)
		default:
			return t
		}
	}
	return time.Time{}
}

// advance moves t to next, or a minute on when a clock change would keep it
// from moving forward.
func advance(t, next time.Time) time.Time {
	if next.After(t) {
		return next
	}
	return t.Add(time.Minute)
}

var zones sync.Map // name → *time.Location

// jobLocation is the time zone a job's schedule is read in; UTC when empty
// or unknown.
func jobLocation(tz string) *time.Location {
	if tz == "" {
		return time.UTC
	}
	if l, ok := zones.Load(tz); ok {
		return l.(*time.Location)
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.UTC
	}
	zones.Store(tz, loc)
	return loc
}

// validTZ accepts IANA zone names (America/Sao_Paulo, UTC), not "Local":
// the panel's own zone would change with the machine it runs on.
func validTZ(tz string) bool {
	if !tzRE.MatchString(tz) || tz == "Local" || strings.Contains(tz, "..") {
		return false
	}
	_, err := time.LoadLocation(tz)
	return err == nil
}
