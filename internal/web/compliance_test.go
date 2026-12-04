package web

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
)

// Two full commit ids, and a third that is only 39 characters long.
var (
	shaA = strings.Repeat("a", 40)
	shaB = strings.Repeat("b", 40)
)

const pipes = "Sancaaa/pipelines/.github/workflows/"

func TestPipelineCallsReadsOnlyTheLinesThatCallThePipelinesRepository(t *testing.T) {
	cases := []struct {
		name string
		text string
		want []pipelineCall
	}{
		{"a sha pin with a comment", "    uses: " + pipes + "security.yml@" + shaA + " # v1.2.0\n",
			[]pipelineCall{{File: "security.yml", Ref: shaA, Tag: "v1.2.0", Pinned: true}}},
		{"a tag pin is not pinned", "uses: " + pipes + "security.yml@v1.2.0\n",
			[]pipelineCall{{File: "security.yml", Ref: "v1.2.0", Pinned: false}}},
		{"a branch pin is not pinned", "uses: " + pipes + "security.yml@main # v1.2.0\n",
			[]pipelineCall{{File: "security.yml", Ref: "main", Tag: "v1.2.0", Pinned: false}}},
		{"the list form", "    steps:\n      - uses: " + pipes + "container.yml@" + shaB + "  # v1.0.0\n",
			[]pipelineCall{{File: "container.yml", Ref: shaB, Tag: "v1.0.0", Pinned: true}}},
		{"double quotes", `uses: "` + pipes + "security.yml@" + shaA + `" # v1.2.0`,
			[]pipelineCall{{File: "security.yml", Ref: shaA, Tag: "v1.2.0", Pinned: true}}},
		{"single quotes", "uses: '" + pipes + "release-android.yml@" + shaA + "'",
			[]pipelineCall{{File: "release-android.yml", Ref: shaA, Pinned: true}}},
		{"another owner is ignored", "uses: Other/pipelines/.github/workflows/security.yml@" + shaA + "\n" +
			"uses: actions/checkout@" + shaA + "\n", nil},
		{"another repository is ignored", "uses: Sancaaa/other/.github/workflows/security.yml@" + shaA, nil},
		{"the owner and repository are compared without case", "uses: sancaaa/Pipelines/.github/workflows/security.yml@" + shaA,
			[]pipelineCall{{File: "security.yml", Ref: shaA, Pinned: true}}},
		{"a file that is not .yml or .yaml", "uses: " + pipes + "security.sh@" + shaA, nil},
		{"a path is not a file name", "uses: " + pipes + "sub/security.yml@" + shaA, nil},
		{"a .yaml file", "uses: " + pipes + "security.yaml@" + shaA,
			[]pipelineCall{{File: "security.yaml", Ref: shaA, Pinned: true}}},
		{"no ref", "uses: " + pipes + "security.yml", nil},
		{"an empty ref", "uses: " + pipes + "security.yml@", nil},
		{"a comment-only line", "# " + pipes + "security.yml@" + shaA + "\n   # v1.2.0\n", nil},
		{"uses: inside a comment", "# uses: " + pipes + "security.yml@" + shaA + "\n  # - uses: " + pipes + "security.yml@" + shaA, nil},
		{"upper-case hex is not a sha", "uses: " + pipes + "security.yml@" + strings.ToUpper(shaA),
			[]pipelineCall{{File: "security.yml", Ref: strings.ToUpper(shaA), Pinned: false}}},
		{"a short sha is not pinned", "uses: " + pipes + "security.yml@" + shaA[:39],
			[]pipelineCall{{File: "security.yml", Ref: shaA[:39], Pinned: false}}},
		{"two calls, with Windows line ends",
			"jobs:\r\n  a:\r\n    uses: " + pipes + "security.yml@" + shaA + " # v1\r\n  b:\r\n    uses: " + pipes + "container.yml@" + shaB + "\r\n",
			[]pipelineCall{
				{File: "security.yml", Ref: shaA, Tag: "v1", Pinned: true},
				{File: "container.yml", Ref: shaB, Pinned: true},
			}},
	}
	for _, c := range cases {
		got := pipelineCalls(c.text)
		if len(got) == 0 && len(c.want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got  %+v\n want %+v", c.name, got, c.want)
		}
	}
}

// pipeFake plays GitHub for the Compliance page: workflow files for octo/shop
// and octo/api, and the public Sancaaa/pipelines repository.
type pipeFake struct {
	mu           sync.Mutex
	files        map[string]string // "shop ci.yml" -> the file's text
	failing      map[string]int    // "api" -> the status its workflow list answers with
	latestStatus int               // when not 0, the answer to releases/latest
	latestTag    string
	latestSHA    string
}

func (f *pipeFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	parts := strings.Split(strings.ToLower(r.URL.Path), "/") // "", repos, owner, repo, ...
	if len(parts) < 4 || parts[1] != "repos" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	owner, repo, rest := parts[2], parts[3], strings.Join(parts[4:], "/")

	if owner == "sancaaa" && repo == "pipelines" {
		switch {
		case rest == "releases/latest" && f.latestStatus != 0:
			w.WriteHeader(f.latestStatus)
		case rest == "releases/latest":
			fmt.Fprintf(w, `{"tag_name":%q}`, f.latestTag)
		case rest == "commits/"+strings.ToLower(f.latestTag):
			fmt.Fprintf(w, `{"sha":%q}`, f.latestSHA)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
		return
	}

	switch {
	case rest == "":
		w.Write([]byte(`{"full_name":"octo/x","default_branch":"main"}`))
	case rest == "actions/workflows":
		if status := f.failing[repo]; status != 0 {
			w.WriteHeader(status)
			return
		}
		names := []string{}
		for key := range f.files {
			if file, ok := strings.CutPrefix(key, repo+" "); ok {
				names = append(names, file)
			}
		}
		sort.Strings(names)
		list := []string{`{"id":99,"name":"not a workflow file","path":"dynamic/pages"}`}
		for i, file := range names {
			list = append(list, fmt.Sprintf(`{"id":%d,"name":%q,"path":".github/workflows/%s"}`, i+1, file, file))
		}
		fmt.Fprintf(w, `{"workflows":[%s]}`, strings.Join(list, ","))
	case strings.HasPrefix(rest, "contents/.github/workflows/"):
		text, ok := f.files[repo+" "+strings.TrimPrefix(rest, "contents/.github/workflows/")]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprintf(w, `{"encoding":"base64","content":%q}`, base64.StdEncoding.EncodeToString([]byte(text)))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// newCompEnv is a buttonEnv (octo/shop as "Shop") plus octo/api as "API", and a
// GitHub that knows only workflow files and the pipelines repository. The latest
// pipelines release is v1.2.0, at commit shaA.
func newCompEnv(t *testing.T) (*buttonEnv, *pipeFake) {
	t.Helper()
	e := newButtonEnv(t)
	// The second app is checked against the ordinary fake, before it is swapped.
	want(t, e.a.do("POST", "/api/apps", e.admin, map[string]any{"repo": "octo/api", "name": "API"}), http.StatusCreated)

	f := &pipeFake{
		files:     map[string]string{},
		failing:   map[string]int{},
		latestTag: "v1.2.0",
		latestSHA: shaA,
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	e.a.s.gh.BaseURL = srv.URL
	return e, f
}

type compAnswer struct {
	Pipelines   string `json:"pipelines"`
	LatestTag   string `json:"latest_tag"`
	LatestError string `json:"latest_error"`
	Apps        []struct {
		Name    string         `json:"name"`
		Calls   []pipelineCall `json:"calls"`
		Flagged bool           `json:"flagged"`
		Flag    string         `json:"flag"`
		Error   string         `json:"error"`
	} `json:"apps"`
}

func (e *buttonEnv) compliance() compAnswer {
	e.t.Helper()
	rec := e.a.do("GET", "/api/compliance", e.viewer, nil)
	want(e.t, rec, http.StatusOK)
	var out compAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		e.t.Fatalf("not JSON: %s (%v)", rec.Body.String(), err)
	}
	return out
}

func TestComplianceNeedsALoginButAnyRoleMaySeeItAndNothingIsWrittenToHistory(t *testing.T) {
	e, _ := newCompEnv(t)
	want(t, e.a.do("GET", "/api/compliance", nil, nil), http.StatusUnauthorized)

	before := len(e.a.events())
	for _, who := range []*http.Cookie{e.viewer, e.operator, e.admin} {
		rec := e.a.do("GET", "/api/compliance", who, nil)
		want(t, rec, http.StatusOK)
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
		}
	}
	if after := len(e.a.events()); after != before {
		t.Errorf("reading the page wrote %d lines to History", after-before)
	}
}

// "An app pinned to an old pipelines tag is shown as behind": the sha decides,
// and the comment, even when it names the latest tag, is never believed.
func TestComplianceJudgesACallByItsShaAndNotByItsComment(t *testing.T) {
	e, f := newCompEnv(t)
	f.files["shop ci.yml"] = "jobs:\n" +
		"  security:\n    uses: " + pipes + "security.yml@" + shaA + " # v1.2.0\n" +
		"  container:\n    uses: " + pipes + "container.yml@" + shaB + " # v1.2.0\n" // lies: it is not v1.2.0's commit
	f.files["shop release.yml"] = "jobs:\n  r:\n    uses: " + pipes + "release-android.yml@v1.0.0\n"
	f.files["shop deploy.yml"] = "jobs:\n  d:\n    uses: actions/checkout@" + shaA + "\n"
	f.files["api security.yml"] = "jobs:\n  s:\n    uses: " + pipes + "security.yml@" + shaA + "\n"

	out := e.compliance()
	if out.Pipelines != "Sancaaa/pipelines" || out.LatestTag != "v1.2.0" || out.LatestError != "" {
		t.Errorf("the latest release: %+v", out)
	}
	if len(out.Apps) != 2 || out.Apps[0].Name != "Shop" || out.Apps[1].Name != "API" {
		t.Fatalf("apps: %+v", out.Apps)
	}

	shop := out.Apps[0]
	if shop.Error != "" || shop.Flagged {
		t.Errorf("shop: %+v", shop)
	}
	states := map[string]string{}
	for _, c := range shop.Calls {
		states[c.File] = c.State
		if c.File == "container.yml" && (c.LatestTag != "v1.2.0" || c.Tag != "v1.2.0" || c.Workflow != ".github/workflows/ci.yml") {
			t.Errorf("a call that is behind: %+v", c)
		}
		if c.File == "security.yml" && c.LatestTag != "" {
			t.Errorf("a current call names a latest tag: %+v", c)
		}
	}
	wantStates := map[string]string{"security.yml": "current", "container.yml": "behind", "release-android.yml": "not-pinned"}
	if !reflect.DeepEqual(states, wantStates) {
		t.Errorf("states = %v, want %v", states, wantStates)
	}
}

// "An app without security.yml is flagged."
func TestComplianceFlagsAnAppThatDoesNotCallSecurityYml(t *testing.T) {
	e, f := newCompEnv(t)
	f.files["shop ci.yml"] = "uses: " + pipes + "security.yml@" + shaA + "\n"
	f.files["api build.yml"] = "uses: " + pipes + "container.yml@" + shaA + "\n" // calls the pipeline, but not the scan

	out := e.compliance()
	if out.Apps[0].Flagged || out.Apps[0].Flag != "" {
		t.Errorf("shop calls security.yml and must not be flagged: %+v", out.Apps[0])
	}
	if !out.Apps[1].Flagged || out.Apps[1].Flag != "does not call the standard security.yml" {
		t.Errorf("api does not call security.yml: %+v", out.Apps[1])
	}
	if len(out.Apps[1].Calls) != 1 {
		t.Errorf("api calls: %+v", out.Apps[1].Calls)
	}
}

func TestComplianceOneAppsGitHubErrorDoesNotFailThePage(t *testing.T) {
	e, f := newCompEnv(t)
	f.files["shop ci.yml"] = "uses: " + pipes + "security.yml@" + shaA + "\n"
	f.files["api ci.yml"] = "uses: " + pipes + "security.yml@" + shaA + "\n"
	f.failing["api"] = http.StatusInternalServerError

	out := e.compliance() // want 200 is checked inside
	if out.Apps[0].Error != "" || len(out.Apps[0].Calls) != 1 {
		t.Errorf("shop: %+v", out.Apps[0])
	}
	api := out.Apps[1]
	if api.Error == "" || len(api.Calls) != 0 || api.Flagged {
		t.Errorf("api: an error row is not flagged, since nothing was read: %+v", api)
	}
}

func TestComplianceWithoutTheLatestReleaseShowsMessageAndStillSaysPinnedOrNot(t *testing.T) {
	e, f := newCompEnv(t)
	f.latestStatus = http.StatusNotFound
	f.files["shop ci.yml"] = "uses: " + pipes + "security.yml@" + shaA + "\nuses: " + pipes + "container.yml@v1.0.0\n"

	out := e.compliance()
	if out.LatestError == "" || out.LatestTag != "" {
		t.Errorf("page-level message: %+v", out)
	}
	states := map[string]string{}
	for _, c := range out.Apps[0].Calls {
		states[c.File] = c.State
	}
	if !reflect.DeepEqual(states, map[string]string{"security.yml": "pinned", "container.yml": "not-pinned"}) {
		t.Errorf("states = %v", states)
	}
}

// The sha of a tag that GitHub cannot resolve is the same kind of page-level
// problem as no release.
func TestComplianceWithACommitThatIsNotAShaIsAPageMessage(t *testing.T) {
	e, f := newCompEnv(t)
	f.latestSHA = "not-a-sha"
	f.files["shop ci.yml"] = "uses: " + pipes + "security.yml@" + shaA + "\n"

	out := e.compliance()
	if out.LatestError == "" || out.Apps[0].Calls[0].State != "pinned" {
		t.Errorf("answer: %+v", out)
	}
}
