package main

import (
	"context"
	"errors"
	"math"
	"sync"
	"time"
)

const (
	// pollInterval is how often usage is read in the background. The endpoint is
	// undocumented and its rate limit is per account, shared with Claude Code
	// itself: see "How often it asks" in the README before lowering this.
	pollInterval = 5 * time.Minute
	// localRetry applies when the last attempt never reached Anthropic.
	localRetry = time.Minute
	maxBackoff = time.Hour
	// minGap keeps repeated clicks from becoming repeated requests.
	minGap = 15 * time.Second
)

// Monitor polls usage and keeps the last good answer.
type Monitor struct {
	fetch    func(context.Context) ([]Limit, error)
	onChange func()
	wake     chan struct{}

	mu           sync.Mutex
	limits       []Limit
	updated      time.Time // when limits was read
	err          error     // result of the last attempt
	failures     int       // failed requests in a row
	lastTry      time.Time
	blockedUntil time.Time // no requests before this, not even on a click
}

func newMonitor(fetch func(context.Context) ([]Limit, error), onChange func()) *Monitor {
	return &Monitor{fetch: fetch, onChange: onChange, wake: make(chan struct{}, 1)}
}

// Run polls until ctx ends. All requests happen here, one at a time.
func (m *Monitor) Run(ctx context.Context) {
	for {
		limits, err := m.fetch(ctx)
		if ctx.Err() != nil {
			return
		}
		wait := m.record(limits, err, time.Now())
		m.onChange()

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		case <-m.wake:
			timer.Stop()
		}
	}
}

// Refresh asks for a read now, unless one just happened or the server has asked
// us to wait.
func (m *Monitor) Refresh() {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if now.Before(m.blockedUntil) || now.Sub(m.lastTry) < minGap {
		return
	}
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// record stores the result of an attempt and returns the wait before the next.
func (m *Monitor) record(limits []Limit, err error, now time.Time) time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lastTry, m.err = now, err
	if err == nil {
		m.limits, m.updated, m.failures = limits, now, 0
		m.blockedUntil = time.Time{}
		return pollInterval
	}
	m.failures++
	wait := retryDelay(err, m.failures)
	var http *httpError
	if errors.As(err, &http) {
		m.blockedUntil = now.Add(wait)
	}
	return wait
}

// retryDelay is the wait after the given number of failures in a row. Error
// answers from the server double the wait each time; Retry-After can lengthen
// it but not shorten it, because the endpoint is known to send 0.
func retryDelay(err error, failures int) time.Duration {
	var http *httpError
	if errors.As(err, &http) {
		backoff := pollInterval << min(failures, 10)
		return max(min(backoff, maxBackoff), http.retryAfter)
	}
	if errors.Is(err, errBadResponse) {
		return pollInterval
	}
	return localRetry
}

// Snapshot returns the last good limits, their time, and the current error.
func (m *Monitor) Snapshot() ([]Limit, time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.limits, m.updated, m.err
}

// Row is one bar in the popover.
type Row struct {
	Label string  `json:"label"`
	Used  int     `json:"used"` // percent
	Time  float64 `json:"time"` // percent of the window that has passed, -1 for none
	Reset string  `json:"reset"`
}

// View is everything the popover shows.
type View struct {
	Rows   []Row  `json:"rows"`
	Status string `json:"status"`
	Error  string `json:"error"`
}

func buildView(limits []Limit, updated time.Time, err error, now time.Time, clock string) View {
	view := View{Rows: []Row{}}
	for _, l := range limits {
		row := Row{Label: l.Label, Used: int(math.Round(l.Used)), Time: -1, Reset: resetText(l, now, clock)}
		if fraction, ok := elapsed(l, now); ok {
			row.Time = fraction * 100
		}
		view.Rows = append(view.Rows, row)
	}
	if !updated.IsZero() {
		view.Status = "Updated " + ageText(updated, now)
	} else if err == nil {
		view.Status = "Checking usage"
	}
	if err != nil {
		view.Error = err.Error()
	}
	return view
}
