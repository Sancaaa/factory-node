package github

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// zipOf makes the zip of an artifact: one file for each entry.
func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// summaryText is a good summary.json for the tool, in one line.
func summaryText(tool string) string {
	return `{"schema":1,"tool":"` + tool + `","target":"ghcr.io/octo/shop:v1.4.0","commit":"3f9c2ab",` +
		`"scanned_at":"2026-12-05T02:00:00Z","counts":{"critical":0,"high":2,"medium":5,"low":9},` +
		`"ignored":3,"ignored_expiring_7d":1}`
}

// artifactEnv plays two servers: GitHub's API, which lists the artifact and
// answers its zip with a redirect, and the storage the redirect points at. The
// storage is https (httptest's own certificate, which its client trusts),
// because the tool accepts nothing else.
type artifactEnv struct {
	mu  sync.Mutex // the servers run on their own goroutines
	c   *Client
	now *time.Time

	id         int64
	declared   int64  // the size_in_bytes the list claims; 0 means the real size
	noArtifact bool   // the list is empty
	expired    bool   // the artifact is in the list, but expired
	location   string // where the zip call redirects to; "" means the storage
	zip        []byte // what the storage serves
	storageURL string

	listCalls, zipCalls, storageCalls int
	listQuery                         string
	zipAuth                           string   // Authorization of the call to the API for the zip
	storageAuth                       []string // Authorization headers the storage received
}

func newArtifactEnv(t *testing.T, zipBytes []byte) *artifactEnv {
	t.Helper()
	e := &artifactEnv{id: 7, zip: zipBytes}

	storage := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		e.storageCalls++
		e.storageAuth = r.Header.Values("Authorization")
		body := e.zip
		e.mu.Unlock()
		w.Write(body)
	}))
	t.Cleanup(storage.Close)
	e.storageURL = storage.URL

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		defer e.mu.Unlock()
		switch r.URL.Path {
		case "/repos/octo/shop/actions/artifacts":
			e.listCalls++
			e.listQuery = r.URL.RawQuery
			w.Write([]byte(e.listJSON()))
		case "/repos/octo/shop/actions/artifacts/" + strconv.FormatInt(e.id, 10) + "/zip":
			e.zipCalls++
			e.zipAuth = r.Header.Get("Authorization")
			location := e.location
			if location == "" {
				location = e.storageURL + "/blob"
			}
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(api.Close)

	c := NewClient(filepath.Join(t.TempDir(), "secrets"))
	c.BaseURL = api.URL
	c.HTTP = storage.Client() // trusts the storage's certificate; speaks plain http to the API too
	now := time.Unix(1_700_000_000, 0)
	c.Now = func() time.Time { return now }
	if err := c.SaveToken("octo", fakeToken); err != nil {
		t.Fatal(err)
	}
	e.c, e.now = c, &now
	return e
}

// listJSON is the answer to the list of artifacts. The caller holds e.mu.
func (e *artifactEnv) listJSON() string {
	if e.noArtifact {
		return `{"total_count":0,"artifacts":[]}`
	}
	size := e.declared
	if size == 0 {
		size = int64(len(e.zip))
	}
	return fmt.Sprintf(`{"total_count":1,"artifacts":[{"id":%d,"name":"security-summary-gitleaks","size_in_bytes":%d,"expired":%t,`+
		`"created_at":"2026-12-05T02:03:00Z","workflow_run":{"head_branch":"main"}}]}`, e.id, size, e.expired)
}

func (e *artifactEnv) set(change func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	change()
}

// calls says how many requests each server has had.
func (e *artifactEnv) calls() (list, zipCalls, storage int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.listCalls, e.zipCalls, e.storageCalls
}

// read asks for the summary. The clock moves a minute first, so the list of
// artifacts (kept in memory for 10 s) is asked again: what is being tested is
// the summary cache, not that one.
func (e *artifactEnv) read() (SecuritySummary, bool, error) {
	*e.now = e.now.Add(time.Minute)
	return e.c.SecuritySummary("octo", "octo", "shop", "gitleaks")
}

func refusedWith(t *testing.T, err error, part string) {
	t.Helper()
	var refused *Refused
	if !errors.As(err, &refused) {
		t.Errorf("error %v is not a refusal", err)
		return
	}
	if !strings.Contains(refused.Message, part) {
		t.Errorf("refusal %q does not say %q", refused.Message, part)
	}
}

func TestAGoodSummaryIsReadOnceAndThenAnsweredFromMemory(t *testing.T) {
	e := newArtifactEnv(t, zipOf(t, map[string]string{"summary.json": summaryText("gitleaks")}))

	sum, found, err := e.read()
	if err != nil || !found {
		t.Fatalf("found %v, error %v", found, err)
	}
	scanned := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	if sum.Tool != "gitleaks" || sum.Critical != 0 || sum.High != 2 || sum.Medium != 5 || sum.Low != 9 ||
		sum.Ignored != 3 || sum.IgnoredExpiring7d != 1 || !sum.ScannedAt.Equal(scanned) ||
		sum.Target != "ghcr.io/octo/shop:v1.4.0" || sum.Commit != "3f9c2ab" || sum.Branch != "main" || sum.ArtifactID != 7 {
		t.Errorf("summary: %+v", sum)
	}
	e.mu.Lock()
	query := e.listQuery
	e.mu.Unlock()
	if query != "name=security-summary-gitleaks&per_page=1" {
		t.Errorf("the list was asked as %q", query)
	}
	if list, zipCalls, storage := e.calls(); list != 1 || zipCalls != 1 || storage != 1 {
		t.Errorf("first read: %d list, %d zip, %d storage requests, want 1 of each", list, zipCalls, storage)
	}

	// The same newest artifact: the list is asked again, the zip is not.
	again, found, err := e.read()
	if err != nil || !found || again != sum {
		t.Errorf("second read: %+v, %v, %v", again, found, err)
	}
	if list, zipCalls, storage := e.calls(); list != 2 || zipCalls != 1 || storage != 1 {
		t.Errorf("second read: %d list, %d zip, %d storage requests, want 2, 1, 1", list, zipCalls, storage)
	}

	// A newer artifact replaces the entry: it is downloaded, and nothing piles up.
	e.set(func() { e.id = 8 })
	newer, found, err := e.read()
	if err != nil || !found || newer.ArtifactID != 8 {
		t.Errorf("third read: %+v, %v, %v", newer, found, err)
	}
	if _, zipCalls, storage := e.calls(); zipCalls != 2 || storage != 2 {
		t.Errorf("a new artifact: %d zip and %d storage requests, want 2 and 2", zipCalls, storage)
	}
	e.c.mu.Lock()
	entries := len(e.c.summaries)
	e.c.mu.Unlock()
	if entries != 1 {
		t.Errorf("%d cached summaries, want 1", entries)
	}
}

func TestTheStorageGetsNoTokenButTheAPIDoes(t *testing.T) {
	e := newArtifactEnv(t, zipOf(t, map[string]string{"summary.json": summaryText("gitleaks")}))
	if _, _, err := e.read(); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.zipAuth != "Bearer "+fakeToken {
		t.Errorf("the API got Authorization %q", e.zipAuth)
	}
	if e.storageCalls != 1 || len(e.storageAuth) != 0 {
		t.Errorf("the storage got %d requests with Authorization %q: it must get none", e.storageCalls, e.storageAuth)
	}
}

func TestNoArtifactAndAnExpiredOneAreNone(t *testing.T) {
	e := newArtifactEnv(t, zipOf(t, map[string]string{"summary.json": summaryText("gitleaks")}))

	e.set(func() { e.noArtifact = true })
	if _, found, err := e.read(); found || err != nil {
		t.Errorf("an empty list: found %v, error %v", found, err)
	}

	e.set(func() { e.noArtifact, e.expired = false, true })
	if _, found, err := e.read(); found || err != nil {
		t.Errorf("an expired artifact: found %v, error %v", found, err)
	}
	if _, zipCalls, storage := e.calls(); zipCalls != 0 || storage != 0 {
		t.Errorf("something was downloaded: %d zip and %d storage requests", zipCalls, storage)
	}
}

func TestAnArtifactThatIsTooBigIsNotDownloaded(t *testing.T) {
	e := newArtifactEnv(t, zipOf(t, map[string]string{"summary.json": summaryText("gitleaks")}))
	e.set(func() { e.declared = 2 << 20 })

	_, found, err := e.read()
	refusedWith(t, err, "summary is larger than 1 MB")
	if found {
		t.Error("a refused artifact was found")
	}
	if _, zipCalls, storage := e.calls(); zipCalls != 0 || storage != 0 {
		t.Errorf("the size in the list was not believed: %d zip and %d storage requests", zipCalls, storage)
	}
}

func TestABodyThatIsBiggerThanTheListSaidIsRefusedAndRemembered(t *testing.T) {
	e := newArtifactEnv(t, bytes.Repeat([]byte{'x'}, maxSummaryZip+10))
	e.set(func() { e.declared = 100 }) // the list lies

	_, _, err := e.read()
	refusedWith(t, err, "summary is larger than 1 MB")
	if _, zipCalls, storage := e.calls(); zipCalls != 1 || storage != 1 {
		t.Errorf("%d zip and %d storage requests, want 1 and 1", zipCalls, storage)
	}

	// Remembered for that artifact: a second look downloads nothing.
	_, _, err = e.read()
	refusedWith(t, err, "summary is larger than 1 MB")
	if _, zipCalls, storage := e.calls(); zipCalls != 1 || storage != 1 {
		t.Errorf("a refused artifact was downloaded again: %d zip and %d storage requests", zipCalls, storage)
	}
}

func TestAddressesThatAreNotHTTPSAreNotFollowed(t *testing.T) {
	e := newArtifactEnv(t, zipOf(t, map[string]string{"summary.json": summaryText("gitleaks")}))

	for _, location := range []string{
		"http://127.0.0.1:1/blob",
		"https://user:secret@127.0.0.1:1/blob",
		"/relative/path",
		"ftp://example.com/blob",
	} {
		e.set(func() { e.location = location })
		_, found, err := e.read()
		var apiErr *Error
		if found || !errors.As(err, &apiErr) || apiErr.Status != http.StatusFound {
			t.Errorf("%q: found %v, error %v", location, found, err)
			continue
		}
		if strings.Contains(apiErr.Message, location) || strings.Contains(apiErr.Message, "secret") {
			t.Errorf("%q: the error repeats the address: %s", location, apiErr.Message)
		}
	}
	if _, _, storage := e.calls(); storage != 0 {
		t.Errorf("the storage was asked %d times", storage)
	}
}

func TestASummaryThatIsNotTheDocumentedFormatIsRefused(t *testing.T) {
	good := summaryText("gitleaks")
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"no summary.json", map[string]string{"other.txt": good}, "no summary.json"},
		{"an unknown field", map[string]string{"summary.json": strings.Replace(good, `"ignored":3`, `"ignored":3,"x":1`, 1)}, `unknown field "x"`},
		{"an unknown field in counts", map[string]string{"summary.json": strings.Replace(good, `"low":9`, `"low":9,"info":1`, 1)}, `unknown field "info"`},
		{"an unknown tool", map[string]string{"summary.json": strings.Replace(good, `"gitleaks"`, `"snyk"`, 1)}, `unknown tool "snyk"`},
		{"a tool that is not the artifact's", map[string]string{"summary.json": strings.Replace(good, `"gitleaks"`, `"trivy-fs"`, 1)}, `but the artifact is for "gitleaks"`},
		{"negative counts", map[string]string{"summary.json": strings.Replace(good, `"high":2`, `"high":-1`, 1)}, "counts.high is negative"},
		{"a negative ignored", map[string]string{"summary.json": strings.Replace(good, `"ignored":3`, `"ignored":-3`, 1)}, "ignored is negative"},
		{"a bad scanned_at", map[string]string{"summary.json": strings.Replace(good, `2026-12-05T02:00:00Z`, `yesterday`, 1)}, "scanned_at"},
		{"another schema", map[string]string{"summary.json": strings.Replace(good, `"schema":1`, `"schema":2`, 1)}, "schema is 2"},
		{"a missing field", map[string]string{"summary.json": strings.Replace(good, `"commit":"3f9c2ab",`, ``, 1)}, "commit is missing"},
		{"a second object after it", map[string]string{"summary.json": good + "\n{}"}, "more after the object"},
		{"garbage after it", map[string]string{"summary.json": good + " garbage"}, "more after the object"},
		{"not JSON", map[string]string{"summary.json": "<html>"}, "summary.json:"},
		{"a list instead of an object", map[string]string{"summary.json": "[1]"}, "summary.json:"},
		{"too big once unpacked", map[string]string{"summary.json": good + strings.Repeat(" ", 100<<10)}, "larger than 64 KB"},
	}
	for _, tc := range cases {
		_, err := ReadSummaryZip(zipOf(t, tc.files), "gitleaks")
		if err == nil {
			t.Errorf("%s: accepted", tc.name)
			continue
		}
		refusedWith(t, err, tc.want)
	}

	if _, err := ReadSummaryZip([]byte("this is not a zip"), "gitleaks"); err == nil {
		t.Error("a file that is not a zip was accepted")
	} else {
		refusedWith(t, err, "not a zip")
	}

	// The good one, and a trailing newline, which is not "more after the object".
	for _, text := range []string{good, good + "\n"} {
		sum, err := ReadSummaryZip(zipOf(t, map[string]string{"summary.json": text}), "gitleaks")
		if err != nil || sum.High != 2 {
			t.Errorf("a good summary: %+v, %v", sum, err)
		}
	}
}
