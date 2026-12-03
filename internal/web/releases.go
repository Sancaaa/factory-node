package web

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"factory-node/internal/github"
	"factory-node/internal/store"
)

// Releases (FN4): reading them is part of the pages (apps.go), and downloading
// a file is one route. Both are ActionView: a viewer is exactly a tester who
// has no GitHub login (OD-28), so no new action was needed.

// releasesOf reads an app's releases for a page. A release list that cannot be
// read must not fail the whole page: it comes back empty with a sentence.
func (s *Server) releasesOf(app store.App) ([]github.Release, string) {
	releases, err := s.gh.Releases(app.Owner, app.Owner, app.Repo)
	if err == nil {
		return releases, ""
	}
	if isGitHubError(err) {
		return []github.Release{}, err.Error()
	}
	slog.Error("read the releases of "+app.Owner+"/"+app.Repo, "err", err)
	return []github.Release{}, "GitHub's answer could not be read."
}

// refusedByUs tells a download this tool declined (GitHub answered with the
// file itself, or with an address we do not accept) from one that failed.
func refusedByUs(err error) bool {
	var ge *github.Error
	return errors.As(err, &ge) && (ge.Status == http.StatusOK || (ge.Status >= 300 && ge.Status < 400))
}

// failDownload answers a download that did not happen, and writes it to
// History. message never holds the signed address: AssetLocation does not put
// it in its errors.
func (s *Server) failDownload(w http.ResponseWriter, r *http.Request, me store.User, target, result string, status int, message string) {
	s.record(r, me, "release.download", target, result, message)
	writeError(w, status, message)
}

// downloadAsset sends the browser to a release file on GitHub:
//
//  1. check the asset belongs to this app's repository (GitHub answers 404
//     for one of another repository), and learn its name for History;
//  2. ask GitHub for the file, without following its redirect (the token is
//     sent here, to api.github.com, and nowhere else);
//  3. answer the browser with a redirect to the short-lived address GitHub
//     gave. The file never crosses this server and the token never leaves it.
//
// The signed address is a credential while it lives, so it is neither written
// to History nor to the log.
func (s *Server) downloadAsset(w http.ResponseWriter, r *http.Request, me store.User) {
	app, ok := s.loadApp(w, r)
	if !ok {
		return
	}
	what := "release file " + app.Name

	id, err := strconv.ParseInt(r.PathValue("asset_id"), 10, 64)
	if err != nil || id < 1 {
		// The typed text is not written down: it may be anything.
		s.failDownload(w, r, me, what, store.ResultRefused, http.StatusBadRequest, "The file number must be a positive whole number.")
		return
	}
	target := what + " / file " + strconv.FormatInt(id, 10)

	name, err := s.gh.AssetName(app.Owner, app.Owner, app.Repo, id)
	if err != nil {
		var ge *github.Error
		switch {
		case errors.As(err, &ge) && ge.Status == http.StatusNotFound:
			s.failDownload(w, r, me, target, store.ResultRefused, http.StatusNotFound, "That file is not a release file of this app.")
		case isGitHubError(err):
			s.failDownload(w, r, me, target, store.ResultFailed, http.StatusBadGateway, err.Error())
		default:
			s.record(r, me, "release.download", target, store.ResultFailed, "an internal error")
			serverError(w, "read the release file", err)
		}
		return
	}
	target = what + " / " + name

	location, err := s.gh.AssetLocation(app.Owner, app.Owner, app.Repo, id)
	if err != nil {
		switch {
		case refusedByUs(err):
			s.failDownload(w, r, me, target, store.ResultRefused, http.StatusBadGateway, err.Error())
		case isGitHubError(err):
			s.failDownload(w, r, me, target, store.ResultFailed, http.StatusBadGateway, err.Error())
		default:
			s.record(r, me, "release.download", target, store.ResultFailed, "an internal error")
			serverError(w, "ask GitHub for the release file", err)
		}
		return
	}

	s.record(r, me, "release.download", target, store.ResultOK, "sent to GitHub's short-lived download address")
	// The address stops working within minutes: it must not be stored by the
	// browser or a cache, nor offered again later.
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, location, http.StatusFound)
}
