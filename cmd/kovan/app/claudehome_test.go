package app

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/boratanrikulu/kovan/internal/agent"
	"github.com/boratanrikulu/kovan/internal/config"
	"github.com/boratanrikulu/kovan/internal/session"
)

// TestClaudeAccountHomeLaunch: a Claude account with a home launches with
// CLAUDE_CONFIG_DIR on it, so Claude Code reads that dir's login and org
// instead of ~/.claude's.
func TestClaudeAccountHomeLaunch(t *testing.T) {
	g := &config.Global{Accounts: map[string]config.Account{"company": {Home: "/x/claude-company"}}}
	got := authPrefix(g, mustDriver(agent.Claude), "company")
	if want := unsetCreds + "CLAUDE_CONFIG_DIR='/x/claude-company' "; got != want {
		t.Errorf("prefix = %q, want %q", got, want)
	}
}

// TestClaudeConvoUnderAccountHome: a Claude transcript is found under the
// config dir of the agent's account.
func TestClaudeConvoUnderAccountHome(t *testing.T) {
	kh := t.TempDir()
	t.Setenv("KOVAN_HOME", kh)
	t.Setenv("HOME", t.TempDir())
	acct := t.TempDir()
	writeFile(t, filepath.Join(kh, "config.yaml"), "accounts:\n  company: {home: "+acct+"}\n")
	writeFile(t, filepath.Join(acct, "projects", "-repo-x", "c-1.jsonl"),
		`{"type":"user","message":{"content":"hello company"}}`+"\n")
	transcriptPaths.Delete("c-1")
	m := &session.Manifest{Agent: agent.Claude, Account: "company", SessionID: "c-1"}
	if c := manifestConvo(m); !c.exists() || c.digest() != "you: hello company" {
		t.Errorf("exists = %v, digest = %q", c.exists(), c.digest())
	}
}

// TestHookTargetsClaudeHome: kovan setup installs the hooks in every Claude
// account's home too, after ~/.claude.
func TestHookTargetsClaudeHome(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", "")
	t.Setenv("PATH", "/nonexistent")
	chome := t.TempDir()
	g := &config.Global{Accounts: map[string]config.Account{
		"company":  {Home: chome},
		"personal": {},
	}}
	var got []string
	for _, h := range hookTargets(g) {
		got = append(got, h.path)
	}
	want := []string{filepath.Join(os.Getenv("HOME"), ".claude", "settings.json"), filepath.Join(chome, "settings.json")}
	if !slices.Equal(got, want) {
		t.Errorf("targets = %v, want %v", got, want)
	}
}

// TestComposeMethodAccountHome: the global layer is left out only when the
// CLAUDE.md of the agent's own config dir loads it. A company home without
// one gets it composed, though ~/.claude/CLAUDE.md links it.
func TestComposeMethodAccountHome(t *testing.T) {
	home, files := methodHome(t)
	writeFile(t, filepath.Join(os.Getenv("HOME"), ".claude", "CLAUDE.md"), "@"+files["global"]+"\n")
	acct := t.TempDir()
	writeFile(t, filepath.Join(home, "config.yaml"), "accounts:\n  company: {home: "+acct+"}\n")
	m := &session.Manifest{ID: "t", Title: "x", Repo: "kovan", Account: "company"}
	text, err := composeMethod(home, m, mustDriver(agent.Claude))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "GLOBAL RULE") {
		t.Errorf("a home without CLAUDE.md lost the global layer:\n%s", text)
	}
	writeFile(t, filepath.Join(acct, "CLAUDE.md"), "@"+files["global"]+"\n")
	text, _ = composeMethod(home, m, mustDriver(agent.Claude))
	if strings.Contains(text, "GLOBAL RULE") {
		t.Errorf("the home's CLAUDE.md loads the global layer, yet it is composed again:\n%s", text)
	}
}

// TestInstallHooksThroughLink: a linked settings.json stays a link; the hooks
// and the backup land next to the file it points at.
func TestInstallHooksThroughLink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "default", "settings.json")
	writeFile(t, real, `{"model":"opus"}`)
	link := filepath.Join(dir, "company", "settings.json")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	d := mustDriver(agent.Claude)
	if _, err := installHooks(link, d); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("settings.json is no longer a link (%v)", err)
	}
	if !hooksInstalled(real, d) {
		t.Error("the linked file has no hooks")
	}
	if fileExists(link + ".bak") {
		t.Error("the backup landed in the account home instead of next to the real file")
	}
}

// claudeDefault is a ~/.claude with some of the shared entries, under a
// throwaway HOME.
func claudeDefault(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	src := filepath.Join(os.Getenv("HOME"), ".claude")
	writeFile(t, filepath.Join(src, "CLAUDE.md"), "@x\n")
	writeFile(t, filepath.Join(src, "settings.json"), "{}")
	writeFile(t, filepath.Join(src, "projects", "-r", "s.jsonl"), "")
	return src
}

func isLink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSymlink != 0
}

// TestLinkClaudeHome: an account's config dir gets a link to each shared entry
// ~/.claude has, made once and never over an entry already there.
func TestLinkClaudeHome(t *testing.T) {
	src := claudeDefault(t)
	dst := filepath.Join(t.TempDir(), "company")
	got, kept, err := linkClaudeHome(src, dst)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"CLAUDE.md", "projects", "settings.json"}; !slices.Equal(got, want) || len(kept) != 0 {
		t.Errorf("linked %v kept %v, want %v and nothing kept", got, kept, want)
	}
	if info, err := os.Stat(dst); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("home = %v, %v; want a 0700 dir", info, err)
	}
	if target, _ := os.Readlink(filepath.Join(dst, "projects")); target != filepath.Join(src, "projects") {
		t.Errorf("projects links to %q", target)
	}
	if again, kept, _ := linkClaudeHome(src, dst); len(again) != 0 || len(kept) != 0 {
		t.Errorf("second run linked %v kept %v, want nothing", again, kept)
	}

	own := filepath.Join(t.TempDir(), "own")
	writeFile(t, filepath.Join(own, "CLAUDE.md"), "MINE\n")
	got, kept, _ = linkClaudeHome(src, own)
	if !slices.Equal(got, []string{"projects", "settings.json"}) || !slices.Equal(kept, []string{"CLAUDE.md"}) {
		t.Errorf("with its own CLAUDE.md, linked %v kept %v", got, kept)
	}
	if data, _ := os.ReadFile(filepath.Join(own, "CLAUDE.md")); string(data) != "MINE\n" {
		t.Errorf("an existing CLAUDE.md was replaced: %q", data)
	}

	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.MkdirAll(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "other.md"), filepath.Join(elsewhere, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	if _, kept, _ = linkClaudeHome(src, elsewhere); !slices.Equal(kept, []string{"CLAUDE.md"}) {
		t.Errorf("a link pointing elsewhere: kept %v", kept)
	}
}

// TestLinkClaudeHomeFreshMachine: a ~/.claude that never ran a session has no
// projects dir yet. The home links one anyway, or the account's first session
// makes its own and splits transcripts and memory from ~/.claude's.
func TestLinkClaudeHomeFreshMachine(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	src := filepath.Join(os.Getenv("HOME"), ".claude")
	dst := filepath.Join(t.TempDir(), "company")
	if _, _, err := linkClaudeHome(src, dst); err != nil {
		t.Fatal(err)
	}
	if !isLink(filepath.Join(dst, "projects")) {
		t.Error("projects is not linked on a fresh machine")
	}
}

// TestLinkClaudeHomeTightens: a home made by hand with a loose umask holds a
// login, so it is closed to other users.
func TestLinkClaudeHomeTightens(t *testing.T) {
	src := claudeDefault(t)
	dst := filepath.Join(t.TempDir(), "company")
	if err := os.Mkdir(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dst, 0o750); err != nil {
		t.Fatal(err)
	}
	if _, _, err := linkClaudeHome(src, dst); err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(dst); info.Mode().Perm() != 0o700 {
		t.Errorf("home mode = %v, want 0700", info.Mode().Perm())
	}
}

// TestClaudeHomeValue: a home is compared and exported as one cleaned string.
// Claude Code keys the login on the raw value, so a trailing slash or an
// explicit ~/.claude would put the agent on another login than the one setup
// and doctor check.
func TestClaudeHomeValue(t *testing.T) {
	kh := t.TempDir()
	t.Setenv("KOVAN_HOME", kh)
	t.Setenv("HOME", t.TempDir())
	writeFile(t, filepath.Join(kh, "config.yaml"), "accounts:\n  company: {home: /x/claude-co/}\n  same: {home: ~/.claude}\n")
	g, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	d := mustDriver(agent.Claude)
	if got := authPrefix(g, d, "company"); got != unsetCreds+"CLAUDE_CONFIG_DIR='/x/claude-co' " {
		t.Errorf("trailing slash: prefix = %q", got)
	}
	if !slices.Equal(claudeHomes(g), []string{"/x/claude-co"}) {
		t.Errorf("claudeHomes = %v", claudeHomes(g))
	}
	if got := authPrefix(g, d, "same"); strings.Contains(got, "CLAUDE_CONFIG_DIR=") {
		t.Errorf("home ~/.claude: prefix = %q, want no CLAUDE_CONFIG_DIR, so Claude Code keeps its default login", got)
	}
}

// TestClaudeHomeChecked: a relative home would put a login in every worktree,
// and $HOME would overwrite the default login's ~/.claude.json.
func TestClaudeHomeChecked(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	g := &config.Global{Accounts: map[string]config.Account{
		"rel":  {Home: "claude-co"},
		"home": {Home: os.Getenv("HOME")},
	}}
	for _, name := range []string{"rel", "home"} {
		if err := checkAccount(g, agent.Claude, name); err == nil || !strings.Contains(err.Error(), "home") {
			t.Errorf("%s: err = %v, want one about the home", name, err)
		}
	}
}

// TestLaunchReadiesClaudeHome: an agent or a summary launched on a home before
// kovan setup ran links it first. Otherwise its first session makes projects/
// as a dir of its own, setup leaves that alone, and the account's agents stop
// resuming.
func TestLaunchReadiesClaudeHome(t *testing.T) {
	home, _ := methodHome(t)
	writeFile(t, filepath.Join(os.Getenv("HOME"), ".claude", "settings.json"), "{}")
	chome := filepath.Join(t.TempDir(), "company")
	writeFile(t, filepath.Join(home, "config.yaml"), "accounts:\n  company: {home: "+chome+"}\n")
	m := &session.Manifest{ID: "t", Title: "x", Repo: "kovan", Tmux: "kovan-kovan-t", Worktree: t.TempDir(), Agent: agent.Claude, Account: "company"}
	if _, err := runnerSession(m, launchFresh, "go"); err != nil {
		t.Fatal(err)
	}
	if !isLink(filepath.Join(chome, "projects")) || !isLink(filepath.Join(chome, "settings.json")) {
		t.Error("an agent launch left the home unlinked")
	}

	other := filepath.Join(t.TempDir(), "company")
	writeFile(t, filepath.Join(home, "config.yaml"), "accounts:\n  company: {home: "+other+"}\n")
	bin := filepath.Join(t.TempDir(), "claude")
	writeFile(t, bin, "#!/bin/sh\nmkdir -p \"$CLAUDE_CONFIG_DIR/projects/-x\"\necho summary\n")
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	g, _ := config.LoadGlobal()
	g.Agents = map[string]config.Agent{agent.Claude: {Command: bin}}
	if _, err := runOneShot(g, agent.Claude, "company", "", t.TempDir(), "sum", ""); err != nil {
		t.Fatal(err)
	}
	if !isLink(filepath.Join(other, "projects")) {
		t.Error("a summary launch made projects/ a dir of its own")
	}
}

// TestInitWithClaudeHome: onboarding under an account with a home links the
// home first and grants ~/.claude, whose CLAUDE.md the prompt reads.
func TestInitWithClaudeHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("KOVAN_HOME", home)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", "")
	fakeClaudeAuth(t)
	initRepo(t)
	fake := filepath.Join(t.TempDir(), "claude")
	record := filepath.Join(t.TempDir(), "record")
	writeFile(t, fake, "#!/bin/sh\nfor a in \"$@\"; do echo \"$a\" >> "+record+"; done\n")
	if err := os.Chmod(fake, 0o755); err != nil {
		t.Fatal(err)
	}
	chome := filepath.Join(t.TempDir(), "company")
	writeFile(t, filepath.Join(home, "config.yaml"), "agent: "+fake+"\naccounts:\n  company: {home: "+chome+"}\n")
	if err := runInit("", "company"); err != nil {
		t.Fatal(err)
	}
	if !isLink(filepath.Join(chome, "settings.json")) {
		t.Error("init gave the home a settings.json of its own")
	}
	out, _ := os.ReadFile(record)
	if !strings.Contains(string(out), "\n"+filepath.Join(os.Getenv("HOME"), ".claude")+"\n") || strings.Contains(string(out), "\n"+chome+"\n") {
		t.Errorf("init should grant ~/.claude and not the home:\n%s", out)
	}
}

// setupHome runs kovan setup with one Claude account on a home of its own.
func setupHome(t *testing.T, flags ...string) (chome string) {
	t.Helper()
	fakeClaudeAuth(t)
	t.Setenv("CODEX_HOME", "")
	kh := t.TempDir()
	t.Setenv("KOVAN_HOME", kh)
	chome = filepath.Join(t.TempDir(), "company")
	writeFile(t, filepath.Join(kh, "config.yaml"), "accounts:\n  company: {home: "+chome+"}\n")
	setupSettings = ""
	if len(flags) > 0 {
		setupSettings = flags[0]
		t.Cleanup(func() { setupSettings = "" })
	}
	if err := setupCmd.RunE(setupCmd, nil); err != nil {
		t.Fatal(err)
	}
	return chome
}

// TestSetupClaudeHome: kovan setup links a Claude account's home before it
// installs the hooks, so the home's settings.json stays the link to
// ~/.claude's, which carries the hooks.
func TestSetupClaudeHome(t *testing.T) {
	src := claudeDefault(t)
	chome := setupHome(t)
	if !isLink(filepath.Join(chome, "settings.json")) {
		t.Error("the home's settings.json is not a link")
	}
	if !hooksInstalled(filepath.Join(src, "settings.json"), mustDriver(agent.Claude)) {
		t.Error("~/.claude/settings.json has no hooks")
	}
}

// TestSetupClaudeHomeFreshMachine: with no ~/.claude/settings.json yet, setup
// writes ~/.claude's hooks first, so the home links that file instead of
// getting one of its own.
func TestSetupClaudeHomeFreshMachine(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	chome := setupHome(t)
	if !isLink(filepath.Join(chome, "settings.json")) {
		t.Error("on a fresh machine the home got a settings.json of its own")
	}
}

// TestSetupSettingsFlag: --settings stands in for ~/.claude/settings.json, so
// the account homes, which link that file, are left alone.
func TestSetupSettingsFlag(t *testing.T) {
	src := claudeDefault(t)
	alt := filepath.Join(t.TempDir(), "settings.json")
	chome := setupHome(t, alt)
	if !hooksInstalled(alt, mustDriver(agent.Claude)) {
		t.Error("the --settings file has no hooks")
	}
	if hooksPresent(filepath.Join(src, "settings.json"), mustDriver(agent.Claude)) {
		t.Error("--settings still wrote ~/.claude/settings.json")
	}
	if fileExists(chome) {
		t.Error("--settings still made the account home")
	}
}

// TestInstallHooksDanglingLink: a linked settings.json whose target is gone
// gets the target written, and stays a link.
func TestInstallHooksDanglingLink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "default", "settings.json")
	link := filepath.Join(dir, "company", "settings.json")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	d := mustDriver(agent.Claude)
	if _, err := installHooks(link, d); err != nil {
		t.Fatal(err)
	}
	if !isLink(link) || !hooksInstalled(real, d) {
		t.Errorf("link = %v, target hooked = %v", isLink(link), hooksInstalled(real, d))
	}
}

// TestBackupKeepsMode: the .bak of a private settings file is as private.
func TestBackupKeepsMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	writeFile(t, path, `{"model":"opus"}`)
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := installHooks(path, mustDriver(agent.Claude)); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path + ".bak"); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf(".bak = %v, %v; want 0600", info, err)
	}
}

// fakeClaudeAuth puts a claude on PATH whose `auth status` answers like the
// real one: it makes the CLAUDE_CONFIG_DIR it is given, the login is keyed on
// the raw value, set (even to ~/.claude) or not, a credential in the env or a
// helper in the cwd's settings wins over it, and a logged-out dir exits 1. A home is logged in by an
// "org" file in it; ~/.claude's default login by ~/.default-org. The calling
// shell carries a token and another agent's CLAUDE_CONFIG_DIR, logged in to
// "stray-org", which a check must not pick up.
func fakeClaudeAuth(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	script := `#!/bin/sh
[ "${CLAUDE_CONFIG_DIR+set}" = set ] && mkdir -p "$CLAUDE_CONFIG_DIR"
if [ -n "$CLAUDE_CODE_OAUTH_TOKEN" ]; then echo '{"loggedIn":true,"authMethod":"oauth_token"}'; exit 0; fi
if [ -n "$ANTHROPIC_API_KEY" ]; then echo '{"loggedIn":true,"authMethod":"api_key"}'; exit 0; fi
if [ -f "$PWD/.apikeyhelper" ]; then echo '{"loggedIn":true,"authMethod":"api_key_helper"}'; exit 0; fi
if [ "${CLAUDE_CONFIG_DIR+set}" = set ]; then org="$CLAUDE_CONFIG_DIR/org"; else org="$HOME/.default-org"; fi
[ -f "$CLAUDE_CONFIG_DIR/garbage" ] && { echo 'unknown option --json' >&2; exit 1; }
exp="${org%/*}/expires"; [ "${CLAUDE_CONFIG_DIR+set}" = set ] || exp="$HOME/.default-expires"
end=null; [ -f "$exp" ] && end="$(cat "$exp")"
if [ -f "$org" ]; then printf '{"loggedIn":true,"orgId":"%s","loginExpiresAt":%s}\n' "$(cat "$org")" "$end"; else echo '{"loggedIn":false}'; exit 1; fi
`
	writeFile(t, filepath.Join(bin, "claude"), script)
	if err := os.Chmod(filepath.Join(bin, "claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "from-the-calling-shell")
	t.Setenv("ANTHROPIC_API_KEY", "from-the-calling-shell")
	stray := t.TempDir()
	writeFile(t, filepath.Join(stray, "org"), "stray-org")
	t.Setenv("CLAUDE_CONFIG_DIR", stray)
}

func findingNotes(fs []config.Finding) string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Path+": "+f.Note)
	}
	return strings.Join(out, "\n")
}

// TestClaudeHomeFindings: doctor flags every way a Claude account reports the
// wrong org or drifts from ~/.claude.
func TestClaudeHomeFindings(t *testing.T) {
	src := claudeDefault(t)
	fakeClaudeAuth(t)
	home := os.Getenv("HOME")
	check := func(name string, g *config.Global, want ...string) {
		t.Helper()
		got := findingNotes(claudeHomeFindings(g))
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: no %q in\n%s", name, w, got)
			}
		}
		if len(want) == 0 && got != "" {
			t.Errorf("%s: want no findings, got\n%s", name, got)
		}
	}
	accounts := func(a map[string]config.Account) *config.Global { return &config.Global{Accounts: a} }

	check("two accounts on ~/.claude", accounts(map[string]config.Account{"company": {Home: sysHome()}, "personal": {Home: sysHome()}}),
		"accounts.company, accounts.personal", "share")
	check("no claude account", accounts(map[string]config.Account{"oa": {Agent: agent.Codex, Home: "/x/codex"}}))

	missing := filepath.Join(t.TempDir(), "gone")
	check("a home not made yet", accounts(map[string]config.Account{"company": {Home: missing}}))
	if fileExists(missing) {
		t.Error("doctor made the home it checked")
	}

	chome := filepath.Join(t.TempDir(), "company")
	if _, _, err := linkClaudeHome(src, chome); err != nil {
		t.Fatal(err)
	}
	split := accounts(map[string]config.Account{"company": {Home: chome}, "personal": {Home: sysHome()}})
	writeFile(t, filepath.Join(home, ".default-org"), "personal-org")
	kh, _ := config.Dir()
	check("a home with no login", split, "accounts.company.home", "cd '"+kh+"' && CLAUDE_CONFIG_DIR='"+chome+"' claude")

	writeFile(t, filepath.Join(chome, "org"), "personal-org")
	check("two homes on one org", split, "accounts.company, accounts.personal", "personal-org")

	writeFile(t, filepath.Join(chome, "org"), "company-org")
	check("a clean split", split)

	if err := os.Remove(filepath.Join(home, ".default-org")); err != nil {
		t.Fatal(err)
	}
	check("~/.claude logged out under an account", split, "accounts.personal", "no login")
	if f := claudeHomeFindings(split); len(f) != 1 || f[0].Path != "accounts.personal" {
		t.Errorf("label of an account on ~/.claude = %+v", f)
	}
	writeFile(t, filepath.Join(home, ".default-org"), "personal-org")

	writeFile(t, filepath.Join(chome, "garbage"), "")
	check("a login that can't be read", split, "accounts.company.home", "couldn't read")
	if err := os.Remove(filepath.Join(chome, "garbage")); err != nil {
		t.Fatal(err)
	}

	check("a refused home is not grouped under ~/.claude",
		accounts(map[string]config.Account{"bad": {Home: "rel"}, "company": {Home: chome}, "personal": {Home: sysHome()}}))
	writeFile(t, filepath.Join(chome, "org"), "")
	writeFile(t, filepath.Join(home, ".default-org"), "")
	check("two logins with no org id", split)
	writeFile(t, filepath.Join(chome, "org"), "company-org")
	writeFile(t, filepath.Join(home, ".default-org"), "personal-org")

	both := accounts(map[string]config.Account{"company": {Home: chome}, "ops": {Home: chome}, "personal": {Home: sysHome()}})
	check("two accounts on one home", both, "accounts.company, accounts.ops", "share")

	settings := filepath.Join(chome, "settings.json")
	if err := os.Remove(settings); err != nil {
		t.Fatal(err)
	}
	writeFile(t, settings, "{}")
	check("a replaced link", split, settings, "not a link")
	if err := os.Remove(settings); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "elsewhere.json"), settings); err != nil {
		t.Fatal(err)
	}
	check("a link to somewhere else", split, settings, "links to")
	if err := os.Remove(settings); err != nil {
		t.Fatal(err)
	}
	check("a missing link", split, settings, "missing")
	if err := os.Symlink(filepath.Join(src, "settings.json"), settings); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(chome, 0o750); err != nil {
		t.Fatal(err)
	}
	check("a home others can read", split, "chmod 700")
	if err := os.Chmod(chome, 0o700); err != nil {
		t.Fatal(err)
	}

	env := accounts(map[string]config.Account{"company": {Home: sysHome(), Env: map[string]string{"CLAUDE_CONFIG_DIR": chome}}})
	check("a config dir set through env", env, "accounts.company.env.CLAUDE_CONFIG_DIR", "home:")
}

// TestConvoBeforeHomeReady: an agent's conversation is found before anything
// linked its home, so a wake right after `home:` is set resumes it instead of
// starting fresh and dropping its id.
func TestConvoBeforeHomeReady(t *testing.T) {
	kh := t.TempDir()
	t.Setenv("KOVAN_HOME", kh)
	t.Setenv("HOME", t.TempDir())
	writeFile(t, filepath.Join(os.Getenv("HOME"), ".claude", "projects", "-r", "c-9.jsonl"),
		`{"type":"user","message":{"content":"hello"}}`+"\n")
	writeFile(t, filepath.Join(kh, "config.yaml"), "accounts:\n  company: {home: "+filepath.Join(t.TempDir(), "company")+"}\n")
	transcriptPaths.Delete("c-9")
	if !manifestConvo(&session.Manifest{Agent: agent.Claude, Account: "company", SessionID: "c-9"}).exists() {
		t.Error("the conversation in ~/.claude/projects is not found for an unlinked home")
	}
}

// TestRefusedHomeIgnored: a home checkClaudeHome refuses is not made, linked,
// tightened or exported by anything: setup, the summarizer, doctor.
func TestRefusedHomeIgnored(t *testing.T) {
	claudeDefault(t)
	fakeClaudeAuth(t)
	t.Setenv("CODEX_HOME", "")
	home := os.Getenv("HOME")
	if err := os.Chmod(home, 0o750); err != nil {
		t.Fatal(err)
	}
	kh := t.TempDir()
	t.Setenv("KOVAN_HOME", kh)
	cwd := t.TempDir()
	t.Chdir(cwd)
	writeFile(t, filepath.Join(kh, "config.yaml"), "accounts:\n  mine: {home: \"~\"}\n  rel: {home: rel-co}\n")
	if err := setupCmd.RunE(setupCmd, nil); err != nil {
		t.Fatal(err)
	}
	if isLink(filepath.Join(home, "projects")) || fileExists(filepath.Join(cwd, "rel-co")) {
		t.Error("setup made or linked a refused home")
	}
	if info, _ := os.Stat(home); info.Mode().Perm() != 0o750 {
		t.Errorf("setup changed $HOME's mode to %v", info.Mode().Perm())
	}
	g, _ := config.LoadGlobal()
	bin := filepath.Join(t.TempDir(), "claude")
	writeFile(t, bin, "#!/bin/sh\necho \"dir=${CLAUDE_CONFIG_DIR-unset}\"\n")
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	os.Unsetenv("CLAUDE_CONFIG_DIR")
	g.Agents = map[string]config.Agent{agent.Claude: {Command: bin}}
	if out, err := runOneShot(g, agent.Claude, "mine", "", t.TempDir(), "sum", ""); err == nil {
		t.Errorf("summary ran for an account on a refused home: %q", out)
	}
}

// TestSetupUnmakeableHome: a home that can't be made doesn't stop the hooks
// going into every other CLI's file.
func TestSetupUnmakeableHome(t *testing.T) {
	claudeDefault(t)
	fakeClaudeAuth(t)
	t.Setenv("CODEX_HOME", "")
	kh := t.TempDir()
	t.Setenv("KOVAN_HOME", kh)
	locked := filepath.Join(t.TempDir(), "file") // a file: no uid can make a dir under it
	writeFile(t, locked, "")
	codex := t.TempDir()
	writeFile(t, filepath.Join(kh, "config.yaml"), "accounts:\n  company: {home: "+filepath.Join(locked, "company")+"}\n  oa: {agent: codex, home: "+codex+"}\n")
	if err := setupCmd.RunE(setupCmd, nil); err != nil {
		t.Errorf("setup failed on an unmakeable home: %v", err)
	}
	if !hooksInstalled(filepath.Join(codex, "hooks.json"), mustDriver(agent.Codex)) {
		t.Error("the codex home got no hooks")
	}
}

// TestLaunchFailsOnUnreadyHome: a start or wake on a home kovan can't make
// and link fails, rather than launching on it unlinked.
func TestLaunchFailsOnUnreadyHome(t *testing.T) {
	home, _ := methodHome(t)
	file := filepath.Join(t.TempDir(), "file")
	writeFile(t, file, "")
	writeFile(t, filepath.Join(home, "config.yaml"), "accounts:\n  company: {home: "+filepath.Join(file, "company")+"}\n")
	m := &session.Manifest{ID: "t", Title: "x", Repo: "kovan", Tmux: "kovan-kovan-t", Worktree: t.TempDir(), Agent: agent.Claude, Account: "company"}
	if _, err := runnerSession(m, launchFresh, "go"); err == nil {
		t.Error("launched on a home it couldn't make private")
	}
}

// TestHomeOnlyDropsToken: an account that runs on its home's login launches
// with no token, even one kovan inherited, which would win over the login.
func TestHomeOnlyDropsToken(t *testing.T) {
	g := &config.Global{Accounts: map[string]config.Account{"company": {Home: "/x/claude-company"}}}
	got := authPrefix(g, mustDriver(agent.Claude), "company")
	if want := unsetCreds + "CLAUDE_CONFIG_DIR='/x/claude-company' "; got != want {
		t.Errorf("prefix = %q, want %q", got, want)
	}
	out, err := exec.Command("sh", "-c", got+`echo "token=${CLAUDE_CODE_OAUTH_TOKEN-unset}"`).Output()
	if err != nil || strings.TrimSpace(string(out)) != "token=unset" {
		t.Errorf("run = %q, %v", out, err)
	}
}

// TestHomeOverrideOwnCLI: a home only moves the CLI its account belongs to.
func TestHomeOverrideOwnCLI(t *testing.T) {
	g := &config.Global{Accounts: map[string]config.Account{"oa": {Agent: agent.Codex, Home: "/x/codex"}}}
	if got := homeOverride(g, mustDriver(agent.Claude), "oa"); got != "" {
		t.Errorf("claude on a codex account's home = %q", got)
	}
}

// TestBackupReplacesLinkedBak: a .bak that is a link is replaced, not written
// through, so the file it points at keeps its content and mode.
func TestBackupReplacesLinkedBak(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	writeFile(t, path, `{"model":"opus"}`)
	other := filepath.Join(dir, "other.json")
	writeFile(t, other, "OTHER")
	if err := os.Symlink(other, path+".bak"); err != nil {
		t.Fatal(err)
	}
	if _, err := installHooks(path, mustDriver(agent.Claude)); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(other); string(data) != "OTHER" || isLink(path+".bak") {
		t.Errorf("other = %q, .bak still a link = %v", data, isLink(path+".bak"))
	}
}

// TestClaudeHomeCheckedHard: beyond a relative path and $HOME itself, a home
// is refused when it is / or $HOME by another name, sits inside ~/.claude
// (linking would loop) or inside kovan's own home.
func TestClaudeHomeCheckedHard(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	kh := t.TempDir()
	t.Setenv("KOVAN_HOME", kh)
	alias := filepath.Join(t.TempDir(), "me")
	if err := os.Symlink(os.Getenv("HOME"), alias); err != nil {
		t.Fatal(err)
	}
	claudeAlias := filepath.Join(t.TempDir(), "cl")
	if err := os.MkdirAll(filepath.Join(os.Getenv("HOME"), ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(os.Getenv("HOME"), ".claude"), claudeAlias); err != nil {
		t.Fatal(err)
	}
	kovanAlias := filepath.Join(t.TempDir(), "kv")
	if err := os.Symlink(kh, kovanAlias); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(kh, "claude-co"), 0o700); err != nil {
		t.Fatal(err)
	}
	leafK := filepath.Join(t.TempDir(), "leafk")
	if err := os.Symlink(filepath.Join(kh, "claude-co"), leafK); err != nil {
		t.Fatal(err)
	}
	leafC := filepath.Join(t.TempDir(), "leafc")
	if err := os.Symlink(filepath.Join(os.Getenv("HOME"), ".claude", "gone"), leafC); err != nil {
		t.Fatal(err)
	}
	midK := filepath.Join(t.TempDir(), "midk")
	if err := os.Symlink(filepath.Join(kh, "claude-co"), midK); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"/", alias, filepath.Join(os.Getenv("HOME"), ".claude", "company"), filepath.Join(kh, "claude"),
		kh, claudeAlias, filepath.Join(claudeAlias, "co"), filepath.Join(kovanAlias, "claude"),
		leafK, leafC, filepath.Join(midK, "x")} {
		if err := checkClaudeHome(h); err == nil {
			t.Errorf("%s: accepted", h)
		}
	}
	for _, h := range []string{filepath.Join(os.Getenv("HOME"), ".claude-company"), filepath.Join(os.Getenv("HOME"), ".claude")} {
		if err := checkClaudeHome(h); err != nil {
			t.Errorf("%s: %v", h, err)
		}
	}
}

// TestDoctorChecksSystemLogin: with a home in use, ~/.claude's login is
// checked too, though no account sits on it: "default (system)" agents run
// there, and a home logged in to the same org is the mix-up a shared dir causes.
func TestDoctorChecksSystemLogin(t *testing.T) {
	src := claudeDefault(t)
	fakeClaudeAuth(t)
	chome := filepath.Join(t.TempDir(), "company")
	if _, _, err := linkClaudeHome(src, chome); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(os.Getenv("HOME"), ".default-org"), "personal-org")
	writeFile(t, filepath.Join(chome, "org"), "personal-org")
	g := &config.Global{Accounts: map[string]config.Account{"company": {Home: chome}}}
	want := "accounts.company, the default (system) login in " + filepath.Join(os.Getenv("HOME"), ".claude")
	if f := claudeHomeFindings(g); len(f) != 1 || f[0].Path != want || !strings.Contains(f[0].Note, "personal-org") {
		t.Errorf("home and system login on one org = %+v, want path %q", f, want)
	}
}

// TestCodexAccountExportsHome: a Codex account's home is always exported, even
// when it equals the CODEX_HOME kovan runs under, since the tmux pane takes the
// server's env, not kovan's.
func TestCodexAccountExportsHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	g := &config.Global{Accounts: map[string]config.Account{"oa": {Agent: agent.Codex, Home: home}}}
	if got := authPrefix(g, mustDriver(agent.Codex), "oa"); got != "CODEX_HOME='"+home+"' " {
		t.Errorf("prefix = %q", got)
	}
}

// TestReadyHomeClaudeOnly: a Codex launch on a Codex home gets none of
// ~/.claude's links.
func TestReadyHomeClaudeOnly(t *testing.T) {
	claudeDefault(t)
	codex := t.TempDir()
	g := &config.Global{Accounts: map[string]config.Account{"oa": {Agent: agent.Codex, Home: codex}}}
	if err := readyClaudeHome(g, mustDriver(agent.Codex), "oa"); err != nil {
		t.Fatal(err)
	}
	if fileExists(filepath.Join(codex, "projects")) || fileExists(filepath.Join(codex, "settings.json")) {
		t.Error("a codex home got claude links")
	}
}

// TestRevisePreparesHome: the method editor's agent, run under the default
// account, readies that account's home like any launch.
func TestRevisePreparesHome(t *testing.T) {
	claudeDefault(t)
	kh := t.TempDir()
	t.Setenv("KOVAN_HOME", kh)
	chome := filepath.Join(t.TempDir(), "company")
	writeFile(t, filepath.Join(kh, "config.yaml"), "default_account: company\naccounts:\n  company: {home: "+chome+"}\n")
	if _, err := aiEditCommand(filepath.Join(kh, "method", "global", "soul.md")); err != nil {
		t.Fatal(err)
	}
	if !isLink(filepath.Join(chome, "projects")) {
		t.Error("the method editor left the home unlinked")
	}
}

// TestSetupUnreadableLogin: setup says it couldn't read a home's login, not
// that the home has none.
func TestSetupUnreadableLogin(t *testing.T) {
	claudeDefault(t)
	fakeClaudeAuth(t)
	t.Setenv("CODEX_HOME", "")
	kh := t.TempDir()
	t.Setenv("KOVAN_HOME", kh)
	chome := filepath.Join(t.TempDir(), "company")
	writeFile(t, filepath.Join(chome, "garbage"), "")
	writeFile(t, filepath.Join(kh, "config.yaml"), "accounts:\n  company: {home: "+chome+"}\n")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	err = setupCmd.RunE(setupCmd, nil)
	os.Stdout = stdout
	w.Close()
	out, _ := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "couldn't read the login") || strings.Contains(string(out), "has no login") {
		t.Errorf("setup said:\n%s", out)
	}

	if err := os.Remove(filepath.Join(chome, "garbage")); err != nil {
		t.Fatal(err)
	}
	r, w, _ = os.Pipe()
	os.Stdout = w
	err = setupCmd.RunE(setupCmd, nil)
	os.Stdout = stdout
	w.Close()
	out, _ = io.ReadAll(r)
	if err != nil || !strings.Contains(string(out), "has no login yet") || !strings.Contains(string(out), "cd '"+kh+"' && CLAUDE_CONFIG_DIR='"+chome+"' claude\n") {
		t.Errorf("setup on a home with no login said:\n%s", out)
	}
}

// TestInstallHooksLinkChain: a chain of links to a missing file is followed
// to its end, so no link in it is replaced; a relative link resolves against
// its own dir, not the cwd.
func TestInstallHooksLinkChain(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(t.TempDir())
	real := filepath.Join(dir, "default", "settings.json")
	mid := filepath.Join(dir, "mid", "settings.json")
	link := filepath.Join(dir, "company", "settings.json")
	for _, d := range []string{filepath.Dir(mid), filepath.Dir(link), filepath.Dir(real)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../default/settings.json", mid); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(mid, link); err != nil {
		t.Fatal(err)
	}
	d := mustDriver(agent.Claude)
	if _, err := installHooks(link, d); err != nil {
		t.Fatal(err)
	}
	if !isLink(link) || !isLink(mid) || !hooksInstalled(real, d) {
		t.Errorf("link = %v, mid = %v, end hooked = %v", isLink(link), isLink(mid), hooksInstalled(real, d))
	}
}

// TestBackupReadOnlySettings: a read-only settings.json leaves a read-only
// .bak, and the next install still replaces it.
func TestBackupReadOnlySettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	writeFile(t, path, `{"model":"opus"}`)
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	d := mustDriver(agent.Claude)
	if _, err := installHooks(path, d); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(data), "gate run", "gate  run")), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := installHooks(path, d); err != nil {
		t.Errorf("second install: %v", err)
	}
}

// TestConvoKeptProjects: a home that keeps a projects dir of its own doesn't
// see ~/.claude's conversations, so none is reported for it; a wake starts
// fresh instead of resuming one the agent can't open.
func TestConvoKeptProjects(t *testing.T) {
	kh := t.TempDir()
	t.Setenv("KOVAN_HOME", kh)
	t.Setenv("HOME", t.TempDir())
	writeFile(t, filepath.Join(os.Getenv("HOME"), ".claude", "projects", "-r", "c-8.jsonl"),
		`{"type":"user","message":{"content":"hello"}}`+"\n")
	chome := filepath.Join(t.TempDir(), "company")
	if err := os.MkdirAll(filepath.Join(chome, "projects"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(kh, "config.yaml"), "accounts:\n  company: {home: "+chome+"}\n")
	transcriptPaths.Delete("c-8")
	if manifestConvo(&session.Manifest{Agent: agent.Claude, Account: "company", SessionID: "c-8"}).exists() {
		t.Error("a conversation the home can't open is reported")
	}
}

// fakeEnvClaude is a claude that prints the config dir and token it got.
func fakeEnvClaude(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "claude")
	writeFile(t, bin, "#!/bin/sh\necho \"dir=${CLAUDE_CONFIG_DIR-unset} token=${CLAUDE_CODE_OAUTH_TOKEN-unset}\"\n")
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// TestSummaryRunsOnHome: a company agent's summary runs on the home's login,
// not on a token the board inherited.
func TestSummaryRunsOnHome(t *testing.T) {
	claudeDefault(t)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "the-boards-token")
	chome := filepath.Join(t.TempDir(), "company")
	g := &config.Global{
		Accounts: map[string]config.Account{"company": {Home: chome}},
		Agents:   map[string]config.Agent{agent.Claude: {Command: fakeEnvClaude(t)}},
	}
	out, err := runOneShot(g, agent.Claude, "company", "", t.TempDir(), "sum", "")
	if err != nil || strings.TrimSpace(out) != "dir="+chome+" token=unset" {
		t.Errorf("summary = %q, %v", out, err)
	}
}

// TestSummaryUnreadyHome: a summary on a home kovan can't make fails, rather
// than running claude on it unlinked.
func TestSummaryUnreadyHome(t *testing.T) {
	claudeDefault(t)
	file := filepath.Join(t.TempDir(), "file")
	writeFile(t, file, "")
	g := &config.Global{
		Accounts: map[string]config.Account{"company": {Home: filepath.Join(file, "company")}},
		Agents:   map[string]config.Agent{agent.Claude: {Command: fakeEnvClaude(t)}},
	}
	if out, err := runOneShot(g, agent.Claude, "company", "", t.TempDir(), "sum", ""); err == nil {
		t.Errorf("summary ran on an unready home: %q", out)
	}
}

// TestHomeClaudeDropsToken: a home-only account on ~/.claude itself also runs
// on the login there, with no inherited token.
func TestHomeClaudeDropsToken(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	g := &config.Global{Accounts: map[string]config.Account{"personal": {Home: filepath.Join(os.Getenv("HOME"), ".claude")}}}
	if err := checkAccount(g, agent.Claude, "personal"); err != nil {
		t.Errorf("home ~/.claude refused: %v", err)
	}
	if got := authPrefix(g, mustDriver(agent.Claude), "personal"); got != strings.TrimSuffix(unsetCreds, "; ")+" CLAUDE_CONFIG_DIR; " {
		t.Errorf("prefix = %q", got)
	}
}

// TestLinkTargetThroughLinkedDir: a relative link resolves against the dir it
// really sits in, which may itself be reached through a link.
func TestLinkTargetThroughLinkedDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "x", "y"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "x", "y"), filepath.Join(dir, "a")); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "a", "settings.json")
	if err := os.Symlink("../t/settings.json", link); err != nil {
		t.Fatal(err)
	}
	x, _ := filepath.EvalSymlinks(filepath.Join(dir, "x"))
	if got, want := linkTarget(link), filepath.Join(x, "t", "settings.json"); got != want {
		t.Errorf("linkTarget = %s, want %s", got, want)
	}
}

// TestSetupSettingsFlagKeepsCodex: --settings leaves the Claude homes alone
// but still installs the other CLIs' hooks.
func TestSetupSettingsFlagKeepsCodex(t *testing.T) {
	claudeDefault(t)
	fakeClaudeAuth(t)
	t.Setenv("CODEX_HOME", "")
	kh := t.TempDir()
	t.Setenv("KOVAN_HOME", kh)
	codex := t.TempDir()
	writeFile(t, filepath.Join(kh, "config.yaml"), "accounts:\n  company: {home: "+filepath.Join(t.TempDir(), "company")+"}\n  oa: {agent: codex, home: "+codex+"}\n")
	setupSettings = filepath.Join(t.TempDir(), "settings.json")
	t.Cleanup(func() { setupSettings = "" })
	if err := setupCmd.RunE(setupCmd, nil); err != nil {
		t.Fatal(err)
	}
	if !hooksInstalled(filepath.Join(codex, "hooks.json"), mustDriver(agent.Codex)) {
		t.Error("--settings dropped the codex hooks")
	}
}

// TestLaunchComposesAfterReady: the first launch on a home links it before
// composing the method, so the global layer its linked CLAUDE.md loads is not
// composed a second time.
func TestLaunchComposesAfterReady(t *testing.T) {
	home, files := methodHome(t)
	writeFile(t, filepath.Join(os.Getenv("HOME"), ".claude", "CLAUDE.md"), "@"+files["global"]+"\n")
	chome := filepath.Join(t.TempDir(), "company")
	writeFile(t, filepath.Join(home, "config.yaml"), "accounts:\n  company: {home: "+chome+"}\n")
	m := &session.Manifest{ID: "t", Title: "x", Repo: "kovan", Tmux: "kovan-kovan-t", Worktree: t.TempDir(), Agent: agent.Claude, Account: "company"}
	if _, err := runnerSession(m, launchFresh, "go"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(methodRunFile(home, m.Tmux))
	if strings.Contains(string(data), "GLOBAL RULE") {
		t.Error("the first launch composed the global layer its home's CLAUDE.md already loads")
	}
}

// TestDoctorReportsClaudeHome: kovan doctor runs the home checks and exits
// dirty on them; a refused home is reported under its home key.
func TestDoctorReportsClaudeHome(t *testing.T) {
	home := doctorHome(t)
	fakeClaudeAuth(t)
	src := filepath.Join(os.Getenv("HOME"), ".claude")
	chome := filepath.Join(t.TempDir(), "company")
	if _, _, err := linkClaudeHome(src, chome); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(home, "config.yaml"), "accounts:\n  company: {home: "+chome+"}\n")
	var out strings.Builder
	clean, err := runDoctor(&out, nil)
	if err != nil {
		t.Fatal(err)
	}
	if clean || !strings.Contains(out.String(), "accounts.company.home") || !strings.Contains(out.String(), "CLAUDE_CONFIG_DIR='"+chome+"' claude") {
		t.Errorf("clean = %v, output:\n%s", clean, out.String())
	}
	var keys []string
	for _, f := range globalValueFindings(&config.Global{Runner: "tmux", Accounts: map[string]config.Account{"x": {Home: "rel"}}}, home) {
		keys = append(keys, f.Path)
	}
	if !slices.Contains(keys, "accounts.x.home") {
		t.Errorf("a refused home is reported under %v", keys)
	}
}

// TestReviseUnreadyHome: the method editor on a home it can't ready fails,
// rather than running without the account's home or env.
func TestReviseUnreadyHome(t *testing.T) {
	claudeDefault(t)
	kh := t.TempDir()
	t.Setenv("KOVAN_HOME", kh)
	file := filepath.Join(t.TempDir(), "file")
	writeFile(t, file, "")
	writeFile(t, filepath.Join(kh, "config.yaml"), "default_account: company\naccounts:\n  company: {home: "+filepath.Join(file, "company")+", env: {KQA: v}}\n")
	if _, err := aiEditCommand(filepath.Join(kh, "method", "global", "soul.md")); err == nil {
		t.Error("revise ran on a home it couldn't ready")
	}
}

// TestUnsetOnlyOwnCLI: a Codex account's home doesn't make a Claude launch
// drop its token.
func TestUnsetOnlyOwnCLI(t *testing.T) {
	g := &config.Global{Accounts: map[string]config.Account{"oa": {Agent: agent.Codex, Home: "/x/codex"}}}
	if got := authPrefix(g, mustDriver(agent.Claude), "oa"); strings.Contains(got, "unset") {
		t.Errorf("prefix = %q", got)
	}
}

// sysHome is ~/.claude under the test's HOME.
func sysHome() string { return filepath.Join(os.Getenv("HOME"), ".claude") }

// TestClaudeAccountNeedsHome: a Claude account runs on the login of a home;
// a token_file alone doesn't make it usable.
func TestClaudeAccountNeedsHome(t *testing.T) {
	kh := t.TempDir()
	t.Setenv("KOVAN_HOME", kh)
	t.Setenv("HOME", t.TempDir())
	writeFile(t, filepath.Join(kh, "config.yaml"), "accounts:\n  tok: {token_file: /x/tok}\n  sys: {home: ~/.claude}\n")
	g, err := config.LoadGlobal()
	if err != nil {
		t.Fatal(err)
	}
	if err := checkAccount(g, agent.Claude, "tok"); err == nil || !strings.Contains(err.Error(), "needs a home") {
		t.Errorf("token-only account = %v, want an error asking for a home", err)
	}
	if err := checkAccount(g, agent.Claude, "sys"); err != nil {
		t.Errorf("home ~/.claude = %v", err)
	}
}

// TestLaunchReadsNoToken: no launch reads a token file, even one an old
// config still names; a Claude account's launch drops an inherited token.
func TestLaunchReadsNoToken(t *testing.T) {
	kh := t.TempDir()
	t.Setenv("KOVAN_HOME", kh)
	t.Setenv("HOME", t.TempDir())
	tok := filepath.Join(t.TempDir(), "tok")
	writeFile(t, tok, "x")
	if err := os.Chmod(tok, 0o600); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(kh, "config.yaml"), "accounts:\n  co: {token_file: "+tok+", home: /x/co}\n")
	g, _ := config.LoadGlobal()
	if got, want := authPrefix(g, mustDriver(agent.Claude), "co"), unsetCreds+"CLAUDE_CONFIG_DIR='/x/co' "; got != want {
		t.Errorf("prefix = %q, want %q", got, want)
	}
}

// expiresIn writes the latest end of a login, as `claude auth status` reports
// it, d from now.
func expiresIn(t *testing.T, file string, d time.Duration) time.Time {
	t.Helper()
	end := time.Now().Add(d).UTC()
	writeFile(t, file, `"`+end.Format(time.RFC3339)+`"`)
	return end
}

// TestDoctorLoginEndsSoon: Claude Code reports the latest end of a 3-day
// window and warns from 10 days before it; doctor does the same, names the
// window, says "may have ended" once it opened, and gives the renew command.
func TestDoctorLoginEndsSoon(t *testing.T) {
	src := claudeDefault(t)
	fakeClaudeAuth(t)
	chome := filepath.Join(t.TempDir(), "company")
	if _, _, err := linkClaudeHome(src, chome); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(chome, "org"), "company-org")
	writeFile(t, filepath.Join(os.Getenv("HOME"), ".default-org"), "personal-org")
	g := &config.Global{Accounts: map[string]config.Account{"company": {Home: chome}, "personal": {Home: sysHome()}}}
	end := expiresIn(t, filepath.Join(chome, "expires"), 9*24*time.Hour)
	got := findingNotes(claudeHomeFindings(g))
	earliest := end.Add(-3 * 24 * time.Hour).Local().Format("Jan 2")
	if !strings.Contains(got, "accounts.company.home") || !strings.Contains(got, "ends between "+earliest+" and "+end.Local().Format("Jan 2")) ||
		!strings.Contains(got, "CLAUDE_CONFIG_DIR='"+chome+"' claude auth login") {
		t.Errorf("a login whose window closes in 9 days:\n%s", got)
	}
	expiresIn(t, filepath.Join(chome, "expires"), 11*24*time.Hour)
	if got := findingNotes(claudeHomeFindings(g)); got != "" {
		t.Errorf("a login whose window closes in 11 days: %s", got)
	}
	expiresIn(t, filepath.Join(chome, "expires"), 2*24*time.Hour)
	if got := findingNotes(claudeHomeFindings(g)); !strings.Contains(got, "may have ended") {
		t.Errorf("a login inside its window:\n%s", got)
	}
	writeFile(t, filepath.Join(chome, "expires"), "1796400000")
	if st, ok := claudeLogin(g, chome); !ok || st.OrgID != "company-org" {
		t.Errorf("a numeric end date broke the whole status: %+v %v", st, ok)
	}
}

// TestDoctorSystemLoginEnding: the system login (~/.claude, "default (system)"
// agents) is checked for its end too, with no account on it, and renewed
// without CLAUDE_CONFIG_DIR.
func TestDoctorSystemLoginEnding(t *testing.T) {
	claudeDefault(t)
	fakeClaudeAuth(t)
	writeFile(t, filepath.Join(os.Getenv("HOME"), ".default-org"), "personal-org")
	expiresIn(t, filepath.Join(os.Getenv("HOME"), ".default-expires"), 5*24*time.Hour)
	got := findingNotes(claudeHomeFindings(&config.Global{}))
	if !strings.Contains(got, "default (system)") || !strings.Contains(got, "renew it: claude auth login") || strings.Contains(got, "CLAUDE_CONFIG_DIR") {
		t.Errorf("system login ending:\n%s", got)
	}
}

// TestDoctorReadsLoginOnClaudeHome: an account on ~/.claude alone runs on that
// login too, so a logged-out ~/.claude is flagged with no other home in use.
func TestDoctorReadsLoginOnClaudeHome(t *testing.T) {
	claudeDefault(t)
	fakeClaudeAuth(t)
	g := &config.Global{Accounts: map[string]config.Account{"personal": {Home: sysHome()}}}
	if got := findingNotes(claudeHomeFindings(g)); !strings.Contains(got, "accounts.personal") || !strings.Contains(got, "no login") {
		t.Errorf("personal on a logged-out ~/.claude:\n%s", got)
	}
}

// TestBoardWarnsEndingLogin: the cockpit checks the logins once as it starts
// and keeps a warning up for each that ends soon, named by its accounts.
func TestBoardWarnsEndingLogin(t *testing.T) {
	src := claudeDefault(t)
	fakeClaudeAuth(t)
	kh := t.TempDir()
	t.Setenv("KOVAN_HOME", kh)
	var homes []string
	for _, n := range []string{"claude-co", "claude-ops"} {
		h := filepath.Join(t.TempDir(), n)
		if _, _, err := linkClaudeHome(src, h); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(h, "org"), n+"-org")
		homes = append(homes, h)
	}
	writeFile(t, filepath.Join(kh, "config.yaml"), "accounts:\n  company: {home: "+homes[0]+"}\n  ops: {home: "+homes[1]+"}\n")
	m, _ := model{}.Update(checkLogins()())
	if got := m.(model); got.status != "" {
		t.Errorf("no login ending, status = %q", got.status)
	}
	for _, h := range homes {
		expiresIn(t, filepath.Join(h, "expires"), 5*24*time.Hour)
	}
	m, _ = model{}.Update(checkLogins()())
	got := m.(model)
	if !got.statusErr || !strings.Contains(got.status, "company login ends") || !strings.Contains(got.status, "ops login ends") {
		t.Errorf("status = %q (err %v)", got.status, got.statusErr)
	}
}

// TestBoardChecksLoginOnStart: the cockpit's Init runs the login check.
func TestBoardChecksLoginOnStart(t *testing.T) {
	claudeDefault(t)
	fakeClaudeAuth(t)
	t.Setenv("KOVAN_HOME", t.TempDir())
	batch, ok := model{}.Init()().(tea.BatchMsg)
	if !ok {
		t.Fatal("Init is no batch")
	}
	msgs := make(chan tea.Msg, len(batch))
	for _, c := range batch {
		go func() { msgs <- c() }()
	}
	deadline := time.After(5 * time.Second)
	for range batch {
		select {
		case msg := <-msgs:
			if _, ok := msg.(loginsMsg); ok {
				return
			}
		case <-deadline:
			t.Fatal("Init never checked the logins")
		}
	}
	t.Error("Init never checked the logins")
}

// TestBoardSkipsUnmadeHome: the start check never asks about a home kovan
// hasn't made, since asking makes it, before kovan closes it to others.
func TestBoardSkipsUnmadeHome(t *testing.T) {
	claudeDefault(t)
	fakeClaudeAuth(t)
	h := filepath.Join(t.TempDir(), "notyet")
	endingLogins(&config.Global{Accounts: map[string]config.Account{"company": {Home: h}}}, time.Now())
	if fileExists(h) {
		t.Error("the board's login check made the home")
	}
}

// TestBoardSystemLoginEnding: the board warns about ~/.claude's own login,
// which "default (system)" agents run on, with the plain renew command.
func TestBoardSystemLoginEnding(t *testing.T) {
	claudeDefault(t)
	fakeClaudeAuth(t)
	writeFile(t, filepath.Join(os.Getenv("HOME"), ".default-org"), "personal-org")
	expiresIn(t, filepath.Join(os.Getenv("HOME"), ".default-expires"), 5*24*time.Hour)
	got := strings.Join(endingLogins(&config.Global{}, time.Now()), "\n")
	if !strings.Contains(got, "default (system)") || !strings.HasSuffix(got, "renew: claude auth login") {
		t.Errorf("board warning = %q", got)
	}
}

// TestOneShotUnusableAccount: an account kovan can't run gets no summary,
// rather than one on ~/.claude's login.
func TestOneShotUnusableAccount(t *testing.T) {
	claudeDefault(t)
	g := &config.Global{
		Accounts: map[string]config.Account{"co": {}},
		Agents:   map[string]config.Agent{agent.Claude: {Command: fakeEnvClaude(t)}},
	}
	if out, err := runOneShot(g, agent.Claude, "co", "", t.TempDir(), "sum", ""); err == nil {
		t.Errorf("summary ran for an account with no home: %q", out)
	}
}

// shEnv runs prefix in sh with env set and returns the environment it ended
// with.
func shEnv(t *testing.T, prefix string, env ...string) string {
	t.Helper()
	cmd := exec.Command("sh", "-c", prefix+"env")
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// TestAccountOnClaudeIgnoresInheritedDir: an account on ~/.claude runs there,
// though kovan inherited another agent's CLAUDE_CONFIG_DIR.
func TestAccountOnClaudeIgnoresInheritedDir(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	g := &config.Global{Accounts: map[string]config.Account{"personal": {Home: sysHome()}}}
	if got := shEnv(t, authPrefix(g, mustDriver(agent.Claude), "personal"), "CLAUDE_CONFIG_DIR=/x/company"); strings.Contains(got, "CLAUDE_CONFIG_DIR=") {
		t.Errorf("the inherited dir survived:\n%s", got)
	}
}

// TestLaunchDropsEnvCredentials: every credential that outranks a login is
// dropped for an account's launch; the account's own env still applies.
func TestLaunchDropsEnvCredentials(t *testing.T) {
	g := &config.Global{Accounts: map[string]config.Account{"co": {Home: "/x/co", Env: map[string]string{"KQA": "kept"}}}}
	got := shEnv(t, authPrefix(g, mustDriver(agent.Claude), "co"),
		"ANTHROPIC_API_KEY=k", "ANTHROPIC_AUTH_TOKEN=k", "CLAUDE_CODE_USE_BEDROCK=1", "CLAUDE_CODE_USE_VERTEX=1",
		"CLAUDE_CODE_USE_FOUNDRY=1", "ANTHROPIC_PROFILE=p", "CLAUDE_CODE_OAUTH_TOKEN=t", "ANTHROPIC_FEDERATION_RULE_ID=r",
		"CLAUDE_CODE_USE_ANTHROPIC_AWS=1", "CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD=1", "CLAUDE_CODE_USE_MANTLE=1")
	for _, v := range []string{"ANTHROPIC_API_KEY=", "ANTHROPIC_AUTH_TOKEN=", "CLAUDE_CODE_USE_BEDROCK=", "CLAUDE_CODE_USE_VERTEX=",
		"CLAUDE_CODE_USE_FOUNDRY=", "ANTHROPIC_PROFILE=", "CLAUDE_CODE_OAUTH_TOKEN=", "ANTHROPIC_FEDERATION_RULE_ID=",
		"CLAUDE_CODE_USE_ANTHROPIC_AWS=", "CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD=", "CLAUDE_CODE_USE_MANTLE="} {
		if strings.Contains(got, "\n"+v) {
			t.Errorf("%s survived", v)
		}
	}
	if !strings.Contains(got, "KQA=kept") || !strings.Contains(got, "CLAUDE_CONFIG_DIR=/x/co") {
		t.Errorf("the account's env or home is gone:\n%s", got)
	}
}

// TestLoginCheckIgnoresCallerSettings: a login is read with no credential from
// the caller's environment and not from the caller's project settings, which
// would report some other credential as the dir's login.
func TestLoginCheckIgnoresCallerSettings(t *testing.T) {
	src := claudeDefault(t)
	fakeClaudeAuth(t)
	repo := t.TempDir()
	writeFile(t, filepath.Join(repo, ".apikeyhelper"), "")
	t.Chdir(repo)
	chome := filepath.Join(t.TempDir(), "company")
	if _, _, err := linkClaudeHome(src, chome); err != nil {
		t.Fatal(err)
	}
	if st, ok := claudeLogin(&config.Global{}, chome); !ok || st.LoggedIn {
		t.Errorf("a home with no login read as %+v", st)
	}
}

// TestDoctorSkipsHomelessAccount: an account with no home runs nowhere, so it
// is not counted on ~/.claude (its "needs a home" finding covers it).
func TestDoctorSkipsHomelessAccount(t *testing.T) {
	claudeDefault(t)
	fakeClaudeAuth(t)
	writeFile(t, filepath.Join(os.Getenv("HOME"), ".default-org"), "personal-org")
	g := &config.Global{Accounts: map[string]config.Account{"legacy": {}, "personal": {Home: sysHome()}}}
	if got := findingNotes(claudeHomeFindings(g)); strings.Contains(got, "legacy") {
		t.Errorf("a home-less account in the login findings:\n%s", got)
	}
}

// TestDoctorEnvCredential: a credential in an account's env lands in the
// launch command and outranks the home's login.
func TestDoctorEnvCredential(t *testing.T) {
	claudeDefault(t)
	fakeClaudeAuth(t)
	g := &config.Global{Accounts: map[string]config.Account{"co": {Home: sysHome(), Env: map[string]string{"ANTHROPIC_API_KEY": "k"}}}}
	if got := findingNotes(claudeHomeFindings(g)); !strings.Contains(got, "accounts.co.env.ANTHROPIC_API_KEY") {
		t.Errorf("no finding for a key in env:\n%s", got)
	}
}

// TestReviseRefusesBadDefault: the method editor under a default account it
// can't run fails, rather than editing on another login.
func TestReviseRefusesBadDefault(t *testing.T) {
	claudeDefault(t)
	kh := t.TempDir()
	t.Setenv("KOVAN_HOME", kh)
	writeFile(t, filepath.Join(kh, "config.yaml"), "default_account: company\naccounts:\n  company: {}\n")
	if _, err := aiEditCommand(filepath.Join(kh, "method", "global", "soul.md")); err == nil || !strings.Contains(err.Error(), "home") {
		t.Errorf("err = %v, want the account's error", err)
	}
	writeFile(t, filepath.Join(kh, "config.yaml"), "accounts:\n  company: {}\n")
	if _, err := aiEditCommand(filepath.Join(kh, "method", "global", "soul.md")); err != nil {
		t.Errorf("no default account: %v", err)
	}
}

// TestSummaryShowsAccountError: a summary for an account kovan can't run says
// why, not just that it failed.
func TestSummaryShowsAccountError(t *testing.T) {
	claudeDefault(t)
	g := &config.Global{Accounts: map[string]config.Account{"co": {}}}
	msg := summarizeCmd(g, boardRow{Tmux: "t", Agent: agent.Claude, Account: "co"})().(summaryMsg)
	if !msg.err || !strings.Contains(msg.text, "needs a home") {
		t.Errorf("summary = %+v", msg)
	}
}

// TestLaunchesCheckAccount: start, wake, edit and switch all refuse an account
// with no home, so none runs it on ~/.claude's login.
func TestLaunchesCheckAccount(t *testing.T) {
	home, _ := methodHome(t)
	writeFile(t, filepath.Join(home, "config.yaml"), "accounts:\n  legacy: {}\n")
	g, _ := config.LoadGlobal()
	m := &session.Manifest{ID: "t", Title: "x", Repo: "kovan", Tmux: "kovan-kovan-t", Worktree: t.TempDir(), Agent: agent.Claude, Account: "legacy"}
	if _, err := runnerSession(m, launchFresh, "go"); err == nil {
		t.Error("wake ran a home-less account")
	}
	if _, err := scaffoldAgent(initRepo(t), "x", "t", startOpts{Account: "legacy"}); err == nil || !strings.Contains(err.Error(), "needs a home") {
		t.Errorf("start = %v", err)
	}
	if _, err := checkSwitch(g, agent.Claude, "legacy"); err == nil {
		t.Error("switch accepted a home-less account")
	}
	if err := m.Write(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := editAgent(m.Tmux, "x", "", "", "legacy", ""); err == nil {
		t.Error("edit accepted a home-less account")
	}
}

// unsetCreds is the start of every Claude account's launch: the credentials
// that would outrank its home's login, unset.
var unsetCreds = "unset " + strings.Join(mustDriver(agent.Claude).CredentialEnv(), " ") + "; "

// TestAccountOfOtherCLIRefused: a manifest that names another CLI's account
// (its agent: changed, or the name reused) doesn't run on the system login
// under that account's name.
func TestAccountOfOtherCLIRefused(t *testing.T) {
	home, _ := methodHome(t)
	writeFile(t, filepath.Join(home, "config.yaml"), "accounts:\n  openai: {agent: codex, home: /x/codex}\n")
	m := &session.Manifest{ID: "t", Title: "x", Repo: "kovan", Tmux: "kovan-kovan-t", Worktree: t.TempDir(), Agent: agent.Claude, Account: "openai"}
	if _, err := runnerSession(m, launchFresh, "go"); err == nil || !strings.Contains(err.Error(), "codex account") {
		t.Errorf("wake = %v, want a codex account refused for claude", err)
	}
	g, _ := config.LoadGlobal()
	g.Agents = map[string]config.Agent{agent.Claude: {Command: fakeEnvClaude(t)}}
	if out, err := runOneShot(g, agent.Claude, "openai", "", t.TempDir(), "sum", ""); err == nil {
		t.Errorf("summary ran: %q", out)
	}
}
