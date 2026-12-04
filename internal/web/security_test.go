// Copied from infra-node internal/web/security_test.go on 2026-12-03, trimmed for factory-node.

package web

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"factory-node/internal/store"
)

func TestSameOrigin(t *testing.T) {
	cases := []struct {
		name       string
		method     string
		url        string
		remoteAddr string
		tls        bool
		header     map[string]string
		want       bool
	}{
		{"page loads itself", "GET", "http://127.0.0.1:8100/api/x", "", false, nil, true},
		{"a link from elsewhere still opens the page", "GET", "http://127.0.0.1:8100/api/x", "", false, map[string]string{"Sec-Fetch-Site": "cross-site"}, true},
		{"fetch from our page", "POST", "http://127.0.0.1:8100/api/x", "", false, map[string]string{"Origin": "http://127.0.0.1:8100", "Sec-Fetch-Site": "same-origin"}, true},
		{"post without origin", "POST", "http://127.0.0.1:8100/api/x", "", false, nil, false},
		{"post from another site", "POST", "http://127.0.0.1:8100/api/x", "", false, map[string]string{"Origin": "http://evil.example", "Sec-Fetch-Site": "cross-site"}, false},
		{"post, another site's origin, no fetch metadata", "POST", "http://127.0.0.1:8100/api/x", "", false, map[string]string{"Origin": "http://evil.example"}, false},
		{"post marked cross-site with our origin", "POST", "http://127.0.0.1:8100/api/x", "", false, map[string]string{"Origin": "http://127.0.0.1:8100", "Sec-Fetch-Site": "cross-site"}, false},
		{"https direct with https origin", "POST", "https://factory.example.com/api/x", "198.51.100.4:4000", true, map[string]string{"Origin": "https://factory.example.com", "Sec-Fetch-Site": "same-origin"}, true},
		{"https direct rejects http origin", "POST", "https://factory.example.com/api/x", "198.51.100.4:4000", true, map[string]string{"Origin": "http://factory.example.com", "Sec-Fetch-Site": "same-origin"}, false},
		{"forwarded https from local proxy accepts https origin", "POST", "http://factory.example.com/api/x", "127.0.0.1:4000", false, map[string]string{"Origin": "https://factory.example.com", "X-Forwarded-Proto": "https", "Sec-Fetch-Site": "same-origin"}, true},
		{"forwarded https from local proxy rejects http origin", "POST", "http://factory.example.com/api/x", "127.0.0.1:4000", false, map[string]string{"Origin": "http://factory.example.com", "X-Forwarded-Proto": "https", "Sec-Fetch-Site": "same-origin"}, false},
		{"plain http rejects https origin", "POST", "http://127.0.0.1:8100/api/x", "127.0.0.1:4000", false, map[string]string{"Origin": "https://127.0.0.1:8100", "Sec-Fetch-Site": "same-origin"}, false},
		{"untrusted remote cannot spoof X-Forwarded-Proto", "POST", "http://factory.example.com/api/x", "198.51.100.4:4000", false, map[string]string{"Origin": "https://factory.example.com", "X-Forwarded-Proto": "https", "Sec-Fetch-Site": "same-origin"}, false},
		{"non-http scheme rejected", "POST", "http://127.0.0.1:8100/api/x", "", false, map[string]string{"Origin": "ftp://127.0.0.1:8100"}, false},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, c.url, nil)
		if c.remoteAddr != "" {
			r.RemoteAddr = c.remoteAddr
		}
		if c.tls {
			r.TLS = &tls.ConnectionState{}
		}
		for k, v := range c.header {
			r.Header.Set(k, v)
		}
		if got := sameOrigin(r); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// The wrapper around the whole mux: its headers on every answer, its refusal of
// cross-site changes, and the 401 of the API behind it for somebody not logged in.
func TestSecureWrapsTheMux(t *testing.T) {
	app := newTestApp(t)
	handler := Secure(app.mux)

	get := httptest.NewRecorder()
	handler.ServeHTTP(get, httptest.NewRequest("GET", "/api/anything", nil))
	if get.Code != http.StatusUnauthorized {
		t.Errorf("an API address without a login: code %d, want 401", get.Code)
	}
	if ct := get.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("the 401 has Content-Type %q, want application/json", ct)
	}
	var body struct {
		Error string `json:"error"`
	}
	if err := json.NewDecoder(get.Body).Decode(&body); err != nil || body.Error == "" {
		t.Errorf("the 401 body is not {\"error\": ...}: %v", err)
	}
	if csp := get.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
		t.Errorf("Content-Security-Policy = %q", csp)
	}
	if get.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("X-Content-Type-Options is not nosniff")
	}
	if got := get.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("Referrer-Policy = %q, want no-referrer", got)
	}
	if got := get.Header().Get("Permissions-Policy"); got != "camera=(), microphone=(), geolocation=()" {
		t.Errorf("Permissions-Policy = %q", got)
	}
	if got := get.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("an API answer has Cache-Control %q, want no-store", got)
	}

	// A static file is not an API answer: it may still be cached.
	static := httptest.NewRecorder()
	handler.ServeHTTP(static, httptest.NewRequest("GET", "/app.js", nil))
	if got := static.Header().Get("Cache-Control"); got == "no-store" {
		t.Error("a static file has Cache-Control no-store, want it cacheable")
	}
	if got := static.Header().Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("static Referrer-Policy = %q, want no-referrer", got)
	}

	post := httptest.NewRequest("POST", "/api/anything", nil)
	post.Header.Set("Origin", "http://evil.example")
	post.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, post)
	if rec.Code != http.StatusForbidden {
		t.Errorf("a cross-site POST: code %d, want 403", rec.Code)
	}
}

// FN0's check stays in front of the login: a logged-in admin's browser, driven
// by another website, changes nothing. Every change in the route table is tried.
func TestEveryChangeIsRefusedWhenAnotherSiteSendsIt(t *testing.T) {
	app := newTestApp(t)
	_, admin := app.user("ada", store.RoleAdmin)
	handler := Secure(app.mux)

	send := func(method, path string, headers map[string]string) int {
		req := httptest.NewRequest(method, "http://127.0.0.1:8100"+path, strings.NewReader("{}"))
		req.AddCookie(admin)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Code
	}

	changes := 0
	for _, rt := range app.s.routes() {
		method, path := routeRequest(rt.pattern)
		if method == http.MethodGet {
			continue
		}
		changes++
		crossSite := map[string]string{"Origin": "http://evil.example", "Sec-Fetch-Site": "cross-site"}
		if code := send(method, path, crossSite); code != http.StatusForbidden {
			t.Errorf("%s %s from another site: code %d, want 403", method, path, code)
		}
		if code := send(method, path, nil); code != http.StatusForbidden {
			t.Errorf("%s %s without an Origin: code %d, want 403", method, path, code)
		}
	}
	if changes < 8 {
		t.Fatalf("only %d changes were checked: is the route table being read?", changes)
	}
	// Nothing was done: the only user is still the one made above.
	if users, err := store.ListUsers(app.db); err != nil || len(users) != 1 {
		t.Errorf("users after the refused changes: %v %v", users, err)
	}

	// The same kind of request from our own page goes through.
	same := map[string]string{"Origin": "http://127.0.0.1:8100", "Sec-Fetch-Site": "same-origin"}
	if code := send("POST", "/api/me/sessions/revoke-others", same); code != http.StatusOK {
		t.Errorf("a change from our own page: code %d, want 200", code)
	}
}
