// work.go: the work-board half of the dash. Every key that acts on a work
// session (work/savannah_work.py: one iTerm2 tab per work item, Claude in a
// git worktree above a shell below) and the two screens behind them.
//
// The dash never touches a record, a worktree or a tab itself. Each action
// is one `savannah work <verb>` subprocess, the same CLI the owner types and
// the shim's work_* tools call, so the board can never disagree with the
// command line about what a session is:
//
//	Enter (empty)    work open <name> --json         focus the tab, or reopen it
//	Enter (text)     work say <name> -- <text>       type into its Claude
//	Ctrl-T, Enter    work note <name> -- <text>      append to notes.md
//	Ctrl-T on a      work adopt <name> --session=<id>  name the tab (it becomes a
//	  plain tab          [--title=<words>] --json     work session), then the note
//	Ctrl-R           work title <name> -- <words>    the title the board shows
//	                 work title <name> --clear       (the name stays; `work rename`
//	                                                 changes it); on a plain tab,
//	                 work adopt <name> --session=<id> [--title=<words>] --json
//	Shift-Up/Down    work move <name> --active|--later --rank=N  the section and
//	                                                 the order within it (order.go)
//	(rows, panel)    status.json, from `work status`  the tab's own progress
//	                                                 report (polling.go)
//	Ctrl-O           work output <name> --last 5     the last replies, refetched
//	(panel)          work output <name> --last 1     the highlighted row's last reply
//	Ctrl-X, Ctrl-X   work rm <name>                  close tab, remove worktree
//	Ctrl-D           work attach <name> --toggle --json  the tab into the board's
//	                                                 window, or out into its own;
//	                 work attach --session=<id> --toggle --json  on a plain tab
//	Ctrl-U           work scan --json                running Claude Code tabs with no
//	                                                 row are found and added
//	Ctrl-Y           work mode <name> review|coding  a review (the REVIEWS section,
//	                                                 review.go) or a coding session
//	Ctrl-N           work repos --json, then         the new-task dialog
//	                 work new <name> --repo=<path> [--prompt=<text>]
//	                          [--title=<words>] [--no-worktree] [--detach] --json
//	                 in review mode --mode=review [--target=<text>] where the
//	                 prompt would be
//	Ctrl-S           work snapshots/snapshot/restore --json  save and restore
//	                                                 (snapshot.go)
//	Ctrl-L           (reads the log file itself)     the board's log (logview.go)
//
// A name is typed as a name (fix-parser) or as words (Fix the parser): the
// words become the title the WORK column shows and the name is derived from
// them (fix-the-parser); the name stays the identifier everywhere else.
//
// Values travel in the `=` form or after `--`, so text that begins with "-"
// is never read as an option (the CLI's own rule). A failed command comes
// back as a message carrying the CLI's stderr, which already says why (a
// dirty worktree, a pane that is gone), so the status line just shows it.
//
// Stated limits: the prompt line is one line (a multi-line prompt goes in
// through the tab itself); output is the CLI's human rendering of the last
// five turns, polled every two seconds, not a live stream; a repo typed as
// a unique prefix of a listed name is taken as that repo, so a relative
// path that happens to prefix a repo name must be written with "./".

package main

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
)

const (
	outputTurns   = "5"             // `work output --last N` shown in the output view
	outputRefresh = 2 * time.Second // how often the output view refetches
	outputChrome  = 2               // header + help lines around the viewport
	statusClip    = 120             // runes of a CLI error kept on the status line
)

// Results of the work commands. err is "" on success, else the CLI's
// stderr (or the exec error) ready for the status line.
type workOpenMsg struct{ name, action, err string }
type workNewMsg struct{ name, err string }
type workAdoptMsg struct{ name, title, err string }

// workAttachMsg is the result of Ctrl-D. what is how the board names the
// tab (a work name, or "session <id>"); action is the CLI's word for which
// way the toggle went, "attached" or "detached".
type workAttachMsg struct{ what, action, err string }

// workScanMsg is the result of Ctrl-U (`work scan`): how many Claude Code
// sessions run and what the scan put on the board, by project.
type workScanMsg struct {
	running  int
	found    []string
	followed int // rows re-pointed at a conversation moved to a background job
	err      string
}
type reposMsg struct {
	info reposInfo
	err  string
}

// workOutputMsg carries one fetch of the output view; seq orphans fetches
// and ticks from an earlier view the same way tail.seq does for the tail.
type workOutputMsg struct {
	seq  int
	name string
	text string // stdout, or the CLI's stderr when it failed
}
type outputTick struct{ seq int }

// reposInfo mirrors `work repos --json`: the owner's folder of repos (the
// hub directory, "" when none is remembered), the repo names in it, and the
// scratch directory for tasks that belong to no repo ("" when none).
type reposInfo struct {
	Dir     string   `json:"dir"`
	Picked  string   `json:"picked"` // "given", "remembered" or "cwd"
	Repos   []string `json:"repos"`
	Scratch string   `json:"scratch"`
}

// workArgs builds `work <sub> [<name>] ...` argv for the savannah CLI.
func workArgs(sub, name string, rest ...string) []string {
	args := []string{"work", sub}
	if name != "" {
		args = append(args, name)
	}
	return append(args, rest...)
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return cliError(err)
}

func (m model) workOpenCmd(name string) tea.Cmd {
	bin, args := m.bin, workArgs("open", name, "--json")
	return func() tea.Msg {
		// Output that does not parse is still an open: the exit said so.
		r, errText := runJSON[struct {
			Action string `json:"action"`
		}](run, bin, args, "")
		if errText != "" {
			return workOpenMsg{name: name, err: errText}
		}
		if r.Action == "" {
			r.Action = "opened"
		}
		return workOpenMsg{name: name, action: r.Action}
	}
}

// The work verbs whose whole result is "it worked" or the CLI's refusal:
// the CLI's own subcommand names.
const (
	verbSay   = "say"
	verbNote  = "note"
	verbRm    = "rm"
	verbTitle = "title"
	verbMode  = "mode"
)

// workDoneMsg is the result of one of those verbs. text is what was said,
// noted or set as the title ("" for rm, and for a title cleared).
type workDoneMsg struct{ verb, name, text, err string }

// workVerbs is what the board says about a finished verb: the status
// line's words before the name on a refusal, the INFO record and the
// status line's words before the name on a success, and whether the
// records changed (the sessions are then read again at once). A title's
// success has its own words (updateWork).
var workVerbs = map[string]struct {
	refused, done, ok string
	reread            bool
}{
	verbSay:   {"say to ", "said", "said to ", false},
	verbNote:  {"note ", "noted", "noted ", false},
	verbRm:    {"rm ", "removed", "removed ", true},
	verbTitle: {"title ", "titled", "titled ", true},
	verbMode:  {"mode ", "mode set", "", true},
}

// titleArgs is the argv that sets a work session's title, or clears it when
// the text is empty. The name is untouched: `savannah work rename OLD NEW`
// is the CLI's own verb for that.
func titleArgs(name, text string) []string {
	if text == "" {
		return workArgs(verbTitle, name, "--clear")
	}
	return workArgs(verbTitle, name, "--", text)
}

// workVerbArgs is the exact argv of a verb: text travels after `--`.
func workVerbArgs(verb, name, text string) []string {
	switch verb {
	case verbRm:
		return workArgs(verbRm, name)
	case verbTitle:
		return titleArgs(name, text)
	case verbMode: // text is the kind, one of the CLI's two words
		return workArgs(verbMode, name, text)
	}
	return workArgs(verb, name, "--", text)
}

// workVerbCmd runs a verb as the CLI has it. A refusal is the CLI's to
// word (rm refuses a dirty worktree with its --force hint), and that
// refusal is exactly what the status line shows.
func (m model) workVerbCmd(verb, name, text string) tea.Cmd {
	bin, args := m.bin, workVerbArgs(verb, name, text)
	return func() tea.Msg {
		_, err := run(bin, args...)
		return workDoneMsg{verb: verb, name: name, text: text, err: errText(err)}
	}
}

// namedRecord is the record `work new` and `work adopt` print, as far as
// the board reads it: that it parses is the proof the session exists.
type namedRecord struct {
	Name string `json:"name"`
}

func (m model) workNewCmd(name string, args []string) tea.Cmd {
	bin := m.bin
	return func() tea.Msg {
		_, errText := runJSON[namedRecord](run, bin, args, "work new printed no record")
		return workNewMsg{name: name, err: errText}
	}
}

// adoptArgs is the exact argv that names a plain tab: the hook session id
// travels in the `=` form so an odd id can never read as an option.
func adoptArgs(name, sessionID, title string) []string {
	args := workArgs("adopt", name, "--session="+sessionID)
	if title != "" {
		args = append(args, "--title="+title)
	}
	return append(args, "--json")
}

// workAdoptCmd turns a plain tab into the work session <name> (no new tab:
// the record points at the tab's directory and Claude pane), titled when
// the owner typed words rather than a name.
func (m model) workAdoptCmd(name, sessionID, title string) tea.Cmd {
	bin, args := m.bin, adoptArgs(name, sessionID, title)
	return func() tea.Msg {
		_, errText := runJSON[namedRecord](run, bin, args, "work adopt printed no record")
		return workAdoptMsg{name: name, title: title, err: errText}
	}
}

// attachArgs is the exact argv of Ctrl-D: a work session by name, a plain
// tab by its hook session id in the `=` form.
func attachArgs(name, sessionID string) []string {
	if name != "" {
		return workArgs("attach", name, "--toggle", "--json")
	}
	return workArgs("attach", "", "--session="+sessionID, "--toggle", "--json")
}

// workAttachCmd moves a tab into the board's window or out into its own,
// whichever it is not already (`work attach --toggle`). Output that does
// not say which is an error: the status line must not guess.
func (m model) workAttachCmd(name, sessionID string) tea.Cmd {
	bin, args := m.bin, attachArgs(name, sessionID)
	what := name
	if what == "" {
		what = "session " + sessionID
	}
	return func() tea.Msg {
		r, errText := runJSON[struct {
			Action string `json:"action"`
		}](run, bin, args, "work attach did not say what it did")
		if errText == "" && r.Action != "attached" && r.Action != "detached" {
			errText = "work attach did not say what it did"
		}
		return workAttachMsg{what: what, action: r.Action, err: errText}
	}
}

// workScanCmd asks the CLI to find the running Claude Code tabs the board
// has no row for and to write their status files (savannah_scan.py).
func (m model) workScanCmd() tea.Cmd {
	bin, args := m.bin, workArgs("scan", "", "--json")
	return func() tea.Msg {
		r, errText := runJSON[struct {
			Running int `json:"running"`
			Found   []struct {
				Name    string `json:"name"`
				Project string `json:"project"`
			} `json:"found"`
			Followed []struct{} `json:"followed"`
		}](run, bin, args, "work scan printed no result")
		msg := workScanMsg{running: r.Running, followed: len(r.Followed), err: errText}
		for _, f := range r.Found {
			label := projectLabel(f.Project)
			if f.Name != "" {
				label = f.Name + " (" + label + ")"
			}
			msg.found = append(msg.found, label)
		}
		return msg
	}
}

func (m model) reposCmd() tea.Cmd {
	bin, args := m.bin, workArgs("repos", "", "--json")
	return func() tea.Msg {
		info, errText := runJSON[reposInfo](run, bin, args, "work repos printed no list")
		return reposMsg{info: info, err: errText}
	}
}

func (m model) workOutputCmd(seq int, name string) tea.Cmd {
	bin, args := m.bin, workArgs("output", name, "--last", outputTurns)
	return func() tea.Msg {
		out, err := poll(bin, args...)
		if err != nil {
			return workOutputMsg{seq: seq, name: name, text: cliError(err)}
		}
		return workOutputMsg{seq: seq, name: name, text: string(out)}
	}
}

func outputTickCmd(seq int) tea.Cmd {
	return tea.Tick(outputRefresh, func(time.Time) tea.Msg { return outputTick{seq: seq} })
}

// updateWork folds the work commands' results into the model. These arrive
// in any mode (a `new` can finish after Esc left the dialog), so each one
// checks where the user is now before touching a screen.
func (m model) updateWork(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case workOpenMsg:
		return m.workOpened(msg)
	case workDoneMsg:
		return m.workDone(msg)
	case workNewMsg:
		return m.workNewDone(msg)
	case workAdoptMsg:
		return m.workAdopted(msg)
	case workAttachMsg:
		return m.workAttached(msg)
	case workScanMsg:
		return m.workScanned(msg)
	case reposMsg:
		if m.mode == modeNew {
			m.nd.repos, m.nd.reposErr = msg.info, msg.err
		}
	case workOutputMsg:
		if m.mode == modeOutput && msg.seq == m.out.seq {
			m.out.text = msg.text
			m.refreshOutput()
		}
	case outputTick:
		if m.mode == modeOutput && msg.seq == m.out.seq {
			return m, tea.Batch(m.workOutputCmd(msg.seq, m.out.name), outputTickCmd(msg.seq))
		}
	}
	return m, nil
}

// workOpened is the result of `work open`: a tab made again means the
// sessions have changed.
func (m model) workOpened(msg workOpenMsg) (model, tea.Cmd) {
	if msg.err != "" {
		m.fail("open failed", "open "+msg.name, msg.err, "name", msg.name)
		return m, nil
	}
	slog.Info("open done", "name", msg.name, "action", msg.action)
	m.status = okStyle.Render(msg.action + " " + msg.name)
	if msg.action == "reopened" {
		return m, readSessionsCmd()
	}
	return m, nil
}

// workAttached is the result of Ctrl-D. The records do not change (a tab
// keeps its ids across windows), so nothing is read again.
func (m model) workAttached(msg workAttachMsg) (model, tea.Cmd) {
	if msg.err != "" {
		m.fail("attach failed", "move "+msg.what, msg.err, "what", msg.what)
		return m, nil
	}
	slog.Info(msg.action, "what", msg.what)
	where := " to this window"
	if msg.action == "detached" {
		where = " into its own window"
	}
	m.status = okStyle.Render(msg.action + " " + msg.what + where)
	return m, nil
}

// workScanned is the result of Ctrl-U: what the scan added, and the
// sessions read again so the new rows are there.
func (m model) workScanned(msg workScanMsg) (model, tea.Cmd) {
	switch {
	case msg.err != "":
		m.fail("scan failed", "scan", msg.err)
		return m, nil
	case len(msg.found) == 0 && msg.followed > 0:
		m.status = okStyle.Render(fmt.Sprintf("scan: re-pointed %d row%s at a conversation Claude Code moved to the background", msg.followed, plural(msg.followed)))
	case len(msg.found) == 0 && msg.running == 0:
		m.status = warnStyle.Render("scan: Claude Code lists no running session (its registry is empty or reads differently now)")
	case len(msg.found) == 0:
		m.status = okStyle.Render(fmt.Sprintf("scan: all %d running Claude Code session%s are on the board", msg.running, plural(msg.running)))
	default:
		m.status = okStyle.Render(fmt.Sprintf("scan: added %d tab%s: %s", len(msg.found), plural(len(msg.found)), strings.Join(msg.found, ", ")))
	}
	slog.Info("scan done", "running", msg.running, "found", len(msg.found))
	return m, readSessionsCmd()
}

// workDone is the result of say, note, rm or title (workVerbs). A title
// set or cleared ends the title prompt; refused, its text stays in the box
// so it is a one-edit fix.
func (m model) workDone(msg workDoneMsg) (model, tea.Cmd) {
	v := workVerbs[msg.verb]
	if msg.err != "" {
		m.fail(msg.verb+" failed", v.refused+msg.name, msg.err, "name", msg.name)
		return m, nil
	}
	switch {
	case msg.verb == verbMode && msg.text == kindReview:
		slog.Info(v.done, "name", msg.name, "kind", msg.text)
		m.status = okStyle.Render(msg.name + " is a review, in REVIEWS (Ctrl-Y again makes it a coding session)")
	case msg.verb == verbMode:
		slog.Info(v.done, "name", msg.name, "kind", msg.text)
		m.status = okStyle.Render(msg.name + " is a coding session again")
	case msg.verb != verbTitle:
		slog.Info(v.done, "name", msg.name)
		m.status = okStyle.Render(v.ok + msg.name)
	case msg.text == "":
		slog.Info("title cleared", "name", msg.name)
		m.status = okStyle.Render("cleared the title of " + msg.name)
	default:
		slog.Info(v.done, "name", msg.name, "title", msg.text)
		m.status = okStyle.Render(v.ok + msg.name + ": " + msg.text)
	}
	if msg.verb == verbTitle {
		if m.prompt.kind == promptTitle {
			m.prompt = promptState{}
		}
		m.input.SetValue("")
	}
	if v.reread {
		return m, readSessionsCmd()
	}
	return m, nil
}

// workNewDone is the result of `work new`. A refusal with the dialog still
// up goes into the dialog, which keeps what was typed so a typo is a
// one-field fix; success closes it.
func (m model) workNewDone(msg workNewMsg) (model, tea.Cmd) {
	switch {
	case msg.err != "" && m.mode == modeNew:
		slog.Warn("new failed", "name", msg.name, "err", msg.err)
		m.nd.busy = false
		m.nd.err = clip(msg.err)
		return m, nil
	case msg.err != "":
		m.fail("new failed", "new "+msg.name, msg.err, "name", msg.name)
		return m, nil
	case m.mode == modeNew:
		m.mode = modeBoard
		m.nd = newDialog{}
	}
	slog.Info("new done", "name", msg.name)
	m.status = okStyle.Render("opened " + msg.name)
	return m, readSessionsCmd()
}

// workAdopted is the result of `work adopt`. Refused, the name stays in the
// box so it is a one-edit fix. The adopt may be a drag's or Ctrl-P's
// (adoptForMove) with the prompt line on another job: only the naming
// prompt ends here, and only Ctrl-T's naming goes on to the note.
func (m model) workAdopted(msg workAdoptMsg) (model, tea.Cmd) {
	if msg.err != "" {
		m.fail("adopt failed", "name "+msg.name, msg.err, "name", msg.name)
		return m, nil
	}
	slog.Info("adopted", "name", msg.name, "title", msg.title)
	thenNote := m.prompt.kind == promptAdopt && m.prompt.thenNote
	if m.prompt.kind == promptAdopt {
		m.prompt = promptState{}
	}
	m.input.SetValue("")
	named := "named it " + msg.name
	if msg.title != "" {
		named += " (" + msg.title + ")"
	}
	if thenNote {
		m.setPrompt(promptState{kind: promptNote, target: msg.name}, noteStamp())
		m.status = okStyle.Render(named + "; now its note (Enter saves, Esc skips)")
	} else {
		m.status = okStyle.Render(named)
	}
	return m, readSessionsCmd()
}

type outputState struct {
	name   string
	seq    int // bumped on enter and leave; stale fetches and ticks are dropped
	text   string
	follow bool // stick to the bottom as new replies arrive
}

func (m model) enterOutput(name string) (model, tea.Cmd) {
	m.mode = modeOutput
	m.out = outputState{name: name, seq: m.out.seq + 1, follow: true, text: "fetching..."}
	m.vp = viewport.New(m.width, m.bodyHeight(outputChrome))
	m.refreshOutput()
	m.status = ""
	return m, tea.Batch(m.workOutputCmd(m.out.seq, name), outputTickCmd(m.out.seq))
}

func (m *model) leaveOutput() {
	m.mode = modeBoard
	m.out.seq++
}

func (m *model) refreshOutput() {
	m.vp.Width = m.width
	m.vp.Height = m.bodyHeight(outputChrome)
	m.vp.SetContent(wrapTo(stripCR(m.out.text), m.width))
	if m.out.follow {
		m.vp.GotoBottom()
	}
}

func (m model) updateOutputKeys(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.Type {
	case tea.KeyCtrlC:
		return m, tea.Quit
	case tea.KeyEsc, tea.KeyTab:
		m.leaveOutput()
		return m, nil
	}
	scrollKey(&m.vp, &m.out.follow, k.Type)
	return m, nil
}

func (m model) viewOutput() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s   last %s turns, refreshed every %ds   %s\n",
		headerStyle.Render("savannah  output "+m.out.name), outputTurns,
		int(outputRefresh/time.Second), clock())
	b.WriteString(m.vp.View() + "\n")
	b.WriteString(helpStyle.Render("Up/Down scroll   End follow   Esc back   Ctrl-C quit"))
	return b.String()
}

// ---- the new-task dialog (Ctrl-N) ------------------------------------------

const (
	fieldName = iota
	fieldRepo
	fieldMode
	fieldPrompt
	fieldWorktree
	fieldDetach
	fieldCount
)

type newDialog struct {
	name, repo, prompt textinput.Model
	worktree           bool
	detach             bool // the tab gets a window of its own; off by default
	review             bool // Mode: a review, not a coding session; the prompt field is its target
	task               bool // Mode: a task; the repo field is the directory it runs in, as typed
	shell              bool // a task's shell pane under Claude; off by default
	focus              int
	err                string // validation or CLI error, shown under the fields
	busy               bool   // `work new` is running; Enter waits, Esc leaves
	repos              reposInfo
	reposErr           string
}

func (m model) enterNew() (model, tea.Cmd) {
	m.mode = modeNew
	if !m.finding() { // a filter being typed is still being typed after the dialog
		m.prompt = promptState{}
	}
	m.pendingRm, m.status = "", ""
	mk := func(placeholder string, limit int) textinput.Model {
		ti := textinput.New()
		ti.Placeholder = placeholder
		ti.CharLimit = limit
		ti.Width = 56
		return ti
	}
	m.nd = newDialog{
		name:     mk("fix-parser, or words: Fix the parser (the name is derived)", 120),
		repo:     mk(repoHint, 512),
		prompt:   mk(promptHint, 4000),
		worktree: true,
	}
	m.nd.setFocus(fieldName)
	return m, m.reposCmd()
}

func (d *newDialog) setFocus(i int) {
	d.focus = ((i % fieldCount) + fieldCount) % fieldCount
	d.name.Blur()
	d.repo.Blur()
	d.prompt.Blur()
	switch d.focus {
	case fieldName:
		d.name.Focus()
	case fieldRepo:
		d.repo.Focus()
	case fieldPrompt:
		d.prompt.Focus()
	}
}

// The prompt field's placeholder, by mode: in review mode it is the target.
const (
	promptHint = "what that Claude should do first (optional)"
	targetHint = "a pull request (123 or its URL) or a branch; empty = the repo's current changes"
)

// The repo field's placeholder, by mode: a task takes a directory as typed.
const (
	repoHint = "a repo from the list, scratch, or a path"
	pathHint = "the directory Claude runs in, as typed (~ is your home); no git needed"
)

// setMode is the Mode field: coding, review or task. A review's prompt
// field asks for its target; a task's repo field asks for a directory.
func (d *newDialog) setMode(kind string) {
	d.review, d.task = kind == kindReview, kind == kindTask
	d.prompt.Placeholder, d.repo.Placeholder = promptHint, repoHint
	if d.review {
		d.prompt.Placeholder = targetHint
	}
	if d.task {
		d.repo.Placeholder = pathHint
	}
}

// kind is the Mode field's value as `work new --mode` spells it.
func (d *newDialog) kind() string {
	switch {
	case d.review:
		return kindReview
	case d.task:
		return kindTask
	}
	return kindCoding
}

// stepMode moves the Mode field one step: coding, review, task, and round.
func (d *newDialog) stepMode(by int) {
	kinds := []string{kindCoding, kindReview, kindTask}
	for ndx, k := range kinds {
		if k == d.kind() {
			d.setMode(kinds[((ndx+by)%len(kinds)+len(kinds))%len(kinds)])
			return
		}
	}
}

// setReview switches between a coding session and a review.
func (d *newDialog) setReview(on bool) {
	if on {
		d.setMode(kindReview)
	} else {
		d.setMode(kindCoding)
	}
}

func (m model) updateNewKeys(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	d := &m.nd
	switch k.Type {
	case tea.KeyCtrlC:
		return m, tea.Quit
	case tea.KeyEsc:
		m.mode = modeBoard
		m.nd = newDialog{}
		return m, nil
	case tea.KeyTab, tea.KeyDown:
		d.setFocus(d.focus + 1)
		return m, nil
	case tea.KeyShiftTab, tea.KeyUp:
		d.setFocus(d.focus - 1)
		return m, nil
	case tea.KeyEnter:
		return m.submitNew()
	case tea.KeySpace:
		switch d.focus {
		case fieldWorktree:
			if d.task { // a task has no worktree: the box is its shell pane
				d.shell = !d.shell
			} else {
				d.worktree = !d.worktree
			}
			return m, nil
		case fieldDetach:
			d.detach = !d.detach
			return m, nil
		case fieldMode:
			d.stepMode(1)
			return m, nil
		}
	case tea.KeyLeft, tea.KeyRight:
		if d.focus == fieldMode {
			if k.Type == tea.KeyLeft {
				d.stepMode(-1)
			} else {
				d.stepMode(1)
			}
			return m, nil
		}
	}
	d.err = "" // typing again is the fix for whatever was wrong
	var cmd tea.Cmd
	switch d.focus {
	case fieldName:
		d.name, cmd = d.name.Update(k)
	case fieldRepo:
		d.repo, cmd = d.repo.Update(k)
	case fieldPrompt:
		d.prompt, cmd = d.prompt.Update(k)
	}
	return m, cmd
}

// submitNew validates in the dialog (so a bad name never reaches git) and
// hands the rest to `work new`, whose own refusals come back into d.err.
func (m model) submitNew() (tea.Model, tea.Cmd) {
	d := &m.nd
	if d.busy {
		return m, nil
	}
	text := strings.TrimSpace(d.name.Value())
	repo := strings.TrimSpace(d.repo.Value())
	if text == "" {
		d.err = "name is required"
		d.setFocus(fieldName)
		return m, nil
	}
	name, title, nerr := nameFor(text, m.takenNames())
	switch {
	case nerr != "":
		d.err = nerr
		d.setFocus(fieldName)
		return m, nil
	case repo == "" && d.task:
		d.err = "path is required: the directory the task runs in"
		d.setFocus(fieldRepo)
		return m, nil
	case repo == "":
		d.err = "repo is required: a name from the list, scratch, or a path"
		d.setFocus(fieldRepo)
		return m, nil
	}
	if d.task {
		args := workTaskArgs(name, title, repo, strings.TrimSpace(d.prompt.Value()), d.shell, d.detach, m.home)
		action("new", "name", name, "title", title, "args", args)
		d.busy, d.err = true, ""
		return m, m.workNewCmd(name, args)
	}
	args := workNewArgs(name, title, repo, strings.TrimSpace(d.prompt.Value()), d.worktree, d.detach, d.review, d.repos, m.home)
	action("new", "name", name, "title", title, "args", args)
	d.busy, d.err = true, ""
	return m, m.workNewCmd(name, args)
}

// resolveRepo turns the Repo field into the --repo path: a listed repo's
// name (exact, else a unique prefix) becomes <dir>/<name>; "scratch" is the
// scratch directory, which has no git and so no worktree; anything else is
// a path, with a leading ~ expanded.
func resolveRepo(text string, repos reposInfo, home string) (path string, scratch bool) {
	text = strings.TrimSpace(text)
	if text == "scratch" && repos.Scratch != "" {
		return repos.Scratch, true
	}
	if repos.Dir != "" && text != "" {
		var prefixed []string
		for _, r := range repos.Repos {
			if r == text {
				return filepath.Join(repos.Dir, r), false
			}
			if strings.HasPrefix(r, text) {
				prefixed = append(prefixed, r)
			}
		}
		if len(prefixed) == 1 {
			return filepath.Join(repos.Dir, prefixed[0]), false
		}
	}
	if home != "" && (text == "~" || strings.HasPrefix(text, "~/")) {
		return filepath.Join(home, text[1:]), false
	}
	return text, false
}

// workNewArgs is the pure half of submitNew: the exact argv for `work new`.
// In review mode the prompt field's text is the review's target, and the
// first prompt is the CLI's (/code-review on that target).
func workNewArgs(name, title, repoText, prompt string, worktree, detach, review bool, repos reposInfo, home string) []string {
	path, scratch := resolveRepo(repoText, repos, home)
	args := workArgs("new", name, "--repo="+path)
	if title != "" {
		args = append(args, "--title="+title)
	}
	switch {
	case review && prompt != "":
		args = append(args, "--mode=review", "--target="+prompt)
	case review:
		args = append(args, "--mode=review")
	case prompt != "":
		args = append(args, "--prompt="+prompt)
	}
	if !worktree || scratch {
		args = append(args, "--no-worktree")
	}
	if detach {
		args = append(args, "--detach")
	}
	return append(args, "--json")
}

// taskPath is a task's Path field as --dir gets it: the text as typed, a
// leading ~ expanded. No repo list, no prefix match: a path is a path.
func taskPath(text, home string) string {
	text = strings.TrimSpace(text)
	if home != "" && (text == "~" || strings.HasPrefix(text, "~/")) {
		return filepath.Join(home, text[1:])
	}
	return text
}

// workTaskArgs is the argv for `work new --mode task`: the prompt run in
// the directory as it is, Claude alone in the tab unless shell.
func workTaskArgs(name, title, pathText, prompt string, shell, detach bool, home string) []string {
	args := workArgs("new", name, "--mode=task", "--dir="+taskPath(pathText, home))
	if title != "" {
		args = append(args, "--title="+title)
	}
	if prompt != "" {
		args = append(args, "--prompt="+prompt)
	}
	if shell {
		args = append(args, "--shell")
	}
	if detach {
		args = append(args, "--detach")
	}
	return append(args, "--json")
}

// taskPathHint is the line under a task's Path field: where the text
// points and whether a directory is there (the CLI refuses one that is not).
func taskPathHint(text, home string) string {
	path := taskPath(text, home)
	if path == "" {
		return "any directory: no git needed, no worktree, no branch; Claude starts in it as it is"
	}
	if !filepath.IsAbs(path) {
		return "a relative path is read from where the board was started; ~/... or /... is surer"
	}
	if st, err := os.Stat(path); err != nil || !st.IsDir() {
		return path + " is not a directory (yet)"
	}
	return "runs in " + tilde(path, home) + " as it is"
}

// tilde shortens a path under home to ~/..., for hints.
func tilde(path, home string) string {
	if home != "" && (path == home || strings.HasPrefix(path, home+string(filepath.Separator))) {
		return "~" + path[len(home):]
	}
	return path
}

// repoMatches lists the repos the typed prefix still allows (plus "scratch"
// when a scratch directory exists), for the hint under the Repo field.
func repoMatches(text string, repos reposInfo, max int) []string {
	text = strings.TrimSpace(text)
	var out []string
	for _, r := range repos.Repos {
		if strings.HasPrefix(r, text) {
			out = append(out, r)
		}
	}
	if repos.Scratch != "" && strings.HasPrefix("scratch", text) {
		out = append(out, "scratch")
	}
	if len(out) > max {
		out = out[:max]
	}
	return out
}

func (m model) viewNew() string {
	d := m.nd
	var b strings.Builder
	fmt.Fprintf(&b, "%s   %s\n\n", headerStyle.Render("savannah  new work session"),
		clock())
	label := func(i int, text string) string {
		s := pad(text, 10)
		if d.focus == i {
			return selectedStyle.Render(s)
		}
		return colStyle.Render(s)
	}
	b.WriteString("  " + label(fieldName, "Name") + d.name.View() + "\n")
	b.WriteString("  " + pad("", 10) + helpStyle.Render(fit(nameHint(d.name.Value()), m.width-14)) + "\n")
	repoLabel := "Repo"
	if d.task {
		repoLabel = "Path"
	}
	b.WriteString("  " + label(fieldRepo, repoLabel) + d.repo.View() + "\n")
	hint := ""
	switch {
	case d.task:
		hint = taskPathHint(d.repo.Value(), m.home)
	case d.reposErr != "":
		hint = "repos: " + d.reposErr
	case d.repos.Dir == "" && d.repos.Scratch == "":
		hint = "no folder of repos remembered (savannah work repos DIR sets one); type a path"
	default:
		ms := repoMatches(d.repo.Value(), d.repos, 8)
		where := tilde(d.repos.Dir, m.home)
		if d.repos.Picked == "cwd" {
			where += " (the cwd; savannah work repos DIR remembers a folder)"
		}
		if len(ms) == 0 {
			hint = "nothing in " + where + " matches; the text is used as a path"
		} else {
			hint = where + ": " + strings.Join(ms, "  ")
		}
	}
	b.WriteString("  " + pad("", 10) + helpStyle.Render(fit(hint, m.width-14)) + "\n")
	mode := "(coding)  review   task    a coding session"
	promptLabel, wtLabel, wtOn := "Prompt", "Worktree", d.worktree
	wtText := " fresh worktree on branch work/<name>  (Space toggles; off = run in the repo itself)"
	switch {
	case d.review:
		mode = " coding  (review)  task    a review: /code-review on the target, listed under REVIEWS"
		promptLabel = "Target"
		wtText = " the target checked out in a worktree, no branch  (Space toggles; off = review from the repo as it is)"
	case d.task:
		mode = " coding   review  (task)   a task: the prompt run in the path as it is"
		wtLabel, wtOn = "Shell", d.shell
		wtText = " a shell pane under Claude  (Space toggles; off = Claude alone; savannah work open <name> --shell adds it later)"
	}
	b.WriteString("  " + label(fieldMode, "Mode") + mode + "  (Space switches)\n")
	b.WriteString("  " + label(fieldPrompt, promptLabel) + d.prompt.View() + "\n")
	box := "[ ]"
	if wtOn {
		box = "[x]"
	}
	b.WriteString("  " + label(fieldWorktree, wtLabel) + box + wtText + "\n")
	box = "[ ]"
	if d.detach {
		box = "[x]"
	}
	b.WriteString("  " + label(fieldDetach, "Detach") + box +
		" a window of its own  (Space toggles; off = a tab in this window; Ctrl-D on the board moves it later)\n\n")
	switch {
	case d.busy:
		b.WriteString("  opening " + strings.TrimSpace(d.name.Value()) + "...\n")
	case d.err != "":
		b.WriteString("  " + warnStyle.Render(fit(d.err, m.width-4)) + "\n")
	default:
		b.WriteString("\n")
	}
	b.WriteString("\n" + helpStyle.Render(
		"Tab/Shift-Tab fields   Space switches Mode or a checkbox   Enter opens the tab   Esc cancels"))
	return b.String()
}

// nameHint is the line under the dialog's Name field: what words become.
func nameHint(text string) string {
	text = strings.TrimSpace(text)
	switch {
	case text == "" || validWorkName(text):
		return ""
	case slugName(text) == "":
		return "no name can be made from that (a name needs a letter or digit and is never t-<digits>)"
	}
	return "name " + slugName(text) + ", titled as typed"
}
