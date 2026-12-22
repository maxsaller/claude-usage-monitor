package main

import (
	"math"
	"os"
	"testing"
	"time"
)

// now is a Thursday, and the time the fixture is read at.
var now = time.Date(2026, 1, 15, 11, 30, 0, 0, time.UTC)

func fixture(t *testing.T) []Limit {
	t.Helper()
	data, err := os.ReadFile("testdata/usage.json")
	if err != nil {
		t.Fatal(err)
	}
	limits, err := parseUsage(data)
	if err != nil {
		t.Fatal(err)
	}
	return limits
}

func TestParseUsage(t *testing.T) {
	session := time.Date(2026, 1, 15, 14, 0, 0, 0, time.UTC)
	week := time.Date(2026, 1, 19, 3, 0, 0, 0, time.UTC)
	want := []Limit{
		{Key: "session", Label: "5-hour", Used: 42, Window: 5 * time.Hour, ResetsAt: session},
		{Key: "weekly_all", Label: "Weekly", Used: 28, Window: 168 * time.Hour, ResetsAt: week},
		{Key: "weekly_scoped:Fable", Label: "Fable", Used: 61, Window: 168 * time.Hour, ResetsAt: week},
	}
	got := fixture(t)
	if len(got) != len(want) {
		t.Fatalf("got %d limits, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if !got[i].ResetsAt.Equal(want[i].ResetsAt) {
			t.Errorf("limit %d resets at %v, want %v", i, got[i].ResetsAt, want[i].ResetsAt)
		}
		got[i].ResetsAt = want[i].ResetsAt
		if got[i] != want[i] {
			t.Errorf("limit %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestParseUsageVariants(t *testing.T) {
	tests := []struct {
		name, body string
		labels     []string // nil means an error
	}{
		{"no Fable limit", `{"limits":[{"kind":"session","percent":1},{"kind":"weekly_all","percent":2}]}`, []string{"5-hour", "Weekly"}},
		{"window not started", `{"limits":[{"kind":"session","percent":0,"resets_at":null}]}`, []string{"5-hour"}},
		{"unknown kind", `{"limits":[{"kind":"monthly","percent":9},{"kind":"weekly_all","percent":2}]}`, []string{"Weekly"}},
		{"missing percent", `{"limits":[{"kind":"session"},{"kind":"weekly_all","percent":2}]}`, []string{"Weekly"}},
		{"scoped without a model", `{"limits":[{"kind":"weekly_scoped","percent":9,"scope":null},{"kind":"session","percent":2}]}`, []string{"5-hour"}},
		{"no limits", `{"limits":[]}`, nil},
		{"error body", `{"error":{"type":"rate_limit_error"}}`, nil},
		{"not JSON", `<html>`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			limits, err := parseUsage([]byte(tt.body))
			if (err != nil) != (tt.labels == nil) {
				t.Fatalf("err = %v, want labels %v", err, tt.labels)
			}
			if len(limits) != len(tt.labels) {
				t.Fatalf("got %+v, want labels %v", limits, tt.labels)
			}
			for i, label := range tt.labels {
				if limits[i].Label != label {
					t.Errorf("label %d = %q, want %q", i, limits[i].Label, label)
				}
			}
		})
	}
}

func TestTightest(t *testing.T) {
	if _, ok := tightest(nil); ok {
		t.Error("tightest(nil) reported a limit")
	}
	if l, _ := tightest(fixture(t)); l.Label != "Fable" || l.Remaining() != 39 {
		t.Errorf("got %s with %v remaining, want Fable with 39", l.Label, l.Remaining())
	}
	if l, _ := tightest([]Limit{{Key: "a", Used: 5}, {Key: "b", Used: 5}}); l.Key != "a" {
		t.Errorf("a tie went to %q, want the first", l.Key)
	}
}

func TestElapsed(t *testing.T) {
	at := func(left, window time.Duration) Limit { return Limit{Window: window, ResetsAt: now.Add(left)} }
	tests := []struct {
		name  string
		limit Limit
		want  float64
		ok    bool
	}{
		{"just started", at(5*time.Hour, sessionWindow), 0, true},
		{"halfway", at(150*time.Minute, sessionWindow), 0.5, true},
		{"six of seven days", at(24*time.Hour, weeklyWindow), 6.0 / 7, true},
		{"past the reset", at(-time.Minute, sessionWindow), 1, true},
		{"reset further away than the window", at(6*time.Hour, sessionWindow), 0, true},
		{"not started", Limit{Window: sessionWindow}, 0, false},
	}
	for _, tt := range tests {
		got, ok := elapsed(tt.limit, now)
		if ok != tt.ok || math.Abs(got-tt.want) > 1e-9 {
			t.Errorf("%s: got %v, %v; want %v, %v", tt.name, got, ok, tt.want, tt.ok)
		}
	}
}

func TestResetText(t *testing.T) {
	tests := []struct {
		left   time.Duration
		window time.Duration
		want   string
	}{
		{2*time.Hour + 14*time.Minute, sessionWindow, "resets in 2h 14m"},
		{2 * time.Hour, sessionWindow, "resets in 2h 0m"},
		{59*time.Minute + 30*time.Second, sessionWindow, "resets in 1h 0m"},
		{14 * time.Minute, sessionWindow, "resets in 14m"},
		{20 * time.Second, sessionWindow, "resets in 1m"},
		{0, sessionWindow, "reset due"},
		{-time.Hour, weeklyWindow, "reset due"},
		{87*time.Hour + 30*time.Minute, weeklyWindow, "resets Mon 3:00 AM"},
		{2 * time.Hour, weeklyWindow, "resets Thu 1:30 PM"},
	}
	for _, tt := range tests {
		l := Limit{Window: tt.window, ResetsAt: now.Add(tt.left)}
		if got := resetText(l, now, clock12); got != tt.want {
			t.Errorf("%v left of %v: got %q, want %q", tt.left, tt.window, got, tt.want)
		}
	}
	if got := resetText(Limit{Window: sessionWindow}, now, clock12); got != "not started" {
		t.Errorf("no reset time: got %q", got)
	}
}

func TestAgeText(t *testing.T) {
	for age, want := range map[time.Duration]string{
		30 * time.Second:               "just now",
		119 * time.Second:              "1m ago",
		2*time.Hour + 5*time.Minute:    "2h 5m ago",
		-10 * time.Second:              "just now",
		5*time.Minute + 59*time.Second: "5m ago",
	} {
		if got := ageText(now.Add(-age), now); got != want {
			t.Errorf("%v: got %q, want %q", age, got, want)
		}
	}
}
