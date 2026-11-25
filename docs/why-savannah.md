# Building a Claude-to-Claude agent mesh on my own RPC framework

> **DRAFT.** Written 11/25/2026 for Dennis to rewrite in his own voice. Every
> number below was measured that day, on this repository and on song at
> commit `d8835c6`; "How the numbers were measured" at the end says how.
> Nothing is copied from either README.

## The problem: I was the message bus

By the middle of 2026 I had a habit that did not scale. A dozen Claude Code
sessions open in iTerm2 tabs, on a Mac and on a Linux box, each one deep in
its own piece of work. One was waiting on a permission prompt I had not
seen. One had finished twenty minutes ago. One needed the test suite run on
the other machine, which meant I copied a prompt out of one terminal, pasted
it into another, waited, and carried the answer back by hand.

Each session was capable. The system as a whole had a single-threaded
bottleneck, and it was me.

What I wanted was small to say: an agent on one machine should be able to
ask an agent on another machine for help, in the middle of a task, when it
judges that to be useful. "Have the Linux box run the tests." "Get a review
from a context that has not seen my reasoning." No orchestration script
deciding in advance, and no human relaying text.

savannah is what I built. Every machine runs `savannahd`, a small C++20
daemon that exposes that machine's headless Claude (`claude -p`) as a
network service. Later it grew a second half, a terminal board for my own
local sessions, but the mesh is the part this essay is about.

## Why song, and not gRPC or HTTP

The obvious way to build this is an HTTP server with JSON and server-sent
events, or gRPC if you want types. I used neither. I built it on
[song](https://github.com/dbjwhs/song), an RPC framework I had already
written: an IDL compiler, a binary wire protocol, streaming, process
hosting, mDNS discovery and HMAC authentication, in C++20.

There are two reasons, and I would rather state both.

The first is fit. Write down what an agent node needs and it is a list of
plumbing: a typed contract for a stream of chunks, supervision of a flaky
long-running child process, a way for machines to find each other without
a config file, and authentication, because the service on the other end
runs tools. song already had all four. The whole node contract is one
104-line IDL file. `songc` generates the streaming client proxy and the
server dispatcher from it at build time. The same service runs over a local
pipe, so a solo node opens no port at all, or over TCP, and turning on
discovery and authentication is a flag and a key file. gRPC would have
given me the contract and the streaming and none of the rest.

The second reason is that song was mine and had never carried a real
workload. A framework that has only run its own examples has only met its
author's assumptions. savannah was the stress test, and it worked as one:
building it turned up 22 bugs and gaps in song, each logged in this repo's
`CLAUDE.md` with the upstream commit that fixed it. Some were embarrassing
in the useful way. mDNS registration had never actually worked, because the
service type string had three DNS labels where the spec wants two.
Streaming buffered every chunk until the end of the stream. A hardcoded
five-second chunk timeout killed any request whose first token took longer,
which no test caught, because a fake agent answers instantly and a real
model does not.

That last one deserves the caveat that goes with it. I did not choose song
for speed. On my machine one song call over a pipe takes 7 to 15
microseconds. A complete savannah ask against a fake agent, including
starting the daemon and the agent process, takes about 137 milliseconds. A
real ask takes seconds, all of it the model thinking. The wire is a
rounding error, and what matters is everything around it.

## Joining without forking: the MCP shim

The mesh is not useful if the agent cannot reach it, and I did not want to
patch Claude Code. It already has an extension point, the Model Context
Protocol. So the face of the mesh is `shim/peer.py`, an MCP server that
gives a stock Claude Code session the mesh as tools. It started with three:
`list_peers`, `ask_peer` and `peer_status`.

```mermaid
flowchart LR
    A["Claude Code<br/>(machine A)"] -- "MCP tool call:<br/>ask_peer" --> S["peer shim<br/>(stdlib Python)"]
    S -- "subprocess" --> C["savannah CLI<br/>(C++, song client)"]
    C -- "song wire: mDNS,<br/>HMAC, streamed chunks" --> D["savannahd<br/>(machine B)"]
    D -- "spawns, supervises" --> K["claude -p<br/>or fake-claude in tests"]
```

To the model, `ask_peer` is one more tool beside Bash and Read. Nothing
tells it when to delegate. It decides inside its own reasoning loop, which
was the point.

The decision I would defend hardest here is a boring one: the shim does not
speak song. It shells out to the `savannah` command line. When I wrote it,
song's Python runtime had no streaming, no authentication and no discovery,
and writing those a second time in Python would have meant two
implementations of the parts that are hardest to get right. So the shim is
plain standard-library Python that speaks newline-delimited JSON-RPC by
hand, and every hard thing has exactly one implementation, the tested C++
one. It costs a process per tool call. Next to a model's latency I cannot
measure the difference.

## Testing code whose main dependency is a language model

This is the part I would most like a reviewer to look at. savannahd's job
is to babysit a process that is slow, costs money, and never does the same
thing twice. Testing against the real CLI would give a suite that is slow,
billed and flaky. Mocking the agent inside the daemon would skip fork,
pipes, timeouts and kill, which is where the bugs are.

So there is `fake-claude`: a separate executable, about 250 lines, that
speaks the same stream-json bytes as the real CLI. savannahd cannot tell
the difference, so all of the supervision code runs for real. The fake has
ten scenarios, and most are ways to misbehave. It can hang forever. It can
die before sending a result. It can emit garbage lines, flood stderr, send
a single 4 MiB text block, or split a UTF-8 character across two writes.
For each one there is a test that pins what the daemon does. The one rule
it enforces everywhere is that a stream always ends with exactly one result
chunk; if the agent dies first, the daemon writes an honest error trailer
in its place.

The numbers, from a clean build: 18 ctest suites, of which 16 run and pass
and 2 are skipped unless you opt in. Four are C++ unit suites, four spawn
the real daemon against the fake agent, and eight are Python suites for the
shim, the session hook, the installer and the local tooling, run against a
fake terminal and throwaway git repositories. The board is a separate Go
program with 127 tests of its own. A full run takes 82 seconds on my
laptop and spends zero tokens.

The two skipped suites are the honest edge of this approach. One advertises
on the real network. The other runs the real `claude` once and checks its
output against the subset the fake pins. A fake only proves you handle what
you believed the real thing does, so that check is the single guard against
drift, and it runs when I remember to run it.

## What it does not do

I keep a section called "What does not work yet" in the README and I would
rather it be long than surprising.

- One ask at a time per node. A second caller gets an immediate busy
  answer, and cancel is SIGKILL.
- `ask` is stateless. Persistent workers exist, but their table lives in
  the daemon's memory, and a restart forgets them.
- savannahd is not a sandbox. It passes tool restrictions to the claude CLI
  and supervises the process.
- Traffic is authenticated but not encrypted, with one shared key. It is
  for a LAN you trust.
- Prompt out, text back. No file transfer between nodes.
- CI covers Linux and macOS, but only against the fakes. The real CLI, a
  real LAN and a real iTerm2 are exercised by hand.

And one from the day this was drafted. Running the suite in a clean Ubuntu
container, to check the CI job before trusting it, failed two Python
suites. Python 3.12 parses a command line form differently from 3.13, and
it was the exact form the shim sends for two of its tools. I had seen the
symptom before on one machine and filed it as a quirk of that interpreter.
It was a real bug for anyone on the default Python of a current Ubuntu LTS,
and the suite I trusted could not see it, because it ran on a newer Python.
That is the fake-agent lesson again from another direction: deterministic
tests tell you about the environment you ran them in, and nothing else.

## What I would tell someone starting this

The interesting problems in multi-agent systems, at least at the scale of
one person and two machines, were not about models. They were process
supervision, stream framing, discovery, timeouts and honest error
reporting: plumbing. Owning that plumbing end to end meant every bug was
mine to find, and 22 of them were. I would make the same trade again.

## How the numbers were measured

All on 11/25/2026, Apple M3 Max, macOS, Apple clang 21, unless noted.

- **18 suites, 16 pass, 2 skipped, 82 s:** `ctest --test-dir build` on a
  clean Debug build of this repo against song at `d8835c6`. The same run in
  an Ubuntu 24.04 container (GCC 13.3, Python 3.12.3) took 52 s.
- **127 Go tests:** `go test -v ./...` in `dash/`.
- **137 ms per ask against the fake agent:** `hyperfine`, 100 runs of
  `./savannah ask local hello --config cfg_echo.toml`, standard deviation
  13 ms.
- **7 to 15 microseconds per song pipe call:** song's own
  `StressTest.PipeRPCLatency` (1000 sequential calls to an echo service
  over a pipe), run 20 times on a Release build of song at `d8835c6`;
  median 10.8.
- **104-line IDL, about 250-line fake agent:** `wc -l idl/agent.song
  tools/fake_claude.cpp` (104 and 251).
- **22 song findings:** the numbered list in `CLAUDE.md`; all 19 song
  commit hashes it cites exist in song at `d8835c6`.

Deliberately left out: song's own test and line counts. Measured at the
pin, song's suite is 776 tests, all passing on macOS, and `wc -l` over its
`include/`, `src/` and `compiler/` gives 13,520 lines (34,843 across every
`.cpp` and `.hpp` in the repository). Those do not match the figures in
song's README at that commit, so settle which is right before quoting
either.
