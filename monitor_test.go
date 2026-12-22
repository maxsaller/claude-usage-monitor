package main

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseCredentials(t *testing.T) {
	const live, dead = "1768480200001", "1768476600000" // just after and exactly at now
	at := time.UnixMilli(1768476600000)
	tests := []struct {
		name, data, token string
		err               error
	}{
		{"valid", `{"claudeAiOauth":{"accessToken":"t","expiresAt":` + live + `}}`, "t", nil},
		{"no expiry", `{"claudeAiOauth":{"accessToken":"t"}}`, "t", nil},
		{"expired", `{"claudeAiOauth":{"accessToken":"t","expiresAt":` + dead + `}}`, "", errExpired},
		{"no token", `{"claudeAiOauth":{}}`, "", errNoCredentials},
		{"not JSON", `nope`, "", errNoCredentials},
	}
	for _, tt := range tests {
		token, err := parseCredentials([]byte(tt.data), at)
		if token != tt.token || err != tt.err {
			t.Errorf("%s: got %q, %v; want %q, %v", tt.name, token, err, tt.token, tt.err)
		}
	}
}

func TestRequestUsage(t *testing.T) {
	good, err := os.ReadFile("testdata/usage.json")
	if err != nil {
		t.Fatal(err)
	}
	status, retryAfter, body := http.StatusOK, "", good
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer secret" || r.Header.Get("anthropic-beta") != oauthBeta {
			t.Errorf("wrong request: %s %v", r.Method, r.Header)
		}
		if retryAfter != "" {
			w.Header().Set("Retry-After", retryAfter)
		}
		w.Header().Set("Location", "/elsewhere")
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	get := func() ([]Limit, error) { return requestUsage(context.Background(), server.URL, "secret") }

	if limits, err := get(); err != nil || len(limits) != 3 {
		t.Errorf("200: got %v, %v", limits, err)
	}

	status = http.StatusUnauthorized
	if _, err := get(); err != errExpired {
		t.Errorf("401: got %v", err)
	}

	status, retryAfter = http.StatusTooManyRequests, "600"
	var answer *httpError
	if _, err := get(); !errors.As(err, &answer) || answer.retryAfter != 10*time.Minute {
		t.Errorf("429: got %v", err)
	}

	requests, status = 0, http.StatusFound
	if _, err := get(); !errors.As(err, &answer) || answer.status != http.StatusFound || requests != 1 {
		t.Errorf("302: got %v after %d requests; redirects must not be followed", err, requests)
	}

	status, body = http.StatusOK, []byte("<html>")
	if _, err := get(); err != errBadResponse {
		t.Errorf("bad body: got %v", err)
	}

	server.Close()
	if _, err := get(); err != errOffline {
		t.Errorf("server gone: got %v", err)
	}
}

func TestRejectedTokenIsNotSentAgain(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Header.Get("Authorization") == "Bearer old" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"limits":[{"kind":"session","percent":1}]}`))
	}))
	defer server.Close()
	token := "old"
	client := &usageClient{url: server.URL, readToken: func(context.Context) (string, error) { return token, nil }}

	for range 3 {
		if _, err := client.fetch(context.Background()); err != errExpired {
			t.Errorf("old token: got %v", err)
		}
	}
	if requests != 1 {
		t.Errorf("the rejected token was sent %d times", requests)
	}
	token = "new"
	if limits, err := client.fetch(context.Background()); err != nil || len(limits) != 1 {
		t.Errorf("new token: got %v, %v", limits, err)
	}
}

func TestRetryDelay(t *testing.T) {
	limited := func(retryAfter time.Duration) error { return &httpError{status: 429, retryAfter: retryAfter} }
	tests := []struct {
		name     string
		err      error
		failures int
		want     time.Duration
	}{
		{"offline", errOffline, 9, localRetry},
		{"expired", errExpired, 9, localRetry},
		{"bad response", errBadResponse, 1, pollInterval},
		{"429 once", limited(0), 1, 2 * pollInterval},
		{"429 twice", limited(0), 2, 4 * pollInterval},
		{"429 many times", limited(0), 50, maxBackoff},
		{"short Retry-After", limited(time.Second), 1, 2 * pollInterval},
		{"long Retry-After", limited(2 * time.Hour), 1, 2 * time.Hour},
	}
	for _, tt := range tests {
		if got := retryDelay(tt.err, tt.failures); got != tt.want {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestMonitorKeepsLastGoodData(t *testing.T) {
	m := newMonitor(nil, nil)
	good := []Limit{{Key: "session", Label: "5-hour", Used: 42, Window: sessionWindow, ResetsAt: now.Add(time.Hour)}}
	if wait := m.record(good, nil, now); wait != pollInterval {
		t.Errorf("wait after success = %v", wait)
	}
	m.record(nil, errOffline, now.Add(7*time.Minute))

	limits, updated, err := m.Snapshot()
	view := buildView(limits, updated, err, now.Add(7*time.Minute), clock24)
	if len(view.Rows) != 1 || view.Status != "Updated 7m ago" || view.Error != errOffline.Error() {
		t.Errorf("got %+v", view)
	}
	if row := view.Rows[0]; row.Used != 42 || row.Reset != "resets in 53m" || row.Time < 82 || row.Time > 83 {
		t.Errorf("got %+v", row)
	}
}

func TestRefresh(t *testing.T) {
	asked := func(m *Monitor) bool {
		m.Refresh()
		select {
		case <-m.wake:
			return true
		default:
			return false
		}
	}
	m := newMonitor(nil, nil)
	m.record(nil, nil, time.Now())
	if asked(m) {
		t.Error("refreshed again right after a read")
	}
	m.record(nil, nil, time.Now().Add(-time.Minute))
	if !asked(m) {
		t.Error("did not refresh a minute after a read")
	}
	m.record(nil, &httpError{status: 429}, time.Now().Add(-time.Minute))
	if asked(m) {
		t.Error("refreshed while the server asked us to wait")
	}
	m.record(nil, errExpired, time.Now().Add(-time.Minute))
	m.blockedUntil = time.Time{}
	if !asked(m) {
		t.Error("did not refresh after an expired sign-in")
	}
}

func TestTrayIcon(t *testing.T) {
	// opaque counts the solid pixels, a stand-in for how full the glyph looks.
	opaque := func(remaining float64, ok bool) int {
		img, err := png.Decode(bytes.NewReader(trayIcon(remaining, ok, iconSize)))
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for i := range iconSize * iconSize {
			if _, _, _, a := img.At(i%iconSize, i/iconSize).RGBA(); a == 0xffff {
				count++
			}
		}
		return count
	}
	dashed, empty, half, full := opaque(0.5, false), opaque(0, true), opaque(0.5, true), opaque(1, true)
	if !(dashed < empty && empty < half && half < full) {
		t.Errorf("solid pixels: dashed %d, empty %d, half %d, full %d; want ascending", dashed, empty, half, full)
	}
}

// The app must never spend tokens: the usage URL is the only address in the
// source, and nothing mentions the endpoints that run a model.
func TestOnlyTheUsageEndpointIsCalled(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range append(files, "frontend/index.html") {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		source := string(data)
		for _, banned := range []string{"/v1/", "/messages", "/complete"} {
			if strings.Contains(source, banned) {
				t.Errorf("%s contains %q", name, banned)
			}
		}
		want := 0
		if name == "client.go" {
			want = 1
		}
		if got := strings.Count(source, "https://") + strings.Count(source, "http://"); got != want {
			t.Errorf("%s has %d addresses, want %d", name, got, want)
		}
	}
}
