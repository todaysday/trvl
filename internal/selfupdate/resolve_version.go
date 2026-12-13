package selfupdate

import (
	"regexp"
	"runtime/debug"
	"strings"
)

// trvlModule is the module whose version may stand in for the stamp. A host
// program embedding trvl's MCP server has its own main module, and its version
// must not be reported as trvl's.
const trvlModule = "github.com/MikkoParkkola/trvl"

// releaseTag matches a clean release tag. Go 1.24+ stamps checkout builds with
// a VCS pseudo-version (v1.29.2-0.2026…-abc, often +dirty); those stay "dev".
var releaseTag = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)
var gitRevision = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// ResolveBuildSHA returns the commit that produced this binary. An embedding
// application's revision and a dirty checkout cannot identify trvl's sources.
func ResolveBuildSHA(read func() (*debug.BuildInfo, bool)) *string {
	info, ok := read()
	if !ok || info == nil || info.Main.Path != trvlModule {
		return nil
	}
	var vcs, revision, modified string
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs":
			vcs = s.Value
		case "vcs.revision":
			revision = s.Value
		case "vcs.modified":
			modified = s.Value
		}
	}
	if vcs != "git" || modified != "false" || !gitRevision.MatchString(revision) {
		return nil
	}
	return &revision
}

// ResolveVersion returns the build-time stamp, or, when the stamp is missing
// or "dev", the release tag of trvl's own module from the build info.
// `go install …@vX.Y.Z` never applies goreleaser's -ldflags, so without this
// fallback a Go-installed release reports "dev" and never sees an update
// (#918).
func ResolveVersion(stamped string, read func() (*debug.BuildInfo, bool)) string {
	if stamped != "" && stamped != "dev" {
		return stamped
	}
	if info, ok := read(); ok && info != nil && info.Main.Path == trvlModule && !builtFromCheckout(info) {
		if v := info.Main.Version; releaseTag.MatchString(v) {
			return strings.TrimPrefix(v, "v")
		}
	}
	return "dev"
}

// builtFromCheckout reports VCS stamping, which Go adds to builds made inside
// a repository checkout and never to `go install …@version` from the module
// proxy. A checkout sitting exactly on a release tag is still a dev build.
func builtFromCheckout(info *debug.BuildInfo) bool {
	for _, s := range info.Settings {
		if strings.HasPrefix(s.Key, "vcs.") {
			return true
		}
	}
	return false
}
