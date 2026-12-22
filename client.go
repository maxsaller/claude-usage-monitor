package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strconv"
	"time"
)

const (
	// usageURL is the only address this app ever contacts. It reports usage and
	// spends no tokens.
	usageURL        = "https://api.anthropic.com/api/oauth/usage"
	oauthBeta       = "oauth-2025-04-20"
	userAgent       = "claude-usage-monitor/0.1.0"
	keychainService = "Claude Code-credentials"
	requestTimeout  = 10 * time.Second
)

var (
	errNoCredentials = errors.New("No Claude Code sign-in found. Open Claude Code and sign in.")
	errKeychain      = errors.New("Can't read the Claude Code sign-in from the keychain.")
	errExpired       = errors.New("Claude Code sign-in has expired. Open Claude Code to refresh it.")
	errOffline       = errors.New("Can't reach Anthropic. Check your connection.")
	errBadResponse   = errors.New("Anthropic sent usage data this app can't read.")
)

// httpError is an answer other than 200 from the usage endpoint.
type httpError struct {
	status     int
	retryAfter time.Duration
}

func (e *httpError) Error() string {
	if e.status == http.StatusTooManyRequests {
		return "Anthropic is limiting usage checks. Trying again later."
	}
	return fmt.Sprintf("Anthropic answered with HTTP %d.", e.status)
}

var httpClient = &http.Client{
	Timeout: requestTimeout,
	// The token goes to usageURL and nowhere else, so redirects are not followed.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// usageClient asks Anthropic for the current usage. It is not safe for
// concurrent use.
type usageClient struct {
	url       string
	readToken func(context.Context) (string, error)
	rejected  string // a token the server has refused, never sent again
}

func (c *usageClient) fetch(ctx context.Context) ([]Limit, error) {
	token, err := c.readToken(ctx)
	if err != nil {
		return nil, err
	}
	if token == c.rejected {
		return nil, errExpired
	}
	limits, err := requestUsage(ctx, c.url, token)
	if err == errExpired {
		c.rejected = token
	}
	return limits, err
}

// readKeychainToken returns Claude Code's access token. It goes through Apple's
// security tool, which Claude Code itself uses, so macOS doesn't ask for
// permission. The keychain item is never changed, and an expired token is never
// refreshed, because that could sign Claude Code out.
func readKeychainToken(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-s", keychainService, "-w").Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 44 { // errSecItemNotFound
			return "", errNoCredentials
		}
		return "", errKeychain
	}
	return parseCredentials(out, time.Now())
}

func parseCredentials(data []byte, now time.Time) (string, error) {
	var credentials struct {
		OAuth struct {
			AccessToken string `json:"accessToken"`
			ExpiresAt   int64  `json:"expiresAt"` // milliseconds
		} `json:"claudeAiOauth"`
	}
	if json.Unmarshal(data, &credentials) != nil || credentials.OAuth.AccessToken == "" {
		return "", errNoCredentials
	}
	if e := credentials.OAuth.ExpiresAt; e > 0 && !now.Before(time.UnixMilli(e)) {
		return "", errExpired
	}
	return credentials.OAuth.AccessToken, nil
}

func requestUsage(ctx context.Context, url, token string) ([]Limit, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-beta", oauthBeta)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, errOffline
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return nil, errExpired
	default:
		seconds, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return nil, &httpError{status: resp.StatusCode, retryAfter: time.Duration(max(seconds, 0)) * time.Second}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, errOffline
	}
	limits, err := parseUsage(body)
	if err != nil {
		return nil, errBadResponse
	}
	return limits, nil
}
