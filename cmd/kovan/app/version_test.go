package app

import (
	"bytes"
	"runtime/debug"
	"strings"
	"testing"
)

// TestVersionOf: a release build shows its tag; any other build shows "dev"
// with its commit, so a binary built from a checkout never passes for a
// release.
func TestVersionOf(t *testing.T) {
	vcs := func(rev, modified string) []debug.BuildSetting {
		return []debug.BuildSetting{{Key: "vcs.revision", Value: rev}, {Key: "vcs.modified", Value: modified}}
	}
	rev := "47f1f25316de11bf52556c58066c0f4483debe7f"
	cases := []struct {
		name, version string
		settings      []debug.BuildSetting
		want          string
	}{
		{"release", "v0.4.0", nil, "v0.4.0"},
		{"release from a clean tag checkout", "v0.4.0", vcs(rev, "false"), "v0.4.0"},
		{"past a tag", "v0.3.2-0.20261205214419-47f1f25316de", vcs(rev, "false"), "dev (47f1f25)"},
		{"pre-release past a tag", "v0.4.1-rc.1.0.20261205214419-47f1f25316de", vcs(rev, "false"), "dev (47f1f25)"},
		{"modified tag checkout", "v0.4.0+dirty", vcs(rev, "true"), "dev (47f1f25, modified)"},
		{"no vcs stamp", "(devel)", nil, "dev"},
	}
	for _, c := range cases {
		info := &debug.BuildInfo{Main: debug.Module{Version: c.version}, Settings: c.settings}
		if got := versionOf(info); got != c.want {
			t.Errorf("%s: versionOf(%q) = %q, want %q", c.name, c.version, got, c.want)
		}
	}
}

// TestVersionShown: `kovan --version` prints the version, and the board's
// header carries it.
func TestVersionShown(t *testing.T) {
	var out bytes.Buffer
	rootCmd.SetOut(&out)
	rootCmd.SetArgs([]string{"--version"})
	t.Cleanup(func() { rootCmd.SetOut(nil); rootCmd.SetArgs(nil) })
	if err := rootCmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out.String()); got != "kovan "+buildVersion() {
		t.Errorf("--version printed %q", got)
	}
	board := testModel(modeBoard, []boardRow{{State: "idle", ID: "A"}})
	if h := board.header(); !strings.Contains(h, buildVersion()) {
		t.Errorf("board header = %q, want the version", h)
	}
}
