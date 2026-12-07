package cicd

import (
	"strings"
	"testing"
	"time"
)

func mustSchedule(t *testing.T, spec string) *Schedule {
	t.Helper()
	s, err := ParseSchedule(spec)
	if err != nil {
		t.Fatalf("%q: %v", spec, err)
	}
	return s
}

func TestParseScheduleRejects(t *testing.T) {
	for spec, want := range map[string]string{
		"":                                     "informe",
		"* * * *":                              "5 campos",
		"* * * * * *":                          "5 campos",
		"60 * * * *":                           "minuto",
		"* 24 * * *":                           "hora",
		"* * 0 * *":                            "dia do mês",
		"* * * 13 *":                           "mês",
		"* * * * 8":                            "dia da semana",
		"5-1 * * * *":                          "minuto",
		"*/0 * * * *":                          "minuto",
		"*/x * * * *":                          "minuto",
		"-5 * * * *":                           "minuto",
		"+5 * * * *":                           "minuto",
		"1,,2 * * * *":                         "minuto",
		"@reboot":                              "não suportado",
		"@every 5m":                            "não suportado",
		"* * * foo *":                          "mês",
		"0 0 * * mon-xyz":                      "dia da semana",
		strings.Repeat("1,", 70) + "1 * * * *": "longo",
	} {
		if _, err := ParseSchedule(spec); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v (queria %q)", spec, err, want)
		}
	}
}

func TestScheduleNext(t *testing.T) {
	at := func(s string) time.Time {
		t.Helper()
		v, err := time.Parse("2006-01-02 15:04", s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	// 2026-12-07 is a Monday.
	for _, c := range []struct{ spec, from, want string }{
		{"*/15 * * * *", "2026-12-07 10:07", "2026-12-07 10:15"},
		{"*/15 * * * *", "2026-12-07 10:15", "2026-12-07 10:30"},
		{"0 3 * * *", "2026-12-07 10:07", "2026-12-08 03:00"},
		{"@daily", "2026-12-07 23:59", "2026-12-08 00:00"},
		{"@hourly", "2026-12-07 10:00", "2026-12-07 11:00"},
		{"0 9 * * MON", "2026-12-07 09:00", "2026-12-14 09:00"},
		{"0 9 * * 1-5", "2026-12-11 10:00", "2026-12-14 09:00"}, // Friday → Monday
		{"0 0 * * 7", "2026-12-07 00:00", "2026-12-13 00:00"},   // 7 is Sunday
		{"30 2 1 * *", "2026-12-07 00:00", "2027-01-01 02:30"},
		{"0 0 29 2 *", "2026-12-07 00:00", "2028-02-29 00:00"},   // the next leap day
		{"5/20 * * * *", "2026-12-07 10:06", "2026-12-07 10:25"}, // 5, 25, 45
		{"0 12 1 * MON", "2026-12-07 12:30", "2026-12-14 12:00"}, // both restricted: either day
		{"0 12 15 * *", "2026-12-07 12:30", "2026-12-15 12:00"},
		{"0 0 1 jan *", "2026-12-07 00:00", "2027-01-01 00:00"},
		{"0,30 8-9 * * *", "2026-12-07 08:45", "2026-12-07 09:00"},
	} {
		got := mustSchedule(t, c.spec).Next(at(c.from))
		if want := at(c.want); !got.Equal(want) {
			t.Errorf("%s depois de %s: %s, queria %s", c.spec, c.from, got.Format("2006-01-02 15:04 Mon"), c.want)
		}
	}
	if got := mustSchedule(t, "0 0 30 2 *").Next(at("2026-12-07 00:00")); !got.IsZero() {
		t.Fatalf("30 de fevereiro não existe: %s", got)
	}
}

func TestScheduleMatchesInTheJobZone(t *testing.T) {
	loc := jobLocation("America/Sao_Paulo")
	if loc == time.UTC {
		t.Fatal("fuso não carregou")
	}
	s := mustSchedule(t, "0 3 * * *")
	// 06:00 UTC is 03:00 in São Paulo (UTC-3).
	utc := time.Date(2026, 12, 7, 6, 0, 0, 0, time.UTC)
	if !s.Matches(utc.In(loc)) || s.Matches(utc) {
		t.Fatal("o agendamento deve ser lido no fuso da tarefa")
	}
	next := NextJobRun(Job{Schedule: "0 3 * * *", TZ: "America/Sao_Paulo", Enabled: true}, utc)
	if want := time.Date(2026, 12, 8, 6, 0, 0, 0, time.UTC); !next.Equal(want) {
		t.Fatalf("próxima: %s", next)
	}
	if !NextJobRun(Job{Schedule: "0 3 * * *"}, utc).IsZero() {
		t.Fatal("tarefa desligada não tem próxima execução")
	}
	if validTZ("Local") || validTZ("../etc/passwd") || validTZ("Mars/Olympus") || !validTZ("UTC") || !validTZ("Europe/Lisbon") {
		t.Fatal("validação de fuso")
	}
}

func TestScheduleAcrossAClockChange(t *testing.T) {
	// New York, 2026-11-01: 01:00–01:59 happens twice.
	ny := jobLocation("America/New_York")
	s := mustSchedule(t, "30 1 * * *")
	first := time.Date(2026, 11, 1, 5, 30, 0, 0, time.UTC) // 01:30 EDT
	if !s.Matches(first.In(ny)) || !s.Matches(first.Add(time.Hour).In(ny)) {
		t.Fatal("01:30 acontece duas vezes nesse dia")
	}
	next := s.Next(first.In(ny))
	if !next.After(first) {
		t.Fatalf("Next voltou no tempo: %s", next)
	}
	// Spring forward (2026-03-08): 02:30 does not exist; the next run is the
	// day after, and Next never loops.
	s2 := mustSchedule(t, "30 2 * * *")
	got := s2.Next(time.Date(2026, 3, 8, 0, 0, 0, 0, ny))
	if got.IsZero() || got.Before(time.Date(2026, 3, 8, 0, 0, 0, 0, ny)) {
		t.Fatalf("depois da troca de horário: %s", got)
	}
}
