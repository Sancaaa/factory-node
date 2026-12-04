package web

import (
	"encoding/json"
	"net/http"
	"testing"

	"factory-node/internal/store"
)

// meLinks reads the links that /api/me hands to the page.
func meLinks(t *testing.T, a *testApp, cookie *http.Cookie) map[string]string {
	t.Helper()
	rec := a.do("GET", "/api/me", cookie, nil)
	want(t, rec, http.StatusOK)
	var got struct {
		Links map[string]string `json:"links"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got.Links
}

func TestAdminSavesDashboardLinks(t *testing.T) {
	a := newTestApp(t)
	_, admin := a.user("ada", store.RoleAdmin)

	if links := meLinks(t, a, admin); links == nil || len(links) != 0 {
		t.Fatalf("a new database has links %v, want {}", links)
	}

	rec := a.do("POST", "/api/settings/links", admin, map[string]string{
		"headnode_url":  "https://head.example.com/",
		"infra_url":     "https://infra.example.com",
		"orchestra_url": "",
	})
	want(t, rec, http.StatusOK)

	links := meLinks(t, a, admin)
	if len(links) != 2 || links["headnode_url"] != "https://head.example.com" || links["infra_url"] != "https://infra.example.com" {
		t.Errorf("links = %v, want the two that were set", links)
	}
	if !a.has("settings.links", store.ResultOK) {
		t.Error("the change is not in History")
	}

	// An empty text removes a link that was set.
	want(t, a.do("POST", "/api/settings/links", admin, map[string]string{
		"headnode_url": "", "infra_url": "https://infra.example.com", "orchestra_url": "",
	}), http.StatusOK)
	if links := meLinks(t, a, admin); len(links) != 1 {
		t.Errorf("links = %v, want only infra_url", links)
	}
}

func TestDashboardLinkMustBeHTTPS(t *testing.T) {
	a := newTestApp(t)
	_, admin := a.user("ada", store.RoleAdmin)

	for _, bad := range []string{"http://head.example.com", "javascript:alert(1)", "https://", "https://head.example.com?x=1"} {
		rec := a.do("POST", "/api/settings/links", admin, map[string]string{
			"headnode_url": bad, "infra_url": "https://infra.example.com", "orchestra_url": "",
		})
		want(t, rec, http.StatusBadRequest)
	}
	// Nothing was saved, not even the good address next to the bad one.
	if links := meLinks(t, a, admin); len(links) != 0 {
		t.Errorf("links = %v after refused saves, want none", links)
	}
}

func TestDashboardLinksNeedEveryKey(t *testing.T) {
	a := newTestApp(t)
	_, admin := a.user("ada", store.RoleAdmin)

	want(t, a.do("POST", "/api/settings/links", admin, map[string]string{
		"headnode_url": "https://head.example.com", "infra_url": "https://infra.example.com",
	}), http.StatusBadRequest)
	// An unknown key is refused too.
	want(t, a.do("POST", "/api/settings/links", admin, map[string]string{
		"headnode_url": "", "infra_url": "", "orchestra_url": "", "factory_url": "",
	}), http.StatusBadRequest)
	if links := meLinks(t, a, admin); len(links) != 0 {
		t.Errorf("links = %v after refused saves, want none", links)
	}
}

func TestOperatorCannotSaveDashboardLinks(t *testing.T) {
	a := newTestApp(t)
	_, operator := a.user("otto", store.RoleOperator)

	want(t, a.do("POST", "/api/settings/links", operator, map[string]string{
		"headnode_url": "", "infra_url": "", "orchestra_url": "",
	}), http.StatusForbidden)
}
