package web

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"factory-node/internal/store"
)

// The card shows the newest published release without its notes; the App page
// lists them with the notes. The draft is in neither.
func TestReleasesShowOnTheCardAndTheAppPage(t *testing.T) {
	e := newButtonEnv(t)

	rec := e.a.do("GET", "/api/apps", e.viewer, nil)
	want(t, rec, http.StatusOK)
	var overview struct {
		Apps []struct {
			Release *struct {
				Tag    string `json:"tag"`
				Notes  string `json:"notes"`
				Assets []struct {
					ID     int    `json:"id"`
					Name   string `json:"name"`
					Size   int    `json:"size"`
					SHA256 string `json:"sha256"`
				} `json:"assets"`
			} `json:"release"`
			ReleaseError string `json:"release_error"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &overview); err != nil || len(overview.Apps) != 1 {
		t.Fatalf("overview: %s (%v)", rec.Body.String(), err)
	}
	card := overview.Apps[0]
	if card.Release == nil || card.Release.Tag != "v1.0.1" || card.ReleaseError != "" {
		t.Fatalf("card release: %s", rec.Body.String())
	}
	if card.Release.Notes != "" {
		t.Errorf("the card carries the notes: %q", card.Release.Notes)
	}
	if len(card.Release.Assets) != 1 || card.Release.Assets[0].ID != 5 || card.Release.Assets[0].Name != "shop-1.0.1.apk" ||
		card.Release.Assets[0].SHA256 != "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" {
		t.Errorf("card assets: %+v", card.Release.Assets)
	}

	rec = e.a.do("GET", "/api/apps/1/runs", e.viewer, nil)
	want(t, rec, http.StatusOK)
	var page struct {
		Releases []struct {
			Tag   string `json:"tag"`
			Notes string `json:"notes"`
		} `json:"releases"`
		ReleasesError string `json:"releases_error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Releases) != 2 || page.Releases[0].Tag != "v1.0.1" || page.Releases[0].Notes != "Fixes things." || page.Releases[1].Tag != "v1.0.0" {
		t.Errorf("app page releases: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "v1.1.0") {
		t.Error("a draft release is on the page")
	}
	if !e.fake.saw("/repos/octo/shop/releases?per_page=10") {
		t.Errorf("the releases were not asked for as the roadmap says: %v", e.fake.requested)
	}

	// Releases that cannot be read leave the page working, with a sentence.
	e.fake.mu.Lock()
	e.fake.releases = ""
	e.fake.mu.Unlock()
	e.a.s.gh.ClearAccount("octo")
	rec = e.a.do("GET", "/api/apps/1/runs", e.viewer, nil)
	want(t, rec, http.StatusOK)
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || page.ReleasesError == "" || len(page.Releases) != 0 {
		t.Errorf("unreadable releases: %s", rec.Body.String())
	}
}

// "A viewer downloads the APK": the browser is sent to GitHub's signed address,
// the file and the token stay out of it, and History says who, what and how it
// ended, without the signed address.
func TestAViewerIsRedirectedToGitHubForADownload(t *testing.T) {
	var logged bytes.Buffer
	saved := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	t.Cleanup(func() { slog.SetDefault(saved) })

	e := newButtonEnv(t)

	rec := e.a.do("GET", "/api/apps/1/assets/5/download", e.viewer, nil)
	want(t, rec, http.StatusFound)
	if got := rec.Header().Get("Location"); got != signedLocation {
		t.Errorf("Location = %q, want GitHub's signed address", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if strings.Contains(rec.Header().Get("Location"), webFakeToken) || strings.Contains(rec.Body.String(), webFakeToken) {
		t.Error("the token reached the browser")
	}

	// GitHub was asked for the file itself, with the token and the octet-stream
	// Accept; the server did not follow the redirect (the fake host does not even
	// exist: following it would have failed the request).
	e.fake.mu.Lock()
	downloads := append([]assetCall(nil), e.fake.downloads...)
	e.fake.mu.Unlock()
	if len(downloads) != 1 || downloads[0].path != "/repos/octo/shop/releases/assets/5" ||
		downloads[0].accept != "application/octet-stream" || downloads[0].auth != "Bearer "+webFakeToken {
		t.Errorf("what GitHub saw of the download: %+v", downloads)
	}

	// Each download asks GitHub again: the signed address is never cached.
	want(t, e.a.do("GET", "/api/apps/1/assets/5/download", e.viewer, nil), http.StatusFound)
	e.fake.mu.Lock()
	n := len(e.fake.downloads)
	e.fake.mu.Unlock()
	if n != 2 {
		t.Errorf("GitHub got %d download requests for two downloads", n)
	}

	ev, ok := e.event("release.download", store.ResultOK)
	if !ok || ev.Username != "vera" || !strings.Contains(ev.Target, "shop-1.0.1.apk") || !strings.Contains(ev.Target, "Shop") {
		t.Errorf("the History line: %+v", ev)
	}

	// The signed address is a credential: not in History, not in the log.
	for _, secret := range []string{"SIGNEDSECRET123", "X-Amz", "objects.githubusercontent.com"} {
		for _, event := range e.a.events() {
			if strings.Contains(event.Username+event.Action+event.Target+event.Detail, secret) {
				t.Errorf("History holds %q: %+v", secret, event)
			}
		}
		if strings.Contains(logged.String(), secret) {
			t.Errorf("the log holds %q:\n%s", secret, logged.String())
		}
	}
}

func TestDownloadsAreRefusedAndTheRefusalsAreInHistory(t *testing.T) {
	e := newButtonEnv(t)
	want(t, e.a.do("POST", "/api/apps", e.admin, map[string]any{"repo": "octo/api"}), http.StatusCreated) // app 2

	check := func(what, path string, status int) {
		t.Helper()
		rec := e.a.do("GET", path, e.viewer, nil)
		want(t, rec, status)
		if rec.Header().Get("Location") != "" {
			t.Errorf("%s: the browser was sent somewhere: %s", what, rec.Header().Get("Location"))
		}
		if strings.Contains(rec.Body.String(), "evil.example.com") {
			t.Errorf("%s: the answer repeats the refused address: %s", what, rec.Body.String())
		}
	}
	setLocation := func(location string) {
		e.fake.mu.Lock()
		e.fake.location = location
		e.fake.mu.Unlock()
	}

	// An id that is not a positive whole number.
	for _, id := range []string{"abc", "0", "-3", "1.5"} {
		check("id "+id, "/api/apps/1/assets/"+id+"/download", http.StatusBadRequest)
	}
	// An asset of another repository: GitHub says 404 for it under this one.
	check("another repository", "/api/apps/2/assets/5/download", http.StatusNotFound)
	check("no such app", "/api/apps/99/assets/5/download", http.StatusNotFound)
	refused := 0
	for _, ev := range e.a.events() {
		if ev.Action == "release.download" && ev.Result == store.ResultRefused {
			refused++
		}
	}
	if refused != 5 { // four bad ids and the other repository
		t.Errorf("%d refused downloads in History, want 5", refused)
	}

	// An address on another host, or not https: refused, not passed on.
	setLocation("https://evil.example.com/file?sig=1")
	check("another host", "/api/apps/1/assets/5/download", http.StatusBadGateway)
	setLocation("http://objects.githubusercontent.com/file")
	check("plain http", "/api/apps/1/assets/5/download", http.StatusBadGateway)
	// GitHub answering with the file itself: not streamed (OD-28).
	setLocation("")
	check("a body", "/api/apps/1/assets/5/download", http.StatusBadGateway)

	refused = 0
	for _, ev := range e.a.events() {
		if ev.Action == "release.download" && ev.Result == store.ResultRefused && strings.Contains(ev.Target, "shop-1.0.1.apk") {
			refused++
			if strings.Contains(ev.Detail, "evil.example.com") {
				t.Errorf("History holds the refused address: %+v", ev)
			}
		}
	}
	if refused != 3 {
		t.Errorf("%d refusals with the file's name in History, want 3", refused)
	}
	if e.a.has("release.download", store.ResultOK) {
		t.Error("a refused download is also written as ok")
	}

	// Nobody logged in: the same 401 as everywhere.
	want(t, e.a.do("GET", "/api/apps/1/assets/5/download", nil, nil), http.StatusUnauthorized)
}
