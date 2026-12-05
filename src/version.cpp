// MIT License
// Copyright (c) 2026 Dennis B Jones
//
// version.cpp: see version.hpp.

#include "version.hpp"

#include "savannah_build_info.inc"

#include <cstdio>

namespace savannah {

namespace {

// Commits are abbreviated by git, which may lengthen one for uniqueness:
// two names for one commit are equal when one is the start of the other.
bool same_commit(const std::string& a, const std::string& b) {
    if (a.empty() || b.empty()) return false;
    const std::string& shorter = a.size() <= b.size() ? a : b;
    const std::string& longer = a.size() <= b.size() ? b : a;
    return longer.compare(0, shorter.size(), shorter) == 0;
}

bool is_hex(const std::string& s) {
    if (s.empty()) return false;
    for (char c : s) {
        if (!((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'))) return false;
    }
    return true;
}

std::string json_string(const std::string& s) {
    std::string out = "\"";
    for (char c : s) {
        if (c == '"' || c == '\\') {
            out += '\\';
            out += c;
        } else if (static_cast<unsigned char>(c) < 0x20) {
            char buf[8];
            std::snprintf(buf, sizeof buf, "\\u%04x", c);
            out += buf;
        } else {
            out += c;
        }
    }
    return out + "\"";
}

std::string json_build(const song::BuildInfo& b) {
    return std::string("{\"version\":") + json_string(b.version) + ",\"commit\":" + json_string(b.commit) +
           ",\"date\":" + json_string(b.date) + ",\"dirty\":" + (b.dirty ? "true" : "false") + "}";
}

}  // namespace

std::string checkout_commit(const std::string& dir) {
    if (dir.empty()) return "";
    std::string quoted = "'";
    for (char c : dir) {
        if (c == '\'') {
            quoted += "'\\''";
        } else {
            quoted += c;
        }
    }
    quoted += "'";
    const std::string cmd = "git -C " + quoted + " rev-parse --short=7 HEAD 2>/dev/null";
    FILE* pipe = popen(cmd.c_str(), "r");
    if (pipe == nullptr) return "";
    char buf[128];
    std::string out;
    while (std::fgets(buf, sizeof buf, pipe) != nullptr) out += buf;
    const int rc = pclose(pipe);
    while (!out.empty() && (out.back() == '\n' || out.back() == '\r')) out.pop_back();
    if (rc != 0 || !is_hex(out)) return "";
    return out;
}

VersionReport version_report() {
    VersionReport r;
    r.self = song::BuildInfo{SAVANNAH_BUILD_VERSION, SAVANNAH_BUILD_COMMIT, SAVANNAH_BUILD_DATE,
                             SAVANNAH_BUILD_DIRTY != 0};
    r.song = song::build_info();
    r.song_pin = SAVANNAH_BUILD_SONG_PIN;
    r.source_dir = SAVANNAH_BUILD_SOURCE_DIR;
    r.checkout = checkout_commit(r.source_dir);
    return r;
}

bool stale(const VersionReport& r) {
    const std::string built = r.self.commit;
    return !built.empty() && !r.checkout.empty() && !same_commit(built, r.checkout);
}

bool off_pin(const VersionReport& r) {
    const std::string linked = r.song.commit;
    return !linked.empty() && !r.song_pin.empty() && !same_commit(linked, r.song_pin);
}

std::string version_text(const VersionReport& r) {
    std::string out = "savannah " + song::format_build(r.self) + "\n";
    out += "song     " + song::format_build(r.song);
    if (!r.song_pin.empty()) {
        out += "   CI pin: " + r.song_pin.substr(0, 7);
        if (off_pin(r)) out += " (this song is not the one CI tests)";
    }
    out += "\n";
    if (stale(r)) {
        out += "note: the checkout is now at " + r.checkout + " and the binaries are from " + r.self.commit +
               "; the Python tools and the hook run from the checkout. Rebuild: ./install.sh\n";
    }
    return out;
}

std::string version_json(const VersionReport& r) {
    return "{\"savannah\":" + json_build(r.self) + ",\"song\":" + json_build(r.song) +
           ",\"song_pin\":" + json_string(r.song_pin) + ",\"off_pin\":" + (off_pin(r) ? "true" : "false") +
           ",\"checkout\":" + json_string(r.checkout) + ",\"stale\":" + (stale(r) ? "true" : "false") + "}\n";
}

}  // namespace savannah
