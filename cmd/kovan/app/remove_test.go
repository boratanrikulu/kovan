package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boratanrikulu/kovan/internal/session"
)

// TestRemoveAgentWorktreeGone: a worktree deleted by hand must not make its
// agent unremovable. Whether git still has its record or has pruned it, the
// agent goes, its branch stays, and the repo's teardown hook, which would run
// in a dir that no longer exists, is not run.
func TestRemoveAgentWorktreeGone(t *testing.T) {
	for _, pruned := range []bool{false, true} {
		parent, _ := siblingRepos(t)
		repo := filepath.Join(parent, "agent")
		wt := filepath.Join(parent, "agent-gone")
		mustGit(t, repo, "worktree", "add", "-q", "-b", "feat/gone", wt)
		writeFile(t, filepath.Join(repo, ".kovan", "teardown.sh"), "exit 1\n")
		m := &session.Manifest{ID: "gone", Title: "x", Repo: "agent", RepoRoot: repo, Worktree: wt, Tmux: "kovan-agent-gone", Branch: "feat/gone"}
		if err := m.Write(); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(wt); err != nil {
			t.Fatal(err)
		}
		if pruned {
			mustGit(t, repo, "worktree", "prune")
		}

		msg, err := removeAgent("gone", false)
		if err != nil {
			t.Fatalf("pruned=%v: removeAgent: %v", pruned, err)
		}
		if !strings.Contains(msg, "already gone") {
			t.Errorf("pruned=%v: message = %q, want it to say the worktree was already gone", pruned, msg)
		}
		if _, err := session.ReadByTmux(m.Tmux); err == nil {
			t.Errorf("pruned=%v: the manifest is still there", pruned)
		}
		out, _ := exec.Command("git", "-C", repo, "worktree", "list").Output()
		if strings.Contains(string(out), wt) {
			t.Errorf("pruned=%v: git still lists the worktree:\n%s", pruned, out)
		}
		if err := exec.Command("git", "-C", repo, "rev-parse", "--verify", "-q", "feat/gone").Run(); err != nil {
			t.Errorf("pruned=%v: branch feat/gone was not kept", pruned)
		}
	}
}
