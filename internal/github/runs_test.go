package github

import (
	"net/http"
	"testing"
)

func TestLatestPerWorkflowKeepsTheNewestOfEach(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"total_count":4,"workflow_runs":[
			{"id":4,"name":"Test","workflow_id":10,"status":"in_progress","conclusion":null,"head_branch":"main","html_url":"https://github.com/octo/shop/actions/runs/4","created_at":"2026-12-03T10:00:00Z"},
			{"id":3,"name":"Deploy","workflow_id":20,"status":"completed","conclusion":"success","head_branch":"main","html_url":"https://evil.example/phish","created_at":"2026-12-03T09:00:00Z"},
			{"id":2,"name":"Test","workflow_id":10,"status":"completed","conclusion":"failure","head_branch":"main","html_url":"https://github.com/octo/shop/actions/runs/2","created_at":"2026-12-03T08:00:00Z"},
			{"id":1,"name":"Deploy","workflow_id":20,"status":"completed","conclusion":"success","head_branch":"main","html_url":"https://github.com/octo/shop/actions/runs/1","created_at":"2026-12-03T07:00:00Z"}
		]}`))
	})
	c, _ := newTestClient(t, f)

	runs, err := c.LatestPerWorkflow("octo", "octo", "shop", "feature/a b")
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 2 || runs[0].ID != 4 || runs[1].ID != 3 {
		t.Fatalf("runs: %+v, want runs 4 and 3", runs)
	}
	if runs[0].Conclusion != "" || runs[0].Status != "in_progress" {
		t.Errorf("a run in progress: %+v", runs[0])
	}
	if runs[1].HTMLURL != "" {
		t.Errorf("a link off github.com was kept: %q", runs[1].HTMLURL)
	}
	if runs[0].HTMLURL != "https://github.com/octo/shop/actions/runs/4" {
		t.Errorf("a github.com link was lost: %q", runs[0].HTMLURL)
	}

	u := f.requests[0].URL
	if u.Path != "/repos/octo/shop/actions/runs" || u.Query().Get("branch") != "feature/a b" || u.Query().Get("per_page") != "30" {
		t.Errorf("address %s", u)
	}
}

func TestRunsChoosesTheAddressByWorkflowAndBranch(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"workflow_runs":[]}`)) })
	c, _ := newTestClient(t, f)

	c.Runs("octo", "octo", "shop", 0, "", 20)
	c.Runs("octo", "octo", "shop", 77, "main", 20)

	if got := f.requests[0].URL.String(); got != "/repos/octo/shop/actions/runs?per_page=20" {
		t.Errorf("all runs: %s", got)
	}
	if got := f.requests[1].URL.String(); got != "/repos/octo/shop/actions/workflows/77/runs?per_page=20&branch=main" {
		t.Errorf("one workflow and branch: %s", got)
	}
}

func TestRepoAndWorkflowsAreReadAndPartsAreEscaped(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/octo/shop" {
			w.Write([]byte(`{"full_name":"octo/shop","default_branch":"trunk"}`))
			return
		}
		w.Write([]byte(`{"workflows":[{"id":5,"name":"Test"}]}`))
	})
	c, _ := newTestClient(t, f)

	repo, err := c.GetRepo("octo", "octo", "shop")
	if err != nil || repo.DefaultBranch != "trunk" {
		t.Errorf("repo: %+v, %v", repo, err)
	}
	flows, err := c.Workflows("octo", "octo", "shop")
	if err != nil || len(flows) != 1 || flows[0].ID != 5 || flows[0].Name != "Test" {
		t.Errorf("workflows: %+v, %v", flows, err)
	}

	// Even input that slipped past validation cannot add path segments.
	c.GetRepo("octo", "octo", "a/../b")
	if got := f.requests[len(f.requests)-1].URL.EscapedPath(); got != "/repos/octo/a%2F..%2Fb" {
		t.Errorf("escaped path = %q", got)
	}
}
