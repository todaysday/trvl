package selfupdate

import (
	"runtime/debug"
	"testing"
)

func info(v string) func() (*debug.BuildInfo, bool) {
	return func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Main: debug.Module{Path: "github.com/MikkoParkkola/trvl", Version: v}}, true
	}
}

// go install …@vX.Y.Z skips goreleaser's -ldflags, so the stamp stays "dev";
// the module version in the build info is the real release (#918).
func TestResolveVersion(t *testing.T) {
	noInfo := func() (*debug.BuildInfo, bool) { return nil, false }
	cases := []struct {
		name, stamped string
		read          func() (*debug.BuildInfo, bool)
		want          string
	}{
		{"stamped release wins", "1.29.1", info("v1.28.6"), "1.29.1"},
		{"go install tag", "dev", info("v1.29.0"), "1.29.0"},
		{"empty stamp", "", info("v1.29.0"), "1.29.0"},
		{"go build in a checkout", "dev", info("(devel)"), "dev"},
		{"no build info", "dev", noInfo, "dev"},
		{"empty module version", "dev", info(""), "dev"},
		{"pseudo version from a checkout stays dev", "dev", info("v1.29.2-0.20261204120000-abcdef123456"), "dev"},
		{"dirty VCS build stays dev", "dev", info("v1.29.1+dirty"), "dev"},
		{"pre-release stays dev", "dev", info("v1.30.0-rc.1"), "dev"},
		{"checkout exactly on a release tag", "dev", func() (*debug.BuildInfo, bool) {
			return &debug.BuildInfo{
				Main:     debug.Module{Path: "github.com/MikkoParkkola/trvl", Version: "v1.29.1"},
				Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "abc"}},
			}, true
		}, "dev"},
		{"host program embedding the server", "dev", func() (*debug.BuildInfo, bool) {
			return &debug.BuildInfo{Main: debug.Module{Path: "example.com/host", Version: "v3.1.0"}}, true
		}, "dev"},
	}
	for _, c := range cases {
		if got := ResolveVersion(c.stamped, c.read); got != c.want {
			t.Errorf("%s: ResolveVersion(%q) = %q, want %q", c.name, c.stamped, got, c.want)
		}
	}
}

func TestResolveBuildSHA(t *testing.T) {
	const sha = "af39dc0b1234567890abcdef1234567890abcdef"
	for _, tc := range []struct {
		name, module, revision, modified string
		want                             bool
	}{
		{"release", trvlModule, sha, "false", true},
		{"dirty checkout", trvlModule, sha, "true", false},
		{"unknown status", trvlModule, sha, "", false},
		{"embedding application", "example.com/host", sha, "false", false},
		{"invalid revision", trvlModule, "dev", "false", false},
		{"missing revision", trvlModule, "", "false", false},
	} {
		got := ResolveBuildSHA(func() (*debug.BuildInfo, bool) {
			return &debug.BuildInfo{Main: debug.Module{Path: tc.module}, Settings: []debug.BuildSetting{
				{Key: "vcs", Value: "git"}, {Key: "vcs.revision", Value: tc.revision}, {Key: "vcs.modified", Value: tc.modified},
			}}, true
		})
		if (got != nil) != tc.want || got != nil && *got != sha {
			t.Errorf("%s: unexpected build SHA", tc.name)
		}
	}
	if ResolveBuildSHA(func() (*debug.BuildInfo, bool) { return nil, false }) != nil {
		t.Error("a build without VCS data reported a commit")
	}
}
