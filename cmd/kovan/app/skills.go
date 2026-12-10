package app

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/boratanrikulu/kovan/internal/agent"
	"github.com/boratanrikulu/kovan/internal/config"
	"github.com/boratanrikulu/kovan/internal/git"
	"github.com/boratanrikulu/kovan/internal/method"
	"github.com/boratanrikulu/kovan/internal/skills"
)

// linkSkill symlinks the skill dir src to dst, idempotent and no-clobber. It
// returns true only when it creates a new link. An existing kovan symlink to src
// is a silent no-op; any other existing entry (a real dir, or a foreign symlink)
// is left untouched with a warning — kovan never clobbers a skill it didn't make.
func linkSkill(src, dst string) bool {
	if info, err := os.Lstat(dst); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			if target, _ := os.Readlink(dst); target == src {
				return false // already ours
			}
		}
		fmt.Fprintf(os.Stderr, "kovan: skill %q already exists at %s; leaving it\n", filepath.Base(dst), dst)
		return false
	}
	if err := os.Symlink(src, dst); err != nil {
		fmt.Fprintf(os.Stderr, "kovan: link skill %s: %v\n", filepath.Base(dst), err)
		return false
	}
	return true
}

// linkGlobalSkills symlinks every global-layer skill into claudeSkillsDir (a
// CLI's global skills dir, ~/.claude/skills for Claude Code), so they apply to
// every session of that CLI, kovan or not, as intended. Best-effort and
// no-clobber, except that a user skill replaces a replaceable link (kovan's to
// a built-in of the same name, or a dangling one); an absent global/skills dir
// is a no-op. It returns the names it newly linked.
func linkGlobalSkills(home, claudeSkillsDir string) ([]string, error) {
	srcs := method.GlobalSkills(home)
	if len(srcs) == 0 {
		return nil, nil
	}
	if err := os.MkdirAll(claudeSkillsDir, 0o755); err != nil {
		return nil, fmt.Errorf("create %s: %w", claudeSkillsDir, err)
	}
	var linked []string
	for _, src := range srcs {
		name := filepath.Base(src)
		dst := filepath.Join(claudeSkillsDir, name)
		if target, _ := os.Readlink(dst); target != src && replaceableLink(home, dst) {
			_ = os.Remove(dst)
		}
		if linkSkill(src, dst) {
			linked = append(linked, name)
		}
	}
	return linked, nil
}

// worktreeSkillDirs are the worktree-relative dirs the agent CLIs scan for
// skills. A tab can move to another CLI, so its worktree carries every one.
func worktreeSkillDirs() []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range agent.Names() {
		if d := mustDriver(n).SkillsDir(); !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

// linkWorktreeSkills symlinks an agent's scoped skills (account + domain +
// project) into each CLI's skills dir in its worktree, keeping each link
// untracked via the worktree's git exclude rather than the committed
// .gitignore. No-clobber: a name already present (e.g. a committed repo skill)
// is left alone. It returns the names it newly linked.
func linkWorktreeSkills(repo *git.Repo, worktree, account, domain, repoName string) ([]string, error) {
	home, err := config.Dir()
	if err != nil {
		return nil, err
	}
	srcs := method.WorktreeSkills(home, account, domain, repoName)
	if len(srcs) == 0 {
		return nil, nil
	}
	var linked []string
	for _, rel := range worktreeSkillDirs() {
		skillsDir := filepath.Join(worktree, rel)
		if err := os.MkdirAll(skillsDir, 0o755); err != nil {
			return nil, fmt.Errorf("create %s: %w", skillsDir, err)
		}
		for _, src := range srcs {
			name := filepath.Base(src)
			if !linkSkill(src, filepath.Join(skillsDir, name)) {
				continue
			}
			if !slices.Contains(linked, name) {
				linked = append(linked, name)
			}
			// Keep our symlink out of git without touching the committed .gitignore.
			if err := repo.AddExclude(filepath.Join(rel, name)); err != nil {
				fmt.Fprintf(os.Stderr, "kovan: exclude skill %s: %v\n", name, err)
			}
		}
	}
	return linked, nil
}

// unlinkWorktreeSkills removes the scoped-skill symlinks linkWorktreeSkills made
// in a worktree, recomputed from the same layers. It removes only a symlink
// that still points at the kovan skill source, never a real directory or a
// foreign link, so a name the user took over is left intact. It returns the
// names it removed.
func unlinkWorktreeSkills(worktree, account, domain, repoName string) ([]string, error) {
	home, err := config.Dir()
	if err != nil {
		return nil, err
	}
	var removed []string
	for _, rel := range worktreeSkillDirs() {
		for _, src := range method.WorktreeSkills(home, account, domain, repoName) {
			dst := filepath.Join(worktree, rel, filepath.Base(src))
			info, err := os.Lstat(dst)
			if err != nil || info.Mode()&os.ModeSymlink == 0 {
				continue // gone, or a real entry we never made
			}
			if target, _ := os.Readlink(dst); target != src {
				continue // a foreign link; not ours to remove
			}
			if err := os.Remove(dst); err != nil {
				fmt.Fprintf(os.Stderr, "kovan: unlink skill %s: %v\n", filepath.Base(dst), err)
				continue
			}
			if !slices.Contains(removed, filepath.Base(dst)) {
				removed = append(removed, filepath.Base(dst))
			}
		}
	}
	return removed, nil
}

// builtinSkillDirs lists where kovan keeps its copy of each built-in skill
// the user's global layer does not override with a skill of the same name.
// It writes nothing: a launch or a link run does that.
func builtinSkillDirs(home string) []string {
	var out []string
	for _, name := range skills.Names() {
		if _, mine := userGlobalSkill(home, name); !mine {
			out = append(out, filepath.Join(skills.Dir(home), name))
		}
	}
	return out
}

// userGlobalSkill returns the user's global-layer skill named name.
func userGlobalSkill(home, name string) (string, bool) {
	for _, s := range method.GlobalSkills(home) {
		if filepath.Base(s) == name {
			return s, true
		}
	}
	return "", false
}

// linkBuiltinSkills writes kovan's built-in skills to its home and links each
// name into dir (a CLI's global skills dir): to the user's global skill of
// that name when there is one, else to kovan's copy. A link that is
// replaceable gives way; any other entry is left alone. It returns the names
// it newly linked.
func linkBuiltinSkills(home, dir string) ([]string, error) {
	if err := skills.Install(home); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create %s: %w", dir, err)
	}
	var linked []string
	for _, name := range skills.Names() {
		src := filepath.Join(skills.Dir(home), name)
		if mine, ok := userGlobalSkill(home, name); ok {
			src = mine
		}
		dst := filepath.Join(dir, name)
		if target, _ := os.Readlink(dst); target != src && replaceableLink(home, dst) {
			_ = os.Remove(dst)
		}
		if linkSkill(src, dst) {
			linked = append(linked, name)
		}
	}
	return linked, nil
}

// replaceableLink reports whether dst is a link kovan may replace: one to
// this kovan home's copy of a built-in skill, or one whose target is gone. A
// link to another kovan home's copy stays while that copy is there, so a run
// on a scratch home never re-points the real links.
func replaceableLink(home, dst string) bool {
	target, err := os.Readlink(dst)
	if err != nil {
		return false
	}
	if _, err := os.Stat(dst); errors.Is(err, fs.ErrNotExist) {
		return true
	}
	return filepath.Dir(target) == skills.Dir(home)
}

// linkKovanSkills links the built-in skills into Claude Code's global skills
// dir (claudeDir) and every other CLI's. Best-effort: a failure is reported,
// never fatal.
func linkKovanSkills(home, claudeDir string) {
	dirs := []string{claudeDir}
	for _, name := range agent.Names() {
		if name != agent.Claude {
			dirs = append(dirs, mustDriver(name).GlobalSkillsDir())
		}
	}
	for _, dir := range dirs {
		linked, err := linkBuiltinSkills(home, dir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "kovan: built-in skills: %v\n", err)
			continue
		}
		if len(linked) > 0 {
			fmt.Printf("Linked skill(s) %s into %s.\n", strings.Join(linked, ", "), dir)
		}
	}
}
