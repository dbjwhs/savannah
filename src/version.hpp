// MIT License
// Copyright (c) 2026 Dennis B Jones
//
// version.hpp: which build this is, for `savannah --version`.
//
// Two stamps: savannah's own (cmake/build_info.cmake, written on every
// build) and song's, read from the libsong this binary links
// (song::build_info()). The version numbers do not move per change; the git
// commits are what tell two builds apart. The report also carries the song
// commit CI is pinned to, and the commit the source checkout is at now:
// work/, hooks/ and shim/ are Python run from that checkout, so they can be
// newer than the binaries, and the report says so.
#pragma once

#include <song/build_info.hpp>

#include <string>

namespace savannah {

struct VersionReport {
    song::BuildInfo self{"", "", "", false};  // this build of savannah
    song::BuildInfo song{"", "", "", false};  // the libsong it links
    std::string song_pin;                     // CI's SONG_REF, "" when unknown
    std::string source_dir;                   // the checkout it was built from
    std::string checkout;                     // that checkout's commit now, "" when unknown
};

// The report for this binary. Runs `git rev-parse` once on the source
// checkout for `checkout`; any failure there leaves it empty.
VersionReport version_report();

// The commit `dir` is at now ("" when git or the checkout is missing).
std::string checkout_commit(const std::string& dir);

// True when both commits are known and differ: the checkout moved (a pull,
// a commit) after the binaries were built.
bool stale(const VersionReport& r);

// True when the pin and song's commit are both known and the linked song is
// not the pinned one.
bool off_pin(const VersionReport& r);

// Two lines, and a third when stale:
//   savannah 0.1.0 (b815b01, 2026-12-04)
//   song     1.0.0 (960df06, 2026-12-04)   CI pin: 960df06
std::string version_text(const VersionReport& r);

// One JSON object on one line: {"savannah":{...},"song":{...},
// "song_pin":"...","off_pin":bool,"checkout":"...","stale":bool}.
std::string version_json(const VersionReport& r);

}  // namespace savannah
