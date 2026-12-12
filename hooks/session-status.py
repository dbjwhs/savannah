#!/usr/bin/env python3
# session-status.py - a Claude Code hook that records each interactive
# session's live state to a file, so savannah-dash can show every open tab
# on one board and flag the ones that need you.
#
# Wire it into ~/.claude/settings.json (see hooks/settings.snippet.json):
# one entry per event, all pointing here. Claude Code passes the event as
# JSON on stdin; we upsert
#   $SAVANNAH_SESSIONS_DIR/<session_id>.json   (default ~/.claude/savannah/sessions)
# and delete it on SessionEnd. Stdlib only, no third-party imports, so it
# runs anywhere Claude Code does; the one import of our own, the shared log
# module beside this checkout's work/, is optional (see below).
#
# The state we record, and what fires it:
#   idle     SessionStart          fresh session, nothing pending
#   working  UserPromptSubmit      you asked; Claude is on it
#   waiting  Notification          NEEDS YOU: a permission prompt or a
#                                  question (this is the attention signal the
#                                  dash counts and highlights). The idle nudge
#                                  (notification_type idle_prompt, sent once a
#                                  tab has sat unused for a minute) is NOT
#                                  that: it refreshes the timestamp and leaves
#                                  the state alone, an idle tab is green, not
#                                  one that needs you.
#   done     Stop                  finished responding; ready for your read
#   (file removed on SessionEnd)
#
# Leaving waiting. Answering a permission prompt fires none of the events
# above, so a row stayed red until the whole turn stopped. Three tool events
# close that gap and do nothing else:
#   PermissionRequest     fires the moment Claude asks; it names the tool
#                         (and the subagent, when one asked). Remembered as
#                         pending_tool / pending_agent, state untouched.
#   PostToolUse           the tool ran, so its prompt was answered: a waiting
#   PostToolUseFailure    session goes back to working. Only for the tool
#                         that was asked about, in the thread that asked:
#                         another tool finishing beside a prompt that is still
#                         up must not turn the row green. With no remembered
#                         tool (an older Claude Code, a question dialog) any
#                         tool finishing in the main thread counts.
# A tool event that changes nothing writes nothing, not even the timestamp:
# these fire on every tool call, and the board reads `updated` as the last
# time the STATE moved (its polling rule compares it with status.json).
#
# Terminal identity (ITERM_SESSION_ID, TMUX_PANE, ...) is captured from the
# hook's environment so the dash can jump you to the right tab. Two more
# fields help you remember what a tab was doing: transcript_path (where Claude
# Code keeps the conversation) and last_prompt (the first line of what you
# last typed, capped at 200 chars). Both are kept across later events that do
# not carry them. The hook does no joining of its own: work sessions (work/)
# match a hook file to their worktree at read time by comparing "project".
# So "project" has to hold still: it is the directory this Claude Code
# process was in at the first event we saw from it, and it stays that while
# the process lives. Claude changes directory as it works (every event
# carries the cwd of that moment), and a project that followed it took the
# tab away from its work session and handed it to whichever session lives in
# the directory it wandered into. Where Claude is now is "cwd".
# A parked session. Claude Code can move a tab's conversation into a
# background job (seen 11/16/2026, Claude Code 2.1.322 and 2.1.325): the tab's
# own process stays, as the viewer, and fires no more events; the
# conversation goes on under a NEW session id in a `claude bg-spare` process
# whose environment has no ITERM_SESSION_ID. Left alone that is two wrong
# rows: the tab's old file, frozen in its last state, and a new one that no
# tab can be found for. Claude Code's own registry
# ($CLAUDE_CONFIG_DIR/sessions/<pid>.json, not a documented interface) links
# the two: the job's entry has "jobId", the viewer's has the same value as
# "parkedJobId". So a process with no terminal identity looks itself up
# there, and when a viewer holds its job it takes the terminal identity from
# the viewer's status file and removes that file: one tab, one row, live.
# A registry that no longer reads this way changes nothing: the session
# keeps its file, without a pane.
# One thing besides the file: on SessionStart, when the cwd is a work
# session's worktree, the hook prints one JSON object with additionalContext
# (Claude Code adds it to that session's context) that tells the Claude in
# the tab which session it is and the `work status` command that reports a
# poll (a test run, CI, a deploy) to the board. Nothing on any other event,
# nothing when no record matches, nothing else ever on stdout.
# $SAVANNAH_HOOK_IGNORE set (savannah's own headless `claude -p` calls set
# it) means: do nothing at all, so those calls are never a row on the board.
# Everything is best-effort: a missing field or env var is simply omitted,
# never fatal, and the hook always exits 0 so it can never block or break a
# Claude session.
# The hook also writes savannah's one log (work/savannah_log.py, src=hook):
# a DEBUG line per event and an INFO line when a work session's Claude is
# handed its context; `work log --level debug` reads them. Best effort
# too: a hook copied out of the checkout, or a log directory that cannot be
# written, logs nothing, and nothing ever reaches stdout or stderr for it.

import json
import os
import sys
import time

try:
    sys.path.insert(0, os.path.join(os.path.dirname(os.path.realpath(__file__)), os.pardir, "work"))
    import savannah_log
    savannah_log.configure("hook")
    log_debug, log_info, log_warn = savannah_log.log_debug, savannah_log.log_info, savannah_log.log_warn
except Exception:  # noqa: BLE001 - no log is fine, a failed hook is not
    def log_debug(_msg, **_kv):
        pass

    def log_info(_msg, **_kv):
        pass

    def log_warn(_msg, **_kv):
        pass


# Event -> state. Events not listed here refresh the timestamp without
# changing state; the tool events (TOOL_EVENTS) take their own path,
# apply_tool_event, and usually write nothing at all.
EVENT_STATE = {
    "SessionStart": "idle",
    "UserPromptSubmit": "working",
    "Notification": "waiting",
    "Stop": "done",
}


# The tool events: see "Leaving waiting" at the top.
TOOL_DONE_EVENTS = ("PostToolUse", "PostToolUseFailure")
TOOL_EVENTS = ("PermissionRequest",) + TOOL_DONE_EVENTS
# A remembered permission request older than this is not the one a
# notification is about (the notification follows its request by seconds).
PENDING_MAX_AGE = 60


def sessions_dir():
    d = os.environ.get("SAVANNAH_SESSIONS_DIR")
    if d:
        return d
    return os.path.join(os.path.expanduser("~"), ".claude", "savannah", "sessions")


def terminal_identity():
    """Whatever we can learn about which terminal/tab this session is in."""
    ident = {}
    for key, field in (
        ("ITERM_SESSION_ID", "iterm_session_id"),
        ("TERM_PROGRAM", "term"),
        ("TMUX_PANE", "tmux_pane"),
        ("WEZTERM_PANE", "wezterm_pane"),
        ("KITTY_WINDOW_ID", "kitty_window_id"),
    ):
        v = os.environ.get(key)
        if v:
            ident[field] = v
    return ident


def first_line(text, limit):
    """First non-blank line of text, stripped, cut to limit characters."""
    for line in text.splitlines():
        line = line.strip()
        if line:
            return line[:limit]
    return ""


def atomic_write(path, obj):
    tmp = path + ".tmp.%d" % os.getpid()
    with open(tmp, "w") as f:
        json.dump(obj, f)
    os.replace(tmp, path)  # atomic on POSIX; a reader never sees a half file


# What a work session's Claude is told at SessionStart. Statements, not
# instructions: Claude Code treats imperative hook context with suspicion.
WORK_CONTEXT = (
    'This directory is savannah work session "{name}", shown on the savannah '
    'board. Progress on a long wait or a poll for the owner (tests, CI, a '
    'deploy, a slow build) can be reported to that board with: {cmd} work '
    'status {name} -- "waiting for ctest (run 2 of 3)" . Each run counts as '
    'one poll; the board shows the text, the poll count and how long ago it '
    'was reported. The report stops showing as live when the turn ends, and '
    '{cmd} work status {name} --clear removes it.'
)


def work_dir():
    d = os.environ.get("SAVANNAH_WORK_DIR")
    if d:
        return d
    return os.path.join(os.path.expanduser("~"), ".claude", "savannah", "work")


def savannah_command():
    """How to run savannah from this checkout (the hook lives in <repo>/hooks/):
    the built CLI when it exists, else the work module under python3."""
    repo = os.path.dirname(os.path.dirname(os.path.realpath(__file__)))
    cli = os.path.join(repo, "build", "savannah")
    if os.path.isfile(cli):
        return cli
    return "python3 " + os.path.join(repo, "work", "savannah_work.py")


# The same join as work/savannah_work.py (session_here, hooks_in): kept as a
# standalone copy on purpose, change both together.
def work_session_for(cwd, iterm_session_id):
    """Name of the work session (work/) whose worktree is cwd, or "". Reads
    the record files directly (the work module is not imported; this hook
    stays one standalone file), skipping archive/ and anything unreadable.
    Several records on one directory: the one whose claude_pane is this
    iTerm2 session (the uuid after the colon in ITERM_SESSION_ID) wins, else
    the newest."""
    if not isinstance(cwd, str) or not cwd:
        return ""
    root = work_dir()
    try:
        names = sorted(os.listdir(root))
    except OSError:
        return ""
    here = os.path.realpath(cwd)
    sid = iterm_session_id or ""
    pane = sid.split(":", 1)[1] if ":" in sid else sid
    matches = []
    for name in names:
        if name == "archive":
            continue
        try:
            with open(os.path.join(root, name, "record.json")) as f:
                rec = json.load(f)
        except (OSError, ValueError):
            continue
        worktree = rec.get("worktree") if isinstance(rec, dict) else None
        if not isinstance(worktree, str) or not worktree:
            continue
        if os.path.realpath(worktree) != here:
            continue
        if pane and rec.get("claude_pane") == pane:
            return name
        try:
            created = int(rec.get("created") or 0)
        except (TypeError, ValueError, OverflowError):
            created = 0
        matches.append((created, name))
    if not matches:
        return ""
    return max(matches)[1]


def read_event():
    """The event Claude Code passes on stdin, as a dict. Anything else (no
    input, bad JSON, valid JSON that is not an object: an array, a string, a
    number) carries no fields we can read and is an empty event."""
    try:
        raw = sys.stdin.read()
        event = json.loads(raw) if raw.strip() else {}
    except (ValueError, OSError):
        event = {}
    return event if isinstance(event, dict) else {}


def is_live_other(pid):
    """True when pid (a session file's recorded Claude Code process) is a
    running process that is not the one this hook runs under. Anything that
    is not a positive int, or a process that is gone, is not."""
    if isinstance(pid, bool) or not isinstance(pid, int) or pid <= 1 or pid == os.getppid():
        return False
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    except OSError:
        return True   # it exists and is not ours to signal
    return True


def steady_project(record, cwd, pid):
    """The directory the session is filed under: the one already recorded
    while the same Claude Code process writes the file, else (a new file, a
    file without one, or the conversation resumed by another process, maybe
    somewhere else) where that process is now."""
    kept = record.get("project")
    if isinstance(kept, str) and kept and record.get("pid") == pid:
        return kept
    return cwd


IDENTITY_FIELDS = ("iterm_session_id", "term", "tmux_pane", "wezterm_pane", "kitty_window_id")


def read_json_object(path):
    try:
        with open(path) as f:
            d = json.load(f)
    except (OSError, ValueError):
        return {}
    return d if isinstance(d, dict) else {}


def claude_registry_dir():
    return os.path.join(os.environ.get("CLAUDE_CONFIG_DIR") or os.path.expanduser("~/.claude"), "sessions")


def parked_viewer(pid):
    """The pid of the Claude Code process whose tab shows the background job
    that process pid runs, 0 when pid runs no job or nothing views it."""
    root = claude_registry_dir()
    job = read_json_object(os.path.join(root, f"{pid}.json")).get("jobId")
    if not isinstance(job, str) or not job:
        return 0
    try:
        names = sorted(os.listdir(root))
    except OSError:
        return 0
    for fn in names:
        if not fn.endswith(".json"):
            continue
        d = read_json_object(os.path.join(root, fn))
        viewer = d.get("pid")
        if d.get("parkedJobId") == job and isinstance(viewer, int) and not isinstance(viewer, bool) \
                and viewer > 1 and viewer != pid:
            return viewer
    return 0


def follow_viewer(record, directory, sid, pid):
    """A job with no terminal identity of its own takes its viewer's (the
    header, "A parked session"): the identity fields of the status file the
    viewer's process wrote go into record, and that file, which nothing
    updates any more, is removed."""
    viewer = parked_viewer(pid)
    if not viewer:
        return
    try:
        names = sorted(os.listdir(directory))
    except OSError:
        return
    for fn in names:
        if not fn.endswith(".json") or fn == sid + ".json":
            continue
        path = os.path.join(directory, fn)
        old = read_json_object(path)
        ident = {k: old[k] for k in IDENTITY_FIELDS if isinstance(old.get(k), str) and old[k]}
        if old.get("pid") != viewer or not ident:
            continue
        record.update(ident)
        record["viewer_pid"] = viewer
        try:
            os.remove(path)
        except OSError:
            pass
        log_info("parked session followed", session=sid, was=old.get("session_id") or "", viewer=viewer,
                 iterm=ident.get("iterm_session_id", ""))
        return


def load_record(path):
    """The session file already there, or {}: a state-less event (a
    heartbeat) starts from it and so preserves the message and identity
    already captured. A missing or damaged file, or one that parses but is
    not an object, is rebuilt from scratch rather than crashing on the first
    key assignment."""
    try:
        with open(path) as f:
            record = json.load(f)
    except (OSError, ValueError):
        return {}
    return record if isinstance(record, dict) else {}


PENDING_FIELDS = ("pending_tool", "pending_agent", "pending_at")


def apply_event(record, event, name, now=0):
    """What event (its hook_event_name is name) changes in record: the
    transcript path, the last prompt, the state, the notification message
    and type. Pure: reads nothing but its arguments, so the rules can be
    tested without a file or an environment. Fields an event does not carry
    keep the value record already has."""
    # Where Claude Code keeps this conversation's transcript. Most events
    # carry it; when one does not, the previous value stands.
    tp = event.get("transcript_path")
    if isinstance(tp, str) and tp:
        record["transcript_path"] = tp
    record.setdefault("transcript_path", "")

    # What you last asked for, so a tab still tells you what it was doing.
    # "prompt" is the documented field, "user_prompt" an alternate name. First
    # line only, capped at 200 chars, and kept through every later event.
    if name == "UserPromptSubmit":
        prompt = event.get("prompt")
        if not isinstance(prompt, str) or not prompt.strip():
            prompt = event.get("user_prompt")
        if isinstance(prompt, str) and prompt.strip():
            record["last_prompt"] = first_line(prompt, 200)
    record.setdefault("last_prompt", "")

    notify_type = event.get("notification_type", "") if name == "Notification" else ""
    if not isinstance(notify_type, str):
        notify_type = ""
    if name == "Notification" and notify_type == "idle_prompt":
        # The idle nudge: nothing needs you, so it carries no message and
        # keeps the state it found. A file an older hook stamped waiting for
        # the nudge itself (state waiting, notify_type idle_prompt) heals
        # here: idle. A real waiting (a permission prompt still up) stays,
        # and its message and type with it.
        record.setdefault("state", "idle")
        if record["state"] == "waiting" and record.get("notify_type") == "idle_prompt":
            record["state"] = "idle"
        if record["state"] != "waiting":
            record["message"] = ""
            record["notify_type"] = notify_type
    elif name == "Notification":
        # A notification carries why it needs you (notification_message is
        # the documented field; message is an older/alternate name we also
        # accept). notification_type says which kind, so the dash can say why.
        record["state"] = EVENT_STATE[name]
        record["message"] = (event.get("notification_message")
                             or event.get("message") or "needs attention")
        record["notify_type"] = notify_type
        # The permission request this notification is about came seconds
        # ago. An older one (a prompt answered before any notification, then
        # denied, so no tool event ever cleared it) is not it.
        at = record.get("pending_at")
        if not isinstance(at, int) or now - at > PENDING_MAX_AGE:
            for k in PENDING_FIELDS:
                record.pop(k, None)
    else:
        # Any non-notification event clears the message and the type, and a
        # state-setting one the remembered permission request.
        if name in EVENT_STATE:
            for k in PENDING_FIELDS:
                record.pop(k, None)
        if name in EVENT_STATE:
            record["state"] = EVENT_STATE[name]
        record.setdefault("state", "working")
        record["message"] = ""
        record["notify_type"] = ""
    return record


def event_text(event, key):
    v = event.get(key)
    return v if isinstance(v, str) else ""


def apply_tool_event(record, event, name, now):
    """What a tool event changes in record: "" for nothing (the caller then
    writes nothing), "pending" when only the remembered permission request
    moved (written, `updated` left alone), "working" when a waiting session
    went back to work. Pure, like apply_event."""
    tool = event_text(event, "tool_name")
    agent = event_text(event, "agent_id")  # "" is the main thread
    if name == "PermissionRequest":
        if not tool:
            return ""
        record["pending_tool"] = tool
        record["pending_agent"] = agent
        record["pending_at"] = now
        return "pending"

    pending = record.get("pending_tool")
    if not isinstance(pending, str):
        pending = ""
    if pending:
        mine = tool == pending and agent == (record.get("pending_agent") or "")
    else:
        mine = not agent
    if not mine:
        return ""
    waiting = record.get("state") == "waiting" and record.get("notify_type") != "idle_prompt"
    if not pending and not waiting:
        return ""
    for k in PENDING_FIELDS:
        record.pop(k, None)
    if not waiting:
        return "pending"
    record["state"] = "working"
    record["message"] = ""
    record["notify_type"] = ""
    return "working"


def emit_work_context(record, sid):
    """A work session's Claude learns which session it is and how to report
    a poll to the board. The only thing this hook ever prints to stdout, and
    only on SessionStart: Claude Code adds additionalContext to the session
    (stdout that is not JSON would have to be plain text). Nothing when the
    session's directory is no work session's worktree."""
    work_name = work_session_for(record["project"], os.environ.get("ITERM_SESSION_ID", ""))
    if not work_name:
        return
    cmd = savannah_command()
    context = WORK_CONTEXT.format(name=work_name, cmd=cmd)
    log_info("work context", session=sid, name=work_name, cmd=cmd)
    print(json.dumps({"hookSpecificOutput": {
        "hookEventName": "SessionStart", "additionalContext": context}}))


def run():
    # savannah's own headless calls (work autoname's `claude -p`) set this so
    # they never show up as a tab on the board, whatever Claude Code's flags
    # do with hooks that run.
    if os.environ.get("SAVANNAH_HOOK_IGNORE"):
        return 0
    event = read_event()

    sid = event.get("session_id") or ""
    if not isinstance(sid, str):
        sid = ""
    if not sid:
        return 0  # nothing we can key on; do no harm

    name = event.get("hook_event_name", "")
    directory = sessions_dir()
    try:
        os.makedirs(directory, exist_ok=True)
    except OSError:
        return 0

    path = os.path.join(directory, sid + ".json")

    if name == "SessionEnd":
        # The file belongs to the Claude Code process that wrote it. A second
        # process can carry the same session id (the conversation resumed in
        # another tab while the first is still open: `claude --resume`, or
        # savannah's own `work open`), and when THAT one exits its SessionEnd
        # must not take the first one's file: an idle tab fires no event to
        # write it again, so it would be gone from the board for good.
        owner = load_record(path).get("pid")
        if is_live_other(owner):
            log_info("session end ignored", session=sid, file=path, owner=owner, ender=os.getppid())
            return 0
        try:
            os.remove(path)
        except OSError:
            pass
        log_debug("event", event=name, session=sid, cwd=event.get("cwd") or "", file=path, removed=True)
        return 0

    if name in TOOL_EVENTS:
        # Fires on every tool call: only ever touches a file that exists, and
        # writes only when something changed.
        record = load_record(path)
        if not record:
            return 0
        now = int(time.time())
        change = apply_tool_event(record, event, name, now)
        if not change:
            return 0
        if change == "working":
            record["updated"] = now
        try:
            atomic_write(path, record)
        except OSError as e:
            log_warn("session file not written", session=sid, file=path, error=e.strerror or str(e))
            return 0
        if change == "working":
            log_debug("event", event=name, session=sid, state="working", file=path,
                      tool=event_text(event, "tool_name"), was="waiting")
        return 0

    # What only this process knows (the clock, the directory, the Claude Code
    # pid, the terminal) is stamped here; what the event says is apply_event.
    record = load_record(path)
    pid = os.getppid()  # the Claude Code process, not this hook
    ident = terminal_identity()
    cwd = event.get("cwd") or os.getcwd()
    record["session_id"] = sid
    record["project"] = steady_project(record, cwd, pid)
    record["cwd"] = cwd
    record["updated"] = int(time.time())
    record["pid"] = pid
    record["mode"] = event.get("permission_mode", record.get("mode", ""))
    record.update(ident)
    if not any(record.get(k) for k in IDENTITY_FIELDS):
        follow_viewer(record, directory, sid, pid)
    apply_event(record, event, name, record["updated"])

    written = True
    try:
        atomic_write(path, record)
    except OSError as e:
        written = False
        log_warn("session file not written", session=sid, file=path, error=e.strerror or str(e))
    log_debug("event", event=name or "", session=sid, state=record.get("state", ""), cwd=cwd,
              project=record["project"],
              iterm=record.get("iterm_session_id", ""), file=path, written=written)

    if name == "SessionStart":
        emit_work_context(record, sid)
    return 0


def main():
    # Best effort, always. A hook that exits nonzero can block a Claude
    # session, so whatever goes wrong in run() (an unexpected payload shape,
    # a filesystem surprise) is swallowed and the session carries on.
    try:
        return run()
    except Exception:  # noqa: BLE001 - the whole point is to never fail
        return 0


if __name__ == "__main__":
    sys.exit(main())
