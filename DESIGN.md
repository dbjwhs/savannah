# Savannah: Design Document

**Claude-to-Claude agent mesh, built on [song](https://github.com/dbjwhs/song).**
v0.4 (as-built) · October 27, 2026 · Dennis Jones + Claude
Status: **Phases 1 through 4 complete; Phase 5 patterns 5a through 5d
landed** (task mesh, session handoff, local-session attention, local work
sessions). Two-machine acceptance ran 7/29/2026 (both platforms in one
`savannah ls`, bidirectional HMAC asks); the peer MCP shim landed the same
day and completed the payoff loop live: MCP tool call on the mac, answer
streamed back from the linux node. 20 ctest suites plus the dash's Go tests
(counted 11/25/2026); live-CLI and mDNS suites opt-in. CI on GitHub Actions
since 11/25/2026, song pinned.

> One-liner: Claude Code instances become discoverable peers on your network.
> Any agent can ask any other agent for help, mid-task, on its own judgment.
> song provides the substrate (typed IDL, binary wire protocol, process
> supervision, mDNS discovery, streaming, HMAC/TLS); MCP provides the standard
> face so stock Claude Code needs zero forking.

This document is the source of truth for architecture and rationale.
`CLAUDE.md` holds working conventions and the pinned wire/stream contracts.
The decision log at the bottom is append-only.

---

## 1. Why this exists (and why it is not redundant)

Surveyed July 2026. The space is active, which validates demand; nobody
occupies this design point:

| Prior art | Shape | Why Savannah differs |
|---|---|---|
| claude-peers-mcp (louislva, jamditis fork) | Central SQLite broker; delivers by typing into tmux panes; Tailscale gossip cross-machine | Chat between live sessions. Savannah is typed RPC to supervised headless workers |
| WebSocket-broker homebrews | ~80-line relay, experimental channels flag | No auth, no persistence, research-preview API |
| Google A2A | HTTP/JSON-RPC agent cards, enterprise/cloud, 150+ orgs | Heavyweight, web-native, cross-org. Savannah is two boxes on a LAN with zero config |
| anthropics/claude-code#28300 | Open feature request for cross-machine agents | The product does not do it; people want it |

Savannah's five differentiators: **mDNS zero-config discovery** (no broker, no
relay, no tunnel), **typed IDL contract + binary streaming** (not JSON chat),
**supervised headless workers** (`claude -p` under crash containment, not
someone's live terminal), **no central anything**, and **a zero-dependency
substrate we own end to end**.

The meta-reason: Savannah is song's showcase workload. The thesis is that the
missing piece around agents was always plumbing (discovery, supervision, typed
contracts, streaming, security) and song already is that plumbing. Building
Savannah stress-tests the thesis and feeds a wishlist back into song
(seven findings in Phase 1 alone; see CLAUDE.md).

## 2. Architecture: two layers

**Layer 1: song mesh (substrate).** Each machine runs `savannahd`, a C++20
daemon exposing that machine's agent as a song service (`AgentNode`). Nodes
register via mDNS (`_agent-song._tcp`), stream responses, carry HMAC auth,
and inherit song's process supervision: agents are flaky long-running
processes, and crash containment + restart is exactly the right tool.

**Layer 2: MCP shim (face).** A small MCP stdio server, `peer` (Python
first: song's generated Python client + MCP SDK), registered in each Claude
Code config. Tools: `list_peers`, `ask_peer(name, prompt)`,
`peer_status(name)`. Its implementation is a song client. The win: the model
itself decides when to delegate ("have the linux box run the tests," "get a
clean-context review") as part of its reasoning loop, not an orchestration
script.

Key insight: LLM latency (seconds) dwarfs wire latency (microseconds).
song's value here is not speed. It is discovery, supervision, typed
contracts, streaming, and security.

```
Claude Code (A)                          Claude Code (B)
     |  MCP: ask_peer("linux-box", ...)       ^
     v                                        | spawns claude -p per ask
  peer shim (song client)                savannahd (song service)
     |                                        ^
     +---- mDNS discovery / HMAC / stream ----+
                    (song wire)
```

## 3. The wire contract (as built)

`idl/agent.song`, compiled by songc into `generated/savannah.hpp`:

- `AgentChunk { i32 kind; string payload; }` streamed from `ask()`.
  kind: 0 TEXT (assistant text delta, verbatim), 1 TOOL_EVENT (one-line
  summary, "Bash: git status", truncated at 120 chars), 2 RESULT (compact
  JSON trailer: cost_usd, duration_ms, num_turns, is_error).
- Every ask ends with exactly one RESULT chunk. If the agent dies first,
  savannahd synthesizes `{"is_error":true,"reason":...,"exit_code":...}`.
  Cost visibility ships in v1 for free because the real CLI's result event
  carries usage.
- `AgentInfo` (name, model, workspace, tags, protocol_ver) from `info()`.
- `AskOptions` (timeout_ms, fresh_context, system_hint).
- Unary methods (`info`, `cancel`, `status`) live on service id 1; streaming
  `ask` lives on service id 2 (`src/wire_ids.hpp`) because song dispatches
  stream-vs-unary per service id, per its own backup example.
- The stream-json subset savannahd parses is pinned in CLAUDE.md; fake-claude
  implements the identical subset, and a `SAVANNAH_LIVE=1` test (Phase 2)
  guards against real-CLI drift.

## 4. Components

| Component | Language | Job | Status |
|---|---|---|---|
| `savannahd` | C++20 | song service; forks headless agent; stream-json → typed chunks; single-flight; timeout/cancel/kill | ✅ Phase 1 |
| `savannah` CLI | C++20 | human remote control + test harness: ask/info/status | ✅ Phase 1 (local pipes) |
| `fake-claude` | C++20 | deterministic stream-json stand-in, 10 scenarios incl. hang/die/garbage/giant/utf8-split/stderr-flood | ✅ Phase 1+2 |
| config (TOML subset) | C++20 | hand-written; tables, strings, ints, bools, string arrays; nothing more on purpose | ✅ Phase 1 |
| JSON (subset) | C++20 | hand-written; full value model, \uXXXX + surrogates; exists to read stream-json | ✅ Phase 1 |
| `peer` MCP shim | Python | list_peers / ask_peer / peer_status, plus the task and work tools, through the `savannah` CLI | ✅ Phase 4 |

## 5. Security and trust model

- LAN threat model: HMAC-SHA256 shared key across the mesh (song
  SecureTransport). TLS-PSK for anything beyond the LAN.
- Each node uses its own Anthropic auth; no key sharing. Every ask_peer burns
  real tokens on the remote node; the RESULT trailer reports what it cost.
- `allowed_tools` / `workspace` are enforced by delegation: savannahd passes
  the CLI's own flags and supervises the process. savannahd is not a sandbox,
  and the docs say so.

## 6. Sessions: `ask` is stateless, sessions live elsewhere

Every `ask` is a fresh `claude -p`. Clean, testable, no context-lifetime
headaches, and it matches the best first use case (clean-context review).
That was the whole v1 story and it still holds for `ask`. Persistent sessions
arrived as separate things, never through `ask`: Phase 5a tasks are headless
`claude --resume` workers owned by savannahd with session ids in the IDL
(`TaskInfo.session_id`), and Phase 5d work sessions are the owner's own
interactive Claude Code tabs, file-owned and joined to the hook's session
files at read time. Cooperative cancellation and context lifetime remain the
hard parts and remain open.

## 7. Roadmap (tests define done)

1. ✅ **Solo node**: CLI → savannahd → fake-claude over local pipes.
   Done 7/27/2026: 4 suites green, -Werror clean, GCC 13.
2. ✅ **Streaming hardening**: done 7/28/2026: giant chunks (512 KiB split
   around song's 1 MB string cap), mid-UTF8 splits at pipe and chunk layer,
   slow drip past the poll tick, stderr floods past pipe capacity,
   single-flight busy, cancel-while-busy; `savannahd --tcp` loopback
   multi-client landed as the test vehicle (and Phase 3 transport embryo).
   `SAVANNAH_LIVE=1` drift check runs the real CLI through the savannahd
   parse path; green against claude CLI on 7/28/2026, skipped in CI.
3. ✅ **Two machines**: acceptance ran 7/29/2026 (M4 mac + dbj-devone,
   Ubuntu 26.04 GCC 15): both nodes in one `savannah ls`, asks green in
   both directions with HMAC, keyless clients dropped. Bring-up findings
   upstreamed to song same day; macOS gotcha recorded in README (the
   application firewall silently eats inbound for unapproved binaries).
4. ✅ **THE PAYOFF: MCP shim**: landed 7/29/2026. `shim/peer.py`, MCP
   stdio server, stdlib-only Python, wraps the savannah CLI (discovery,
   HMAC, streaming stay on the tested C++ paths). Live loop verified:
   MCP `ask_peer("dbj-devone", ...)` from the mac answered by the linux
   node. `.mcp.json` registers it for Claude Code sessions in this repo.
5. **Patterns**, landed so far:
   5a ✅ Task Mesh (persistent, resumable headless workers: task engine in
   savannahd, `task_*` CLI and shim tools, the dash); 5b ✅ session handoff
   (9/17/2026, `DECISION_NEEDED` convention plus the dash as decision inbox,
   zero server changes); 5c ✅ local-session attention (9/17/2026, Claude
   Code hook plus the dash's LOCAL SESSIONS section and unified "need you"
   count); 5d ✅ local work sessions (10/27/2026, `work/`: one iTerm2 tab
   per work item with interactive Claude in a worktree over a shell,
   plain-text notes, `work_*` shim tools, dash WORK column; iTerm2 only);
   5e ✅ hub (10/29/2026, `savannah hub DIR`: a coordinating Claude session
   over the `work_*` tools; optional since 5f); 5f ✅ direction reset
   (11/3/2026: bare `savannah` is the board, the dash in work mode;
   `savannah mesh` the mesh board; the Terminal seam on iTerm2's `it2`;
   `work open`, `work repos`, `.worktreeinclude`).
   Remaining: reviewer pair (author node + clean-context reviewer), tag
   fan-out ("all idle nodes tagged cpp"), file transfer via song's datacopy
   pattern, a tmux Terminal behind the work/ seam, and live-status push via
   song classes/properties in place of today's polling.

## 8. Known limitations (stated, on purpose)

- NodeBusy arrives as an error RESULT chunk, not a wire-thrown error
  (stream-dispatcher error semantics in song not yet investigated).
- Single-flight per node; N-flight is a v2 option via run_tcp_multi.
- No cross-node file transfer in v1 (prompt out, text back).
- Cancel is SIGKILL, not cooperative.
- Cost rollup across the mesh: deferred (per-ask trailer exists today).

## 9. Decision log (append-only)

- **7/21/2026**: Project named Savannah (after the artist). Architecture:
  song substrate under MCP face. v1 stateless, single-flight. Shim Python
  first. Phase plan with fake-agent CI (cql offline-mode pattern).
- **7/27/2026**: Phase 1 built and green in one session (cloud Linux,
  GCC 13). Chunks are typed structs (AgentChunk), not prefixed strings;
  `kind` is i32 on the wire until songc emits enum codecs. Streaming split
  onto its own service id (song dispatch rule). Doc comments in IDL are
  single-line until songc handles multi-line. Seven song findings recorded
  in CLAUDE.md; `patches/song-cstdint.patch` required to build song on
  Linux GCC 13. Repo DESIGN.md (this file) becomes source of truth; the
  copy in Claude Memory is a pointer.
- **7/28/2026**: Phase 2 core landed (macOS this time; suite now 5/5).
  The giant-chunk test found silent data loss: song's `encode_string`
  refuses >1 MB, and a throwing stream dispatcher sends `stream_end`
  before the error reply, so clients saw a clean empty stream (findings
  8 and 9). Decision: savannahd splits TEXT payloads at 512 KiB
  (`kMaxChunkPayload`); clients already concatenate TEXT, so the contract
  holds and split points may legally land mid-UTF8. Non-TEXT chunks stay
  whole ("exactly one RESULT chunk" is load-bearing). Exception paths
  hardened: busy gate cleared via RAII, agent child reaped when the sink
  throws. Decision: `savannahd --tcp PORT` (run_tcp_multi, loopback only
  until HMAC) added ahead of Phase 3 because pipe mode dispatches
  sequentially, making NodeBusy and cancel-while-busy unreachable and
  untestable over pipes.
- **7/28/2026 (Phase 3)**: Mesh plumbing landed. The mDNS self-test found
  song finding 10: DNS-SD requires two-label service types, so the
  `_agent._song._tcp` format from the original design could never register
  (dns_sd BadParam); fixed upstream in song, mesh type is now
  `_agent-song._tcp`. Decision: savannahd carries its own accept loop
  (thread per client, capped at 32) because run_tcp_multi has no
  SecureTransport hook (finding 11). Policy: `--tcp` alone binds loopback;
  `--mdns` binds all interfaces and refuses to start without
  mesh.hmac_key_file, so an advertised node always authenticates. HMAC is
  authentication only, not encryption; TLS-PSK stays a later phase.
- **7/29/2026 (Phase 3 acceptance)**: Two-machine run green: mac + Ubuntu
  26.04 in one `savannah ls`, bidirectional HMAC asks, keyless rejected.
  Bring-up found and upstreamed two more song fixes: runtime_test missing
  <algorithm> under GCC 15, and the Avahi implementation's includes nested
  inside namespace song (the Linux mDNS path had never compiled anywhere;
  no prior build host had Avahi headers). savannah now mirrors song's
  optional avahi-client link dependency. Field note: macOS ALF completes
  the TCP handshake in-kernel but never delivers connections to unapproved
  binaries; looks like a client-side read timeout while loopback works.
  Allow savannahd via socketfilterfw, and re-allow after rebuilds.
- **7/29/2026 (Phase 4)**: Decision: the peer shim wraps the savannah CLI
  via subprocess instead of speaking song natively. song's Python runtime
  is unary-only (no streaming, no SecureTransport, no discovery), and
  reimplementing those in Python would fork the wire logic; the CLI hop
  keeps one implementation of everything hard. The MCP layer itself is
  hand-written stdlib (newline-delimited JSON-RPC 2.0), keeping the
  zero-dependency rule intact. v2: generated Python bindings once song's
  Python runtime learns streaming and HMAC. Payoff loop verified live.
- **7/30/2026 (flagship demo)**: Both nodes now run the real claude CLI
  (tags carry real-claude; tools Bash/Read/Glob/Grep). The roadmap's
  Phase 4 demo executed literally: the mac asked dbj-devone to run its
  own test suite; the remote agent ran ctest, reported 9/9, and explained
  the two opt-in skips, in 15.5 s for USD 0.15. Streaming fix (findings
  14/15) proved out the same day: real first-token latency of 5 to 10 s
  is routine and now survives.
- **7/30/2026**: Deployment posture: Linux nodes run savannahd as a user
  systemd service with lingering (survives reboots, restarts on crash, no
  login needed). Ephemeral ports on every start are fine on purpose: mDNS
  re-advertises, nothing pins. Unit recorded in README. macOS analog
  (launchd) not written yet.
- **8/25/2026 (dash view mode)**: The dash grew the tmux-like piece: a
  full-screen live view per worker (empty Enter/Tab on a board row), with
  Left/Right flipping between workers across the whole mesh and the prompt
  line still live at the bottom. Decision: it rides the CLI's `task tail`
  seam in a respawn loop rather than holding a connection open. tail
  replays then follows one turn and exits, so every rerun is a fresh full
  replay; the screen swaps to a new run's buffer only once it has caught
  up with the last completed one (the transcript is append-only, so the
  newer replay is a prefix-superset), which makes the loop self-healing
  after disconnects and flicker-free by construction. The dash stays a
  thin client with zero wire knowledge; push (song property fan-out or a
  `watch --json` event source) can replace the loop under the same
  rendering. First Go tests landed in dash/ with it (wrap/trim/switch
  helpers plus the tail run state machine driven by synthetic messages).
- **9/17/2026 (session handoff, design B)**: Reviewed the "Session Handoff
  via Savannah" brief (CI job needs a human decision on another machine).
  Decision: design B, decision delegation, and the insight that shrank it:
  the task engine already IS the pause/resume primitive. A worker that needs
  a human ends its turn with a final line
  `DECISION_NEEDED {"question":...,"options":[...],"context":...}` and goes
  idle; a pending decision is a task whose state is idle/incomplete and
  whose last output line carries the marker; the answer is an ordinary
  task_send; the next turn's output clears the flag. Zero server changes,
  no new wire surface, no session migration (design A stays shelved). Not a
  blocking mesh call on purpose: chunk timeouts are sized to agents, not
  hours (finding 14), and a held stream would pin single-flight. The dash
  is the inbox (header count, highlighted rows, view banner, answer inline);
  test_task_flight pins the contract that a marker-bearing final line
  reaches last_line byte for byte. Full write-up: docs/handoff.md, including
  security posture (HMAC authenticates, does not encrypt; answers execute
  with the worker's tool permissions) and stated limitations (convention,
  not enforcement; 1 s poll, no push yet). Field note from bring-up: macOS
  Local Network privacy (TCC) can block third-party binaries from LAN
  unicast with EHOSTUNREACH while platform ssh/nc/ping work; the ssh tunnel
  plus --addr 127.0.0.1:PORT is the proven workaround and doubles as the
  locked-down-network recipe.
- **9/17/2026 (task_rm)**: Field gap found minutes after the handoff
  landed: a cancelled or failed task sat on every board forever (the auth
  expiry relic on dbj-devone), and the table had no remove operation at
  all. Added `task_rm(id) -> bool` through the whole stack: IDL method,
  supervisor `remove()` (refuses running tasks, joins the worker, prunes
  any worktree, erases), CLI `task rm`, shim `task_rm` tool, dash Ctrl-X
  on the board (a printable key would collide with the prompt input). The
  table switched from unique_ptr to shared_ptr on purpose: tail() streams
  a replay for seconds without holding the supervisor lock, so remove()
  drops the table entry while a live tail keeps the Task alive through
  its own reference. cancel() now clears the branch after pruning so a
  later rm does not prune twice. rm of an idle worktree task discards
  that worktree, same contract as cancel: harvest results before
  forgetting a worker.
- **9/17/2026 (local-session attention, 5c)**: Answered "my iTerm tab hell
  is unmanageable past 5-6 sessions." Key distinction: savannah's workers are
  headless sessions savannahd owns; the user's tabs are interactive sessions
  it cannot see. So the fix is a bridge, not the mesh. A Claude Code hook
  (`hooks/session-status.py`, stdlib) fires on SessionStart/UserPromptSubmit/
  Notification/Stop/SessionEnd and upserts a per-session status file under
  ~/.claude/savannah/sessions; the dash reads them into a LOCAL SESSIONS
  section above the mesh workers, floats the ones needing you (a permission
  prompt or idle nudge, from the Notification event) to the top, and jumps to
  the iTerm2/tmux tab on Enter. One unified header counter sums sessions
  waiting + pending worker decisions: one glance, total. Pure local files, no
  daemon/network/tokens, so `--no-mesh` is a standalone tab monitor for a
  locked-down work box. Confirmed the Claude Code hook schema via the
  claude-code-guide agent (Notification carries notification_message and
  notification_type permission_prompt|idle_prompt; env like ITERM_SESSION_ID
  inherits into the hook). Also answered the recurring "does this use an API?"
  question: no. Mesh is song's binary wire protocol over TCP (HMAC, not
  HTTP/REST); each node's brain is the claude CLI subprocess, which is the only
  thing that talks to Anthropic's API (HTTPS), holding the auth. savannah never
  holds an Anthropic key. install.py merges the hook into settings.json
  (idempotent, backs up, --uninstall); test_hook.py pins the state machine.
- **10/27/2026 (local work sessions, 5d)**: The problem was the owner's own
  habit, not the mesh. Every work item is an iTerm2 tab split in two:
  interactive Claude Code in a git worktree on top, a shell cd'd into the
  same worktree below. Past a handful of tabs nobody remembers what each
  session was doing, and there was no way for a hub session to talk to the
  others except the human typing. Decisions: (1) the brain stays the
  interactive Claude Code in the upper pane, NOT a mesh task; a `task_*`
  worker is headless and savannahd-owned, and the owner wants to sit in
  these sessions. (2) A work session is a local, file-owned object in the
  same spirit as hooks/: `~/.claude/savannah/work/<name>/record.json` plus
  `notes.md`, zero savannahd or song involvement, zero tokens spent by the
  tool. (3) iTerm2 first, driven over AppleScript (`create tab with default
  profile`, `split horizontally with same profile`, `write text`, `select`,
  `close`), behind a four-method Terminal seam (create_split_tab, write,
  focus, close_tab) so tmux can plug in later without touching the verbs;
  the osascript binary is `$SAVANNAH_OSASCRIPT` so tests run a fake. (4)
  Typing into the pane (`write text`) is the only input channel into an
  interactive Claude Code session; hooks can add context to a session but
  cannot speak to it, so `say` is how the hub talks to a session, and it is
  one-way. (5) The join between a work session and its live Claude Code
  session is computed at read time, `realpath(hook.project) ==
  realpath(record.worktree)`, preferring the hook whose iTerm id matches the
  recorded Claude pane, else the newest; `work ls` and the dash both do it,
  and neither side writes into the other's file. (6) Notes are plain text
  appended with a local timestamp heading, for the human, in the owner's
  words; on `rm` they move to `archive/<name>-<created>.md` rather than
  vanishing, and the branch is never deleted. Shim gained `work_*` tools
  whose descriptions insist these are the owner's local tabs, not workers;
  the hook gained `last_prompt` and `transcript_path` so a tab can say what
  it was doing; the dash gained a WORK column and `offline` rows (last note
  in WHAT, Enter still focuses the recorded pane). Build-time findings:
  iTerm2 tabs have no AppleScript id, so `tab_id` is informational
  (`w<window>t<index>`) and `rm` closes by pane ids; `rm` runs `git worktree
  remove` before closing the tab so a refused dirty worktree leaves
  everything in place; `new` rolls back its worktree and branch if the
  terminal step fails. Stated limitations: macOS + iTerm2 only; `say` and
  `sh` type blind (Enter pressed, no reply read, readiness unchecked);
  nothing watches the panes, a hand-closed tab is `offline` until `rm`;
  `.savannah-worktrees/` sits untracked inside the repo; hook files are
  trusted; the real AppleScript is compile-checked against iTerm2's
  dictionary, not executed in CI. Deliberately NOT done: owning the Claude
  brain as a mesh task (would make these headless and savannahd-owned, the
  opposite of the point), and hook-side writes into work records (the hook
  stays a dumb best-effort recorder; one writer per file). Tests: test_work
  (temp work dir, temp sessions dir, throwaway git repo, fake osascript),
  test_shim extended through the MCP frames, test_hook for the two new
  fields, Go tests for the join and the offline rows.
  Live bring-up on the mac the same day found two things the fake could not:
  `index of t` on the tab reference returned by `create tab` is not gettable
  (iTerm2 raised -1728), so `tab_id` is now derived from the tab count at
  creation, and every id is read with an explicit `get`; and a script that
  failed after the tab existed left an orphaned tab running `claude`, so the
  create script now closes its own tab on any error before rethrowing, and
  the python rollback (worktree and branch) was confirmed live. Also noted:
  a fresh worktree is a new folder to Claude Code, so the first launch sits
  at the folder-trust prompt and the hook join reads `offline` until it is
  answered. End-to-end smoke (new, sh, jump, say, rm) is green against the
  real iTerm2; it stays out of CI on purpose.
- **10/29/2026 (the hub, 5e)**: Live testing of 5d showed the tool was one
  step short of the owner's actual picture: not "a tab per work item that I
  drive from a shell" but "one Claude session in the directory that holds
  ALL my repos, which opens the tabs and reads them back while I watch the
  board". Two gaps. (1) The peer shim was registered only in savannah's own
  `.mcp.json`, with relative paths, so a Claude started in `~/ng/dbjwhs` had
  no `work_*` tools at all. `work hub DIR` fixes the wiring: it merges a
  `peer` entry with absolute paths into `DIR/.mcp.json` (other servers kept,
  malformed file refused), drops a starter `CLAUDE.md` (template
  `work/hub_CLAUDE.md`, never overwrites) that tells the hub Claude its job is
  to delegate to tabs and not edit repos itself, then execs `claude` in DIR.
  (2) `say` had no reply channel: the hub could type into a tab but only the
  human could read the answer. `work output <name> [--last N]` (shim
  `work_output`) parses the transcript Claude Code itself writes for that tab
  (the hook's recorded `transcript_path`, else the newest `.jsonl` under
  `$CLAUDE_CONFIG_DIR/projects/<encoded worktree>/`) and returns the last N
  turns as prompt + assistant text, dropping thinking, tool calls, tool
  results and sidechain lines. Decisions: read Claude Code's own file rather
  than scrape the pane or wrap the interactive session in a pty, because the
  file is complete, UTF-8 and already there; pin the subset we read with a
  hand-written transcript in test_work rather than pretend it is a contract;
  keep the hook path primary and the projects-dir guess a fallback; the
  hub stays a Claude Code session with files on disk, no new daemon, nothing
  in savannahd or song. Rejected: a `work hub` that is its own TUI or REPL
  (the dash already is the board; the hub's brain is Claude), and extra
  `claude` arguments through `hub` (use `--no-launch`). Live on the mac the
  same day: `hub ..` wrote both files into `~/ng/dbjwhs`, and `output`
  read two real turns back from a tab opened with `new` and driven with
  `say`. Tests: test_work (transcript fixture, projects fallback,
  `CLAUDE_CONFIG_DIR`, hub create/merge/keep/refuse/exec via a fake claude),
  test_shim (`work_output`, `last` validation).
  Same evening, second live test: the owner started `claude` in the hub and
  asked for pi to 20 digits; the hub computed it itself with Bash. Two
  more fixes. The template was too polite ("every real task") and only knew
  repo tasks; it now says EVERY request becomes a tab, and `hub` creates
  `DIR/.savannah-scratch/` (own short CLAUDE.md) for tasks that belong to no
  repo, because a tab opened in the hub dir would read the hub CLAUDE.md
  and become a hub. And "open claude" was the wrong verb for the owner:
  `savannah hub DIR` now remembers DIR in `~/.claude/savannah/hub.json`, and
  the C++ `savannah` binary with no arguments execs that hub (`savannah hub`
  / `savannah work ...` forward to the python module, path baked in at
  build as `SAVANNAH_WORK_PY`), so daily use is the one word `savannah`.
  Rejected: making bare `savannah` hub the cwd (it would scatter
  `.mcp.json`/`CLAUDE.md` into whatever directory you happened to be in).
  test_work now also drives the built CLI (bare, `hub`, `work`, missing
  module) when CMake hands it the binary.
  Third live test, headless (`claude -p "calculate pi to the 20th digit"`
  in the hub): the hub now called `work_list` and `work_new` for a scratch
  tab, exactly as the template says, and was stopped by permission prompts
  on its own MCP tools. So `hub` also merges `enableAllProjectMcpServers`
  and allow rules for the nine `work_*` tools plus `Bash(sleep *)` into
  `DIR/.claude/settings.json` (everything else kept, malformed refused,
  mesh tools deliberately not pre-allowed). Writing Claude Code settings is
  the owner's call, so that step was left for them to run.
- **11/3/2026 (direction reset: the board is the front door, 5f)**: Live
  use of 5e showed the two previous steps had drifted from the owner's
  picture. They did not want a Claude session as the thing they open; they
  wanted a standalone uber terminal: open savannah, see every work item,
  make a new one (a named tab, Claude on top, the worktree shell below),
  jump to it, steer it, close it, eight or more at a time across repos. The
  hub put a model into a loop that should be deterministic (first live run:
  the hub did the task itself; third: it stopped at its own permission
  prompts), and the AppleScript seam re-implemented plumbing iTerm2 now
  ships. Decisions: (1) bare `savannah` execs the dash in work mode, the
  board (`savannah mesh` is the old mesh board); the C++ CLI stays the one
  binary on PATH and the dash runs `savannah work ...` for every key, so
  the board and the CLI cannot disagree. (2) The Terminal seam moves to
  iTerm2's own `it2` CLI (iTerm2 3.7.6, the copy inside iTerm.app;
  `$SAVANNAH_IT2`): `tab new --window`, `session set-name/run/split/focus/
  close`, `app activate`, `session list --json`; AppleScript and
  `tools/fake_osascript.py` are gone, `tools/fake_it2.py` replaces them and
  the tests assert exact argv. (3) The hub and the `work_*` MCP tools stay
  as an optional layer for a Claude that wants to open tabs; the strict
  "every request is a tab" template and `.savannah-scratch/` stay as they
  were, parked, no longer the front door; `hub.json` doubles as the memory
  of the folder of repos the board offers (`work repos DIR`). (4)
  savannah's own worktree layout stays (`<repo>/.savannah-worktrees/<name>`,
  branch `work/<name>`), not Claude Code's `-w`, so a work item is
  savannah's object with a record, notes and an archive; Claude Code's
  `-n <name>` names the session so the tab title and `/resume` agree. (5)
  Borrowed from the field (agent-deck, ccmanager, claude-squad): restore
  after restart (`work open`: focus the tab, or make it again and `claude
  --continue` when the tab is gone), `.worktreeinclude` (the gitignored
  files a fresh worktree needs), and archive-before-delete, which 5d
  already had. Live it2 findings on the owner's Mac, pinned by the fake:
  `tab new` from a script needs an explicit `--window` ("No current
  window"), so the module uses the window of the session it runs in
  (`ITERM_SESSION_ID`), else the first window listed, else `window new`
  whose own tab becomes the work tab; `tab close --force` prints "Tab
  closed" and closes nothing, so tabs are closed pane by pane with `session
  close --force`; `session run --session S -- TEXT` takes the text as an
  argument, so no quoting layer of ours is involved; every call costs 200
  to 500 ms; `session get-status` is iTerm2's own Claude Code status hook
  (installed alongside ours, both kept: ours carries the transcript path
  and project the join needs). The first end-to-end run then showed the
  typed line landing in the tty queue before the shell was up: oh-my-zsh's
  "Would you like to update? [Y/n]" read one key and turned `cd` into `d`
  (an omz alias, so the rest ran in the wrong directory). Fix: both lines
  start with a space that nothing misses (and that `hist_ignore_space`
  keeps out of history); `tab new --command` (a pane that runs Claude
  directly) was considered and rejected because it runs without the
  owner's shell environment and the pane closes when Claude exits. Also:
  the tab name is the terminal title, which the shell's auto-title rewrites
  at every prompt, so `set-name` moved after the run and is best effort;
  `claude -n <name>` is what names the tab while Claude is up. Rejected: Claude Code's `--tmux` and `-w` as
  the substrate (would give up the named-tab habit and savannah's own
  records), a tmux-first rewrite (the owner lives in iTerm2 tabs; the seam
  still reserves tmux), and reading pane text through it2 as the reply
  channel (the transcript file is complete and already there). Tests:
  test_work rewritten against the fake it2 (argv-level assertions, the
  no-window path, a mid-create failure closes the tab, `open`
  focus/reopen/resume/leftover-pane, `repos`, `.worktreeinclude`,
  `pane_alive`, bare `savannah` execs a fake dash and `savannah mesh` adds
  `--mesh`), test_shim (`work_open`), Go tests for the work board (dialog,
  keys, argv per command).

### 11/3/2026, later (the board fills the screen; a note on every row)

The owner's first look at the board on a 2000 px window: the table sat in
the top-left corner with the rest of the window empty, and a plain tab (one
opened by hand, no work record) had nowhere to keep a note. Decisions:

1. **The layout follows the terminal.** The sessions table plans its
   columns from the width: under 120 columns the old compact plan; from 120
   on a TAB column, a NOTE column (the last note's first line) and PROJECT
   widened to the full `~/...` path when every path fits in 40 percent of
   the room, WORK grown to the longest name. The rest of the height is a
   detail panel for the highlighted row: its notes (every entry of
   notes.md, oldest first, the newest kept when they overflow) beside the
   end of its Claude's last reply, with the last prompt and the tab, branch
   and state above. The reply is `work output --last 1`, fetched when the
   highlighted row changes and when that row's hook file is updated (every
   prompt and every finished turn), never on a timer: one transcript parse
   per turn, not one per tick. The prompt box grows with the width too.
   Under 90 columns the panel stacks, under about 20 lines it is left out.
   (`dash/board.go`: sessionColumns, panelLines, refreshPanel.)
2. **Every row can carry a note; a plain tab is named first.** Ctrl-T on a
   plain tab turns the prompt line into "name this tab" (prefilled from the
   directory), Enter runs the new `work adopt <name> --session=<hook id>`,
   and the note prompt follows. Adopt writes an ordinary record pointing at
   the tab's directory and Claude pane with `adopted: true` and opens
   nothing; the pane match in the join rule binds exactly that tab, so two
   tabs in one directory stay apart. say, output, open, jump and notes work
   unchanged. `rm` of an adopted record closes the pane and archives the
   notes but never touches the directory (no git worktree remove, whatever
   the flags). Rejected: notes keyed by the Claude session id or by
   directory outside the work records (a second notes mechanism, and a
   directory key merges two tabs in one repo); `rm` leaving an adopted tab
   open (its row would come straight back as a plain tab).
3. Tests: `dash/board_test.go` (column plans never exceed the width, wide
   and compact headers, the panel for work, plain and offline rows, exact
   panel height, the Ctrl-T naming flow, suggestName, notes parsing,
   wrapping); `test/test_work.py` adopt section (record, join, note, say,
   sh, refusals, rm keeps the directory, open reopens and keeps adopted);
   `test/test_shim.py` work_adopt. Not verified live: adopting one of the
   owner's real tabs (rm would close it); the layout itself was checked
   live through a pty capture of the dash at 200 columns.
4. Live finding, same evening: `say` through `it2 session run` typed the
   text into the demo tab's Claude but never submitted it. `run` appends a
   newline (LF), which Claude Code's input box takes as a line break; the
   Enter key sends a carriage return. `ITerm.write` (say and sh) is now
   two `session send` calls, the text then `\r`, and a shell accepts the
   CR just the same. The smoke test the day before used `echo` in place of
   claude, which is why a shell newline looked fine; the fake cannot see
   this either, so it is pinned by the argv checks and this note.

### 11/3/2026, night (sections, drag, names, polling)

Third ask of the evening: "name each session", "session priorities
draggable: a top section of active high priority and a bottom section that
is less priority", and "know if a session is polling something for me and
communicate the status of the polling back to savannah".

1. **Two sections, the owner's order, kept in the records.** Each record
   carries `priority` ("active" or "later") and `rank`; the board shows
   ACTIVE then LATER, named rows by (rank, name) inside each, and the
   attention sort no longer moves a named row: the glyph, the colour and
   the "N need you" count carry it, because a row that jumps while you
   reach for it is worse than a glance at the header. Unnamed tabs close
   LATER in attention order, with their iTerm2 tab title in parentheses in
   the WORK column (`it2 session list --json` every 5 s; the `title` field
   is clean, `name` escapes slashes). Shift-Up/Down (Ctrl-Up/Down too)
   drags one step; the dash renumbers the sections 10, 20, 30 and runs
   `work move` only for the records whose place changed, after redrawing
   (optimistic; the 1 s re-read puts back whatever the CLI refused). `new`
   and `adopt` write `priority: active, rank: <created>`, so a new session
   lands at the bottom of ACTIVE. Rejected: the order in a dash-side file
   (two sources of truth, and `work ls` could not show it); a third
   "unnamed" section (two were asked for; the parenthesised title tells an
   unnamed row apart); mouse drag (Bubble Tea has it, the keys are enough
   and work over ssh). (`dash/order.go`; `work move`.)
2. **Ctrl-R names.** On a plain tab it is `work adopt` without the note
   that Ctrl-T adds, the name prefilled from the tab title (what Claude
   Code or the owner called the tab) before the directory; on a work
   session it is the new `work rename OLD NEW`, which claims NEW, moves
   record, notes and status and removes OLD. The worktree path and the
   branch keep the old name: renaming a checked-out worktree and branch
   under a running Claude is a bigger operation than a label change, and
   the label was the ask. The join is by path and the hook knows nothing of
   names, so a renamed session stays joined.
3. **Polling is self-reported.** `work status NAME -- "text"` writes
   `status.json` `{text, updated, count}` (count +1 per report; `--clear`
   removes it; `--here` finds the record from `$ITERM_SESSION_ID`, else
   the cwd). The SessionStart hook hands a work session's Claude that exact
   command as `additionalContext`, phrased as statements, not instructions
   (Claude Code treats imperative hook context with suspicion). The board
   shows state `polling` with the text, count and age, a panel line and a
   header count, only while the report is LIVE: the session is working and
   the report is newer than the hook's `updated`, which the hook stamps at
   the prompt and touches only at Stop, Notification and SessionStart; a
   report from an earlier turn stays in the panel as "last status, not
   live" until cleared. Rejected: inferring polling from tool-call patterns
   (the hook sees no tool calls, and a guess would be overclaiming);
   clearing the report from the Stop hook (join logic on a write path, and
   the liveness rule needs no write). Honest limits: an unreported wait
   looks like "working"; a permission prompt mid-turn hides the live marker
   until the turn resumes. (`dash/polling.go`; `work status`;
   `hooks/session-status.py`.)
4. Tests: `dash/order_test.go` (sections, planDrag, renumber writes only
   changes, the drag keys through the model with cursor follow and boundary
   crossing, Ctrl-R on plain and work rows, rename refusals, section
   headers and the empty hints, titles, suggestName from the title, polling
   live, stale and done, readStatus and readWork); `test/test_work.py`
   move, rename and status sections (incl. `--here`); `test/test_hook.py`
   the SessionStart context; `test/test_shim.py` work_move, work_rename,
   work_status. ctest 12/12 (2 skipped by design), `go test` green. Live:
   the board in tab 11 restarted on the new binary; the demo tab's Claude,
   asked through `work say` to run `work status demo` before a 45 s sleep,
   showed on the real board as `polling: waiting for sleep (poll 1 of 1)
   (1 poll, 14s ago)` with `1 polling` in the header while `work ls`
   showed the same STATUS; the hook run by hand against the demo worktree
   printed the context naming `build/savannah work status demo`; the real
   unnamed tabs showed their titles. Python side by a fork; its one
   deviation from the brief: `status --here` takes every positional as text
   (argparse cannot tell a name from text once the name is optional).

### 11/5/2026 (titles, snapshot and restore, one log)

Fourth ask: the name rule refused "Main Claude Code Session", so "a
separate free-text title (capitals, spaces) that the board shows while the
slug stays the identifier underneath"; "save all session state if requested
due to a pending reboot and iTerm relaunch, and when things are back get
everything set up the way it was with the Claude sessions opened again with
their state loaded"; and "Savannah needs logging: the raw log always
verbose, a key in the stamp saying normal, debug or verbose, and the
interface shows only what the user wanted; is this solved in the Go world
already?"

1. **Title beside the name, never instead of it.** The record gains
   `title` (free text, first line, 120 chars); `work title NAME -- TEXT`
   and `--clear` set it, `new` and `adopt` take `--title`, `ls` shows a
   TITLE column. The board's WORK column shows the title when there is one
   (28 columns, cut with `~`), the panel leads with it and keeps the name
   beside it, prompts say "say to <title>". The name stays what every verb,
   the worktree, the branch and `claude -n` take, so nothing that works
   today changes meaning. Where a name is typed (Ctrl-R, Ctrl-T, Ctrl-N) the
   board now accepts words: a valid name is used as typed, anything else is
   slugged (`Fix the parser` to `fix-the-parser`, `-2` when taken) and the
   words become the title; the dialog's hint shows the derived name before
   Enter. Ctrl-R on a work session edits the title; the slug rename stays a
   CLI verb (`work rename`), since a label edit is what the key is for and
   two meanings on one prompt line is a guessing game. Rejected: relaxing
   the name rule itself (names are directory names, branch names and tab
   names; spaces and capitals in all three is a tax forever); showing the
   title in the iTerm2 tab (the tab is named by `claude -n`, and `/resume`
   relies on it).
2. **Snapshot and restore are two verbs over the records plus the hook.**
   `work snapshot [--note]` writes `<work dir>/snapshots/<stamp>.json`
   (and `latest.json`): every record with its tab, panes, worktree and,
   from the hook file joined at that moment, Claude Code's session id and
   transcript path, plus every plain tab (directory, session id, pane,
   title). `work restore [STAMP|latest] [--dry-run] [--no-plain]` walks
   it: a record whose pane is gone gets its tab remade in its worktree with
   `claude -n <name> --resume <session id>` (else `--continue`, else
   fresh), a plain tab a single pane with `--resume`, a live one is skipped,
   nothing is ever closed. Claude Code's own state is its transcript, so
   `--resume` is the whole "state loaded back in"; a turn that was running
   at the crash is gone and the doc says so. The board's Ctrl-S screen is a
   thin client over the three verbs (`snapshots --json` lists; `s`, `d`,
   `r`), with a one-time hint on the board after a start when named rows
   are offline and a snapshot is under two days old. `snapshots` is a
   reserved name on both sides. Rejected: restoring from the records alone
   with no snapshot (the records do not know which tabs were open, and an
   offline record is the normal state of a parked task, not a crash);
   driving iTerm2's own window restoration (opaque, and it restores shells,
   not Claude conversations); a daemon that snapshots on a timer (nothing
   runs when the board is closed; the owner asked for "if requested").
3. **One log, always verbose, filtered on read.** Yes, this is solved:
   Go's `log/slog` (stdlib) writes leveled `key=value` text records to any
   writer and lets a handler rename levels, Python's `logging` does the same
   with a `RotatingFileHandler`, and a line with `level=` in it is what a
   reader filters on. So: one file, `$SAVANNAH_LOG_DIR/savannah.log`
   (default `~/.claude/savannah/log/`), every piece appends in slog's text
   form with `src=dash|work|hook|shim`, a VERBOSE level below DEBUG (`-8`
   in slog, `5` in Python; Python's WARNING is renamed WARN so the stamps
   agree), 10 MiB rotation with three kept on both sides, and the Go writer
   reopens when the file under its path was swapped. Readers: `work log
   [--level normal|debug|verbose] [--lines N] [--follow]` and the board's
   Ctrl-L view (`n`/`d`/`v`, following the end). What goes where: INFO is
   what you did and what came of it (every board action, every CLI verb and
   its refusal), DEBUG is every subprocess with argv, exit and timing plus
   every change of the row set, VERBOSE is payloads and the periodic polls
   (titles every 5 s, mesh task lists, the output view) so debug stays
   readable. No new dependency on either side. Rejected: one file per
   piece (the point is seeing the board's `say` next to the CLI's `it2`
   call next to the hook's event, in order); JSON lines (grep-able text was
   the ask, and slog's text form already quotes what needs quoting); a
   `--verbose` flag that changes what is written (the raw log is always
   complete, by the owner's rule).
4. Tests: `dash/logging_test.go` (level names, the filter, the tail read
   with a torn first line, rotation at the limit, the writer reopening
   after a swap, `openLog` output and `run`/`poll` levels, the Ctrl-L view
   through the model), `dash/snapshot_test.go` (argv, the screen through
   its keys and messages, the one-time hint), titles in `dash/board_test.go`
   and `dash/order_test.go` (nameFor, nameSuggestion, the WORK cell and
   panel, Ctrl-R editing a title, words in the dialog, `snapshots`
   reserved); `test/test_work.py` title, log and (`test/test_restore.py`)
   snapshot/restore sections; `test/test_hook.py` and `test/test_shim.py`
   for their logging and the new tools.

### 11/9/2026 (the board grouped by repository)

Fifth ask: "one of the columns savannah shows is the project, I would
like that organized a little better so I can see all ZFS Claude sessions".

1. **Group inside the sections, never instead of them.** Ctrl-G (and
   `savannah --group`, `--no-group`) gathers each section's rows by
   repository, repositories in the order their first row appears, the
   owner's rank order kept inside each group, a dim `  zfs (4)` header per
   group (with the full path on a wide board), and the PROJECT cell as the
   path inside the repository (`.`, `dash`, the worktree's name). The
   repository is read from the directory, never from a git subprocess:
   `<repo>/.savannah-worktrees/<name>` is that repo, else the nearest
   `.git` walking up, a `.git` file (`git worktree add`) followed to its
   main repository, a directory under no repository its own group; cached
   per path for the run. The choice is remembered in `$SAVANNAH_BOARD_FILE`
   (`~/.claude/savannah/board.json`), the board's first and only
   preference file (a UI preference, not session state, so the "dash owns
   no state" rule stands). Dragging is refused while grouped: a drag edits
   the rank order, and writing ranks in the grouped order would silently
   rewrite the owner's own order. Rejected: a third section per repo (the
   sections are the owner's priority, not the filesystem's); sorting by
   PROJECT (loses the rank order); a filter typed on the prompt line (the
   ask was to see them organised, not one at a time); `git rev-parse` per
   row (a subprocess per row per second, for an answer a stat gives).
2. Tests: `dash/group_test.go` (the root finder on temp directories with a
   `.git` dir, a `.git` file and none, the labels, the grouped order and
   its headers in the view, Ctrl-G with the cursor following and the file
   written or refused, the drag refusal, the flags, the help line that
   drops its last hint when narrow); `test/test_work.py` checks that
   `savannah --group` reaches the dash and `--help` does not.

### 11/9/2026, later (the tabs you opened by hand, named for you)

Sixth ask: "when savannah comes up, figure out a good name for each
Claude session by asking them; later I can change them if needed".

1. **Ask the transcript, not the tab.** Typing a question into a live tab
   would be a prompt to that session (or the answer to a permission
   prompt waiting there), would spend its context and its tokens, and
   would interrupt whatever it is doing. The tab's transcript is what the
   tab knows, so `work autoname` reads it: the human prompts (slash
   commands and interruption notices dropped) and the latest reply, and
   asks a headless Claude for a two-to-five word title over an excerpt
   (directory, first three prompts, the latest prompt, the head of the
   latest reply). The call is `claude -p --safe-mode
   --no-session-persistence --strict-mcp-config --tools "" --max-turns 1
   --output-format json --model haiku`, from the temp directory, with
   `SAVANNAH_HOOK_IGNORE=1` so the session hook writes nothing: safe mode
   turns hooks off (verified live: no session file), the env var is the
   guarantee that does not depend on that. Three seconds and about two
   hundredths of a cent per tab in the live check, four tabs at a time.
   The name is derived from the title the way the board derives one from
   words, `-2` when taken, and the tab is adopted with the title
   (`adopt_session`, the shared half of `adopt`). The fallback is the first
   prompt's first line, and the result says which (`how`, `claude_error`).
2. **The board asks once per tab, when it has something to go on.** On
   every sessions read the dash hands every plain row with a prompt that
   it has not submitted this run to one `work autoname --json <ids>`,
   reports the result on the status line, and re-reads. A tab with no
   prompt yet is submitted once it has one; a refused tab is not retried
   until the next start (no retry storm on a broken CLI). Off with
   `--no-autoname` or `"autoname": "off"` in the board file (hand-written,
   nothing on the board sets it; the board file's writers load before they
   save so Ctrl-G never wipes it). Rejected: naming at the first prompt
   from the hook (one prompt is a thin excerpt, and the hook stays a
   recorder); a name typed back into the tab's title (iTerm2's auto-title
   beats set-name, found 11/5); asking the live session (above); a
   confirmation dialog per name (the ask was names on arrival, with
   Ctrl-R and `rename` as the correction).
3. Tests: `test/test_work.py` autoname section (a fake `claude` that records
   its argv and environment: safe mode, no tools, haiku, the excerpt as the
   prompt, the hook told to stand down; prompts and excerpt from a
   transcript and from the hook alone; title cleaning and slugs; dry run;
   unique names for one title; the id filter; already named and unknown
   ids skipped; the fallback on a failing or missing claude; `--no-claude`);
   `test/test_hook.py` (`SAVANNAH_HOOK_IGNORE` writes nothing);
   `dash/autoname_test.go` (which tabs are pending and once only, the
   sessions tick starting a run, the status lines, the flags, the board
   file keeping both keys).

### 11/10/2026 (idle is green, working is yellow)

Seventh ask: "all the sessions savannah is monitoring, when idle, are
yellow; that looks odd. I want them green, and if they are working they
should be yellow."

1. **The cause was the hook, not the palette.** Claude Code sends a
   Notification of type `idle_prompt` once a tab has sat unused for a
   minute, and the hook mapped every Notification to `waiting`: so every
   idle tab turned into one that "needs you" after sixty seconds, yellow,
   counted in the header. The nudge now refreshes the timestamp and leaves
   the state alone (its type is recorded, no message); a session with no
   file yet is `idle`. The board reads files an older hook stamped
   `waiting` for the nudge as `idle` (`normalizeSession`), so nothing has
   to be cleaned up by hand.
2. **A traffic light.** With the nudge out of the way the colours follow
   the states the way the owner asked: red for `waiting` (a permission
   prompt or a question; the "N need you" count and a pending mesh
   decision are red too), yellow for `working` (a polling row is a working
   one), green for `idle` and `done`, faint for `offline`. One function,
   `rowStyle`, so the rule lives in one place. Status-line warnings stay
   yellow: they are refusals and errors, not rows.
3. **Tests.** `test/test_hook.py` (the nudge keeps `done`, records its
   type and no message, refreshes the timestamp; first-seen is `idle`);
   `dash/sessions_test.go` (`normalizeSession` turns the legacy file into
   idle and keeps a permission prompt waiting; `TestRowStyle` pins the
   colour per state).

### 11/10/2026, later (install.sh)

Eighth ask: "on my other system, what do I do, pull and then how do I
build; can we create an install script to make this easier".

1. **One script, every step idempotent.** `install.sh` is the README's
   build section as a program: tool check, song sibling (clone when
   missing, build when `libsong.a`/`songc` are missing or after `--pull`),
   cmake configure and build, the dash target when go exists, the hook
   installer, a symlink into `~/.local/bin`. Running it again after a pull
   is the upgrade path; `--pull` does the pull too, fast-forward only, so
   a diverged checkout stops rather than merges.
2. **Dry run as the test seam.** `--dry-run` prints each command as
   `+ cmd` and runs none; `test/test_install.py` drives that against temp
   song directories (built, missing) and checks the commands and their
   order. The real steps are cmake, git and the hook installer, each
   tested elsewhere; what the script adds is the sequencing, and that is
   what the test pins.
3. **Stated limits.** It installs none of the tools (brew or apt do), does
   not configure the mesh, and cannot restart open Claude Code tabs. Bash,
   not Python, because it is the thing that runs before anything else is
   known to work; bash 3.2 (the Mac's) is enough.

### 11/10/2026, later still (the owner's checkouts as a tree)

Ninth ask, with a screenshot of thirty tabs: the owner's repository work
happens in checkouts named `<repo>-<TICKET>` beside the repository
(`~/ng/delphix/zfs-DLPX-98816` next to `~/ng/delphix/zfs`, always git
worktrees, always that pattern), and the board should show zfs /
zfs-DLPX-12345 / zfs-DLPX-6789, and name the tabs that way.

1. **The checkout is a first-class fact.** `repoInfo` gained `checkout`,
   the directory holding the row's `.git`. A git worktree already grouped
   under its main repository (the `.git` file); a clone named `<X>-<ID>`
   beside a repository `<X>` now does too (`siblingMain`, the longest
   sibling so `dlpx-qa-gate-DP-2702` is not `dlpx`'s), and a dash in a
   name alone proves nothing (`dp2817-watch` stays its own group). Both
   rules read the filesystem, never git.
2. **The tree is sorting plus the cell, not more header lines.** Inside a
   group the main checkout leads and the other checkouts follow by name,
   rank order kept inside each; the PROJECT cell is the checkout's name
   (`.` for the main one) plus the path inside it. Sub-headers per
   checkout were considered and dropped: with thirty rows and a dozen
   checkouts they would cost a screen, and the sorted cell reads as the
   tree the owner drew. The rank order now holds only inside one checkout
   while grouped, stated in the README.
3. **Names from the checkout.** `work autoname` names a tab after its
   checkout when `checkout_name` finds one (`zfs-dlpx-98816`, `-2` for a
   second tab there), else from the title as before. The title stays the
   model's, so WORK still says what the tab is doing while the name says
   where. Names are lowercase by the existing rule; the ticket keeps its
   case in the path and the title.
4. **Tests.** `dash/group_test.go` (`findRepoRoot` with a worktree, a
   sibling clone, the longest sibling, a lone dash; `inRepoLabel` on a
   real layout; `TestGroupOrdersByCheckout` for the order and the view);
   `test/test_work.py` (`checkout_name` on every shape; a dry run naming
   two worktree tabs `zfs-dlpx-98816` and `-2`, a clone `zfs-cp-11610`, the
   main checkout by its title).

### 11/10/2026, evening (ask every tab what it is doing)

Tenth ask: "a way to invoke from savannah a message to all Claudes asking
for a summary of what they are; I believe there is a built-in skill in
Claude Code for this".

1. **The built-in, and why savannah does not drive it.** Claude Code has
   cross-session messaging (2.1.224+): `ListAgents` and `SendMessage` from
   inside a session, delivered between the receiver's tool calls or as a
   new turn, replies by the receiver's choice. The socket protocol is
   undocumented, only a Claude can send, and a sender cannot see whether
   a receiver is mid-work or at a permission prompt. savannah's hook files
   know exactly that, which is the whole value of doing it here.
2. **`work ask`: say, guarded, with the reply collected.** The question is
   typed into every tab whose hook state is idle or done; working tabs are
   not interrupted, waiting tabs have a prompt up that typed text would
   answer, the asking session (found by walking this process's ancestors
   to the hook's recorded pid) is never asked itself. The reply is
   detected the way the board detects everything: the hook file shows the
   question as `last_prompt` and the state `done`; the text comes from the
   transcript's turn with that prompt. Each work session keeps its reply
   as `summary`, so the answer survives on the record and in the panel.
3. **The board asks twice.** Each asked tab spends one turn of its own
   context, thirty tabs is thirty turns, so Ctrl-A first says how many it
   would ask and the second press asks. The board stays up while the CLI
   waits: the rows go yellow and back to green in front of you, which is
   the progress bar; the replies open as a screen when the CLI returns.
4. **Tests.** `test/test_work.py` (skip reasons; a real run against the
   fake it2 with the hook files flipped and transcripts written while the
   CLI waits; summary kept; timeout, `--no-wait`, offline, usage);
   `dash/ask_test.go` (arm, ask, busy, the screen, the status, Esc, `a`,
   errors, nothing askable; the panel's summary line); `test/test_shim.py`
   (`work_ask`).

Addendum, same evening: "when they reply it should be added to each
one's notes field". The reply is now appended to the session's `notes.md`
too, the question on the note's last line so the NOTE column shows the
answer's first line; the board's note parser only takes a `## ` line of
the stamp's exact shape as a heading, since a reply may carry headings of
its own. The summary field stays: it is the latest reply whatever notes
come after it.

### 11/10/2026, night (the board and the CLI must read a hook file the same way)

The first Ctrl-A on a board of thirty tabs said it would ask most of
them; the run asked three and listed the rest as "waiting for you".
Their files had been stamped `waiting` for the idle nudge by the hook
from before this morning's fix, and nothing rewrites such a file until
the tab's next event (the new hook's nudge kept whatever state it
found). The board already read those files as idle (`normalizeSession`),
the CLI did not, so the count and the run disagreed.

1. **One reading rule, in both readers.** `work/savannah_work.py` now
   runs every hook file through `normalize_hook` (state `waiting` with
   `notify_type` `idle_prompt` is `idle`, no message), the mirror of the
   board's `normalizeSession`. Everything built on `load_hook_sessions`
   (`ls`, the join, `ask`, `autoname`) sees the same state the board
   shows.
2. **The hook heals the file.** On an idle nudge, a record in that old
   shape is rewritten `idle`. And a nudge that lands on a real `waiting`
   (a permission prompt still up) now leaves its message and type in
   place, where before it overwrote them with `idle_prompt` and an empty
   message, which would have made the board read a pending prompt as
   idle.
3. **Tests.** `test/test_hook.py` (the heal; a nudge over a permission
   prompt keeps it), `test/test_work.py` (`normalize_hook`; an old-shape
   file is asked and answers). Docs: hooks and work READMEs, CLAUDE.md.

### 11/10/2026, late (rows fade with age)

"A top section, RECENT, for sessions touched in the last three hours
(configurable)?" Talked through and turned into a fade instead: on a
board of thirty tabs the question is where the eye lands first, and a
section would move rows as they are touched, on top of the ACTIVE/LATER
order the owner set by hand and the Ctrl-G grouping. So nothing moves:

1. **Faint by age, in place.** A row whose last activity is older than
   the fade (3 h unless set) is rendered faint in its state colour
   (`rowStyleAt`, `faded`). A row that needs you or is working never
   fades: it has your attention by definition. Activity is the hook's
   `updated` stamp, refreshed by every event; the idle nudge lands a
   minute after a turn ends, so the fade is "no turn for three hours" to
   within a minute. An offline row goes by its record's stamp. Stated
   limit: reading a tab without typing is not activity the hook sees.
2. **Configurable three ways.** Ctrl-F cycles 1h, 3h, 8h, 24h, off and
   writes `"fade"` to the board file beside `group`; `--fade DUR|off`
   wins for one run (`parseFade`: a Go duration, a bare number of hours,
   or off; a bad value on the command line is refused, a bad value in
   the file is the default). The help line grew to 123 columns; under
   that it drops hints from the end as before.
3. **Tests.** `dash/fade_test.go` (parsing and labels, the cycle, which
   rows fade, the style flags, Ctrl-F writing and the file read back,
   the flag). Docs: dash README (intro, layout, keys, limitations),
   CLAUDE.md.

### 11/10/2026, later that night (a TICKET column)

"It is still hard to figure out which session is the one I am looking
for." The names all read alike (thirty tabs started from handoff
documents name themselves "resuming ... handoff"), but the owner's work
is named by ticket: the checkout `zfs-DLPX-98816` beside the
repository, the session `dp-2673-mssql-snapsync-throughput`, a title
with TOOL-31974, a prompt with PR #940. So the ticket gets its own
column, after WORK, filled from the first source that names one, the
checkout's directory name first ("it should be able to find that info
from the work tree name"), then the session's name and branch, the
title, the last prompt and the `work ask` summary.

1. **A pattern, not a lookup.** `KEY-NUMBER`, key two to five characters
   starting with a letter, two to seven digits; any case in a slug (names
   are lower-cased), upper case only in free text so "step-10" in a
   prompt is not a ticket; `PR` with a number in any spelling as `PR-n`.
   At most two, from the one source. Stated limits: `x86-64` would read
   as a ticket, a lower-case mention in a prompt would not, and a
   checkout named for one ticket hides a second in the title.
2. **The column exists only when a row has one**, in both plans, sized
   to the longest cell (6 to 24); WHAT gives up the room. The panel head
   carries the ticket too. The search, when it comes, matches it.
3. **Tests.** `dash/ticket_test.go` (the pattern over the owner's real
   names, the source order against a checkout layout on disk, the
   column in both plans, the board and the panel). Docs: dash README,
   CLAUDE.md.

### 11/10/2026, later again (tickets and pull requests as links)

"Can the ticket number be a hyperlink?" and "after a PR is created
there should be a PR number that is a link too; we could broadcast a
message to all Claudes asking for active PRs". Both, like this:

1. **OSC 8 hyperlinks.** The TICKET cell's ids are wrapped in terminal
   hyperlinks after the cell is padded (the escape has no width, but
   `pad` counts runes), so iTerm2 shows them and Cmd-click opens them.
   Ctrl-B opens the row's links with the system opener for a terminal
   that shows none (tmux strips OSC 8 unless configured); the status
   line says what opened or why nothing could.
2. **The tracker is configuration.** `savannah --ticket-url
   'https://perforce.atlassian.net/browse/{ticket}'` once per machine
   writes `ticket_url` to the board file, the only flag that remembers
   itself (there is no key on the board to set it); `off` forgets it;
   nothing set means plain text. Anyone not at Perforce sets their own.
3. **Pull requests: two slots, and the broadcast is the existing one.**
   The TICKET cell now holds the ticket and the pull request separately
   (a checkout named for DLPX-98816 and a title naming PR 940 both
   show). The default `work ask` question gained "If a pull request
   exists for this work, include its URL": every Ctrl-A round is the
   broadcast the owner proposed, and a GitHub PR URL in the reply (the
   summary, or the notes it is appended to) is taken first, since it
   says which repository. A PR named only by number links through the
   checkout's `origin` remote on GitHub (one `git remote get-url` per
   checkout per run); another host, or a plain tab under no
   repository, gives no link. Not done: polling `gh pr view` per
   checkout, which would find a PR nobody mentioned, at the cost of a
   subprocess per checkout on a timer; the broadcast covers the owner's
   case for now.
4. **Tests.** `dash/ticket_test.go` (the remote URL forms, the pattern
   forms, the last PR URL in a text, the two slots, the remote asked
   once per checkout, the OSC 8 cell and a cut id left plain, Ctrl-B on
   a row with and without links, the flag). Docs: dash and work
   READMEs, CLAUDE.md.

Addendum, same night: "make the perforce pattern the default". The
built-in pattern is the author's Jira (`defaultTicketURL`), so a fresh
board links tickets with nothing configured; the board file's
`ticket_url` overrides it, `--ticket-url off` is remembered as off and
`--ticket-url default` goes back. Stated in the README: a key from
another tracker opens a wrong page until that line is run.

### 11/12/2026 (closed sessions go to HISTORY)

"When a session goes away it greys out, that is nice, but it stays in
the list; that is messy and causing clutter. Perhaps closed sessions
get moved to an expandable Session History area at the bottom?" Yes,
nearly as said:

1. **A third section, HISTORY, closed by default.** Every offline work
   row (a record whose tab is gone) leaves ACTIVE and LATER for a
   section at the bottom that is one header line with the count and
   what it is. Ctrl-E opens it (the rows, newest first, with the usual
   keys: Enter reopens, Ctrl-X removes, Ctrl-T, Ctrl-O) and closes it;
   the choice is remembered beside `group` and `fade`. The header
   counts closed sessions apart so the number of live tabs stays
   honest. Nothing is lost: the record and the notes are where they
   were, and Enter brings the tab back with its transcript, which is
   why these are rows at all and not a list in a file.
2. **Rank does not apply there.** A closed session has no place in the
   order the owner drags; Shift-Up/Down on it is refused with a
   pointer to Enter, and `sectionNames` keeps it out of the move
   lists, so a drag never renumbers a session that is not on the
   board. Reopening puts it back in its own section at its rank.
3. **What it is not:** the notes `work rm` archived. Those are files
   under `archive/`, not rows; HISTORY is the sessions you can still
   reopen.
4. **Tests.** `dash/history_test.go` (closed by default: rows, header
   count, the line, `openNow` still counting; Ctrl-E opening, the file,
   the cursor clamped on closing; nothing closed means no line; newest
   first whatever the rank; drag refused; the move lists). The shared
   fixtures open HISTORY so the older offline-row tests keep their
   rows, and `sectionedBoard` gives parked and slow live tabs since the
   section tests are about rank, not closure. Docs: dash README,
   CLAUDE.md.

### 11/12/2026, later (find: the board searched)

Item A of the owner's list: "search in the session list". Ctrl-K
(printable keys feed the prompt line, so a control key; Ctrl-K was
free) turns the prompt line into a filter; the rows narrow as each
character lands. One rule: every word typed must appear, case aside,
in what the board already holds for the row (`sessionHaystack`: name,
title, ticket and pull request, `~` path, last prompt, state, branch,
summary, last note line, a plain tab's tab title; a worker's node, id,
title, worktree). Nothing is read for it: the filter runs over the
rows in memory on every keystroke.

1. **Closed sessions are searched.** HISTORY's rows join the search
   whether the section is open or not, because the session you are
   looking for may be the one you closed; the HISTORY header then
   counts the matching ones.
2. **Enter keeps, Esc clears.** Enter hands the prompt line back with
   the filter in force (the header says `matching "x"`), so the usual
   keys act on the row found and a second Enter opens it. Esc clears
   the filter before it does anything else (it still quits a plain
   board). Ctrl-K again edits the filter, prefilled. The cursor follows
   the row it was on while that row still shows, else it goes to the
   top.
3. **Drag refused while filtered**, the grouped rule: the order is not
   all on the screen.
4. **Out of this cut, stated:** the whole of a session's notes (only
   the highlighted row's are read) and the transcripts (a grep per
   tab); the filter is not remembered between runs.
5. **Tests.** `dash/find_test.go` (the haystack fields, the AND of
   words, a worker; Ctrl-K, typing, HISTORY searched, Enter, the drag
   refusal, Ctrl-K prefilled, Esc, Esc quitting a plain board, a
   filter matching nothing). Help line 141 columns. Docs: dash README,
   CLAUDE.md.

### 11/13/2026 (NOW: the section above ACTIVE, Ctrl-P)

The owner, after a week on the board at work with thirty tabs: ACTIVE
is everything live, which is not the three things being jammed on this
afternoon; "what I need is something above Active ... for items I am
jamming on". So a fourth section, and the board reads as a timeline:
NOW, ACTIVE, LATER, HISTORY.

1. **One key, a toggle.** Ctrl-P (push, promote, priority; the key was
   free) on an ACTIVE or LATER row moves it to the bottom of NOW; on a
   NOW row it sends it back to the top of ACTIVE. Shift-Up/Down cross
   the new boundary too, one step at a time, but with thirty rows the
   toggle is the key. Rejected: a second key for the way back (two
   keys to learn for one idea), and a cap on NOW (a habit, not a nag:
   ten rows in NOW is visible and the owner prunes it).
2. **State on the record, not the board file.** `priority` gains
   `now`; `work move --now` and the shim's `work_move` take it; a
   record saying anything else reads `active` as before. Each
   machine's board keeps its own NOW, and the hub's Claude can set it.
   Nothing lands in NOW by itself: not `new`, `adopt` or `autoname`.
3. **Works grouped or filtered.** `sectionNames` now reads the rank
   order from every session the board knows (`orderSessions`), not
   from the rows on the screen, so Ctrl-P appends or prepends without
   needing the neighbours visible; the drag keeps its refusals, since
   a one-step swap does need them. `planDrag` took the three lists;
   `renumberAll` and `applyMoves` are the shared halves of a drag and
   a toggle.
4. **Shown as.** NOW heads the table, cyan and bold; empty, one hint
   line ("Ctrl-P puts the session you are pushing on here"), like
   HISTORY's; the header counts "N now". The fade applies in NOW: a
   row said to be pushed on and untouched for three hours going faint
   is the signal. The board's minimum height is 19 lines, the help
   line 149 columns whole (at 100 it now ends at "^O out").
5. **Tests.** `dash/now_test.go` (the toggle both ways with the ranks
   and the writes, the header count and the hint, grouped, filtered,
   an unnamed tab and a closed session refused, a drag into and out of
   NOW); `planDrag` cases over three sections; `test_work.py` (`--now`
   stored and read, exclusive with `--active`); `test_shim.py`
   (`priority: now`). Docs: work README, dash README, CLAUDE.md.

### 11/13/2026, later (B: the rows clicked)

Item B of the owner's list, "clicking a session row": with thirty rows
a trackpad is faster than the arrow keys. Bubble Tea's cell-motion
mouse reporting is on by default; the map is small on purpose.

1. **What the mouse does.** A click selects the row; a double click
   (two presses on one row within 400 ms) is what an empty Enter does
   there (`activateRow`, shared with Enter: `work open` on a work
   session, a jump to a plain tab, the worker view); the wheel moves
   the highlight one row per notch; a click on the HISTORY header is
   Ctrl-E. Nothing else takes a click: no drag by mouse (the keys do
   it; a row dragged by mouse through a grouped or filtered view has
   the same problem the key refusals solve), nothing on the panel, the
   prompt line or the other screens. Every verb stays on a key.
2. **Reading a click.** `viewBoard`'s top half is now `topLines`,
   which returns the lines and, line for line, a `lineHit` (row index,
   or section header, or nothing); `sessionLines` fills them as it
   draws. `hitAt(y)` rebuilds the same lines to read a click, so the
   map cannot drift from the frame; the stated gap is the tick between
   the frame drawn and the click, a row moved in it takes its
   neighbour's click.
3. **The cost, stated.** With reporting on, iTerm2 hands clicks to the
   board, so text selection is Option-drag. Cmd-click on a link is
   iTerm2's own and is expected to keep working (to be confirmed on
   the owner's board; Ctrl-B is the keyboard way regardless).
   `--no-mouse` for one run, `"mouse": "off"` in the board file for
   good, `--mouse` over the file.
4. **Tests.** `dash/mouse_test.go`: the hits line up with the view
   (every row, the section headers, the header lines hit nothing), a
   click selects, a slow second click only selects, a double click
   opens (a work session, a plain tab), a click off the rows keeps the
   cursor, the wheel both ways and clamped, the HISTORY header both
   ways, a pending Ctrl-X withdrawn, the log view ignoring the wheel;
   the flags. Docs: dash README (a section, the keys, the table, the
   limits), the CLI usage line, CLAUDE.md.

### 11/13/2026, later again (a tab that could not be named, and moving the unnamed)

The owner's screenshot from the delphix board: a plain tab titled "(✱
ZFS shared slog takeover)" refused every name with "adopt: that tab is
already work session resuming-zfs-slog-takeover". Two findings, two
fixes.

1. **The pane claim and the join disagreed.** `adopt` refused on the
   pane id alone: any record whose `claude_pane` was the tab's pane.
   The board (and `ls`, and autoname's "unclaimed") join by directory
   first (`realpath(hook.project) == realpath(record.worktree)`), pane
   second. The old session in that pane had a record (autonamed, in
   `~/ng/delphix`); the owner started a new Claude in the same pane
   in `~/ng/delphix/.claude`; the old record went offline (HISTORY),
   the new session showed plain, and no name could take it: the
   pane was "already" the old record's. Autoname hit the same wall,
   which is why the tab stayed unnamed. Fix: `adopt_session` refuses
   only when the claiming record also joins the hook session
   (`join_session(other, [h])`), the board's own rule. A record that
   claims the pane without joining it holds a stale claim: its
   `claude_pane` and `tab_id` are cleared (WARN `pane released`), so
   its `say` and `rm` never reach the new tab and its `open` remakes
   its own; the adopt goes through. Rejected: joining by pane over
   the directory (a tab reused for other work would keep the old
   name and notes, which is a different, worse surprise).
2. **Moving an unnamed tab names it.** "It is lame to have to rename
   something before I can move it": Shift-Up/Down and Ctrl-P on a
   plain tab now adopt it first, with the tab title as the title and
   the name derived from it (`nameFor`, as Ctrl-R's Enter would), the
   directory's name when there is no title; the board's records and
   sessions take the new record locally so the move plans with it,
   and the `work adopt` and the `work move` run as one sequence. A
   drag lands it at the bottom of LATER's named rows (above the
   unnamed ones, from where the next drag goes on); Ctrl-P lands it
   in NOW. The tab is marked tried for autoname so the two never race
   for one name.
3. **Tests.** `test_work.py`: a second hook in the same pane in
   another directory adopts, the stale record lets go of the pane,
   the release is logged, both still join their own tabs; the
   same-tab refusal stays. `dash/order_test.go` and `now_test.go`:
   a drag and a Ctrl-P on a plain tab name it (title, else the
   directory), place it, and run the sequence. Docs: work README
   (adopt), dash README (sections, keys, limits), CLAUDE.md.

### 11/25/2026 (the claims checked, and CI)

A pass over the repository before showing it to reviewers: build it clean,
count what is there, and make every number in the README one that was
measured that day.

1. **The numbers were stale, not wrong in spirit.** The README said "seven
   test suites" and "a few seconds"; this file said 12. The count is 18
   ctest suites (16 run, `test_live_schema` and `test_mdns` opt-in) and a
   full run is 82 s on an M3 Max, about half of it `test_work`. The README
   now has a table that says how each number was measured. Its opening
   still called the MCP shim "planned", four months after it landed.
2. **CI, with song pinned.** `.github/workflows/ci.yml`: Linux and macOS,
   song checked out beside savannah at a fixed commit (d8835c6) so the
   documented sibling layout is the one tested, `libsong.a` and `songc`
   cached per runner image and pin, the dash built and its Go tests run.
   Rejected: tracking song's `main` (a song push could turn this repo red
   with no commit here), and a submodule (one song build serves every
   consumer; the pin is one line in the workflow). The job fails when any
   suite other than the two opt-in ones reports Skipped, since
   `test_task_flight` skips itself without git and a silent skip reads as
   a pass.
3. **Running the suites on Linux found a real bug.** In an Ubuntu 24.04
   container (Python 3.12.3) `test_work` and `test_shim` failed:
   argparse before 3.13 rejects `VERB NAME --json -- TEXT` when TEXT is a
   `nargs="*"` positional, and that is the exact form the shim sends for
   `work_title` and `work_status`. It had been seen on the Mac's Python
   3.12.0 and filed as an interpreter quirk because ctest picks a newer
   Homebrew Python. It was a product bug for anyone whose `python3` is
   3.12 or older. `parse_argv` in `work/savannah_work.py` now splits at
   `--` itself for `note`, `status` and `title`.
4. **Limits that were true but unlisted** went into the README: busy is
   an error chunk, the mesh task table is in memory (a daemon restart
   forgets its tasks), traffic is authenticated but not encrypted, CI
   covers the fakes only, there are no releases.

### 12/2/2026 (the installer builds song every run; the CI pin moves)

The owner asked whether the installer handles a song that changed. It did
only with `--pull`: with `libsong.a` and `songc` present, a plain
`./install.sh` skipped song. That is the state found on the owner's Mac
that day: song pulled by hand on 11/26, a library seven commits older
than its sources, and savannah linked against it.

1. **Song's build runs every time.** `install.sh` configures and builds
   song's `song` and `songc` targets on every run. It is an incremental
   build, so it costs nothing when song is current. savannah's own build
   then regenerates `generated/savannah.hpp` (it depends on `songc`) and
   relinks (it depends on `libsong.a`). Rejected: comparing timestamps or
   commits in the script, which is cmake's job done worse.
2. **What it still does not do.** Without `--pull` it never fetches: a
   song that is behind its remote stays behind. It does not check that
   song is at the commit CI pins; a machine follows song's `main`.
3. **The pin moves to `db5d9eb`** (song main, 11/26/2026: codegen caps
   on array codecs, optionals, the Python enum and flags codecs), from
   `d8835c6`. All suites pass against it on the Mac.
4. **Tests.** `test/test_install.py`: a built song is neither cloned nor
   pulled, gets exactly one song build, and that build comes before
   savannah is configured.

### 12/2/2026, later (tasks: a prompt in a directory, Claude alone)

The owner's ask: Ctrl-N makes a work item or a review; a third mode,
a task, that takes the path Claude should run in, the prompt, and a
second pane under Claude that is off by default. They chose: tasks stay
in NOW/ACTIVE/LATER, the path is free text.

1. **What was in the way.** `new --repo` refuses a directory that is not
   a git repository and walks one inside a repository up to its root, so
   "run exactly here" could not be said; and `new` always split the tab.
2. **`new --mode task --dir PATH [--shell]`.** The directory as given
   (`~` expanded), no git needed, no worktree, no branch. The record
   holds `kind: task` and `repo == worktree == the directory`, which is
   what keeps `rm` from ever running git there: the rule is the old
   "worktree is the repo itself" one, so it holds even after `work mode`
   relabels the session. Rejected: `repo` as the enclosing repository's
   root (useful to read, but then only the kind would stand between `rm`
   and `git worktree remove` on the owner's subdirectory).
3. **The pane is its own fact, not the kind.** Records carry `split`
   (false only for a tab made as Claude alone; absent reads true).
   `Terminal.create_split_tab(split=False)` makes the one pane,
   `remake_tab` reads the field, so `open`, `restore` and `recover` put a
   task back the way it was. `open NAME --shell` on such a record splits
   the live tab (`Terminal.add_shell`) and sets `split`; `sh` without a
   pane is refused with that command in the message. Rejected: reading
   "no shell" off `kind == task`, since `--shell` and `open --shell` make
   split tasks and `mode` moves the label.
4. **The board.** The dialog's Mode steps coding, review, task (Space or
   Right forward, Left back; it was a two-way toggle). In task mode Repo
   is Path (free text, `taskPath`: only `~` expands, the repo list is not
   consulted) with a hint that stats the directory, and the Worktree box
   is the Shell box. `workTaskArgs` is the argv. No new section: a task is
   not a review, `sectionOf` is unchanged.
5. **Not done.** No completion or recent paths in the Path field. A shell
   pane cannot be taken away again. Ctrl-Y knows two kinds. `open
   --shell` on a long-running pane is tested against the fake it2 only.
6. **Tests.** `test_work.py` `test_task`: the refusals, the exact it2
   calls (no split), the record, `sh` refused, `open --shell` once and
   only once, reopen alone and reopen split, a task in a subdirectory of
   a repository and its `rm`, `mode`. `test_shim.py` `test_work_task`.
   `dash/work_test.go`: the three-way Mode, `TestTaskDialog`.

### 12/4/2026 (versions: which build is this, for savannah and for song)

The owner asked for version information for both projects, late: a paste
from the work machine could not say which savannah or which song had
produced it, and neither binary printed anything.

1. **The commit is the version.** The numbers stay where they are
   (savannah 0.1.0, song 1.0.0) and the git commit beside them is what
   tells two builds apart: `0.1.0 (b815b01, 2026-12-04)`, `-dirty` when
   tracked files differed. Rejected: bumping the number per change, which
   nobody would keep up, and tags, which say nothing about the commits
   between them.
2. **Stamped on every build, not at configure time.** A `git pull` does
   not rerun cmake's configure step, so a configure-time stamp would name
   the commit of the first build forever. Each repo has a
   `cmake/build_info.cmake` run by a custom target on every build; it
   writes its `.inc` only when the text changed, so an unchanged build
   recompiles nothing. A source directory that is not the top of its own
   checkout gets no commit, so an unpacked archive inside another
   repository never reports that repository's commit.
3. **song reports itself.** `song::build_info()` and `build_string()`
   (`song/build_info.hpp`) are compiled into `libsong.a`, and `songc
   --version` prints the same. savannah's song line is read from the
   library it links, which is the song in use; reading the song checkout
   at savannah's build time would name whatever was checked out, built or
   not. The cost: savannah now needs a song with that header, and CMake
   says so (`./install.sh --pull`) when it is missing. The CI pin moves
   for it to `960df06`, in its own commit.
4. **Where it shows.** `savannah --version [--json]` (answered before the
   board or any song code; `savannah version` is the same), the last step
   of `install.sh`, the end of the board's header, and one INFO line in
   the log at the board's start. The report also carries CI's `SONG_REF`
   and flags a linked song that is another commit.
5. **The Python half has no stamp.** `work/`, `hooks/` and `shim/` run
   from the checkout. `--version` reads the checkout's commit at run time
   (one `git rev-parse`) and says when it has moved past the binaries;
   the board's header says `rebuild`.
6. **Not done.** `savannahd --version`; the version of a peer node over
   the mesh (it would be a field of `info`, an IDL change); the dash's own
   stamp (it reports the savannah that started it, and a dash built from
   an older checkout than that binary is not noticed); uncommitted
   changes made after the build.
7. **Tests.** song: `BuildInfoTest` (every shape of the line, this
   build's stamp) and the ctest `songc_version`. savannah: `test_version`
   (text, JSON, stale, off the pin, dirty, no git), `test_work.py` (the
   built CLI: `--version`, `--json`, `version`, a bad flag),
   `test_install.py` (the report is the last step, once),
   `dash/version_test.go` (the header).

### 12/10/2026 (savannah 0.2.0, song 1.0.1)

The owner has been daily driving savannah at work for a few weeks and
asked for the number to say so.

1. **0.2.0, not 1.0.** 0.1.0 was the number the project started with. The
   board, the work sessions and their notes now run a working day, which
   is a release that means something. 1.0 would promise that the record
   formats, the `work` verbs, the `--json` shapes and the board's keys hold
   still, and they do not yet; the mesh half has also had far less daily
   use than the board.
2. **Tagged.** `v0.2.0` in git, the first tag. The 12/4 entry rejected
   tags as the way to tell builds apart, and that stands: the commit in
   `--version` does that. The tag is a named point to go back to.
3. **What moves the number from here.** Patch for fixes only; minor for a
   new verb or key, or a change to a record or a `--json` shape; 1.0 when
   a change to one of those would be a breakage worth a major number.
   Nobody is held to this by a test.
4. **One number.** The board, the Python tools and the daemon carry
   savannah's number; none has its own. The shim's MCP `serverInfo`
   version is a protocol field and was left at 0.1.0.
5. **song 1.0.1 first.** song's Linux CI had hung for six hours on every
   run since August: a discovery test leaked its forked service when a
   connect threw, and ctest waited on the service's pipe. With the leak
   fixed CI showed the failure under it, a same-name service restart
   resolving the dead instance's port for about a second (a goodbye
   record lingers that long, RFC 6762 10.1). `ServiceManager::connect`
   now resolves again and retries for up to three seconds. The CI pin
   moved to `fe4917e` in its own commit. Not fixed here: the savannah CLI
   resolves a node itself (`discover_one` in `cli/savannah_main.cpp`), not
   through `ServiceManager::connect`, so it does not get the retry and can
   still be refused for about a second after a `savannahd --mdns` restart.

### 12/11/2026 (a row leaves red when its prompt is answered)

Owner report from the work machine: a row turned red for a permission
prompt, the prompt was approved, Claude went back to work, and the row was
still red minutes later.

1. **Cause.** The hook heard five events. A notification set `waiting`;
   answering the prompt fires none of the five, so nothing moved the state
   until Stop.
2. **Fix.** Three more events. `PermissionRequest` fires when Claude asks
   and names the tool (and the subagent, by `agent_id`); the hook remembers
   it. `PostToolUse` or `PostToolUseFailure` for that tool in that thread
   means the prompt was answered and the tool ran: `working`.
3. **Why match the tool, not any tool event.** Tools run in parallel and
   subagents run beside the main thread. Another tool finishing while a
   prompt is still up must not turn the row green: the notification is not
   sent twice, so a wrongly cleared row would hide a prompt for good. A
   row that stays red too long is the cheaper mistake.
4. **Nothing written when nothing changed.** These fire on every tool
   call. A tool event that changes no state leaves the file alone,
   `updated` included, because the board's polling rule compares
   `updated` with `status.json` and a `work status` call is itself a tool
   call. It never creates a file either.
5. **Limits.** A denied prompt fires no event (Claude Code's
   `PermissionDenied` is for its auto-mode classifier only), so that row
   stays red until the turn ends or the tool next runs. Two calls of the
   same tool in the same thread, one allowed and one prompting, cannot be
   told apart (`PermissionRequest` carries no tool use id): the allowed
   one finishing clears the row. A session already open keeps the hooks it
   started with. The hook now runs once per tool call, a Python start each
   time. Not verified against a live prompt on the work machine, only
   against the documented event shapes in `test_hook.py`.
