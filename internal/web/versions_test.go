package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"factory-node/internal/github"
)

const shopLink = "https://github.com/octo/shop"

// hexSHA makes a full commit id that is different for each n.
func hexSHA(n int) string { return fmt.Sprintf("%040x", n) }

func testRun(id int64, name, title, status, conclusion, branch, sha, created string) github.Run {
	return github.Run{
		ID: id, Name: name, DisplayTitle: title, Status: status, Conclusion: conclusion,
		HeadBranch: branch, HeadSHA: sha, CreatedAt: created,
		HTMLURL: "https://github.com/octo/shop/actions/runs/" + strconv.FormatInt(id, 10),
	}
}

func releasesOfTags(tags ...string) []github.Release {
	releases := []github.Release{}
	for _, tag := range tags {
		releases = append(releases, github.Release{Tag: tag})
	}
	return releases
}

func TestParseDeploy(t *testing.T) {
	tests := []struct {
		title       string
		env, ver    string
		isDeploy    bool
		known       bool
		description string
	}{
		{"deploy staging v1.0.4 0123456789abcdef", "staging", "v1.0.4", true, true, "the known format"},
		{"deploy production 1.2.3 0123456789abcdef", "production", "1.2.3", true, true, "a version without the v"},
		{"deploy staging v1.0.4", "staging", "v1.0.4", true, true, "no request_id, as a push starts it"},
		{"Deploy staging v1.0.4 abc", "staging", "v1.0.4", true, true, "an uppercase first letter"},
		{"DEPLOY staging v1.0.4 abc", "staging", "v1.0.4", true, true, "all upper case"},
		{"  deploy   staging  v10.20.30   x", "staging", "v10.20.30", true, true, "extra spaces"},
		{"deploy staging v1.0.4 abc and more words after", "staging", "v1.0.4", true, true, "extra words"},
		{"deploy " + strings.Repeat("a", 32) + " v1.0.4", strings.Repeat("a", 32), "v1.0.4", true, true, "an environment of 32 characters"},
		{"deploy eu-west-1 v1.0.4", "eu-west-1", "v1.0.4", true, true, "an environment with dashes"},

		{"deploy staging", "", "", true, false, "a missing version"},
		{"deploy", "", "", true, false, "only the word"},
		{"deploy staging v1.0", "", "", true, false, "a version of two numbers"},
		{"deploy staging v1.0.4-rc1", "", "", true, false, "a version with a suffix"},
		{"deploy staging vv1.0.4", "", "", true, false, "two v"},
		{"deploy staging V1.0.4", "", "", true, false, "an upper case V"},
		{"deploy staging 1..4", "", "", true, false, "an empty number"},
		{"deploy Staging v1.0.4", "", "", true, false, "an upper case environment"},
		{"deploy -staging v1.0.4", "", "", true, false, "an environment that starts with a dash"},
		{"deploy stag_ing v1.0.4", "", "", true, false, "an environment with an underscore"},
		{"deploy " + strings.Repeat("a", 33) + " v1.0.4", "", "", true, false, "an environment of 33 characters"},
		{"Deploy staging 0123456789abcdef", "", "", true, false, "the old Deploy <env> <id> format"},
		{"Deploy 0123456789abcdef", "", "", true, false, "the oldest format, with no environment"},

		{"deployment staging v1.0.4", "", "", false, false, "a word that only starts with deploy"},
		{"Release v1.0.1 0123456789abcdef", "", "", false, false, "another workflow"},
		{"security 0123456789abcdef", "", "", false, false, "a security run"},
		{"staging deploy v1.0.4", "", "", false, false, "deploy is not the first word"},
		{"", "", "", false, false, "an empty title"},
	}
	for _, tt := range tests {
		env, version, isDeploy, known := parseDeploy(tt.title)
		if env != tt.env || version != tt.ver || isDeploy != tt.isDeploy || known != tt.known {
			t.Errorf("%s: parseDeploy(%q) = %q, %q, %v, %v; want %q, %q, %v, %v",
				tt.description, tt.title, env, version, isDeploy, known, tt.env, tt.ver, tt.isDeploy, tt.known)
		}
	}
}

func TestTheNewestSuccessfulDeployOfAnEnvironmentWins(t *testing.T) {
	a, b, c := hexSHA(1), hexSHA(2), hexSHA(3)
	// Not in order, on purpose: the newest is by created_at.
	runs := []github.Run{
		testRun(3, "Deploy", "deploy staging v1.0.4 x", "completed", "success", "main", a, "2026-12-04T08:00:00Z"),
		testRun(5, "Deploy", "deploy production v1.0.2 x", "completed", "success", "main", b, "2026-12-04T10:00:00Z"),
		testRun(4, "Deploy", "deploy staging v1.0.5 x", "completed", "failure", "main", c, "2026-12-04T09:00:00Z"), // newer, but failed
		testRun(2, "Deploy", "deploy staging v1.0.3 x", "completed", "success", "main", b, "2026-12-03T08:00:00Z"),
		testRun(6, "Deploy", "deploy staging v1.0.6 x", "in_progress", "", "main", c, "2026-12-04T11:00:00Z"), // not finished
		testRun(7, "Deploy", "deploy preview v9.9.9", "completed", "success", "main", "not a sha", "2026-12-04T07:00:00Z"),
		testRun(1, "Deploy", "Deploy qa 0123456789abcdef", "completed", "success", "main", a, "2026-12-04T06:00:00Z"), // unknown
		testRun(8, "Test", "Test", "completed", "success", "main", a, "2026-12-04T12:00:00Z"),
	}
	releases := releasesOfTags("v1.0.4", "v1.0.3", "v1.0.2", "v1.0.1")

	got := environmentsOf(runs, releases, shopLink)
	if len(got) != 3 || got[0].Name != "preview" || got[1].Name != "production" || got[2].Name != "staging" {
		t.Fatalf("environments (sorted by name): %+v", got)
	}

	staging := got[2]
	if staging.Version != "v1.0.4" || staging.Commit != a || staging.Short != a[:7] ||
		staging.CommitURL != shopLink+"/commit/"+a || staging.RunURL != "https://github.com/octo/shop/actions/runs/3" ||
		staging.RanAt != "2026-12-04T08:00:00Z" {
		t.Errorf("staging: %+v", staging)
	}
	if staging.Behind == nil || *staging.Behind != 0 {
		t.Errorf("staging behind: %v", staging.Behind)
	}

	// Production's release is the third in the list: two newer ones exist.
	production := got[1]
	if production.Version != "v1.0.2" || production.Behind == nil || *production.Behind != 2 {
		t.Errorf("production: %+v behind %v", production, production.Behind)
	}

	// A version that is not a release has no "behind", and a bad sha has no commit.
	preview := got[0]
	if preview.Behind != nil || preview.Commit != "" || preview.CommitURL != "" || preview.Short != "" {
		t.Errorf("preview: %+v", preview)
	}
}

func TestBehindIgnoresOneLeadingV(t *testing.T) {
	runs := []github.Run{
		testRun(1, "Deploy", "deploy production 1.0.2 x", "completed", "success", "main", hexSHA(1), "2026-12-04T08:00:00Z"),
	}
	got := environmentsOf(runs, releasesOfTags("1.0.3", "v1.0.2"), shopLink)
	if len(got) != 1 || got[0].Behind == nil || *got[0].Behind != 1 {
		t.Errorf("environments: %+v", got)
	}
	// No release list at all: nothing to compare with, so no guess.
	got = environmentsOf(runs, nil, shopLink)
	if len(got) != 1 || got[0].Behind != nil {
		t.Errorf("without releases: %+v", got)
	}
}

func TestUnknownDeploysAreCountedAndNeverGuessed(t *testing.T) {
	runs := []github.Run{
		testRun(1, "Deploy", "Deploy staging 0123456789abcdef", "completed", "success", "main", hexSHA(1), "2026-12-04T08:00:00Z"),
		testRun(2, "Deploy", "deploy production", "completed", "success", "main", hexSHA(1), "2026-12-04T09:00:00Z"),
		testRun(3, "Deploy", "deploy staging v1.0.4 x", "completed", "success", "main", hexSHA(1), "2026-12-04T10:00:00Z"),
		testRun(4, "Test", "Test", "completed", "success", "main", hexSHA(1), "2026-12-04T11:00:00Z"),
	}
	view := versionsOf(runs, nil, "main", shopLink)
	if view.UnknownDeploys != 2 {
		t.Errorf("unknown deploys: %d, want 2", view.UnknownDeploys)
	}
	// Only the known deploy gives an environment.
	if len(view.Environments) != 1 || view.Environments[0].Name != "staging" {
		t.Errorf("environments: %+v", view.Environments)
	}
	if view.LatestRelease != "" {
		t.Errorf("latest release: %q", view.LatestRelease)
	}
	if got := versionsOf(runs, releasesOfTags("v2.0.0", "v1.0.0"), "main", shopLink).LatestRelease; got != "v2.0.0" {
		t.Errorf("latest release: %q", got)
	}
}

func labelsOf(row trailRow) string {
	labels := []string{}
	for _, step := range row.Steps {
		labels = append(labels, step.Label)
	}
	return strings.Join(labels, " > ")
}

func TestTheTrailKeepsTheDefaultBranchAndTenCommitsNewestFirst(t *testing.T) {
	runs := []github.Run{}
	for i := 0; i < 12; i++ {
		runs = append(runs, testRun(int64(100+i), "security", "security x", "completed", "success", "main", hexSHA(i+1),
			fmt.Sprintf("2026-12-04T%02d:00:00Z", i)))
	}
	// A newer run on another branch, and a run of an old commit that is also on a
	// branch: neither counts.
	runs = append(runs, testRun(200, "security", "security x", "completed", "success", "feature", hexSHA(50), "2026-12-04T20:00:00Z"))
	runs = append(runs, testRun(201, "container", "container x", "completed", "success", "feature", hexSHA(1), "2026-12-04T21:00:00Z"))

	rows := trailOf(runs, "main", shopLink)
	if len(rows) != 10 {
		t.Fatalf("%d commits, want 10", len(rows))
	}
	if rows[0].SHA != hexSHA(12) || rows[9].SHA != hexSHA(3) {
		t.Errorf("order: first %s, last %s", rows[0].SHA, rows[9].SHA)
	}
	for _, row := range rows {
		if row.SHA == hexSHA(50) {
			t.Error("a commit that has runs only on another branch is in the trail")
		}
		if len(row.Steps) != 1 {
			t.Errorf("%s has %d steps: a run of another branch was added", row.SHA, len(row.Steps))
		}
		if row.Short != row.SHA[:7] || row.URL != shopLink+"/commit/"+row.SHA {
			t.Errorf("row: %+v", row)
		}
	}

	if got := trailOf(runs, "", shopLink); len(got) != 0 {
		t.Errorf("with no default branch: %d rows", len(got))
	}
}

func TestTheTrailPutsStepsInPipelineOrderAndKeepsTheNewestOfALabel(t *testing.T) {
	x := hexSHA(7)
	// Newest first is how GitHub lists them; the order here is scrambled to show
	// that created_at decides.
	runs := []github.Run{
		testRun(15, "Deploy", "deploy staging v1.0.4 b", "completed", "success", "main", x, "2026-12-04T08:40:00Z"), // the re-dispatch
		testRun(11, "security", "security a", "completed", "success", "main", x, "2026-12-04T08:00:00Z"),
		testRun(16, "Deploy", "Deploy production 0123456789abcdef", "in_progress", "", "main", x, "2026-12-04T08:50:00Z"),
		testRun(13, "Deploy", "deploy staging v1.0.4 a", "completed", "failure", "main", x, "2026-12-04T08:20:00Z"),
		testRun(12, "container", "container a", "completed", "success", "main", x, "2026-12-04T08:10:00Z"),
		testRun(14, "release", "release v1.0.4 a", "completed", "success", "main", x, "2026-12-04T08:30:00Z"),
	}
	rows := trailOf(runs, "main", shopLink)
	if len(rows) != 1 {
		t.Fatalf("rows: %+v", rows)
	}
	// The failed staging run is gone; the newest one is in its own place, after release.
	if got := labelsOf(rows[0]); got != "security > container > release > deploy staging > deploy (unknown environment)" {
		t.Errorf("steps: %s", got)
	}
	staging := rows[0].Steps[3]
	if staging.Conclusion != "success" || staging.Status != "completed" || staging.RunURL != "https://github.com/octo/shop/actions/runs/15" {
		t.Errorf("staging step: %+v", staging)
	}
	last := rows[0].Steps[4]
	if last.Status != "in_progress" || last.Conclusion != "" || last.RunURL != "https://github.com/octo/shop/actions/runs/16" {
		t.Errorf("last step: %+v", last)
	}
}

func TestARunWithABadShaIsSkippedFromTheTrail(t *testing.T) {
	good := hexSHA(1)
	runs := []github.Run{
		testRun(1, "security", "security", "completed", "success", "main", good, "2026-12-04T08:00:00Z"),
		testRun(2, "security", "security", "completed", "success", "main", "abc123", "2026-12-04T09:00:00Z"),
		testRun(3, "security", "security", "completed", "success", "main", "", "2026-12-04T09:10:00Z"),
		testRun(4, "security", "security", "completed", "success", "main", strings.ToUpper(hexSHA(255)), "2026-12-04T09:20:00Z"),
		testRun(5, "security", "security", "completed", "success", "main", good+"0", "2026-12-04T09:30:00Z"),
		testRun(6, "security", "security", "completed", "success", "main", "../../"+good[:34], "2026-12-04T09:40:00Z"),
	}
	rows := trailOf(runs, "main", shopLink)
	if len(rows) != 1 || rows[0].SHA != good {
		t.Errorf("rows: %+v", rows)
	}
}

// ---------------------------------------------------------------- handlers

// versionRuns is what octo/shop's run list says in the handler tests: staging on
// v1.0.1 and production on v1.0.0 (goodReleases lists v1.0.1 and v1.0.0), a deploy
// of the old format, and a test run, on two commits.
func versionRuns() string {
	a, b := hexSHA(1), hexSHA(2)
	run := func(id int, title, name, sha, created string) string {
		return fmt.Sprintf(`{"id":%d,"name":%q,"display_title":%q,"workflow_id":20,"status":"completed","conclusion":"success","head_branch":"main","head_sha":%q,"html_url":"https://github.com/octo/shop/actions/runs/%d","created_at":%q}`,
			id, name, title, sha, id, created)
	}
	return `{"workflow_runs":[` + strings.Join([]string{
		run(13, "deploy production v1.0.0 aaaa", "Deploy", a, "2026-12-03T12:00:00Z"),
		run(12, "deploy staging v1.0.1 bbbb", "Deploy", a, "2026-12-03T11:00:00Z"),
		run(11, "Test", "Test", a, "2026-12-03T10:00:00Z"),
		run(10, "Deploy staging 0123456789abcdef", "Deploy", b, "2026-12-03T09:00:00Z"),
	}, ",") + `]}`
}

func TestTheVersionsRouteNeedsALoginAndAnswersAViewer(t *testing.T) {
	e := newButtonEnv(t)
	e.fake.mu.Lock()
	e.fake.runsJSON = versionRuns()
	e.fake.mu.Unlock()

	want(t, e.a.do("GET", "/api/apps/1/versions", nil, nil), http.StatusUnauthorized)

	rec := e.a.do("GET", "/api/apps/1/versions", e.viewer, nil)
	want(t, rec, http.StatusOK)
	var got struct {
		LatestRelease string `json:"latest_release"`
		Environments  []struct {
			Name      string `json:"name"`
			Version   string `json:"version"`
			Short     string `json:"short"`
			CommitURL string `json:"commit_url"`
			RunURL    string `json:"run_url"`
			Behind    *int   `json:"behind"`
		} `json:"environments"`
		UnknownDeploys int `json:"unknown_deploys"`
		Trail          []struct {
			SHA   string `json:"sha"`
			Short string `json:"short"`
			URL   string `json:"url"`
			Steps []struct {
				Label      string `json:"label"`
				Conclusion string `json:"conclusion"`
				RunURL     string `json:"run_url"`
			} `json:"steps"`
		} `json:"trail"`
		ReleasesError string `json:"releases_error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("answer: %s (%v)", rec.Body.String(), err)
	}
	if got.LatestRelease != "v1.0.1" || got.UnknownDeploys != 1 || got.ReleasesError != "" || len(got.Environments) != 2 {
		t.Fatalf("answer: %s", rec.Body.String())
	}
	production, staging := got.Environments[0], got.Environments[1]
	if production.Name != "production" || production.Version != "v1.0.0" || production.Behind == nil || *production.Behind != 1 ||
		production.RunURL != "https://github.com/octo/shop/actions/runs/13" {
		t.Errorf("production: %+v", production)
	}
	if staging.Name != "staging" || staging.Version != "v1.0.1" || staging.Behind == nil || *staging.Behind != 0 ||
		staging.Short != hexSHA(1)[:7] || staging.CommitURL != "https://github.com/octo/shop/commit/"+hexSHA(1) {
		t.Errorf("staging: %+v", staging)
	}
	if len(got.Trail) != 2 || got.Trail[0].SHA != hexSHA(1) || got.Trail[1].SHA != hexSHA(2) {
		t.Fatalf("trail: %s", rec.Body.String())
	}
	if len(got.Trail[0].Steps) != 3 || got.Trail[0].Steps[0].Label != "Test" || got.Trail[0].Steps[1].Label != "deploy staging" ||
		got.Trail[0].Steps[2].Label != "deploy production" || got.Trail[0].Steps[2].RunURL != "https://github.com/octo/shop/actions/runs/13" {
		t.Errorf("first row: %+v", got.Trail[0])
	}
	if len(got.Trail[1].Steps) != 1 || got.Trail[1].Steps[0].Label != "deploy (unknown environment)" {
		t.Errorf("second row: %+v", got.Trail[1])
	}

	// A run list GitHub cannot give is a 502 here, the way the App page does it.
	e2 := newButtonEnv(t)
	e2.fake.mu.Lock()
	e2.fake.wideRunsStatus = http.StatusInternalServerError
	e2.fake.mu.Unlock()
	want(t, e2.a.do("GET", "/api/apps/1/versions", e2.viewer, nil), http.StatusBadGateway)
}

func TestTheCardShowsTheEnvironmentsAndSurvivesAFailedRunListRead(t *testing.T) {
	type card struct {
		Error        string     `json:"error"`
		Runs         []struct{} `json:"runs"`
		Environments []struct {
			Name    string `json:"name"`
			Version string `json:"version"`
			Behind  *int   `json:"behind"`
		} `json:"environments"`
	}
	read := func(e *buttonEnv) card {
		t.Helper()
		rec := e.a.do("GET", "/api/apps", e.viewer, nil)
		want(t, rec, http.StatusOK)
		var answer struct {
			Apps []card `json:"apps"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || len(answer.Apps) != 1 {
			t.Fatalf("overview: %s (%v)", rec.Body.String(), err)
		}
		return answer.Apps[0]
	}

	e := newButtonEnv(t)
	e.fake.mu.Lock()
	e.fake.runsJSON = versionRuns()
	e.fake.mu.Unlock()
	got := read(e)
	if got.Error != "" || len(got.Environments) != 2 || got.Environments[0].Name != "production" || got.Environments[1].Name != "staging" ||
		got.Environments[0].Behind == nil || *got.Environments[0].Behind != 1 {
		t.Errorf("card: %+v", got)
	}

	// The wide read fails: the card still answers with its runs, and has no line.
	e = newButtonEnv(t)
	e.fake.mu.Lock()
	e.fake.runsJSON = versionRuns()
	e.fake.wideRunsStatus = http.StatusInternalServerError
	e.fake.mu.Unlock()
	got = read(e)
	if got.Error != "" || len(got.Runs) == 0 || len(got.Environments) != 0 {
		t.Errorf("card after a failed read: %+v", got)
	}
}
