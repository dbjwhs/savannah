// version.go: which build is running, on the board's header.
//
// The dash asks the savannah binary that started it once, at start
// (`savannah --version --json`): savannah's version and git commit, the
// commit of the song it links, and whether the checkout has moved since the
// binaries were built. The header ends with the short form, dim:
//
//	v0.1.0 b815b01 · song 1.0.0 960df06
//
// with "-dirty" after a commit built from changed files and a yellow
// "rebuild" when the checkout is newer than the build (the Python tools run
// from the checkout, the binaries do not). The line is also written to the
// log once, so a log excerpt says which build wrote it. A savannah too old
// to know --version, or none at all, leaves the header as it was.

package main

import (
	"log/slog"

	tea "github.com/charmbracelet/bubbletea"
)

// buildStamp is one half of `savannah --version --json`.
type buildStamp struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Date    string `json:"date"`
	Dirty   bool   `json:"dirty"`
}

// versionReport is `savannah --version --json`.
type versionReport struct {
	Savannah buildStamp `json:"savannah"`
	Song     buildStamp `json:"song"`
	SongPin  string     `json:"song_pin"`
	OffPin   bool       `json:"off_pin"`
	Checkout string     `json:"checkout"`
	Stale    bool       `json:"stale"`
}

type versionMsg struct {
	report versionReport
	err    string
}

func versionArgs() []string { return []string{"--version", "--json"} }

// versionCmd reads the build once; the board never asks again.
func (m model) versionCmd() tea.Cmd {
	bin := m.bin
	return func() tea.Msg {
		r, errText := runJSON[versionReport](run, bin, versionArgs(), "savannah --version printed no report")
		return versionMsg{report: r, err: errText}
	}
}

// commitLabel is a stamp's commit as the header shows it.
func commitLabel(b buildStamp) string {
	switch {
	case b.Commit == "":
		return "no commit"
	case b.Dirty:
		return b.Commit + "-dirty"
	}
	return b.Commit
}

// versionLabel is the header's short form, "" when nothing is known.
func versionLabel(r versionReport) string {
	if r.Savannah.Version == "" {
		return ""
	}
	song := commitLabel(r.Song)
	if r.Song.Version != "" {
		song = r.Song.Version + " " + song
	}
	return "v" + r.Savannah.Version + " " + commitLabel(r.Savannah) + " · song " + song
}

func (m model) updateVersion(msg versionMsg) (tea.Model, tea.Cmd) {
	if msg.err != "" {
		slog.Warn("version unknown", "err", msg.err)
		return m, nil
	}
	m.version, m.versionStale = versionLabel(msg.report), msg.report.Stale
	slog.Info("version", "savannah", msg.report.Savannah.Version, "commit", commitLabel(msg.report.Savannah),
		"song", msg.report.Song.Version, "song_commit", commitLabel(msg.report.Song),
		"checkout", msg.report.Checkout, "stale", msg.report.Stale, "off_pin", msg.report.OffPin)
	return m, nil
}

// versionDeco is what the header line ends with: the build, dim, and a
// yellow "rebuild" when the checkout has moved past it.
func (m model) versionDeco() string {
	if m.version == "" {
		return ""
	}
	deco := "   " + helpStyle.Render(m.version)
	if m.versionStale {
		deco += " " + warnStyle.Render("rebuild")
	}
	return deco
}
