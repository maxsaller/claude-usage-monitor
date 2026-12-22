package main

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAlertsDue(t *testing.T) {
	marks := alertMarks{}
	reset := now.Add(2 * time.Hour)
	steps := []struct {
		name  string
		used  float64
		at    time.Time
		reset time.Time
		want  string // start of the alert's ID, or "" for no alert
	}{
		{"below", 79.9, now, reset, ""},
		{"crosses 80", 80, now, reset, "session-80"},
		{"still above 80", 88, now, reset, ""},
		{"dips below", 70, now, reset, ""},
		{"crosses 80 again in the same window", 81, now, reset, ""},
		{"crosses 95", 96, now, reset, "session-95"},
		{"full", 100, now, reset, ""},
		{"new window, low", 3, reset.Add(time.Minute), reset.Add(5 * time.Hour), ""},
		{"new window, straight to 97", 97, reset.Add(time.Hour), reset.Add(5 * time.Hour), "session-95"},
		{"no 80 after 95", 85, reset.Add(time.Hour), reset.Add(5 * time.Hour), ""},
		{"window without a reset time", 99, reset.Add(9 * time.Hour), time.Time{}, ""},
	}
	ids := map[string]bool{}
	for _, s := range steps {
		l := Limit{Key: "session", Label: "5-hour", Used: s.used, Window: sessionWindow, ResetsAt: s.reset}
		alerts := marks.due([]Limit{l}, s.at, clock24)
		if s.want == "" {
			if len(alerts) > 0 {
				t.Errorf("%s: got %+v, want none", s.name, alerts)
			}
			continue
		}
		if len(alerts) != 1 || !strings.HasPrefix(alerts[0].ID, s.want) {
			t.Errorf("%s: got %+v, want %q", s.name, alerts, s.want)
			continue
		}
		if ids[alerts[0].ID] {
			t.Errorf("%s: ID %q was used before, so macOS would show no banner", s.name, alerts[0].ID)
		}
		ids[alerts[0].ID] = true
	}
}

func TestAlertsAreSeparatePerLimit(t *testing.T) {
	limits := []Limit{
		{Key: "session", Label: "5-hour", Used: 82, Window: sessionWindow, ResetsAt: now.Add(63 * time.Minute)},
		{Key: "weekly_scoped:Fable", Label: "Fable", Used: 95, Window: weeklyWindow, ResetsAt: now.Add(24 * time.Hour)},
	}
	want := []Alert{
		{"session-80-1768480380", "5-hour limit: 82% used", "The limit resets in 1h 3m."},
		{"weekly_scoped:Fable-95-1768563000", "Fable limit: 95% used", "The limit resets Fri 11:30."},
	}
	if got := (alertMarks{}).due(limits, now, clock24); !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestAlertMarksSurviveARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dir", "alerts.json")
	limits := []Limit{{Key: "session", Used: 85, Window: sessionWindow, ResetsAt: now.Add(time.Hour)}}
	marks := loadAlertMarks(path) // no file yet
	if len(marks.due(limits, now, clock24)) != 1 {
		t.Fatal("no alert at 85%")
	}
	if err := marks.save(path); err != nil {
		t.Fatal(err)
	}
	if again := loadAlertMarks(path).due(limits, now, clock24); len(again) != 0 {
		t.Errorf("alert repeated after a restart: %+v", again)
	}
}
