package main

import (
	"encoding/json"
	"runtime/debug"
	"strings"
	"testing"
)

func TestValidateEvidence(t *testing.T) {
	module := func(v string) *debug.Module { return &debug.Module{Path: textModule, Version: v} }
	for _, tc := range []struct {
		name, goVersion, path string
		deps                  []*debug.Module
		wantError             string
	}{
		{"exact floors", "go1.26.10", "datapan", []*debug.Module{module("v0.41.0")}, ""},
		{"above floors", "go1.26.12", "datapan", []*debug.Module{module("v0.100.0")}, ""},
		{"new Go minor", "go1.27.0", "datapan", []*debug.Module{module("v0.41.1")}, ""},
		{"new major", "go2.0.0", "datapan", []*debug.Module{module("v1.0.0")}, ""},
		{"Go too old", "go1.26.9", "datapan", []*debug.Module{module("v0.41.0")}, "Go version"},
		{"Go missing", "", "datapan", []*debug.Module{module("v0.41.0")}, "Go version"},
		{"Go prerelease", "go1.27rc1", "datapan", []*debug.Module{module("v0.41.0")}, "Go version"},
		{"Go custom", "go1.26.12-custom", "datapan", []*debug.Module{module("v0.41.0")}, "Go version"},
		{"Go malformed", "go1.26.012", "datapan", []*debug.Module{module("v0.41.0")}, "Go version"},
		{"text too old", "go1.26.12", "datapan", []*debug.Module{module("v0.40.99")}, "x/text version"},
		{"text dep missing", "go1.26.12", "datapan", []*debug.Module{{Path: "golang.org/x/text-extra", Version: "v0.41.0"}}, "missing golang.org/x/text"},
		{"text version missing", "go1.26.12", "datapan", []*debug.Module{module("")}, "x/text version"},
		{"text malformed", "go1.26.12", "datapan", []*debug.Module{module("v0.041.0")}, "x/text version"},
		{"text prerelease", "go1.26.12", "datapan", []*debug.Module{module("v0.42.0-rc.1")}, "x/text version"},
		{"text pseudo-version", "go1.26.12", "datapan", []*debug.Module{module("v0.42.1-0.20261201000000-123456789abc")}, "x/text version"},
		{"text replaced locally", "go1.26.12", "datapan", []*debug.Module{{Path: textModule, Version: "v0.41.0", Replace: &debug.Module{Path: "../text"}}}, "is replaced"},
		{"text replaced with valid version", "go1.26.12", "datapan", []*debug.Module{{Path: textModule, Version: "v0.41.0", Replace: module("v0.42.0")}}, "is replaced"},
		{"text duplicate", "go1.26.12", "datapan", []*debug.Module{module("v0.41.0"), module("v0.42.0")}, "duplicate"},
		{"null dep", "go1.26.12", "datapan", []*debug.Module{nil, module("v0.41.0")}, "invalid null"},
		{"wrong command", "go1.26.12", "dp", []*debug.Module{module("v0.41.0")}, "command path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := debug.BuildInfo{GoVersion: tc.goVersion, Path: commandPrefix + tc.path, Deps: tc.deps}
			out, err := json.Marshal(info)
			if err != nil {
				t.Fatal(err)
			}
			goVersion, text, err := validateEvidence(out, "datapan")
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("error = %v, want %q", err, tc.wantError)
				}
				return
			}
			if err != nil || goVersion != tc.goVersion || text != tc.deps[0].Version {
				t.Fatalf("got (%q, %q, %v), want (%q, %q, nil)", goVersion, text, err, tc.goVersion, tc.deps[0].Version)
			}
		})
	}
}

func TestValidateMissingOrInvalidMetadata(t *testing.T) {
	for _, out := range []string{"", "null", "{", `{"GoVersion":42}`, `{} {}`} {
		if _, _, err := validateEvidence([]byte(out), "dp"); err == nil {
			t.Errorf("unexpected acceptance of %q", out)
		}
	}
}
