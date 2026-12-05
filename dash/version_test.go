package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// The header ends with the build once `savannah --version --json` has
// answered, and is as it always was until then or when it cannot.
func TestVersionOnTheHeader(t *testing.T) {
	m := testBoard(t, opts{autoname: -1}, sized(160, 30))
	before := m.headerLine()
	if strings.Contains(before, "song") {
		t.Fatalf("no version is known yet: %q", before)
	}
	var r versionReport
	text := `{"savannah":{"version":"0.1.0","commit":"b815b01","date":"2026-12-04","dirty":false},` +
		`"song":{"version":"1.0.0","commit":"db5d9eb","date":"2026-11-26","dirty":true},` +
		`"song_pin":"db5d9eb6","off_pin":false,"checkout":"b815b01","stale":false}`
	if err := json.Unmarshal([]byte(text), &r); err != nil {
		t.Fatal(err)
	}
	m, _ = send(m, versionMsg{report: r})
	if got := m.headerLine(); !strings.HasSuffix(got, "v0.1.0 b815b01 · song 1.0.0 db5d9eb-dirty") {
		t.Errorf("header with a version: %q", got)
	}
	r.Stale = true
	m, _ = send(m, versionMsg{report: r})
	if got := m.headerLine(); !strings.HasSuffix(got, "song 1.0.0 db5d9eb-dirty rebuild") {
		t.Errorf("a checkout past the build says rebuild: %q", got)
	}

	// A savannah that does not know --version changes nothing.
	old := testBoard(t, opts{autoname: -1}, sized(160, 30))
	old, _ = send(old, versionMsg{err: "exit status 2"})
	if got := old.headerLine(); strings.Contains(got, "song") || strings.Contains(got, "v0.1.0") {
		t.Errorf("an unknown version leaves the header alone: %q", got)
	}
	if got := versionLabel(versionReport{}); got != "" {
		t.Errorf("empty report: %q", got)
	}
	if got := versionLabel(versionReport{Savannah: buildStamp{Version: "0.1.0"}, Song: buildStamp{Version: "1.0.0"}}); got != "v0.1.0 no commit · song 1.0.0 no commit" {
		t.Errorf("a build outside git: %q", got)
	}
	if got := strings.Join(versionArgs(), " "); got != "--version --json" {
		t.Errorf("argv: %q", got)
	}
}
