package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"
)

const (
	sessionWindow = 5 * time.Hour
	weeklyWindow  = 7 * 24 * time.Hour
)

// Limit is one usage limit as Claude reports it.
type Limit struct {
	Key      string // stable across polls, for example "weekly_scoped:Fable"
	Label    string
	Used     float64       // percent, 0 to 100
	Window   time.Duration // length of the limit's window
	ResetsAt time.Time     // zero while the window has not started
}

func (l Limit) Remaining() float64 { return 100 - l.Used }

var errNoLimits = errors.New("no known limits in the usage response")

// parseUsage reads the "limits" array of GET /api/oauth/usage. Rows are
// classified by "kind"; a model limit takes its name from the server. Kinds
// this app does not know are skipped.
func parseUsage(body []byte) ([]Limit, error) {
	var response struct {
		Limits []struct {
			Kind     string     `json:"kind"`
			Percent  *float64   `json:"percent"`
			ResetsAt *time.Time `json:"resets_at"`
			Scope    *struct {
				Model *struct {
					DisplayName string `json:"display_name"`
				} `json:"model"`
			} `json:"scope"`
		} `json:"limits"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("usage response: %w", err)
	}

	var limits []Limit
	for _, row := range response.Limits {
		if row.Percent == nil {
			continue
		}
		limit := Limit{Key: row.Kind, Used: min(max(*row.Percent, 0), 100), Window: weeklyWindow}
		switch row.Kind {
		case "session":
			limit.Label, limit.Window = "5-hour", sessionWindow
		case "weekly_all":
			limit.Label = "Weekly"
		case "weekly_scoped":
			if row.Scope == nil || row.Scope.Model == nil || row.Scope.Model.DisplayName == "" {
				continue
			}
			limit.Label = row.Scope.Model.DisplayName
			limit.Key += ":" + limit.Label
		default:
			continue
		}
		if row.ResetsAt != nil {
			limit.ResetsAt = *row.ResetsAt
		}
		limits = append(limits, limit)
	}
	if len(limits) == 0 {
		return nil, errNoLimits
	}
	return limits, nil
}

// tightest returns the limit with the least remaining. The first one wins a tie.
func tightest(limits []Limit) (Limit, bool) {
	if len(limits) == 0 {
		return Limit{}, false
	}
	result := limits[0]
	for _, l := range limits[1:] {
		if l.Used > result.Used {
			result = l
		}
	}
	return result, true
}

// elapsed is the fraction of the limit's window that has passed, from 0 to 1.
// It reports false while the window has not started.
func elapsed(l Limit, now time.Time) (float64, bool) {
	if l.ResetsAt.IsZero() || l.Window <= 0 {
		return 0, false
	}
	left := float64(l.ResetsAt.Sub(now)) / float64(l.Window)
	return min(max(1-left, 0), 1), true
}

// resetText says when the limit resets: a countdown for the 5-hour window, a
// weekday and time for the weekly ones. clock is the time layout to use.
func resetText(l Limit, now time.Time, clock string) string {
	left := l.ResetsAt.Sub(now)
	switch {
	case l.ResetsAt.IsZero():
		return "not started"
	case left <= 0:
		return "reset due"
	case l.Window > 24*time.Hour:
		return "resets " + l.ResetsAt.In(now.Location()).Format("Mon "+clock)
	default:
		return "resets in " + durationText(left)
	}
}

// durationText formats a positive duration as "2h 14m", rounding up to a minute.
func durationText(d time.Duration) string {
	minutes := int(math.Ceil(d.Minutes()))
	if minutes < 60 {
		return fmt.Sprintf("%dm", minutes)
	}
	return fmt.Sprintf("%dh %dm", minutes/60, minutes%60)
}

// ageText formats how long ago t was.
func ageText(t, now time.Time) string {
	age := now.Sub(t)
	if age < time.Minute {
		return "just now"
	}
	return durationText(age.Truncate(time.Minute)) + " ago"
}
