package github

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestRepoSecretsReadsNamesAndDatesAndNothingElse(t *testing.T) {
	// A "value" field never comes from GitHub, but if it did, it must not get anywhere.
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"total_count":2,"secrets":[
			{"name":"DEPLOY_KEY","created_at":"2026-01-01T00:00:00Z","updated_at":"2026-06-01T12:30:00Z","value":"TOPSECRET"},
			{"name":"` + strings.Repeat("N", maxShortText+5) + `","updated_at":"2026-12-01T00:00:00+02:00"}
		]}`))
	})
	c, _ := newTestClient(t, f)

	secrets, total, err := c.RepoSecrets("octo", "octo", "shop")
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(secrets) != 2 {
		t.Fatalf("total %d, %d secrets", total, len(secrets))
	}
	if secrets[0].Name != "DEPLOY_KEY" || !secrets[0].UpdatedAt.Equal(time.Date(2026, 6, 1, 12, 30, 0, 0, time.UTC)) {
		t.Errorf("first secret: %+v", secrets[0])
	}
	if got := []rune(secrets[1].Name); len(got) != maxShortText+1 || got[len(got)-1] != '…' {
		t.Errorf("a long name was not cut: %d characters", len(got))
	}
	if strings.Contains(strings.Join([]string{secrets[0].Name, secrets[1].Name}, " "), "TOPSECRET") {
		t.Error("a value reached a Secret")
	}

	// Only a GET of the list is ever made.
	for _, r := range f.requests {
		if r.Method != http.MethodGet || r.URL.Path != "/repos/octo/shop/actions/secrets" || r.URL.RawQuery != "per_page=100" {
			t.Errorf("unexpected call: %s %s", r.Method, r.URL)
		}
	}
	if len(f.requests) != 1 {
		t.Errorf("%d requests, want 1", len(f.requests))
	}
}

func TestRepoSecretsPassesTheTotalThroughWhenThereAreMoreThanAreShown(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"total_count":250,"secrets":[{"name":"A","updated_at":"2026-06-01T00:00:00Z"}]}`))
	})
	c, _ := newTestClient(t, f)

	secrets, total, err := c.RepoSecrets("octo", "octo", "shop")
	if err != nil || total != 250 || len(secrets) != 1 {
		t.Fatalf("total %d, %d secrets, %v", total, len(secrets), err)
	}
}

func TestRepoSecretsTurnsA403IntoTheHintAndKeepsOtherFailures(t *testing.T) {
	status := http.StatusForbidden
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		w.Write([]byte(`{"message":"Resource not accessible by personal access token"}`))
	})
	c, _ := newTestClient(t, f)

	_, _, err := c.RepoSecrets("octo", "octo", "shop")
	var ge *Error
	if !errors.As(err, &ge) || ge.Status != http.StatusForbidden ||
		ge.Message != "The token of octo cannot read secret names: add Secrets: read-only to it on GitHub." {
		t.Fatalf("a 403: %v", err)
	}

	// Another failure keeps the general sentence.
	status = http.StatusInternalServerError
	c.ClearAccount("octo")
	_, _, err = c.RepoSecrets("octo", "octo", "shop")
	if !errors.As(err, &ge) || ge.Status != http.StatusInternalServerError || strings.Contains(ge.Message, "Secrets") {
		t.Errorf("a 500: %v", err)
	}
}

func TestRepoSecretsRefusesABadDateWithoutPanicking(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"total_count":1,"secrets":[{"name":"A","updated_at":"yesterday"}]}`))
	})
	c, _ := newTestClient(t, f)

	if _, _, err := c.RepoSecrets("octo", "octo", "shop"); err == nil {
		t.Error("a bad updated_at was accepted")
	}
}
