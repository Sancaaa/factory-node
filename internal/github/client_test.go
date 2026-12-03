package github

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const fakeToken = "github_pat_FAKE0123456789abcdef"

// fakeGitHub plays api.github.com. The handler decides the answer; the test
// reads what was received.
type fakeGitHub struct {
	srv      *httptest.Server
	requests []*http.Request
}

func newFake(t *testing.T, handler http.HandlerFunc) *fakeGitHub {
	t.Helper()
	f := &fakeGitHub{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests = append(f.requests, r)
		handler(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// newTestClient makes a client that talks to the fake, with a clock the test
// moves, and a token for account "octo".
func newTestClient(t *testing.T, f *fakeGitHub) (*Client, *time.Time) {
	t.Helper()
	c := NewClient(filepath.Join(t.TempDir(), "secrets"))
	c.BaseURL = f.srv.URL
	now := time.Unix(1_700_000_000, 0)
	c.Now = func() time.Time { return now }
	if err := c.SaveToken("octo", fakeToken); err != nil {
		t.Fatal(err)
	}
	return c, &now
}

func TestGetSendsTheHeadersGitHubNeeds(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{}`)) })
	c, _ := newTestClient(t, f)

	if _, err := c.Get("octo", "/repos/octo/shop"); err != nil {
		t.Fatal(err)
	}
	r := f.requests[0]
	for header, want := range map[string]string{
		"Authorization":        "Bearer " + fakeToken,
		"Accept":               "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28",
		"User-Agent":           "factory-node",
	} {
		if got := r.Header.Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	if r.URL.Path != "/repos/octo/shop" {
		t.Errorf("path = %q", r.URL.Path)
	}
	if got := r.Header.Get("If-None-Match"); got != "" {
		t.Errorf("the first call sent If-None-Match %q", got)
	}
}

func TestAnswerYoungerThanTenSecondsComesFromMemory(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		w.Write([]byte(`{"n":1}`))
	})
	c, now := newTestClient(t, f)

	for i := 0; i < 3; i++ {
		body, err := c.Get("octo", "/repos/octo/shop")
		if err != nil || string(body) != `{"n":1}` {
			t.Fatalf("call %d: %s, %v", i, body, err)
		}
	}
	if len(f.requests) != 1 {
		t.Errorf("%d calls reached GitHub, want 1", len(f.requests))
	}
	if s := c.StatsOf("octo"); s.Requests != 1 || s.FromMemory != 2 {
		t.Errorf("stats %+v, want 1 request and 2 from memory", s)
	}

	*now = now.Add(FreshFor - time.Second)
	c.Get("octo", "/repos/octo/shop")
	if len(f.requests) != 1 {
		t.Error("a 9 s old answer was asked for again")
	}
	*now = now.Add(2 * time.Second) // 11 s after the first answer
	c.Get("octo", "/repos/octo/shop")
	if len(f.requests) != 2 {
		t.Errorf("an 11 s old answer was not asked for again (%d calls)", len(f.requests))
	}
}

func TestETagGives304ServedFromTheStoredBody(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.Write([]byte(`{"n":1}`))
	})
	c, now := newTestClient(t, f)

	c.Get("octo", "/repos/octo/shop")
	*now = now.Add(30 * time.Second)
	body, err := c.Get("octo", "/repos/octo/shop")
	if err != nil || string(body) != `{"n":1}` {
		t.Fatalf("after the 304: %s, %v", body, err)
	}
	if got := f.requests[1].Header.Get("If-None-Match"); got != `"v1"` {
		t.Errorf("If-None-Match = %q, want the stored ETag", got)
	}
	if s := c.StatsOf("octo"); s.Requests != 2 || s.NotModified != 1 {
		t.Errorf("stats %+v, want 2 requests, 1 not modified", s)
	}

	// The 304 made the answer fresh again: no call within 10 s.
	c.Get("octo", "/repos/octo/shop")
	if len(f.requests) != 2 {
		t.Errorf("a call was made right after a 304 (%d calls)", len(f.requests))
	}
}

func TestCacheIsPerAccountAndClearedWhenTheTokenChanges(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		// Each token sees a different body.
		w.Header().Set("ETag", `"e"`)
		w.Write([]byte(`{"saw":"` + strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ") + `"}`))
	})
	c, _ := newTestClient(t, f)
	if err := c.SaveToken("other", "github_pat_OTHER0123456789"); err != nil {
		t.Fatal(err)
	}

	a, _ := c.Get("octo", "/repos/x/y")
	b, _ := c.Get("other", "/repos/x/y")
	if string(a) == string(b) || len(f.requests) != 2 {
		t.Fatalf("two accounts shared an answer: %s / %s (%d calls)", a, b, len(f.requests))
	}
	// Names are not case sensitive, as on GitHub.
	c.Get("OCTO", "/repos/x/y")
	if len(f.requests) != 2 {
		t.Error("the same account in capitals was asked for again")
	}

	// Replacing octo's token forgets octo's answers, and only octo's.
	if err := c.SaveToken("octo", "github_pat_NEW0123456789"); err != nil {
		t.Fatal(err)
	}
	c.Get("other", "/repos/x/y")
	if len(f.requests) != 2 {
		t.Error("another account's cache was cleared")
	}
	got, _ := c.Get("octo", "/repos/x/y")
	if len(f.requests) != 3 || !strings.Contains(string(got), "NEW0123456789") {
		t.Errorf("after the token changed: %s (%d calls)", got, len(f.requests))
	}
	if h := f.requests[2].Header.Get("If-None-Match"); h != "" {
		t.Errorf("the new token sent the old token's ETag %q", h)
	}

	if err := c.RemoveToken("octo"); err != nil {
		t.Fatal(err)
	}
	_, err := c.Get("octo", "/repos/x/y")
	var apiErr *Error
	if !errors.As(err, &apiErr) || !strings.Contains(apiErr.Message, "No token") {
		t.Errorf("after the token was removed: %v", err)
	}
}

func TestErrorsAreSaidInPlainWords(t *testing.T) {
	status := http.StatusOK
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if status == http.StatusForbidden && r.URL.Query().Get("limit") == "1" {
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", "1700003600")
		}
		w.WriteHeader(status)
		w.Write([]byte(`{"message":"` + fakeToken + `"}`)) // GitHub's text must not be repeated
	})
	c, now := newTestClient(t, f)

	cases := []struct {
		status int
		path   string
		want   string
	}{
		{401, "/repos/octo/shop", "not valid or has expired"},
		{403, "/repos/octo/shop", "cannot reach octo/shop"},
		{404, "/repos/octo/shop/actions/runs?per_page=1", "cannot reach octo/shop"},
		{403, "/repos/octo/shop?limit=1", "rate limit"},
		{429, "/repos/octo/shop", "rate limit"},
		{500, "/repos/octo/shop", "HTTP 500"},
	}
	for _, tc := range cases {
		status = tc.status
		*now = now.Add(time.Minute)
		_, err := c.Get("octo", tc.path)
		var apiErr *Error
		if !errors.As(err, &apiErr) || apiErr.Status != tc.status || !strings.Contains(apiErr.Message, tc.want) {
			t.Errorf("status %d: %v, want a sentence with %q", tc.status, err, tc.want)
			continue
		}
		if strings.Contains(err.Error(), fakeToken) {
			t.Errorf("status %d: the error repeats GitHub's text: %v", tc.status, err)
		}
	}

	// A failure is not remembered: when GitHub is well again, so are we.
	status = http.StatusOK
	if _, err := c.Get("octo", "/repos/octo/shop"); err != nil {
		t.Errorf("after the failures: %v", err)
	}

	// Nobody answering.
	f.srv.Close()
	*now = now.Add(time.Minute)
	_, err := c.Get("octo", "/repos/octo/other")
	var apiErr *Error
	if !errors.As(err, &apiErr) || !strings.Contains(apiErr.Message, "could not be reached") {
		t.Errorf("network error: %v", err)
	}
}

func TestAnAnswerOverTheCapIsRefused(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(strings.Repeat("x", 100)))
	})
	c, _ := newTestClient(t, f)
	c.MaxBody = 99

	_, err := c.Get("octo", "/repos/octo/big")
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("a 100-byte answer with a 99-byte cap: %v", err)
	}
	c.MaxBody = 100
	if _, err := c.Get("octo", "/repos/octo/big"); err != nil {
		t.Errorf("an answer exactly at the cap: %v", err)
	}
}

func TestTheExpiryAndTheRateLimitAreRemembered(t *testing.T) {
	expires := "2026-12-20 08:00:00 UTC"
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if expires != "" {
			w.Header().Set("GitHub-Authentication-Token-Expiration", expires)
		}
		w.Header().Set("X-RateLimit-Limit", "5000")
		w.Header().Set("X-RateLimit-Remaining", "4000")
		w.Header().Set("X-RateLimit-Reset", "1700003600")
		w.Write([]byte(`{}`))
	})
	c, now := newTestClient(t, f)

	if c.ExpiryOf("octo") != "" {
		t.Error("an expiry before any call")
	}
	c.Get("octo", "/repos/octo/shop")
	if got := c.ExpiryOf("octo"); got != expires {
		t.Errorf("expiry = %q", got)
	}
	s := c.StatsOf("octo")
	if !s.RateKnown || s.RateLimit != 5000 || s.RateRemaining != 4000 || s.RateReset != 1700003600 {
		t.Errorf("rate limit %+v", s)
	}
	if c.LowRate() {
		t.Error("80 % left counted as low")
	}

	// Replacing the token forgets the expiry (a token that does not expire
	// sends no header, so nothing would ever clear it otherwise).
	expires = ""
	if err := c.SaveToken("octo", "github_pat_NEW0123456789"); err != nil {
		t.Fatal(err)
	}
	if c.ExpiryOf("octo") != "" {
		t.Error("the expiry survived a token change")
	}
	*now = now.Add(time.Minute)
	c.Get("octo", "/repos/octo/shop")
	if c.ExpiryOf("octo") != "" {
		t.Errorf("a token without the header has an expiry: %q", c.ExpiryOf("octo"))
	}
}

func TestLowRateBelowTenPercent(t *testing.T) {
	remaining := "499"
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Limit", "5000")
		w.Header().Set("X-RateLimit-Remaining", remaining)
		w.Write([]byte(`{}`))
	})
	c, now := newTestClient(t, f)

	c.Get("octo", "/repos/octo/a")
	if !c.LowRate() {
		t.Error("499 of 5000 is below 10 % but LowRate is false")
	}
	remaining = "500"
	*now = now.Add(time.Minute)
	c.Get("octo", "/repos/octo/b")
	if c.LowRate() {
		t.Error("500 of 5000 is exactly 10 %, not below it")
	}
}

func TestParseExpiryIsLenient(t *testing.T) {
	for _, raw := range []string{"2026-12-20 08:00:00 UTC", "2026-12-20 08:00:00 +0000", "2026-12-20T08:00:00Z", "2026-12-20 08:00:00", " 2026-12-20 "} {
		got, ok := ParseExpiry(raw)
		if !ok || got.Year() != 2026 || got.Month() != 12 || got.Day() != 20 {
			t.Errorf("ParseExpiry(%q) = %v, %v", raw, got, ok)
		}
	}
	if _, ok := ParseExpiry("sometime next week"); ok {
		t.Error("nonsense was parsed")
	}
}

func TestTokenFileIsPrivateAndTheNameIsChecked(t *testing.T) {
	c := NewClient(filepath.Join(t.TempDir(), "secrets"))
	if err := c.SaveToken("Octo", fakeToken); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(c.SecretsDir, "github-octo.token")
	data, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(data)) != fakeToken {
		t.Fatalf("token file: %q, %v", data, err)
	}
	if runtime.GOOS != "windows" {
		if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
			t.Errorf("token file mode %o, want 600", info.Mode().Perm())
		}
		if info, _ := os.Stat(c.SecretsDir); info.Mode().Perm() != 0o700 {
			t.Errorf("secrets folder mode %o, want 700", info.Mode().Perm())
		}
	}
	// No temporary file is left behind.
	entries, _ := os.ReadDir(c.SecretsDir)
	if len(entries) != 1 {
		t.Errorf("%d files in the secrets folder, want 1", len(entries))
	}

	// Replacing works, and a token with a space or newline inside is refused.
	if err := c.SaveToken("octo", "github_pat_SECOND0123456789\n"); err != nil {
		t.Errorf("a token with a trailing newline (a paste): %v", err)
	}
	for _, bad := range []string{"", "two words", "a\nb", strings.Repeat("x", 501)} {
		if err := c.SaveToken("octo", bad); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("SaveToken(%q) = %v, want ErrInvalidToken", bad, err)
		}
	}
	// A login that could point outside the folder is refused.
	for _, bad := range []string{"../evil", "a/b", "", "-x"} {
		if err := c.SaveToken(bad, fakeToken); err == nil {
			t.Errorf("SaveToken for login %q was accepted", bad)
		}
	}
	if err := c.RemoveToken("octo"); err != nil {
		t.Fatal(err)
	}
	if err := c.RemoveToken("octo"); err != nil {
		t.Errorf("removing a token twice: %v", err)
	}
}

func TestValidNames(t *testing.T) {
	for _, ok := range []string{"a", "octo-cat", "Octo123", strings.Repeat("a", 39)} {
		if !ValidLogin(ok) {
			t.Errorf("login %q refused", ok)
		}
	}
	for _, bad := range []string{"", "-a", "a_b", "a b", "a/b", strings.Repeat("a", 40)} {
		if ValidLogin(bad) {
			t.Errorf("login %q accepted", bad)
		}
	}
	for _, ok := range []string{"shop-api", "my.repo_1", ".github"} {
		if !ValidRepo(ok) {
			t.Errorf("repo %q refused", ok)
		}
	}
	for _, bad := range []string{"", ".", "..", "a/b", "a b", "a?b"} {
		if ValidRepo(bad) {
			t.Errorf("repo %q accepted", bad)
		}
	}
}
