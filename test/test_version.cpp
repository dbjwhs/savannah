// MIT License
// Copyright (c) 2026 Dennis B Jones
//
// Unit tests: the --version report (src/version.cpp).

#include "json.hpp"
#include "test_support.hpp"
#include "version.hpp"

#include <string>

using namespace savannah;

static VersionReport sample() {
    VersionReport r;
    r.self = song::BuildInfo{"0.1.0", "b815b01", "2026-12-04", false};
    r.song = song::BuildInfo{"1.0.0", "db5d9eb", "2026-11-26", false};
    r.song_pin = "db5d9eb63d9eebf9fc9d0a1b106292459a8ee3d8";
    r.checkout = "b815b01";
    return r;
}

static void test_text() {
    VersionReport r = sample();
    CHECK(version_text(r) ==
          "savannah 0.1.0 (b815b01, 2026-12-04)\n"
          "song     1.0.0 (db5d9eb, 2026-11-26)   CI pin: db5d9eb\n");
    CHECK(!stale(r));
    CHECK(!off_pin(r));

    // The checkout moved after the build: said in a third line.
    r.checkout = "54ba7b3";
    CHECK(stale(r));
    CHECK(version_text(r).find("note: the checkout is now at 54ba7b3 and the binaries are from b815b01") !=
          std::string::npos);
    // git lengthened one of the two names: still the same commit.
    r.checkout = "b815b01c2";
    CHECK(!stale(r));
    // Unknown on either side is never called stale.
    r.checkout = "";
    CHECK(!stale(r));

    // A song that is not the pinned one is named as such.
    r = sample();
    r.song.commit = "1234567";
    CHECK(off_pin(r));
    CHECK(version_text(r).find("CI pin: db5d9eb (this song is not the one CI tests)") != std::string::npos);
    r.song_pin = "";
    CHECK(!off_pin(r));
    CHECK(version_text(r).find("CI pin") == std::string::npos);

    // A dirty build and a build outside git.
    r = sample();
    r.self.dirty = true;
    CHECK(version_text(r).rfind("savannah 0.1.0 (b815b01-dirty, 2026-12-04)\n", 0) == 0);
    r.self = song::BuildInfo{"0.1.0", "", "", false};
    CHECK(version_text(r).rfind("savannah 0.1.0 (no git commit)\n", 0) == 0);
    CHECK(!stale(r));
}

static void test_json() {
    VersionReport r = sample();
    r.checkout = "54ba7b3";
    const std::string text = version_json(r);
    CHECK(!text.empty() && text.back() == '\n');
    const json::Value v = json::parse(text);
    CHECK(v["savannah"]["version"].as_string() == "0.1.0");
    CHECK(v["savannah"]["commit"].as_string() == "b815b01");
    CHECK(v["savannah"]["date"].as_string() == "2026-12-04");
    CHECK(v["savannah"]["dirty"].as_bool() == false);
    CHECK(v["song"]["version"].as_string() == "1.0.0");
    CHECK(v["song"]["commit"].as_string() == "db5d9eb");
    CHECK(v["song_pin"].as_string() == "db5d9eb63d9eebf9fc9d0a1b106292459a8ee3d8");
    CHECK(v["off_pin"].as_bool() == false);
    CHECK(v["checkout"].as_string() == "54ba7b3");
    CHECK(v["stale"].as_bool() == true);
}

// This very build: a version always; the song stamp is the linked library's.
static void test_this_build() {
    const VersionReport r = version_report();
    CHECK(std::string(r.self.version) == "0.1.0");
    CHECK(std::string(r.song.version) == song::build_info().version);
    CHECK(std::string(r.song.commit) == song::build_info().commit);
    CHECK(!r.source_dir.empty());
    CHECK(checkout_commit("/nonexistent/savannah-test-dir").empty());
    CHECK(checkout_commit("").empty());
    CHECK(version_text(r).rfind("savannah 0.1.0 (", 0) == 0);
}

int main() {
    test_text();
    test_json();
    test_this_build();
    return savannah::test::finish("test_version");
}
