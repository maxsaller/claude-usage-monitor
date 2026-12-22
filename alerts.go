package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// alertLevels are the percentages used that trigger a notification, ascending.
var alertLevels = []int{80, 95}

// Alert is a notification that is due.
type Alert struct {
	ID, Title, Body string
}

// alertMark remembers the highest level already announced in a window.
type alertMark struct {
	Level    int       `json:"level"`
	ResetsAt time.Time `json:"resets_at"`
}

// alertMarks holds the marks by Limit.Key.
type alertMarks map[string]alertMark

// due returns the alerts to send now and records them. Each level is announced
// once per window; a jump past both levels announces only the higher one.
func (marks alertMarks) due(limits []Limit, now time.Time, clock string) []Alert {
	var alerts []Alert
	for _, l := range limits {
		if l.ResetsAt.IsZero() {
			continue
		}
		mark, seen := marks[l.Key]
		if seen && !now.Before(mark.ResetsAt) {
			mark = alertMark{} // that window is over
		}
		level := 0
		for _, candidate := range alertLevels {
			if l.Used >= float64(candidate) {
				level = candidate
			}
		}
		if level <= mark.Level {
			continue
		}
		marks[l.Key] = alertMark{Level: level, ResetsAt: l.ResetsAt}
		alerts = append(alerts, Alert{
			// macOS shows no banner for an ID that is still in Notification
			// Center, so each window needs its own.
			ID:    fmt.Sprintf("%s-%d-%d", l.Key, level, l.ResetsAt.Unix()),
			Title: fmt.Sprintf("%s limit: %.0f%% used", l.Label, l.Used),
			Body:  "The limit " + resetText(l, now, clock) + ".",
		})
	}
	return alerts
}

// The marks are kept on disk so a restart doesn't repeat an alert. The file
// holds only levels and reset times.

func alertsPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "claude-usage-monitor", "alerts.json")
}

func loadAlertMarks(path string) alertMarks {
	marks := alertMarks{}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &marks)
	}
	if marks == nil {
		marks = alertMarks{}
	}
	return marks
}

func (marks alertMarks) save(path string) error {
	data, err := json.Marshal(marks)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
