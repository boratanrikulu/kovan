package skills

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestInstall(t *testing.T) {
	home := t.TempDir()
	if err := Install(home); err != nil {
		t.Fatal(err)
	}
	if names := Names(); len(names) != 1 || names[0] != "kovan-spawn" {
		t.Fatalf("built-in skills = %v, want [kovan-spawn]", names)
	}
	skill := filepath.Join(Dir(home), "kovan-spawn", "SKILL.md")
	embedded, err := os.ReadFile(skill)
	if err != nil {
		t.Fatal(err)
	}

	// A stale copy is rewritten to the binary's content.
	if err := os.WriteFile(skill, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Install(home); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(skill); string(got) != string(embedded) {
		t.Errorf("stale copy not refreshed: %q", got)
	}

	// A current copy is left as it is.
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(skill, old, old); err != nil {
		t.Fatal(err)
	}
	if err := Install(home); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(skill); !info.ModTime().Equal(old) {
		t.Error("a current copy was rewritten")
	}
}

// TestInstallLeavesLinks: a link where a copy would go is the user's doing;
// Install writes through neither a linked skill dir nor a linked file.
func TestInstallLeavesLinks(t *testing.T) {
	home := t.TempDir()
	mine := filepath.Join(t.TempDir(), "SKILL.md")
	if err := os.WriteFile(mine, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(Dir(home), "kovan-spawn")
	if err := os.MkdirAll(skill, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(mine, filepath.Join(skill, "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if err := Install(home); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(mine); string(got) != "mine" {
		t.Errorf("Install wrote through a linked file: %q", got)
	}

	home = t.TempDir()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(Dir(home), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, filepath.Join(Dir(home), "kovan-spawn")); err != nil {
		t.Fatal(err)
	}
	if err := Install(home); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "SKILL.md")); string(got) != "mine" {
		t.Errorf("Install wrote through a linked skill dir: %q", got)
	}

	// A link one level up, in place of the skills dir itself.
	home = t.TempDir()
	elsewhere := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "builtin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, Dir(home)); err != nil {
		t.Fatal(err)
	}
	if err := Install(home); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Errorf("Install wrote through a linked skills dir: %v", entries)
	}
}
