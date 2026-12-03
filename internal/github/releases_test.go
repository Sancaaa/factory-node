package github

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

const goodDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestReleasesSkipDraftsKeepDigestsCutNotesAndBlankForeignLinks(t *testing.T) {
	longNotes := strings.Repeat("é", maxNotes+50)
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[
			{"tag_name":"v1.1.0","name":"","draft":true,"html_url":"https://github.com/octo/shop/releases/tag/v1.1.0","assets":[]},
			{"tag_name":"v1.0.1","name":"Second","draft":false,"prerelease":true,"published_at":"2026-12-03T10:00:00Z",
			 "html_url":"https://evil.example/phish","body":"` + longNotes + `",
			 "assets":[{"id":5,"name":"shop.apk","size":1234,"digest":"` + goodDigest + `"},
			           {"id":6,"name":"old.zip","size":9,"digest":null},
			           {"id":7,"name":"odd.bin","size":9,"digest":"md5:abc"}]},
			{"tag_name":"v1.0.0","draft":false,"html_url":"https://github.com/octo/shop/releases/tag/v1.0.0","body":"line one\r\nline two","assets":[]}
		]`))
	})
	c, _ := newTestClient(t, f)

	releases, err := c.Releases("octo", "octo", "shop")
	if err != nil {
		t.Fatal(err)
	}
	if got := f.requests[0].URL.String(); got != "/repos/octo/shop/releases?per_page=10" {
		t.Errorf("address %s", got)
	}
	if len(releases) != 2 || releases[0].Tag != "v1.0.1" || releases[1].Tag != "v1.0.0" {
		t.Fatalf("releases: %+v, want v1.0.1 and v1.0.0 (the draft left out)", releases)
	}

	r := releases[0]
	if !r.Prerelease || r.Name != "Second" || r.PublishedAt != "2026-12-03T10:00:00Z" {
		t.Errorf("fields: %+v", r)
	}
	if r.URL != "" {
		t.Errorf("a link off github.com was kept: %q", r.URL)
	}
	if got := []rune(r.Notes); len(got) != maxNotes+1 || got[len(got)-1] != '…' {
		t.Errorf("notes are %d characters, want %d and a cut mark", len(got), maxNotes+1)
	}
	if len(r.Assets) != 3 || r.Assets[0].ID != 5 || r.Assets[0].Size != 1234 || r.Assets[0].SHA256 != strings.TrimPrefix(goodDigest, "sha256:") {
		t.Errorf("assets: %+v", r.Assets)
	}
	if r.Assets[1].SHA256 != "" || r.Assets[2].SHA256 != "" {
		t.Errorf("a missing or non-SHA-256 digest became %q and %q", r.Assets[1].SHA256, r.Assets[2].SHA256)
	}

	if releases[1].URL != "https://github.com/octo/shop/releases/tag/v1.0.0" || releases[1].Notes != "line one\nline two" {
		t.Errorf("second release: %+v", releases[1])
	}
}

func TestAssetLocationDoesNotFollowTheRedirectAndAsksForOctetStream(t *testing.T) {
	signed := "https://objects.githubusercontent.com/file?X-Amz-Signature=SECRET"
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", signed)
		w.WriteHeader(http.StatusFound)
	})
	c, _ := newTestClient(t, f)

	got, err := c.AssetLocation("octo", "octo", "shop", 5)
	if err != nil || got != signed {
		t.Fatalf("location %q, %v", got, err)
	}
	if len(f.requests) != 1 {
		t.Fatalf("%d requests: the redirect was followed?", len(f.requests))
	}
	r := f.requests[0]
	if r.URL.Path != "/repos/octo/shop/releases/assets/5" || r.Header.Get("Accept") != "application/octet-stream" ||
		r.Header.Get("Authorization") != "Bearer "+fakeToken {
		t.Errorf("request %s, Accept %q", r.URL, r.Header.Get("Accept"))
	}
}

func TestAssetLocationRefusesWhatIsNotAGitHubAddress(t *testing.T) {
	for _, location := range []string{
		"https://evil.example/file",
		"https://github.com.evil.example/file",
		"https://evilgithubusercontent.com/file",
		"http://objects.githubusercontent.com/file",
		"https://user@objects.githubusercontent.com/file",
		"https://objects.githubusercontent.com:8443/file",
		"/relative/path",
		"",
	} {
		f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusFound)
		})
		c, _ := newTestClient(t, f)
		got, err := c.AssetLocation("octo", "octo", "shop", 5)
		var apiErr *Error
		if got != "" || !errors.As(err, &apiErr) {
			t.Errorf("%q was accepted: %q, %v", location, got, err)
		} else if location != "" && strings.Contains(apiErr.Message, location) {
			t.Errorf("the refusal repeats the address: %s", apiErr.Message)
		}
	}

	for _, location := range []string{
		"https://github.com/octo/shop/releases/download/v1/a.apk",
		"https://release-assets.githubusercontent.com/x",
		"https://objects.github.com/x",
	} {
		if !safeDownloadURL(location) {
			t.Errorf("%q was refused", location)
		}
	}
}

func TestAssetLocationRefusesABodyAnswer(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("the whole apk")) })
	c, _ := newTestClient(t, f)
	got, err := c.AssetLocation("octo", "octo", "shop", 5)
	var apiErr *Error
	if got != "" || !errors.As(err, &apiErr) || apiErr.Status != http.StatusOK {
		t.Errorf("a 200 body: %q, %v", got, err)
	}
}

func TestAssetNameChecksTheIDAndPassesA404On(t *testing.T) {
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/octo/shop/releases/assets/5" {
			w.Write([]byte(`{"id":5,"name":"shop.apk"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	c, _ := newTestClient(t, f)

	if name, err := c.AssetName("octo", "octo", "shop", 5); err != nil || name != "shop.apk" {
		t.Errorf("name %q, %v", name, err)
	}
	_, err := c.AssetName("octo", "octo", "shop", 6)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusNotFound {
		t.Errorf("an unknown asset: %v", err)
	}
}
