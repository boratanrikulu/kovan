package app

import (
	"regexp"
	"runtime/debug"
	"strings"
)

// pseudoVersion matches the timestamp and commit Go appends to the version of
// a build that is not exactly on a tag.
var pseudoVersion = regexp.MustCompile(`[-.]\d{14}-[0-9a-f]{12}$`)

// buildVersion is the version Go stamped into the running binary.
func buildVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	return versionOf(info)
}

// versionOf is a release's tag (v0.4.0), or "dev" with the commit for any
// other build: one past a tag, from a modified checkout, or with no stamp.
func versionOf(info *debug.BuildInfo) string {
	v := info.Main.Version
	if strings.HasPrefix(v, "v") && !strings.HasSuffix(v, "+dirty") && !pseudoVersion.MatchString(v) {
		return v
	}
	var rev, modified string
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			modified = s.Value
		}
	}
	if rev == "" {
		return "dev"
	}
	if len(rev) > 7 {
		rev = rev[:7]
	}
	if modified == "true" {
		return "dev (" + rev + ", modified)"
	}
	return "dev (" + rev + ")"
}
