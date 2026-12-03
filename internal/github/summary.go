package github

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"
)

// Security summaries (FN5): each scan job of an app uploads an artifact with one
// small summary.json (the format is in docs/conventions.md). The counting is
// done in CI, so this file only reads numbers and checks them.
//
// The artifact is untrusted data, like everything from GitHub: it is size
// limited at every step, parsed strictly, and a bad one is refused with a
// sentence instead of being half used.

// SummaryTools are the tools the summaries may come from, in the order the page
// shows them.
var SummaryTools = []string{"gitleaks", "trivy-fs", "trivy-image", "android-lint"}

// maxSummaryJSON is the most that is read of summary.json once the zip is open.
// A zip can be a few kilobytes that unpack to gigabytes (a zip bomb); reading
// through this limit is what stops that, whatever the zip claims about itself.
const maxSummaryJSON = 64 << 10

// Summary is what a scan job found, as the page shows it.
type Summary struct {
	Tool              string
	Target            string
	Commit            string
	ScannedAt         time.Time
	Critical          int
	High              int
	Medium            int
	Low               int
	Ignored           int
	IgnoredExpiring7d int
}

// SecuritySummary is a Summary plus what the artifact list said about where it
// came from.
type SecuritySummary struct {
	Summary
	ArtifactID int64
	Branch     string
}

// summaryEntry is what the memory cache holds for one repository and tool: the
// artifact it is about, and either its summary or why it was refused. An
// artifact never changes, so this is true for as long as it is the newest.
type summaryEntry struct {
	artifactID int64
	summary    Summary
	refused    *Refused
}

// refuse makes a Refused with a fixed sentence.
func refuse(message string) *Refused { return &Refused{Message: message} }

// SecuritySummary returns the summary of the newest artifact of this tool.
//
//   - found is false when there is no artifact (or it has expired): the page
//     says "no summary yet".
//   - A *Refused error means the artifact is there but cannot be used.
//   - Any other error is GitHub's (or the network's), and is not remembered:
//     the next call tries again.
//
// When the newest artifact is the one already read, nothing is downloaded. The
// cache has one entry for each repository and tool, replaced when a newer
// artifact arrives, so it cannot grow.
func (c *Client) SecuritySummary(account, owner, repo, tool string) (sum SecuritySummary, found bool, err error) {
	art, err := c.LatestArtifact(account, owner, repo, artifactPrefix+tool)
	if err != nil {
		return SecuritySummary{}, false, err
	}
	if art == nil {
		return SecuritySummary{}, false, nil
	}

	key := strings.ToLower(owner+"/"+repo) + " " + tool
	c.mu.Lock()
	entry := c.summaries[key]
	c.mu.Unlock()

	if entry == nil || entry.artifactID != art.ID {
		entry = &summaryEntry{artifactID: art.ID}
		summary, err := c.downloadSummary(account, owner, repo, art, tool)
		var refused *Refused
		switch {
		case errors.As(err, &refused):
			entry.refused = refused
			// Once per artifact: the entry below is what stops the repeats.
			slog.Warn("security summary refused", "repo", owner+"/"+repo, "tool", tool, "artifact", art.ID, "reason", refused.Message)
		case err != nil:
			return SecuritySummary{}, false, err
		default:
			entry.summary = summary
		}
		c.mu.Lock()
		if c.summaries == nil {
			c.summaries = map[string]*summaryEntry{}
		}
		c.summaries[key] = entry
		c.mu.Unlock()
	}

	if entry.refused != nil {
		return SecuritySummary{}, false, entry.refused
	}
	return SecuritySummary{Summary: entry.summary, ArtifactID: art.ID, Branch: art.Branch}, true, nil
}

// downloadSummary gets the zip of the artifact and reads the summary from it.
func (c *Client) downloadSummary(account, owner, repo string, art *Artifact, tool string) (Summary, error) {
	// The list says how big it is: a big one is not even downloaded.
	if art.Size > maxSummaryZip {
		return Summary{}, refuse("summary is larger than 1 MB")
	}
	data, err := c.artifactZip(account, owner, repo, art.ID)
	if err != nil {
		return Summary{}, err
	}
	return ReadSummaryZip(data, tool)
}

// ReadSummaryZip opens the zip of an artifact, finds summary.json in it and
// parses it. Every failure is a *Refused. tool is the tool the artifact is
// named for: the summary must say the same.
func ReadSummaryZip(data []byte, tool string) (Summary, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return Summary{}, refuse("the artifact is not a zip file")
	}
	var file *zip.File
	for _, f := range zr.File {
		if f.Name == "summary.json" {
			file = f
			break
		}
	}
	if file == nil {
		return Summary{}, refuse("the artifact has no summary.json")
	}
	rc, err := file.Open()
	if err != nil {
		return Summary{}, refuse("summary.json cannot be opened in the zip")
	}
	defer rc.Close()

	text, err := io.ReadAll(io.LimitReader(rc, maxSummaryJSON+1))
	if err != nil {
		return Summary{}, refuse("summary.json cannot be read from the zip")
	}
	if len(text) > maxSummaryJSON {
		return Summary{}, refuse("summary.json is larger than 64 KB")
	}
	return ParseSummary(text, tool)
}

// ParseSummary checks summary.json field by field. Everything is required, and
// nothing unknown is allowed: a summary that is not exactly the documented
// format is refused, so a typo in a scan job shows up instead of showing zeros.
func ParseSummary(text []byte, tool string) (Summary, error) {
	// Pointers, so a field that is missing can be told from a zero.
	var raw struct {
		Schema    *int    `json:"schema"`
		Tool      *string `json:"tool"`
		Target    *string `json:"target"`
		Commit    *string `json:"commit"`
		ScannedAt *string `json:"scanned_at"`
		Counts    *struct {
			Critical *int `json:"critical"`
			High     *int `json:"high"`
			Medium   *int `json:"medium"`
			Low      *int `json:"low"`
		} `json:"counts"`
		Ignored           *int `json:"ignored"`
		IgnoredExpiring7d *int `json:"ignored_expiring_7d"`
	}

	dec := json.NewDecoder(bytes.NewReader(text))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		// A field of the wrong kind: said without Go's own wording, which names
		// the Go types.
		var wrongType *json.UnmarshalTypeError
		if errors.As(err, &wrongType) {
			what := "the document"
			if wrongType.Field != "" {
				what = wrongType.Field
			}
			return Summary{}, refuse("summary.json: " + cleanDetail(what) + " has the wrong type (" + cleanDetail(wrongType.Value) + " given)")
		}
		// Others (a syntax error, an unknown field) are short and plain.
		return Summary{}, refuse("summary.json: " + cleanDetail(strings.TrimPrefix(err.Error(), "json: ")))
	}
	// Whatever follows the object (a second object, or garbage) is refused: it
	// would be read by nobody, and a summary should be exactly one thing.
	if _, err := dec.Token(); err != io.EOF {
		return Summary{}, refuse("summary.json: there is more after the object")
	}

	switch {
	case raw.Schema == nil:
		return Summary{}, missing("schema")
	case raw.Tool == nil:
		return Summary{}, missing("tool")
	case raw.Target == nil:
		return Summary{}, missing("target")
	case raw.Commit == nil:
		return Summary{}, missing("commit")
	case raw.ScannedAt == nil:
		return Summary{}, missing("scanned_at")
	case raw.Counts == nil:
		return Summary{}, missing("counts")
	case raw.Counts.Critical == nil:
		return Summary{}, missing("counts.critical")
	case raw.Counts.High == nil:
		return Summary{}, missing("counts.high")
	case raw.Counts.Medium == nil:
		return Summary{}, missing("counts.medium")
	case raw.Counts.Low == nil:
		return Summary{}, missing("counts.low")
	case raw.Ignored == nil:
		return Summary{}, missing("ignored")
	case raw.IgnoredExpiring7d == nil:
		return Summary{}, missing("ignored_expiring_7d")
	}

	if *raw.Schema != 1 {
		return Summary{}, refuse(fmt.Sprintf("summary.json: schema is %d, this tool reads schema 1", *raw.Schema))
	}
	if !knownTool(*raw.Tool) {
		return Summary{}, refuse("summary.json: unknown tool \"" + cleanDetail(*raw.Tool) + "\"")
	}
	if *raw.Tool != tool {
		return Summary{}, refuse("summary.json: the tool is \"" + *raw.Tool + "\" but the artifact is for \"" + tool + "\"")
	}
	for _, number := range []struct {
		name  string
		value int
	}{
		{"counts.critical", *raw.Counts.Critical}, {"counts.high", *raw.Counts.High},
		{"counts.medium", *raw.Counts.Medium}, {"counts.low", *raw.Counts.Low},
		{"ignored", *raw.Ignored}, {"ignored_expiring_7d", *raw.IgnoredExpiring7d},
	} {
		if number.value < 0 {
			return Summary{}, refuse("summary.json: " + number.name + " is negative")
		}
	}
	scanned, err := time.Parse(time.RFC3339, *raw.ScannedAt)
	if err != nil {
		return Summary{}, refuse("summary.json: scanned_at is not a date and time like 2026-12-05T02:00:00Z")
	}

	return Summary{
		Tool:              *raw.Tool,
		Target:            cutText(cleanDetail(*raw.Target), maxShortText),
		Commit:            cutText(cleanDetail(*raw.Commit), maxShortText),
		ScannedAt:         scanned,
		Critical:          *raw.Counts.Critical,
		High:              *raw.Counts.High,
		Medium:            *raw.Counts.Medium,
		Low:               *raw.Counts.Low,
		Ignored:           *raw.Ignored,
		IgnoredExpiring7d: *raw.IgnoredExpiring7d,
	}, nil
}

func missing(field string) *Refused {
	return refuse("summary.json: " + field + " is missing")
}

func knownTool(tool string) bool {
	for _, t := range SummaryTools {
		if t == tool {
			return true
		}
	}
	return false
}
