# savannah

[![CI](https://github.com/dbjwhs/savannah/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/dbjwhs/savannah/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
![C++20](https://img.shields.io/badge/C%2B%2B-20-blue.svg)
![song pinned in CI](https://img.shields.io/badge/song-fe4917e-lightgrey.svg)

savannah is a Claude-to-Claude agent mesh for a LAN, plus a terminal board
for the Claude Code sessions on your own machine. Every machine runs
`savannahd`, a small C++20 daemon that exposes that machine's headless Claude
(`claude -p`) as a typed, streamed, process-supervised service, found over
mDNS and authenticated with a shared HMAC key. It exists because one person
running a dozen Claude Code sessions across two machines ends up as the
message bus between them; here one agent can hand work to another mid-task,
on its own judgment. The interesting part is what it stands on and how it is
tested: the mesh rides [song](https://github.com/dbjwhs/song), a from-scratch
RPC framework by the same author, stock Claude Code joins through a
stdlib-only MCP shim (no fork, no broker, no cloud relay), and every code
path runs in tests against a fake agent, so the suite spends zero tokens.

**Version 0.2.0, 12/10/2026.** The number moved from 0.1.0 because the
author has been daily driving savannah at work for a few weeks now: the
board, the work sessions and their notes are how the day's Claude Code tabs
get run. It is still 0.x on purpose. The record formats, the `work` verbs and
the board's keys still change, and the mesh half has had far less daily use
than the board.

**song and savannah:** [song](https://github.com/dbjwhs/song) is the RPC
framework (IDL compiler, binary wire protocol, streaming, mDNS discovery,
HMAC); savannah is its first real workload, and the 22 song bugs and gaps
that building it turned up are logged in `CLAUDE.md`, each with the song
commit that fixed it or the reason it was left.

```
Claude Code (A)                          Claude Code (B)
     |  MCP: ask_peer("linux-box", ...)       ^
     v                                        | spawns claude -p per ask
  peer shim (wraps the savannah CLI)     savannahd (song service)
     |                                        ^
     +---- mDNS discovery / HMAC / stream ----+
                    (song wire)
```

## Quick start (zero tokens, no Claude needed)

Needs git, CMake 3.16+, a C++20 compiler and python3 (the Python suites;
tested on 3.12 and 3.15). On Linux also `libssl-dev`, and
`libavahi-client-dev` if you want mDNS. Nothing below touches your home
directory or the network beyond the two clones, and song's CMake fetching
GoogleTest.

```bash
git clone https://github.com/dbjwhs/song
git clone https://github.com/dbjwhs/savannah
cmake -S song -B song/build -DCMAKE_BUILD_TYPE=Release
cmake --build song/build --target song songc -j
cd savannah
cmake -B build -DCMAKE_BUILD_TYPE=Debug
cmake --build build -j
ctest --test-dir build --output-on-failure
cd build
./savannah ask local "hello savannah" --config cfg_echo.toml
```

The last command spawns `savannahd` over local pipes, which spawns
`fake-claude`, and prints:

```
hello savannah
[result] {"cost_usd":0.00042,"duration_ms":1234,"is_error":false,"num_turns":1,"subtype":"success"}
```

(The cost and duration are fake-claude's canned trailer, not a measurement.)
`ctest` should report 17 suites passed and 2 skipped: `test_live_schema` and
`test_mdns` are opt-in, see "Tests and CI". The clone above takes song's
`main`; CI pins song at `fe4917e`, so if a newer song ever breaks the build,
`git -C song checkout fe4917e` and build song again. The board and the
installer are under "Build".

**See it as pictures:** [How savannah works](https://dbjwhs.github.io/savannah/how-savannah-works.html)
is a one-page visual tour (the board on one machine, the mesh over song, and
what running across machines still needs). The page is
`how-savannah-works.html` in this repository, served by GitHub Pages.

**The story:** [docs/why-savannah.md](docs/why-savannah.md) is a draft essay
on why this was built on song and how code that depends on an LLM is tested.

`DESIGN.md` is the source of truth for architecture and rationale.
`CLAUDE.md` holds the working conventions and the pinned wire contracts.

## What works today

- **Solo node** (Phase 1): `savannah ask local "..."` spawns `savannahd`
  over local pipes, which forks the agent, maps its stream-json output to
  typed chunks (TEXT, TOOL_EVENT, RESULT), and streams them back. Timeout,
  cancel, crash synthesis, and cost reporting per ask.
- **Streaming hardening** (Phase 2, core cases): 4 MiB text blocks survive
  intact (split into 512 KiB chunks, a contract dating from song's old 1 MB
  string cap), UTF-8
  split mid-codepoint at both the pipe layer and the chunk layer reassembles
  byte-identically, garbage JSON lines are skipped, an agent that dies or
  hangs produces an honest error trailer.
- **Concurrent clients over loopback TCP**: `savannahd --tcp PORT` serves
  multiple clients (thread per client). Single-flight is enforced: a second
  ask while one is in flight gets an immediate `busy` error trailer;
  `cancel` kills the in-flight agent and frees the node.
- **`ask_peer` from stock Claude Code** (Phase 4): `shim/peer.py` is an
  MCP stdio server in pure stdlib Python giving any MCP client the mesh
  tools `list_peers`, `ask_peer(name, prompt)`, `peer_status(name)`, the
  `task_*` tools (Phase 5a) and the local `work_*` tools (Phase 5d).
  It shells out to the `savannah` CLI, so discovery, HMAC, and streaming
  ride the tested C++ paths. This repo's `.mcp.json` registers it
  automatically for Claude Code sessions started here (build first, and
  point `SAVANNAH_KEY` at your mesh key); elsewhere:
  `claude mcp add peer -e SAVANNAH_BIN=/path/build/savannah -e
  SAVANNAH_KEY=/path/mesh.key -- python3 /path/shim/peer.py`
- **Local work sessions and the board** (Phases 5d and 5f): `savannah` with
  no arguments is a board of your own iTerm2 Claude Code tabs, one named tab
  per work item with a worktree shell below, driven through iTerm2's own
  `it2` tool; new, open, say, output, note and rm are keys. No tokens, no
  daemon; see "Work sessions (local)" below.
- **A real two-machine mesh** (Phase 3, acceptance run on a live LAN:
  macOS arm64 + Ubuntu 26.04 x86_64): with a shared key,
  `savannahd --tcp PORT --mdns` authenticates every client via HMAC-SHA256
  and advertises the node as `_agent-song._tcp`. `savannah ls` shows every
  node on the network, and `savannah ask <name> --key FILE` resolves a
  node by name (or `--addr HOST:PORT` directly) and streams the answer
  back, in either direction. Wrong or missing keys are rejected before
  any dispatcher runs.
- **Deterministic tests, zero tokens**: everything above is covered by
  20 ctest suites. The mesh suites drive `fake-claude`, a scenario-driven
  stand-in that speaks the exact stream-json subset savannahd parses; the
  local tooling runs against a fake `it2`, a fake iTerm2 API socket and
  throwaway git repos. Two suites are opt-in: mDNS self-discovery
  (`SAVANNAH_MDNS=1`, it advertises on your real network) and the live
  schema check (`SAVANNAH_LIVE=1`, it runs the real `claude`). Real counts
  and timings are in "Tests and CI".

## What does not work yet

Stated on purpose; this list shrinks phase by phase (see `DESIGN.md`).

- The shim wraps the CLI rather than speaking song natively. song's
  Python runtime has had streaming and HMAC since 11/13/2026 but still has
  no mDNS discovery, so generated Python bindings remain the v2 path.
- The real `claude` CLI is never exercised in CI. fake-claude pins the
  stream-json subset; run `SAVANNAH_LIVE=1 ctest --test-dir build -R
  test_live_schema` manually to check the live CLI against it (one tiny
  prompt, burns a few tokens; skipped otherwise). If the real CLI's output
  drifts, nothing notices until someone runs that.
- `ask` is stateless: every ask is a fresh `claude -p`. Persistent sessions
  exist in two forms only, and neither flows through `ask`: mesh tasks
  (Phase 5a, `savannah task ...` / `task_*` tools, headless workers that
  savannahd owns and resumes per turn) and local work sessions (Phase 5d,
  `work/`, your own interactive Claude tabs in iTerm2; see below). Nothing
  migrates a session between machines.
- Single-flight per node. Cancel is SIGKILL, not cooperative.
- A busy node answers with an error RESULT chunk (`reason: busy`), not a
  typed wire-level error.
- The mesh task table lives in savannahd's memory. Restart the daemon and
  it forgets its tasks; the worktrees and Claude's own transcripts stay on
  disk, but nothing reattaches them.
- No cross-node file transfer: prompt out, text back.
- savannahd delegates tool/workspace restrictions to the claude CLI's own
  flags and supervises the process. It is not a sandbox.
- Mesh traffic is HMAC-authenticated, not encrypted, with one shared key
  for the whole mesh: LAN trust only (see "Mesh mode").
- Tested where it is developed: macOS arm64 and Linux (Ubuntu, GCC 13).
  CI runs both, but only against the fakes: no real `claude`, no real LAN,
  no real iTerm2. Those three are exercised by hand.
- No releases and no packages: every node is built from source.

## Tests and CI

Measured 11/25/2026 on this branch against song at `d8835c6`, from a clean
build directory. Nothing here is copied from an older run.

| What | Count | How it was measured |
|------|-------|---------------------|
| ctest suites | 18: 16 passed, 2 skipped, 0 failed | `ctest --test-dir build` |
| C++ unit suites | 4 (`test_config`, `test_json`, `test_stream_json`, `test_agent_process`) | the suites that link `savannah_core` and start no daemon |
| C++ integration suites | 4 (`test_integration_echo`, `test_tcp_flight`, `test_secure`, `test_task_flight`) | each spawns the real `savannahd` with `fake-claude` as its agent |
| Python suites | 8 (`test_shim`, `test_hook`, `test_install`, `test_work`, `test_restore`, `test_scan`, `test_review`, `test_attach`) | the shim, hook, installer and work CLI run as real processes against fakes |
| Opt-in suites (Skipped by default) | 2 (`test_live_schema`, `test_mdns`) | exit 77 unless `SAVANNAH_LIVE=1` / `SAVANNAH_MDNS=1` |
| Assertions in the 16 suites that run | 244 `CHECK` sites (C++), 1,133 `check(` sites (Python) | `grep -c` over `test/`; call sites, not executions |
| Dash tests (Go, outside ctest) | 127 test functions, all pass | `cd dash && go test -v ./...` |
| Full `ctest` wall time | 82 s on an M3 Max (macOS, Python 3.15); 52 s in an Ubuntu 24.04 arm64 container (GCC 13.3, Python 3.12.3) | ctest's own total; `test_work` alone is about half |
| `savannah ask local` round trip, fake agent | 137 ms mean, 13 ms std dev, 100 runs | `hyperfine` on the Quick start command, Debug build, M3 Max |

That last number is the plumbing's whole overhead for one ask: start
`savannahd`, song handshake, start the agent, stream, tear down. A real ask
takes seconds of model time, which is why speed was never the reason for
song here. Unit against integration is this README's own split, by what a
suite starts; ctest does not label them.

**CI** (`.github/workflows/ci.yml`) runs on every push to `main` and every
pull request, on `ubuntu-latest` and `macos-latest`:

- checks out song beside savannah at a pinned commit (`fe4917e`), builds
  `libsong.a` and `songc`, and caches them per runner image and pin;
- builds savannah with `-Wall -Wextra -Werror`, and the Go dash;
- runs all of ctest against `fake-claude` and the other fakes, then `go vet`
  and `go test` for the dash;
- leaves `SAVANNAH_LIVE` and `SAVANNAH_MDNS` unset, so `test_live_schema`
  and `test_mdns` report Skipped, and fails the job if any other suite skips.

CI does not run the real `claude` CLI, does not advertise or discover over
mDNS, and never drives a real iTerm2.

## Design decisions

The choices a reviewer is most likely to ask about. `DESIGN.md` has the
long form and the dated decision log.

**1. Built on song, not gRPC or HTTP.**
Rejected: gRPC (protobuf over HTTP/2), or HTTP with JSON and server-sent
events plus some registry. Why: a node needs a typed streaming contract,
supervision of a child process, zero-config discovery and shared-key
authentication, and song has all four in one small library that depends on
nothing beyond the platform's own crypto and mDNS libraries:
`idl/agent.song` compiles to the streaming proxy
and dispatcher, the same service runs over a local pipe (a solo node opens
no port) or TCP, and mDNS and HMAC are a flag and a key file. gRPC would
have covered the contract and the streaming and nothing else on that list.
The honest second reason: song is the author's own framework and savannah
is its proving ground. The cost was real, 22 findings in a young framework,
and wire speed was never the point: the model takes seconds, the wire
microseconds.

**2. Single-flight per node, and cancel is SIGKILL.**
Rejected: a per-node queue or several concurrent agents; cooperative
cancellation. Why: one agent per workspace cannot trample another's files,
and a busy node says so at once (an error trailer) so the caller, usually a
model, can pick another peer instead of waiting blind. `max_concurrent`
other than 1 is a config error, not a silent clamp. Kill is the one cancel
that also works on a hung agent; savannahd then synthesizes the RESULT
trailer the agent never sent, so every stream still ends the same way.
Mesh tasks get concurrency the safe way: each bound to its own working
directory (a git worktree when asked for), single-flight per worker.

**3. An MCP shim that wraps the CLI, so stock Claude Code joins unforked.**
Rejected: patching Claude Code, or a native song client inside the shim.
Why: MCP is the extension point Claude Code already has, so the model sees
`ask_peer` as one more tool and decides for itself when to delegate. The
shim (`shim/peer.py`) is stdlib Python speaking newline-delimited JSON-RPC
by hand, and it shells out to the `savannah` CLI, so discovery, HMAC and
streaming have exactly one implementation, the tested C++ one. The cost is
a process per tool call.

**4. fake-claude instead of the real CLI, or an in-process mock.**
Rejected: testing against real `claude` (slow, billed, different every
run), or mocking the agent inside the daemon (which would skip fork, pipes,
timeouts and kill, the parts that break). Why: `tools/fake_claude.cpp` is a
separate executable that speaks the same stream-json bytes, with ten
scenarios including a hang, a death before the result, garbage lines, a
4 MiB text block and UTF-8 split mid-codepoint. savannahd cannot tell it
from the real thing, so supervision is tested for real, deterministically,
for nothing. The risk this buys, drift from the real CLI, is covered only
by the opt-in `test_live_schema`.

**5. `ask` is stateless; durable task state lives in the daemon, not in song objects.**
Rejected: session-carrying asks, or holding tasks as song objects. Why: a
fresh `claude -p` per ask is a clean context and trivially testable.
Persistent workers came later as a separate thing (`task_*`,
`claude --resume` per turn), and their table lives in savannahd because a
song object dies with the connection that created it (finding 19 in
`CLAUDE.md`). The cost: that table is in memory, so a daemon restart
forgets its tasks.

## Build

Requires CMake 3.16+, a C++20 compiler, and song built as a sibling
(or pass `-DSONG_ROOT=/path/to/song`, which is also the way from a git
worktree of savannah, where `../song` is not the song checkout). The board
needs Go (the version in `dash/go.mod`); the work sessions need iTerm2 3.5+
on a Mac.

The short way, on a fresh machine or after every pull:

```bash
./install.sh            # song sibling, CLI, board, hook, ~/.local/bin/savannah
./install.sh --pull     # git pull savannah and song first, then the same
./install.sh --test     # ... and run ctest
./install.sh --dry-run  # print every step, run nothing
```

It clones song beside this checkout when it is missing, builds it when
`libsong.a` or `songc` is missing (or after `--pull`), configures and
builds savannah, builds `dash/savannah-dash` when `go` is on PATH, merges
the session hook into `~/.claude/settings.json` (`hooks/install.py`,
idempotent, backs the file up) and links `build/savannah` into
`~/.local/bin` (`--bin DIR` for elsewhere; it tells you if that directory
is not on your PATH), then prints what it built (`savannah --version`).
Every step is safe to repeat. It does not install
git, cmake, a compiler, Go, Python or iTerm2, does not configure the mesh
(`savannahd`, keys, mDNS), and does not restart Claude Code tabs that are
already open. `--no-hook`, `--no-link`, `--release`, `--song DIR`.

By hand:

```bash
git clone https://github.com/dbjwhs/song ../song
cmake -S ../song -B ../song/build && cmake --build ../song/build --target song songc
cmake -B build -DCMAKE_BUILD_TYPE=Debug
cmake --build build -j
cmake --build build --target dash
python3 hooks/install.py
ctest --test-dir build --output-on-failure
```

`songc` generates the wire code from `idl/agent.song` at build time.

### Which build is this

```bash
savannah --version
# savannah 0.2.0 (675b27c, 2026-12-10)
# song     1.0.1 (fe4917e, 2026-12-10)   CI pin: fe4917e
savannah --version --json    # the same as one object, for a script
```

Each line is a version number and the git commit that piece was built
from, with the commit's date. The numbers do not move per change; the
commits are what tell two builds apart. A number moves when a release
means something (0.2.0, tagged `v0.2.0`, is the first: a few weeks of
daily use at work). Both stamps are read on every
build, not at configure time, so a pull followed by `./install.sh` is
always reported right. The song line comes from the `libsong.a` this
binary links (`song::build_info()`), so it is the song actually in use,
whatever the song checkout has moved to since. `-dirty` after a commit
means tracked files differed from it when it was built. `CI pin` is the
song commit CI tests against (`SONG_REF`); when the linked song is another
one the line says so. `./install.sh` prints the report as its last step,
the board's header ends with the short form (`v0.2.0 675b27c · song
1.0.1 fe4917e`), and the board writes it to the log once at start.

`work/`, `hooks/` and `shim/` are Python run straight from the checkout,
so they are always what is on disk and carry no stamp. When the checkout
has moved past the commit the binaries were built from, `--version` adds a
note saying so and the board's header says `rebuild`.

What it does not do: bump the version number per change (the commit does
that), report a commit for a build made outside a git checkout (`no
git commit`), notice uncommitted changes made after the build, or tell you
what a peer node is running (`savannah info <node>` does not carry it).
`savannahd` has no `--version` of its own; it is built in the same step
as `savannah`.

## Try it (zero tokens)

The build dir contains ready-made configs that point at `fake-claude`:

```bash
cd build
./savannah ask local "hello savannah" --config cfg_echo.toml
./savannah info local --config cfg_echo.toml
```

TEXT chunks stream to stdout verbatim AS THEY ARRIVE (live progress, not
buffered-until-done); tool events and the result trailer (cost, duration,
turns, is_error) go to stderr. Exit code 0 iff the ask succeeded, so it
pipes cleanly.

## Point it at the real thing

Write a config and set `cmd` to the real CLI:

```toml
[node]
name = "linux-box"          # required
workspace = "/home/me/work" # required
tags = ["cpp", "linux"]     # optional

[agent]
cmd = "claude"              # default
allowed_tools = ["Bash", "Read", "Edit"]
max_turns = 25              # default
timeout_ms = 300000         # default, per ask

[mesh]
max_concurrent = 1          # v1: must be 1 (single-flight)
```

```bash
./savannah ask local "summarize the failing tests" --config node.toml
```

Each node uses its own Anthropic auth and burns its own tokens; the RESULT
trailer reports what the ask cost. Read cost_usd for what it is: a local
estimate at standard API list rates, computed by the claude CLI. Under a
subscription login (Pro/Max) nothing is billed per ask; usage draws down
the plan's shared allowance instead, and every node logged into the same
account drains one pool. Under an API key it approximates the real charge.

## Mesh mode (two machines)

What it looks like once two nodes are up (a Mac and an Ubuntu box on one
LAN, July 2026):

```
$ ./savannah ls
dbj-mac 127.0.0.1:59959
dbj-devone 10.0.0.208:36749

$ ./savannah ask dbj-devone "playground warmup check" --key mesh.key
playground warmup check
[result] {"cost_usd":0.00042,"duration_ms":1234,"is_error":false,"num_turns":1}
```

Asks work in both directions; a node with no key, or the wrong key, is
dropped before any dispatcher runs.

Generate one shared key, give it to every node, and start each daemon
advertised:

```bash
head -c 48 /dev/urandom | base64 > mesh.key   # once; scp to each machine
[mesh]
hmac_key_file = "mesh.key"                    # in each node's config
./savannahd --config node.toml --tcp 0 --mdns
```

Then from anywhere on the LAN:

```bash
./savannah ls                                  # browse the mesh
./savannah ask linux-box "run ctest and summarize" --key mesh.key
./savannah ask linux-box "..." --addr 192.168.1.20:7000 --key mesh.key
```

`--mdns` refuses to start without a key: advertised nodes always
authenticate. `--tcp` alone binds loopback; `--mdns` binds all interfaces.
Traffic is HMAC-authenticated, not encrypted (TLS-PSK is a later phase);
treat the mesh as LAN-trust.

macOS gotcha: the application firewall silently swallows inbound
connections to unapproved binaries. The TCP handshake completes in the
kernel, savannahd never sees the connection, and remote clients report a
read timeout while loopback works fine. Allow it once (and again after
rebuilds, since the binary is unsigned):

```bash
sudo /usr/libexec/ApplicationFirewall/socketfilterfw --add $PWD/build/savannahd
sudo /usr/libexec/ApplicationFirewall/socketfilterfw --unblockapp $PWD/build/savannahd
```

Linux needs `libavahi-client-dev` (and a running avahi-daemon) at build
time for mDNS; without it song builds with discovery disabled.

### Run a node as a service (Linux)

A mesh node should survive reboots and crashes without anyone logged in.
A user systemd unit does it; no root beyond one lingering grant:

```ini
# ~/.config/systemd/user/savannahd.service
[Unit]
Description=savannah agent node (AgentNode on the song mesh)

[Service]
WorkingDirectory=%h/ng/dbjwhs/savannah/build
Environment=SAVANNAHD_CONFIG=node.toml
ExecStart=%h/ng/dbjwhs/savannah/build/savannahd --tcp 0 --mdns
Restart=on-failure
RestartSec=2

[Install]
WantedBy=default.target
```

```bash
systemctl --user daemon-reload
systemctl --user enable --now savannahd
loginctl enable-linger $USER      # start at boot, no login required

systemctl --user status savannahd     # inspect
journalctl --user -u savannahd -f     # logs (port marker, client drops)
```

The port is OS-assigned on every start; peers find the node through mDNS,
so nothing needs pinning. macOS nodes have no equivalent yet (a launchd
plist would be the analog); the daemon there is started by hand.

## Work sessions (local)

Not part of the mesh. This is the uber terminal: one board for every task
you have open.

- **A work session** is one named iTerm2 tab per work item: your ordinary
  interactive `claude` in a git worktree in the upper pane, a shell cd'd
  into the same worktree below, and a plain-text notes file.
- **The board** (bare `savannah`) lists them all with the state of each
  Claude.
- **No savannahd, no song, no tokens spent by the tool.** The brain in the
  upper pane is your own interactive Claude Code, not a headless worker.
- `work/savannah_work.py` (stdlib Python, Phase 5d) owns the records and
  drives iTerm2 through iTerm2's own `it2` command; the dash in work mode
  is the board (Phase 5f).

Details and the storage layout are in `work/README.md` and `dash/README.md`.

### Commands

`build/savannah` on your PATH is assumed.

| Command | What it does |
|---------|--------------|
| `savannah` | The board: every work session and its state. Ctrl-N makes a new one. |
| `savannah work repos ~/ng/dbjwhs` | Once: the folder of repos the new-session dialog offers. |
| `savannah work new fix-parser --repo ~/ng/dbjwhs/savannah --prompt "look at src/json.cpp"` | Worktree, named tab and record. |
| `savannah work note fix-parser "flaky on nested arrays"` | Append a note. |
| `savannah work say fix-parser "run ctest -R test_json and summarize"` | Type into the Claude pane. |
| `savannah work output fix-parser --last 2` | What that Claude said: the last two turns, prompt and reply. |
| `savannah work recap` | Back after a few days: where each session in NOW stands, read from disk (Ctrl-Q on the board). `--section now,active` picks sections; `--ask` asks them for fresh summaries first. |
| `savannah work ask --section now -q "rebase on main when you are idle"` | One line typed into every session of a section that is safe to interrupt, the replies collected (`--all`: every tab; Ctrl-A on the board). |
| `savannah work open fix-parser` | Focus the tab, or make it again (`claude --continue`) after an iTerm2 restart. |
| `savannah work adopt old-tab --session <claude session id>` | A tab you opened by hand becomes a work session (the board does this from Ctrl-R or Ctrl-T). |
| `savannah work move fix-parser --later` | The board's LATER section (Shift-Down on the board); `--active` and `--rank N` order it. |
| `savannah work rename fix-parser parser` | A new name; the worktree and branch keep theirs. |
| `savannah work title parser -- "Parser: nested arrays"` | Free text the board shows instead of the name (Ctrl-R on the board); `--clear` drops it. |
| `savannah work status fix-parser -- "waiting for ctest (run 2 of 3)"` | From inside the tab: the board shows that row as polling. |
| `savannah work ls` | NAME, TITLE, BRANCH, STATE, STATUS, LAST PROMPT, LAST NOTE. |
| `savannah work snapshot --note "before reboot"` | Every session's tab, worktree and Claude conversation id to a file (Ctrl-S on the board). |
| `savannah work restore` | After the relaunch: the missing tabs back, each Claude resumed (`--dry-run` shows the plan). |
| `savannah work recover` | After a reboot or a crash nobody planned for: every Claude that went down is started again on its own conversation, no snapshot needed (`--dry-run` shows the plan; Ctrl-S then v on the board). |
| `savannah work log --level debug` | Savannah's log at normal, debug or verbose (Ctrl-L on the board); `--follow` tails it. |
| `savannah mesh` | The mesh board (workers on every node), what a bare `savannah` used to be. |

The rest of the set: `notes` (print the notes), `sh` (type into the shell
pane), `jump` (focus a pane) and `rm` (close the tab, remove the worktree,
archive the notes; the branch stays, it is your work).

### What `new` sets up

- **A worktree**: `<repo>/.savannah-worktrees/<name>` on branch
  `work/<name>`. `--branch B` checks out an existing local branch instead,
  and `--no-worktree` runs in the repo itself.
- **A split tab** in your current iTerm2 window, with the session named
  after the work item (`claude -n <name>`, so the tab title and `/resume`
  agree).
- **A record**: `~/.claude/savannah/work/<name>/record.json`.

Worth knowing:

- `--repo` may point anywhere inside the repository; it is resolved to the
  main worktree root.
- A `.worktreeinclude` file in the repository lists the gitignored files a
  fresh worktree needs (`.env`, local config); `new` copies them in.
- `new` of a name whose `work/<name>` branch survived an earlier `rm`
  reattaches to that branch and says so.
- `open` on a tab that is gone makes it again, resuming that worktree's
  conversation with `claude --continue` when one exists.

### The board

`savannah` (the dash in work mode) shows each work session with the state
of its Claude: idle, working, waiting, done or offline. A row is joined to
its live Claude Code session through the hook files (`hooks/`) by worktree
path at read time.

A row goes red (waiting) when its Claude puts up a permission prompt or a
question, and back to working when the tool you approved has run. That
second half needs the hook listening to three tool events
(`PermissionRequest`, `PostToolUse`, `PostToolUseFailure`), which
`./install.sh` or `python3 hooks/install.py` adds; a Claude Code session
that was already open keeps the hooks it started with, so it shows the fix
after a restart. What it does not do: a prompt you deny fires no event, so
that row stays red until the turn ends or the same tool next runs.

| Key | What it does |
|-----|--------------|
| Enter | Open or focus the row's tab. With text typed, send that text to its Claude pane. |
| Ctrl-N | The new-session dialog: name, repo from the remembered folder, prompt, worktree or not, its own window or not. Mode `review` opens a code review instead (see below); mode `task` runs a prompt in any directory as it is, Claude alone in the tab. |
| Ctrl-O | Show what that Claude said. |
| Ctrl-Q | Recap the row's section on one screen: each session's summary, last note, your last prompt and the end of its last reply. Free: nothing is typed and no Claude is called. On that screen `1` `2` `3` show NOW, ACTIVE or both, and `a` asks those sessions for fresh summaries. |
| Ctrl-A twice | Ask every idle or done tab what it is doing, and keep each reply as that session's summary. |
| Ctrl-T | Take a note. |
| Ctrl-R | Give it a title: free text, capitals and spaces, shown in place of the name. The name stays the identifier; `work rename` changes that. |
| Ctrl-X twice | Remove it. |
| Ctrl-D | Move its tab into the board's window, or out into a window of its own (`work attach`, `work detach`). |
| Ctrl-Y | Mark an existing session as a review. |
| Shift-Up, Shift-Down | Move a session one row, or over the line between sections at the ends. |
| Ctrl-S | The snapshot and recover screen. |
| Ctrl-L | Read savannah's log. |

**Names.** Wherever a name is asked for you may type words: "Fix the
parser" becomes the title and `fix-the-parser` the name.

**Sections.** Rows sit in sections you order yourself: NOW, ACTIVE and
LATER. The order is kept in the records (`work move`), so the CLI and a
restarted board see the same.

**Reviews.** Mode `review` in the dialog opens a code review of a pull
request or a branch, checked out and handed to `/code-review`. Reviews sit
in their own REVIEWS section.

**Plain tabs.** Tabs you opened by hand are on the board too, at the bottom
of LATER with their iTerm2 tab title in parentheses. Ctrl-R on one names it
(`work adopt`: the tab becomes a work session, nothing new opens); Ctrl-T
names it and then takes a note.

**Polling.** A session's Claude can report what it is waiting on (`work
status <name> -- "waiting for ctest (run 2 of 3)"`; the SessionStart hook
tells it the command). While that turn is open the board shows the row as
polling, with the text, the poll count and its age, and counts such rows in
the header.

**Layout.** The board uses the whole terminal. From 120 columns the table
adds TAB and NOTE columns and shows full paths; the rest of the height is a
panel for the highlighted row, with its notes beside the end of its
Claude's last reply.

**Snapshot and restore.** Before a reboot, Ctrl-S saves every session's
tab, worktree and Claude conversation id (`work snapshot`). Once iTerm2 is
back it remakes the tabs that are gone, with each Claude resumed on its
conversation (`work restore`; a dry run first if you like).

**Recover.** A forced update, a crash or a dead battery does not wait for a
snapshot. Savannah's hook already records, for every open Claude Code tab,
which conversation it holds, where, in which iTerm2 pane and under which
process, and it removes that record only when the session ends properly. So
after the machine comes back, `savannah work recover` (or Ctrl-S then v;
the board says so on its status line when it starts and finds Claudes
gone) starts each one again with `claude --resume` on its own conversation:
in its own pane when iTerm2 brought the tab back, else in a pane sitting
idle in its directory, else in a new tab. `--dry-run` (c on the screen)
shows the plan and touches nothing. What it does not do: it never types
into a pane where something other than a shell runs, never touches a
session whose Claude runs, leaves a session whose pane is gone and that was
last active over 7 days ago alone unless you name it (`--within` changes
that), and cannot bring back a turn that was running when the machine went
down. When iTerm2 reopens a tab under a new pane id, the idle pane in the
session's directory is used, and when there is none you get a new tab
beside the one iTerm2 restored.

Every key is a `savannah work ...` subprocess, so the board and the CLI
never disagree. The dash is a Go program: `cmake --build build --target
dash` (or `cd dash && go build -o savannah-dash .`) puts it where the CLI
looks.

### The log

Everything local logs to one file, `~/.claude/savannah/log/savannah.log`
(`$SAVANNAH_LOG_DIR`): the board, the work CLI, the hook and the shim.

- **Format**: one `key=value` line per record, with a `level=` stamp
  (VERBOSE, DEBUG, INFO, WARN, ERROR) and a `src=` (dash, work, hook, shim).
- **Reading it**: the file is always verbose and the readers filter:
  `savannah work log --level normal|debug|verbose` (`--follow` tails) and
  the board's Ctrl-L view.
- **Levels**: normal is what you did and what came of it, debug adds every
  subprocess and every it2 call with its timing, verbose adds payloads.
- **Rotation**: at 10 MiB, three old files kept.
- **No dependency added**: Go's log/slog on one side, Python's logging on
  the other.

### From a Claude: MCP tools and the hub

The same verbs are MCP tools in the shim, so a Claude Code session can open
a tab for you, type a line into it, and read the reply back:

`work_new`, `work_adopt`, `work_list`, `work_note`, `work_notes`,
`work_say`, `work_ask`, `work_recap`, `work_output`, `work_shell`,
`work_jump`, `work_open`,
`work_move`, `work_rename`, `work_title`, `work_status`, `work_rm`.

`savannah hub DIR` sets such a coordinating session up:

- the shim registered in `DIR/.mcp.json` with absolute paths;
- a starter `CLAUDE.md` from `work/hub_CLAUDE.md` that tells it to delegate
  every task to a tab;
- `DIR/.savannah-scratch/` for tasks that belong to no repo.

The hub is optional and no longer the front door; the board is.

### From a script

Your own scripts can open sessions too, review sessions included. There is
no server to talk to: the interface is the `work new` command, made safe to
call unattended.

```bash
savannah work new pr-2353 --repo ~/ng/zfs --mode review --target 2353 \
    --if-absent --background --json
```

- `--if-absent` makes the call repeatable: exit 0 with the session already
  there, matched by name or, for a review, by the same pull request or
  branch in the same repo.
- `--background` leaves the tab you are on selected.
- `--json` prints one JSON value whether it worked or not: the record, or
  `{"error", "code"}` on exit 1.

"Opening sessions from a script" in `work/README.md` has the details and a
`gh pr list` loop to start from.

### What does not work

**Platform**

- iTerm2 on macOS only, 3.5 or newer with its Python API enabled. `it2` is
  iTerm2's own tool; the Terminal seam exists, a tmux implementation does
  not.
- `it2` costs 200 to 500 ms per call (a read-only `it2 session list`
  measured 223 ms here on 11/25/2026), so a new session takes about two
  seconds to appear.
- STATE, LAST PROMPT and the join need the hook installed (`python3
  hooks/install.py`); without it every session reads offline.

**Talking to a tab**

- Typing into a pane is the only input channel into an interactive Claude
  Code session, and it is blind: `say` presses Enter and never checks that
  Claude was ready (it does refuse empty text, exit 2).
- `output` is the read side, but it reads the transcript file Claude Code
  writes, not the pane. The subset of that file it relies on is pinned by a
  test fixture, not by any published contract, and a reply is only final
  once `ls` reports the tab done or waiting.
- Nothing watches the panes: `ls` reports whether the Claude pane still
  exists and `open` brings a gone tab back, but a tab closed by hand stays
  an offline row until you do.

**Worktrees and branches**

- `rm` refuses a dirty worktree without `--force`, and `--force` discards
  uncommitted changes there.
- `rm` refuses when another work session's worktree lies inside the one it
  is about to remove (`--keep-worktree` skips both the removal and that
  check).
- `--branch B` must already exist locally (no DWIM from remotes), and
  cannot be combined with `--no-worktree`.
- `.savannah-worktrees/` lives inside your repo and shows up as untracked
  unless you exclude it.

**Snapshots**

- A snapshot is the layout and the conversation ids, not the terminals'
  contents: a turn that was running when the machine went down is lost.
- `restore` never closes anything (tabs iTerm2 restored on its own sit next
  to the remade ones), and plain tabs come back as single panes.

**Log and tests**

- The log is best effort: a directory that cannot be written means no log,
  not no board, and two writers rotating in the same instant can lose a few
  lines.
- Tests drive a fake `it2` and a throwaway git repo; the real `it2` is
  exercised by hand on a Mac, not in CI.

## Layout

See the table in `CLAUDE.md`. Short version: `idl/` is the contract,
`src/` is the daemon and its hand-written TOML/JSON/stream-json plumbing
(zero dependencies beyond libsong and POSIX, on purpose), `cli/` is the
human remote control, `tools/fake_claude.cpp` is the test agent, `test/`
is the definition of done.

## License

MIT. See `LICENSE`.
