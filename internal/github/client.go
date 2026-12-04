// Package github is the one place that talks to api.github.com. Everything
// goes through Client.Get, which adds the token, keeps a small cache in memory,
// and counts what it costs (roadmap, "Reading GitHub").
//
// What GitHub answers is untrusted data: this package only parses it; the web
// page shows it as text.
package github

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultBaseURL is GitHub's API. Tests point BaseURL at an httptest.Server.
	DefaultBaseURL = "https://api.github.com"

	// FreshFor is how long an answer is served from memory without asking
	// GitHub at all, so ten open browser tabs cost one request.
	FreshFor = 10 * time.Second

	// DefaultMaxBody caps what is read from one answer, so a surprising reply
	// cannot fill the server's memory. Run lists are far smaller.
	DefaultMaxBody = 4 << 20
)

// Error is a failed call, in words a person can act on. Status is GitHub's
// HTTP status, or 0 when there was no answer (no token, no network).
type Error struct {
	Status  int
	Message string
	// Detail is the "message" GitHub put in a failed answer to a POST, cut and
	// cleaned. It is untrusted text: the callers that use it show it as text.
	Detail string
	// RateLimited is set when the failure is the rate limit, so a caller that
	// words 403 in its own way can leave this one alone.
	RateLimited bool
}

func (e *Error) Error() string { return e.Message }

// Stats is what one account's calls have cost so far. It lives in memory and
// starts again at zero when the tool restarts.
type Stats struct {
	Requests      int   `json:"requests"`       // calls that reached GitHub
	NotModified   int   `json:"not_modified"`   // of those, answered 304 (free)
	FromMemory    int   `json:"from_memory"`    // answers served without a call
	RateKnown     bool  `json:"rate_known"`     // false until GitHub has said
	RateLimit     int   `json:"rate_limit"`     // calls per hour for the token
	RateRemaining int   `json:"rate_remaining"` // calls left in this hour
	RateReset     int64 `json:"rate_reset"`     // unix time the hour ends
}

// cached is one stored answer. The key is the account plus the address:
// different tokens may be allowed to see different things.
type cached struct {
	etag    string
	body    []byte
	fetched time.Time
}

type Client struct {
	BaseURL    string
	HTTP       *http.Client
	SecretsDir string // where github-<login>.token files live
	MaxBody    int64
	Now        func() time.Time // tests replace it to move time

	mu     sync.Mutex
	cache  map[string]*cached
	stats  map[string]*Stats
	expiry map[string]string // raw GitHub-Authentication-Token-Expiration, by account
	// summaries holds the security summary read for each repository and tool
	// (summary.go). One entry each, replaced when a newer artifact arrives.
	summaries map[string]*summaryEntry
	// failures holds the jobs and first error of finished, failed runs
	// (failures.go), by repository, run and attempt.
	failures map[string]Failure
}

func NewClient(secretsDir string) *Client {
	return &Client{
		BaseURL:    DefaultBaseURL,
		HTTP:       &http.Client{Timeout: 15 * time.Second},
		SecretsDir: secretsDir,
		MaxBody:    DefaultMaxBody,
		Now:        time.Now,
		cache:      map[string]*cached{},
		stats:      map[string]*Stats{},
		expiry:     map[string]string{},
		summaries:  map[string]*summaryEntry{},
		failures:   map[string]Failure{},
	}
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// statsFor returns the account's counters, making them if needed. The caller
// holds c.mu.
func (c *Client) statsFor(account string) *Stats {
	s := c.stats[account]
	if s == nil {
		s = &Stats{}
		c.stats[account] = s
	}
	return s
}

// Get reads path (such as "/repos/owner/repo", with its query) as the account,
// and returns the JSON body.
//
//   - An answer younger than FreshFor is returned from memory.
//   - Otherwise the call carries the stored ETag as If-None-Match; GitHub's
//     304 means "unchanged" and costs nothing against the rate limit, so the
//     stored body is returned.
//
// Failures are *Error with a sentence in plain words.
func (c *Client) Get(account, path string) ([]byte, error) {
	return c.GetFresh(account, path, FreshFor)
}

// GetFresh is Get with its own freshness: an answer younger than maxAge comes
// from memory. Following a run that has just started needs a few seconds, not
// FreshFor (10 s); everything else keeps calling Get.
func (c *Client) GetFresh(account, path string, maxAge time.Duration) ([]byte, error) {
	account = strings.ToLower(account)
	key := account + " " + path

	c.mu.Lock()
	entry := c.cache[key]
	if entry != nil && c.now().Sub(entry.fetched) < maxAge {
		c.statsFor(account).FromMemory++
		body := entry.body
		c.mu.Unlock()
		return body, nil
	}
	etag := ""
	if entry != nil {
		etag = entry.etag
	}
	c.mu.Unlock()

	token, err := c.loadToken(account)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequest(http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return nil, fmt.Errorf("build the request: %w", err)
	}
	setHeaders(req, token)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		// The text of err is left out on purpose: it is about sockets, and a
		// person cannot act on it.
		return nil, &Error{Message: "GitHub could not be reached (a network error or a timeout)."}
	}
	defer resp.Body.Close()

	c.noteHeaders(account, resp)

	switch {
	case resp.StatusCode == http.StatusNotModified && etag != "":
		c.mu.Lock()
		c.statsFor(account).NotModified++
		// Still the same: it is fresh again for another FreshFor.
		if cur := c.cache[key]; cur != nil {
			cur.fetched = c.now()
			body := cur.body
			c.mu.Unlock()
			return body, nil
		}
		c.mu.Unlock()
		// The cache was cleared while the call was out (the token changed).
		return nil, &Error{Status: resp.StatusCode, Message: "GitHub answered \"not modified\" for something that is no longer remembered. Try again."}

	case resp.StatusCode == http.StatusOK:
		limit := c.MaxBody
		if limit <= 0 {
			limit = DefaultMaxBody
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil {
			return nil, &Error{Message: "GitHub's answer was cut off."}
		}
		if int64(len(body)) > limit {
			return nil, &Error{Status: resp.StatusCode, Message: "GitHub's answer is larger than this tool accepts."}
		}
		c.mu.Lock()
		c.cache[key] = &cached{etag: resp.Header.Get("ETag"), body: body, fetched: c.now()}
		c.mu.Unlock()
		return body, nil
	}

	return nil, c.failure(resp, path)
}

// setHeaders is what every call to GitHub carries, GET or POST.
func setHeaders(req *http.Request, token string) {
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "factory-node")
}

// Post sends payload as JSON to path (such as ".../dispatches") and expects the
// status want (204 for a dispatch). There is no cache: a POST changes things on
// GitHub, so every call goes out. The token, the headers, the body cap and the
// sentences for failures are the ones of Get.
func (c *Client) Post(account, path string, payload any, want int) error {
	account = strings.ToLower(account)
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode the request: %w", err)
	}
	token, err := c.loadToken(account)
	if err != nil {
		return err
	}

	req, err := http.NewRequest(http.MethodPost, c.BaseURL+path, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("build the request: %w", err)
	}
	setHeaders(req, token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return &Error{Message: "GitHub could not be reached (a network error or a timeout)."}
	}
	defer resp.Body.Close()

	c.noteHeaders(account, resp)
	if resp.StatusCode == want {
		return nil
	}

	failure := c.failure(resp, path)
	// GitHub's own words, for the callers that can use them (422 says which input
	// it did not like). Read within the same cap as Get.
	limit := c.MaxBody
	if limit <= 0 {
		limit = DefaultMaxBody
	}
	if body, err := io.ReadAll(io.LimitReader(resp.Body, limit)); err == nil {
		var answer struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(body, &answer) == nil {
			failure.Detail = cleanDetail(answer.Message)
		}
	}
	return failure
}

// cleanDetail keeps the printable start of a text from GitHub.
func cleanDetail(text string) string { return cleanText(text, 200) }

// cleanText is cleanDetail with its own limit (an error line of a job keeps 300).
func cleanText(text string, limit int) string {
	var b strings.Builder
	n := 0
	for _, r := range text {
		if n == limit {
			b.WriteString("…")
			break
		}
		if r < 0x20 || r == 0x7f {
			r = ' '
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

// failure turns a bad status into a sentence.
func (c *Client) failure(resp *http.Response, path string) *Error {
	status := resp.StatusCode
	// GitHub says "rate limited" with 429, or 403 and no calls remaining.
	if status == http.StatusTooManyRequests || (status == http.StatusForbidden && resp.Header.Get("X-RateLimit-Remaining") == "0") {
		msg := "GitHub's rate limit for this token is used up."
		if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			msg += " It starts again at " + time.Unix(reset, 0).UTC().Format("15:04:05") + " UTC."
		}
		return &Error{Status: status, Message: msg, RateLimited: true}
	}
	switch status {
	case http.StatusUnauthorized:
		return &Error{Status: status, Message: "The token is not valid or has expired."}
	case http.StatusForbidden, http.StatusNotFound:
		what := repoOf(path)
		if what == "" {
			what = "that"
		}
		return &Error{Status: status, Message: "The token cannot reach " + what + " (is the repository selected in the token?)."}
	}
	return &Error{Status: status, Message: fmt.Sprintf("GitHub answered with an error (HTTP %d).", status)}
}

// repoOf finds "owner/repo" in "/repos/owner/repo/...", for the sentences above.
func repoOf(path string) string {
	rest, ok := strings.CutPrefix(path, "/repos/")
	if !ok {
		return ""
	}
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 2 {
		return ""
	}
	owner, err1 := url.PathUnescape(parts[0])
	repo, err2 := url.PathUnescape(parts[1])
	if err1 != nil || err2 != nil {
		return ""
	}
	// A "?" can follow the repo when the path stops there.
	repo, _, _ = strings.Cut(repo, "?")
	return owner + "/" + repo
}

// noteHeaders keeps what GitHub says about the token on every answer: the
// calls left, and when the token expires (only tokens that expire carry the
// header).
func (c *Client) noteHeaders(account string, resp *http.Response) {
	c.mu.Lock()
	defer c.mu.Unlock()

	s := c.statsFor(account)
	s.Requests++
	remaining, err1 := strconv.Atoi(resp.Header.Get("X-RateLimit-Remaining"))
	limit, err2 := strconv.Atoi(resp.Header.Get("X-RateLimit-Limit"))
	if err1 == nil && err2 == nil {
		s.RateKnown, s.RateRemaining, s.RateLimit = true, remaining, limit
		if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			s.RateReset = reset
		}
	}
	if raw := strings.TrimSpace(resp.Header.Get("GitHub-Authentication-Token-Expiration")); raw != "" {
		c.expiry[account] = raw
	}
}

// StatsOf returns a copy of the account's counters.
func (c *Client) StatsOf(account string) Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return *c.statsFor(strings.ToLower(account))
}

// LowRate reports whether any account has less than a tenth of its calls left:
// the browser then slows its refresh down (roadmap: to 60 s).
func (c *Client) LowRate() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.stats {
		if s.RateKnown && s.RateLimit > 0 && s.RateRemaining*10 < s.RateLimit {
			return true
		}
	}
	return false
}

// ExpiryOf is the last GitHub-Authentication-Token-Expiration text seen for
// the account, as GitHub wrote it, or "" (none seen: the token does not expire,
// or nothing has been asked yet).
func (c *Client) ExpiryOf(account string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.expiry[strings.ToLower(account)]
}

// ClearAccount forgets the account's cached answers and its expiry. It is for
// a token that was replaced or removed: what the old one could see says
// nothing about the new one. The counters stay.
func (c *Client) ClearAccount(account string) {
	account = strings.ToLower(account)
	c.mu.Lock()
	defer c.mu.Unlock()
	for key := range c.cache {
		if strings.HasPrefix(key, account+" ") {
			delete(c.cache, key)
		}
	}
	delete(c.expiry, account)
}

// ParseExpiry reads GitHub's expiry text, which looks like
// "2026-12-20 08:00:00 UTC". It is lenient, because the format is not a
// promise: ok is false when nothing matched, and the caller then shows the raw
// text.
func ParseExpiry(raw string) (t time.Time, ok bool) {
	raw = strings.TrimSpace(raw)
	for _, layout := range []string{
		"2006-01-02 15:04:05 MST",
		"2006-01-02 15:04:05 -0700",
		"2006-01-02 15:04:05",
		time.RFC3339,
		time.RFC1123,
		"2006-01-02",
	} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}
