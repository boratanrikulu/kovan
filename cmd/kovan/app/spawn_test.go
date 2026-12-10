package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/boratanrikulu/kovan/internal/agent"
	"github.com/boratanrikulu/kovan/internal/config"
	"github.com/boratanrikulu/kovan/internal/method"
	"github.com/boratanrikulu/kovan/internal/session"
	"github.com/boratanrikulu/kovan/internal/skills"
	"github.com/charmbracelet/bubbles/viewport"
)

func TestSpawnGate(t *testing.T) {
	gates := allGates()
	gates.Spawn = "ask"
	asks := []string{
		`kovan start SC-1 "related work" --brief /tmp/h.md`,
		`/Users/me/go/bin/kovan start SC-1 "t" --brief -`,
		`kovan go SC-1 t`,
		`cd /repo && kovan start SC-1 t --mode review`,
		`KOVAN_X=1 kovan start a b`,
		`bash -c 'kovan start a b'`,
		`kovan --mode review start a b`,
		`kovan --brief=/tmp/h.md start a b`,
		`kovan --from main go a b`,
	}
	for _, cmd := range asks {
		if got := evalGates(gateInput{kind: agent.ToolShell, command: cmd, branch: "feat/x"}, gates); got.reason != spawnReason {
			t.Errorf("%q: reason %q, want the spawn gate", cmd, got.reason)
		}
	}
	passes := []string{
		"kovan status",
		"kovan open SC-1",
		"kovan worktree add cloud",
		"echo kovan start a b",
		"go test ./... -run start",
		"kovan status --filter start",
		"kovan --quick start a b", // cobra takes start as --quick's value and runs no start
	}
	for _, cmd := range passes {
		if got := evalGates(gateInput{kind: agent.ToolShell, command: cmd, branch: "feat/x"}, gates); got.reason != "" {
			t.Errorf("%q: gated with %q, want no gate", cmd, got.reason)
		}
	}
	gates.Spawn = "off"
	if got := evalGates(gateInput{kind: agent.ToolShell, command: "kovan start a b"}, gates); got.reason != "" {
		t.Errorf("spawn off: gated with %q", got.reason)
	}
}

func TestSpawnGateDefault(t *testing.T) {
	t.Setenv("KOVAN_HOME", t.TempDir())
	g, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if g.Gates.Spawn != "ask" {
		t.Errorf("gates.spawn default = %q, want ask", g.Gates.Spawn)
	}
}

func TestComposeMethodNamesParent(t *testing.T) {
	home, _ := methodHome(t)
	at := func(m int) time.Time { return time.Date(2026, 12, 7, 10, m, 0, 0, time.UTC) }
	writeFile(t, config.RepoConfigPath(home, "agent"), "task:\n  dir: tickets\n")
	parent := &session.Manifest{ID: "SC-1", Title: "old work", Repo: "agent", Tmux: "kovan-agent-SC-1", Worktree: "/w/agent-SC-1", CreatedAt: at(0)}
	if err := parent.Write(); err != nil {
		t.Fatal(err)
	}
	child := &session.Manifest{ID: "SC-2", Title: "new work", Repo: "kovan", Worktree: "/w/kovan-SC-2", Tmux: "kovan-kovan-SC-2",
		Agent: "claude", Parent: parent.Tmux, CreatedAt: at(1)}
	docs := filepath.Join(home, "projects", "agent", "tickets", "SC-1")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	check := func(name string, named bool) {
		t.Helper()
		text, err := composeMethod(home, child, mustDriver(agent.Claude))
		if err != nil {
			t.Fatal(err)
		}
		want := "This task was started by agent SC-1 (agent); its task docs are " + docs + "."
		if strings.Contains(text, want) != named {
			t.Errorf("%s: parent line present = %v, want %v:\n%s", name, !named, named, text)
		}
		sess, err := runnerSession(child, launchFresh, "go")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(sess.Cmd, "Read(/"+docs+"/**)") != named {
			t.Errorf("%s: parent docs readable = %v, want %v: %s", name, !named, named, sess.Cmd)
		}
		if strings.Contains(sess.Cmd, "--add-dir '"+docs+"'") {
			t.Errorf("%s: parent docs granted for writing: %s", name, sess.Cmd)
		}
	}
	check("parent", true)

	child.Quick = true
	check("a --quick child, with no task block", false)
	child.Quick = false

	parent.Agent = "codex"
	if err := parent.Write(); err != nil {
		t.Fatal(err)
	}
	check("parent on another CLI's own login", false)
	parent.Agent = ""
	if err := parent.Write(); err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(docs); err != nil {
		t.Fatal(err)
	}
	check("parent docs gone", false)
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}

	parent.Account = "company"
	if err := parent.Write(); err != nil {
		t.Fatal(err)
	}
	check("parent on another account", false)

	parent.Account, parent.CreatedAt = "", at(2)
	if err := parent.Write(); err != nil {
		t.Fatal(err)
	}
	check("a newer agent under the parent's tmux name", false)

	if err := session.RemovePointer(parent.Tmux); err != nil {
		t.Fatal(err)
	}
	check("removed parent", false)
}

// TestSortClusteredFamilies: a child agent sorts after its parent's
// workspace, a grandchild joins the same family, and an agent whose parent is
// gone, or on the other tab, stands alone.
func TestSortClusteredFamilies(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 12, 7, 10, m, 0, 0, time.UTC) }
	ms := []*session.Manifest{
		{ID: "U", Tmux: "u", Worktree: "/w/u", CreatedAt: at(5)},
		{ID: "G", Tmux: "g", Worktree: "/w/g", Parent: "c", CreatedAt: at(3)},
		{ID: "O", Tmux: "o", Worktree: "/w/o", Parent: "gone", CreatedAt: at(4)},
		{ID: "C", Tmux: "c", Worktree: "/w/c", Parent: "r", CreatedAt: at(2)},
		{ID: "S", Tmux: "s", Worktree: "/w/r", CreatedAt: at(6)},
		{ID: "R", Tmux: "r", Worktree: "/w/r", CreatedAt: at(0)},
		{ID: "A", Tmux: "a", Worktree: "/w/a", Parent: "r", Archived: true, CreatedAt: at(7)},
	}
	rows := filterRows(assembleBoard(ms, func(string) bool { return true }), "", false)
	var got []string
	for _, r := range rows {
		got = append(got, idCell(r))
	}
	want := []string{"R", "S", "↳ C", "↳ G", "U", "O"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("board order = %v, want %v", got, want)
	}
	archived := filterRows(assembleBoard(ms, func(string) bool { return true }), "", true)
	if len(archived) != 1 || idCell(archived[0]) != "A" {
		t.Errorf("archived child of an active parent = %v, want it alone and unmarked", archived)
	}
}

func TestIDCellMarksChild(t *testing.T) {
	if got := idCell(boardRow{ID: "c1", Child: true}); got != "↳ c1" {
		t.Errorf("child id cell = %q", got)
	}
	if got := idCell(boardRow{ID: "c1", Child: true, Pinned: true}); got != "* ↳ c1" {
		t.Errorf("pinned child id cell = %q", got)
	}
}

func TestReadBrief(t *testing.T) {
	path := filepath.Join(t.TempDir(), "handoff.md")
	writeFile(t, path, "## Goal\n\nship it\n")
	if got, err := readBrief(path, strings.NewReader("")); err != nil || got != "## Goal\n\nship it" {
		t.Errorf("file brief = %q, %v", got, err)
	}
	if got, err := readBrief("-", strings.NewReader("from stdin\n")); err != nil || got != "from stdin" {
		t.Errorf("stdin brief = %q, %v", got, err)
	}
	if _, err := readBrief("-", strings.NewReader(" \n")); err == nil {
		t.Error("an empty brief should be refused")
	}
	if _, err := readBrief(filepath.Join(t.TempDir(), "missing.md"), strings.NewReader("")); err == nil {
		t.Error("a missing brief file should be refused")
	}
}

// spawnRepo is a git repo named myrepo with one commit, and a linked
// worktree of it next to it, both with symlinks resolved.
func spawnRepo(t *testing.T) (main, linked string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	main = filepath.Join(dir, "myrepo")
	linked = filepath.Join(dir, "agent-P1")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", main},
		{"-C", main, "config", "user.name", "t"},
		{"-C", main, "config", "user.email", "t@t"},
		{"-C", main, "commit", "-q", "--allow-empty", "-m", "init"},
		{"-C", main, "worktree", "add", "-q", "-b", "feat/p1", linked},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return main, linked
}

// TestScaffoldFromLinkedWorktree: a start run inside a linked worktree (an
// agent's) works on the main checkout's repo: its name, its config, a new
// worktree next to it. In place, the cwd's checkout stays the agent's.
func TestScaffoldFromLinkedWorktree(t *testing.T) {
	home := t.TempDir()
	t.Setenv("KOVAN_HOME", home)
	main, linked := spawnRepo(t)
	writeFile(t, config.RepoConfigPath(home, "myrepo"), "color: yellow\n")

	spec, err := scaffoldAgent(linked, "c1", "child", startOpts{})
	if err != nil {
		t.Fatal(err)
	}
	defer spec.rollback()
	m := spec.manifest
	if m.Repo != "myrepo" || m.RepoRoot != main {
		t.Errorf("repo = %q at %q, want myrepo at %q", m.Repo, m.RepoRoot, main)
	}
	if m.Color != "yellow" {
		t.Errorf("color = %q, want the repo config's yellow", m.Color)
	}
	if want := filepath.Join(filepath.Dir(main), "myrepo-c1"); m.Worktree != want {
		t.Errorf("worktree = %q, want %q", m.Worktree, want)
	}
	if _, err := os.Stat(filepath.Join(home, "projects", "myrepo", "works", "c1", "context.md")); err != nil {
		t.Errorf("task docs not under the repo's name: %v", err)
	}

	in, err := scaffoldAgent(linked, "c2", "here", startOpts{InPlace: true})
	if err != nil {
		t.Fatal(err)
	}
	defer in.rollback()
	if in.manifest.Repo != "myrepo" || in.manifest.Worktree != linked || in.manifest.RepoRoot != linked {
		t.Errorf("in place = repo %q, worktree %q, root %q; want myrepo in %q", in.manifest.Repo, in.manifest.Worktree, in.manifest.RepoRoot, linked)
	}
}

func TestScaffoldRecordsParent(t *testing.T) {
	t.Setenv("KOVAN_HOME", t.TempDir())
	main, _ := spawnRepo(t)
	parent := &session.Manifest{ID: "P1", Repo: "myrepo", Tmux: "kovan-myrepo-P1", Worktree: "/w/p1"}
	if err := parent.Write(); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ env, want string }{
		{"", ""},
		{parent.Tmux, parent.Tmux},
		{"kovan-myrepo-nobody", ""},
	}
	for i, c := range cases {
		t.Setenv(sessionEnv, c.env)
		spec, err := scaffoldAgent(main, "k"+string(rune('a'+i)), "child", startOpts{})
		if err != nil {
			t.Fatal(err)
		}
		spec.rollback()
		if spec.manifest.Parent != c.want {
			t.Errorf("%s=%q: parent %q, want %q", sessionEnv, c.env, spec.manifest.Parent, c.want)
		}
	}
}

// TestStartWithBrief runs `kovan start --brief` end to end: the file becomes
// the brief, no editor opens, and --brief with --quick is refused before
// anything is made.
func TestStartWithBrief(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	home := t.TempDir()
	t.Setenv("KOVAN_HOME", home)
	t.Setenv("HOME", t.TempDir())
	fake := filepath.Join(t.TempDir(), "claude")
	writeFile(t, fake, "#!/usr/bin/env bash\nsleep 60\n")
	if err := os.Chmod(fake, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(home, "config.yaml"), "agent: "+fake+"\n")
	marker := filepath.Join(t.TempDir(), "editor-ran")
	editor := filepath.Join(t.TempDir(), "editor")
	writeFile(t, editor, "#!/bin/sh\ntouch "+marker+"\n")
	if err := os.Chmod(editor, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDITOR", editor)
	t.Setenv("VISUAL", editor)

	main, _ := spawnRepo(t)
	t.Chdir(main)
	handoff := filepath.Join(t.TempDir(), "handoff.md")
	writeFile(t, handoff, "## Goal\n\nthe related work\n")
	setFlags := func(brief string, quick bool) {
		startBrief, startQuick = brief, quick
		t.Cleanup(func() { startBrief, startQuick = "", false })
	}

	setFlags(handoff, true)
	if err := runStart("q1", "quick and briefed"); err == nil {
		t.Error("--brief with --quick should be refused")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(main), "myrepo-q1")); err == nil {
		t.Error("a refused start left a worktree behind")
	}

	setFlags(handoff, false)
	t.Cleanup(func() { _, _ = removeAgent("b1", true) })
	if err := runStart("b1", "briefed"); err != nil {
		t.Fatal(err)
	}
	brief, err := os.ReadFile(filepath.Join(home, "projects", "myrepo", "works", "b1", "context.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(brief), "the related work") {
		t.Errorf("brief does not carry the handoff:\n%s", brief)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the editor ran despite --brief")
	}

	// --brief - reads stdin.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdin := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = stdin })
	if _, err := w.WriteString("piped handoff\n"); err != nil {
		t.Fatal(err)
	}
	w.Close()
	setFlags("-", false)
	t.Cleanup(func() { _, _ = removeAgent("b2", true) })
	if err := runStart("b2", "piped"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(home, "projects", "myrepo", "works", "b2", "context.md")); !strings.Contains(string(got), "piped handoff") {
		t.Errorf("stdin brief not written:\n%s", got)
	}

	// A task that already has a brief keeps it.
	kept := filepath.Join(home, "projects", "myrepo", "works", "b3", "context.md")
	writeFile(t, kept, "# b3\n\nkeep me\n")
	setFlags(handoff, false)
	if err := runStart("b3", "again"); err == nil || !strings.Contains(err.Error(), "already has a brief") {
		t.Errorf("start over an existing brief: %v", err)
	}
}

// TestLinkBuiltinSkills: kovan links its built-in skills into a CLI's skills
// dir, leaves an entry it didn't make alone, and gives way to a user skill of
// the same name.
func TestLinkBuiltinSkills(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(t.TempDir(), "skills")
	linked, err := linkBuiltinSkills(home, dir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(linked, ",") != "kovan-spawn" {
		t.Errorf("linked %v, want kovan-spawn", linked)
	}
	ours := filepath.Join(skills.Dir(home), "kovan-spawn")
	if target, _ := os.Readlink(filepath.Join(dir, "kovan-spawn")); target != ours {
		t.Errorf("link target %q, want %q", target, ours)
	}
	if _, err := os.Stat(filepath.Join(dir, "kovan-spawn", "SKILL.md")); err != nil {
		t.Errorf("skill unreadable through the link: %v", err)
	}
	if again, _ := linkBuiltinSkills(home, dir); len(again) != 0 {
		t.Errorf("relink linked %v again", again)
	}

	foreign := filepath.Join(t.TempDir(), "skills")
	writeFile(t, filepath.Join(foreign, "kovan-spawn", "SKILL.md"), "mine")
	if _, err := linkBuiltinSkills(home, foreign); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Lstat(filepath.Join(foreign, "kovan-spawn")); info.Mode()&os.ModeSymlink != 0 {
		t.Error("a skill kovan didn't make was replaced")
	}

	user := mkKovanSkill(t, home, filepath.Join("method", "global"), "kovan-spawn")
	if _, err := linkGlobalSkills(home, dir); err != nil {
		t.Fatal(err)
	}
	if target, _ := os.Readlink(filepath.Join(dir, "kovan-spawn")); target != user {
		t.Errorf("user skill did not replace kovan's link: target %q", target)
	}
	// setup links the user's skill under the built-in's name too, replacing
	// kovan's link, so the inspector and the CLI agree.
	setupDir := filepath.Join(t.TempDir(), "skills")
	if err := os.MkdirAll(setupDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(ours, filepath.Join(setupDir, "kovan-spawn")); err != nil {
		t.Fatal(err)
	}
	if _, err := linkBuiltinSkills(home, setupDir); err != nil {
		t.Fatal(err)
	}
	if target, _ := os.Readlink(filepath.Join(setupDir, "kovan-spawn")); target != user {
		t.Errorf("override after setup: target %q, want the user's %q", target, user)
	}

	// The override removed: its dangling link gives way to kovan's copy again.
	if err := os.RemoveAll(user); err != nil {
		t.Fatal(err)
	}
	if _, err := linkBuiltinSkills(home, setupDir); err != nil {
		t.Fatal(err)
	}
	if target, _ := os.Readlink(filepath.Join(setupDir, "kovan-spawn")); target != ours {
		t.Errorf("after the override went: target %q, want %q", target, ours)
	}

	// A link to another kovan home's copy stays while that copy is there: a
	// setup run on a scratch KOVAN_HOME must not re-point the real links, nor
	// the real one a scratch run's. Once the copy is gone, the link gives way.
	other := filepath.Join(t.TempDir(), "builtin", "skills", "kovan-spawn")
	writeFile(t, filepath.Join(other, "SKILL.md"), "old")
	stale := filepath.Join(t.TempDir(), "skills")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(stale, "kovan-spawn")); err != nil {
		t.Fatal(err)
	}
	if _, err := linkBuiltinSkills(home, stale); err != nil {
		t.Fatal(err)
	}
	if target, _ := os.Readlink(filepath.Join(stale, "kovan-spawn")); target != other {
		t.Errorf("link into another kovan home: target %q, want it kept at %q", target, other)
	}
	if err := os.RemoveAll(other); err != nil {
		t.Fatal(err)
	}
	if _, err := linkBuiltinSkills(home, stale); err != nil {
		t.Fatal(err)
	}
	if target, _ := os.Readlink(filepath.Join(stale, "kovan-spawn")); target != ours {
		t.Errorf("after the other copy went: target %q, want %q", target, ours)
	}

	// A target kovan can't look at is not gone.
	locked := t.TempDir()
	mine := filepath.Join(locked, "kovan-spawn")
	writeFile(t, filepath.Join(mine, "SKILL.md"), "mine")
	shut := filepath.Join(t.TempDir(), "skills")
	if err := os.MkdirAll(shut, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(mine, filepath.Join(shut, "kovan-spawn")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0o755)
	if _, err := linkBuiltinSkills(home, shut); err != nil {
		t.Fatal(err)
	}
	if target, _ := os.Readlink(filepath.Join(shut, "kovan-spawn")); target != mine {
		t.Errorf("link to an unreadable target: target %q, want it kept at %q", target, mine)
	}
}

// skillReadable reports whether dir/kovan-spawn/SKILL.md opens.
func skillReadable(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "kovan-spawn", "SKILL.md"))
	return err == nil
}

func TestSetupLinksBuiltinSkills(t *testing.T) {
	claudeDefault(t)
	fakeClaudeAuth(t)
	t.Setenv("CODEX_HOME", "")
	kh := t.TempDir()
	t.Setenv("KOVAN_HOME", kh)
	if err := setupCmd.RunE(setupCmd, nil); err != nil {
		t.Fatal(err)
	}
	home := os.Getenv("HOME")
	for _, dir := range []string{filepath.Join(home, ".claude", "skills"), filepath.Join(home, ".agents", "skills")} {
		if !skillReadable(dir) {
			t.Errorf("setup left kovan-spawn out of %s", dir)
		}
	}
}

func TestMethodLinkLinksBuiltinSkills(t *testing.T) {
	t.Setenv("KOVAN_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	methodLinkClaudeMd = filepath.Join(t.TempDir(), "claude", "CLAUDE.md")
	t.Cleanup(func() { methodLinkClaudeMd = "" })
	if err := methodLinkCmd.RunE(methodLinkCmd, nil); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{filepath.Join(filepath.Dir(methodLinkClaudeMd), "skills"), filepath.Join(os.Getenv("HOME"), ".agents", "skills")} {
		if !skillReadable(dir) {
			t.Errorf("method link left kovan-spawn out of %s", dir)
		}
	}
}

func TestLaunchRefreshesBuiltinSkills(t *testing.T) {
	kh := t.TempDir()
	t.Setenv("KOVAN_HOME", kh)
	t.Setenv("HOME", t.TempDir())
	m := &session.Manifest{Tmux: "kovan-r-1", Worktree: "/wt", Agent: "claude", Title: "g", SessionID: "sid"}
	if _, err := runnerSession(m, launchFresh, "go"); err != nil {
		t.Fatal(err)
	}
	if !skillReadable(skills.Dir(kh)) {
		t.Error("a launch did not write the built-in skill's copy")
	}
}

// TestInspectorBuiltinLayer: the inspector lists the built-in skills without
// writing them, drops one the user overrides, and refuses to edit the copy
// kovan rewrites.
func TestInspectorBuiltinLayer(t *testing.T) {
	home := t.TempDir()
	t.Setenv("KOVAN_HOME", home)
	builtinLayer := func() *method.Layer {
		for _, l := range effectiveMethod(home, methodCtx{repo: "r", mode: "code"}) {
			if l.Name == "built-in" {
				return &l
			}
		}
		return nil
	}
	copyPath := filepath.Join(skills.Dir(home), "kovan-spawn", "SKILL.md")
	l := builtinLayer()
	if l == nil || len(l.Skills) != 1 || l.Skills[0].Path != copyPath {
		t.Fatalf("built-in layer = %+v, want kovan-spawn at %s", l, copyPath)
	}
	if _, err := os.Stat(skills.Dir(home)); err == nil {
		t.Error("listing the layer wrote the copy")
	}

	base := model{mode: modeMethod, methodLayers: []method.Layer{*l}, methodVP: viewport.New(80, 6)}
	for _, k := range []rune{'e', 'E'} {
		nm, cmd := base.handleKey(runeKey(k))
		if cmd != nil || !strings.Contains(nm.(model).status, "global/skills") {
			t.Errorf("%c on the built-in copy: cmd %v, status %q; want a pointer to the override", k, cmd, nm.(model).status)
		}
	}

	mkKovanSkill(t, home, filepath.Join("method", "global"), "kovan-spawn")
	if l := builtinLayer(); l != nil {
		t.Errorf("an overridden built-in is still listed: %+v", l)
	}
}

func TestDoctorFlagsUnlinkedBuiltinSkill(t *testing.T) {
	doctorHome(t)
	g := &config.Global{Agent: "claude"}
	if got := agentFindings(g); len(got) != 0 {
		t.Fatalf("a ready machine has findings: %v", got)
	}
	if err := os.Remove(filepath.Join(os.Getenv("HOME"), ".claude", "skills", "kovan-spawn")); err != nil {
		t.Fatal(err)
	}
	got := agentFindings(g)
	if len(got) != 1 || !strings.Contains(got[0].Note, "kovan setup") || !strings.Contains(got[0].Path, "kovan-spawn") {
		t.Errorf("unlinked skill = %v, want one finding pointing at kovan setup", got)
	}
}

func TestSpawnGateInDoctorAndInspector(t *testing.T) {
	g := &config.Global{Runner: "tmux", Gates: config.Gates{Push: "ask", ReadOnly: "ask", WritePaths: "ask", Spawn: "maybe",
		DefaultBranch: config.DefaultBranch{Action: "ask"}}}
	found := false
	for _, f := range globalValueFindings(g, t.TempDir()) {
		found = found || strings.Contains(f.Path, "gates.spawn")
	}
	if !found {
		t.Error("doctor misses a bad gates.spawn")
	}
	if s := strings.Join(gateSummary(t.TempDir(), methodCtx{mode: "code"}, config.Gates{Spawn: "ask"}), "\n"); !strings.Contains(s, "spawn:") {
		t.Errorf("inspector gates lack spawn:\n%s", s)
	}
}

// TestGuestTakesHostRepoRoot: a tab joining an agent's workspace takes that
// agent's repo_root, whichever checkout the start runs from. remove reads an
// in-place workspace from worktree == repo_root; a guest that got the main
// checkout's root instead would, as the last tab, delete the host's checkout.
func TestGuestTakesHostRepoRoot(t *testing.T) {
	t.Setenv("KOVAN_HOME", t.TempDir())
	main, linked := spawnRepo(t)
	host := &session.Manifest{ID: "h1", Repo: "myrepo", RepoRoot: linked, Worktree: linked, Branch: "feat/p1",
		InPlace: true, Tmux: sessionName("myrepo", "h1"), TaskMode: "code"}
	if err := host.Write(); err != nil {
		t.Fatal(err)
	}
	for _, from := range []string{linked, main} {
		spec, err := scaffoldAgent(from, "g1", "guest", startOpts{In: "h1"})
		if err != nil {
			t.Fatal(err)
		}
		spec.rollback()
		if spec.manifest.RepoRoot != linked || spec.manifest.Worktree != linked {
			t.Errorf("from %s: guest root %q, worktree %q; want the host's %q", from, spec.manifest.RepoRoot, spec.manifest.Worktree, linked)
		}
	}
}

// TestScaffoldInBareLayout: with a bare repo and linked worktrees, the
// worktree the start runs in names the repo; the bare dir is no checkout.
func TestScaffoldInBareLayout(t *testing.T) {
	t.Setenv("KOVAN_HOME", t.TempDir())
	main, _ := spawnRepo(t)
	dir := filepath.Dir(main)
	bare := filepath.Join(dir, "proj.git")
	wt := filepath.Join(dir, "proj")
	for _, args := range [][]string{
		{"clone", "-q", "--bare", main, bare},
		{"-C", bare, "worktree", "add", "-q", wt, "main"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	spec, err := scaffoldAgent(wt, "c1", "child", startOpts{})
	if err != nil {
		t.Fatal(err)
	}
	defer spec.rollback()
	if spec.manifest.Repo != "proj" || spec.manifest.RepoRoot != wt {
		t.Errorf("bare layout: repo %q at %q, want proj at %q", spec.manifest.Repo, spec.manifest.RepoRoot, wt)
	}
}

// TestBriefKeepsExistingBrief: task docs outlive their agent, so --brief for
// an id whose brief was written before refuses to replace it, before any
// worktree is made. An untouched template is no brief and is replaced.
func TestBriefKeepsExistingBrief(t *testing.T) {
	home := t.TempDir()
	t.Setenv("KOVAN_HOME", home)
	main, _ := spawnRepo(t)
	brief := briefInput{text: "the handoff", fromFile: true}

	old := filepath.Join(home, "projects", "myrepo", "works", "x1", "context.md")
	writeFile(t, old, "# x1\n\n## Decisions\n\nkeep me\n")
	if _, err := scaffoldAgent(main, "x1", "again", startOpts{Brief: brief}); err == nil {
		t.Error("--brief replaced an existing brief")
	}
	if got, _ := os.ReadFile(old); !strings.Contains(string(got), "keep me") {
		t.Errorf("existing brief changed:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(main), "myrepo-x1")); err == nil {
		t.Error("a refused start left a worktree behind")
	}

	// An untouched template takes the brief, whatever title it was made with.
	first, err := scaffoldAgent(main, "y1", "first try", startOpts{})
	if err != nil {
		t.Fatal(err)
	}
	first.rollback()
	again, err := scaffoldAgent(main, "y1", "the real title", startOpts{Brief: brief})
	if err != nil {
		t.Fatalf("an untouched template should take the brief: %v", err)
	}
	if got, _ := os.ReadFile(again.briefPath); !strings.Contains(string(got), "the handoff") {
		t.Errorf("brief not written:\n%s", got)
	}

	// The same start run again after a failed launch finds its own brief.
	again.rollback()
	retry, err := scaffoldAgent(main, "y1", "the real title", startOpts{Brief: brief})
	if err != nil {
		t.Fatalf("a retry of the same start was refused: %v", err)
	}
	retry.rollback()
	edited := briefInput{text: "another handoff", fromFile: true}
	if _, err := scaffoldAgent(main, "y1", "the real title", startOpts{Brief: edited}); err == nil {
		t.Error("a different brief replaced the one written")
	}

	// The template with notes added is a brief: at the end, or on a line
	// of its own under the heading.
	tmpl, err := scaffoldAgent(main, "z1", "t", startOpts{})
	if err != nil {
		t.Fatal(err)
	}
	tmpl.rollback()
	scaffolded, err := os.ReadFile(tmpl.briefPath)
	if err != nil {
		t.Fatal(err)
	}
	heading, rest, _ := strings.Cut(string(scaffolded), "\n")
	for name, doc := range map[string]string{
		"appended": string(scaffolded) + "\nmy notes\n",
		"inserted": heading + "\nmy notes\n" + rest,
	} {
		if err := os.WriteFile(tmpl.briefPath, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := scaffoldAgent(main, "z1", "t", startOpts{Brief: brief}); err == nil {
			t.Errorf("notes %s to the template were replaced", name)
		}
		if got, _ := os.ReadFile(tmpl.briefPath); string(got) != doc {
			t.Errorf("notes %s: context.md changed:\n%s", name, got)
		}
	}
}

// TestResolveIDIsOnePathElement: an id names the task-doc dir, so it can't
// climb out of the kovan store.
func TestResolveIDIsOnePathElement(t *testing.T) {
	for _, id := range []string{"../../x", "a/b", `a\b`, "..", "."} {
		if _, err := resolveID(id, ""); err == nil {
			t.Errorf("id %q accepted", id)
		}
	}
	if got, err := resolveID("SC-1", ""); err != nil || got != "SC-1" {
		t.Errorf("SC-1: %q, %v", got, err)
	}
}

// boardIDs is the active board's ID column, top to bottom.
func boardIDs(ms []*session.Manifest) string {
	var ids []string
	for _, r := range filterRows(assembleBoard(ms, func(string) bool { return true }), "", false) {
		ids = append(ids, idCell(r))
	}
	return strings.Join(ids, ",")
}

// TestBoardFamilyRules pins the family rules the main fixture doesn't: a pin
// on a child lifts its family, a family ranks by its newest member, a
// reused tmux name adopts no older agent (a parent is older than its child),
// and ↳ marks a workspace placed under a family, not a tab whose own parent
// is elsewhere.
func TestBoardFamilyRules(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 12, 7, 10, m, 0, 0, time.UTC) }

	pinned := []*session.Manifest{
		{ID: "U", Tmux: "u", Worktree: "/w/u", CreatedAt: at(5)},
		{ID: "R", Tmux: "r", Worktree: "/w/r", CreatedAt: at(0)},
		{ID: "C", Tmux: "c", Worktree: "/w/c", Parent: "r", Pinned: true, CreatedAt: at(1)},
	}
	if got := boardIDs(pinned); got != "R,* ↳ C,U" {
		t.Errorf("pinned child: %s, want its family lifted", got)
	}

	young := []*session.Manifest{
		{ID: "U", Tmux: "u", Worktree: "/w/u", CreatedAt: at(5)},
		{ID: "R", Tmux: "r", Worktree: "/w/r", CreatedAt: at(0)},
		{ID: "C", Tmux: "c", Worktree: "/w/c", Parent: "r", CreatedAt: at(9)},
	}
	if got := boardIDs(young); got != "R,↳ C,U" {
		t.Errorf("young child of an old root: %s, want the family ranked by the child", got)
	}

	// r was removed and its tmux name reused by an agent C started later.
	reused := []*session.Manifest{
		{ID: "C", Tmux: "c", Worktree: "/w/c", Parent: "r", CreatedAt: at(1)},
		{ID: "N", Tmux: "r", Worktree: "/w/n", Parent: "c", CreatedAt: at(2)},
	}
	if got := boardIDs(reused); got != "C,↳ N" {
		t.Errorf("reused tmux name: %s, want C,↳ N", got)
	}

	// T1 and T2 are tabs in P1's workspace; T2 was started by P2.
	tabs := []*session.Manifest{
		{ID: "P1", Tmux: "p1", Worktree: "/w/p1", CreatedAt: at(0)},
		{ID: "P2", Tmux: "p2", Worktree: "/w/p2", CreatedAt: at(1)},
		{ID: "T1", Tmux: "t1", Worktree: "/w/p1", Parent: "p1", CreatedAt: at(2)},
		{ID: "T2", Tmux: "t2", Worktree: "/w/p1", Parent: "p2", CreatedAt: at(3)},
	}
	if got := boardIDs(tabs); got != "P1,T1,T2,P2" {
		t.Errorf("tabs: %s, want the tabs under their workspace, unmarked", got)
	}

	tie := []*session.Manifest{
		{ID: "X1", Tmux: "x1", Worktree: "/w/x1", CreatedAt: at(0)},
		{ID: "Y1", Tmux: "y1", Worktree: "/w/y1", CreatedAt: at(1)},
		{ID: "X2", Tmux: "x2", Worktree: "/w/x2", Parent: "x1", CreatedAt: at(3)},
		{ID: "Y2", Tmux: "y2", Worktree: "/w/y2", Parent: "y1", CreatedAt: at(3)},
	}
	first := boardIDs(tie)
	for i := 0; i < 10; i++ {
		tie[0], tie[1], tie[2], tie[3] = tie[3], tie[0], tie[1], tie[2]
		if got := boardIDs(tie); got != first {
			t.Fatalf("equal newest times: %s, then %s; want one order", first, got)
		}
	}
	if !strings.HasPrefix(first, "X1,↳ X2") && !strings.HasPrefix(first, "Y1,↳ Y2") {
		t.Errorf("equal newest times split a family: %s", first)
	}
}

// TestFormFromLinkedWorktree: the cockpit opened inside a linked worktree (an
// agent's) offers the repo under its own name, once, with its checkout as
// "this checkout" and the repo's workspaces to join.
func TestFormFromLinkedWorktree(t *testing.T) {
	t.Setenv("KOVAN_HOME", t.TempDir())
	main, linked := spawnRepo(t)
	m := &session.Manifest{ID: "P1", Repo: "myrepo", RepoRoot: main, Worktree: linked, Branch: "feat/p1", Tmux: "kovan-myrepo-P1", CreatedAt: time.Now()}
	if err := m.Write(); err != nil {
		t.Fatal(err)
	}
	t.Chdir(linked)

	got := knownProjects()
	if len(got) != 1 || got[0].name != "myrepo" || got[0].root != linked {
		t.Fatalf("projects = %+v, want one myrepo entry rooted at %s", got, linked)
	}
	f := newForm()
	if f.repo != "myrepo" {
		t.Errorf("form repo = %q, want myrepo", f.repo)
	}
	if len(f.workspaces.opts) != 1 || f.workspaces.opts[0].id != "P1" {
		t.Errorf("workspaces = %+v, want P1's", f.workspaces.opts)
	}
}
