package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/boratanrikulu/kovan/internal/agent"
	"github.com/boratanrikulu/kovan/internal/config"
	"github.com/boratanrikulu/kovan/internal/session"
)

func TestResolveAccount(t *testing.T) {
	cases := []struct {
		flag, repo, global, want string
	}{
		{"flagacct", "repoacct", "globalacct", "flagacct"},
		{"", "repoacct", "globalacct", "repoacct"},
		{"", "", "globalacct", "globalacct"},
		{"", "", "", ""},
	}
	for _, c := range cases {
		if got := resolveAccount(c.flag, c.repo, c.global); got != c.want {
			t.Errorf("resolveAccount(%q,%q,%q) = %q, want %q", c.flag, c.repo, c.global, got, c.want)
		}
	}
}

func TestCheckAccount(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	global := &config.Global{Accounts: map[string]config.Account{
		"personal": {Home: filepath.Join(os.Getenv("HOME"), ".claude")},
		"company":  {Home: "/x/claude-company"},
		"bare":     {},
		"oa":       {Agent: agent.Codex},
	}}
	for _, ok := range []string{"", "personal", "company"} {
		if err := checkAccount(global, agent.Claude, ok); err != nil {
			t.Errorf("%q = %v", ok, err)
		}
	}
	for _, bad := range []string{"unknown", "bare", "oa"} {
		if err := checkAccount(global, agent.Claude, bad); err == nil {
			t.Errorf("%q should error", bad)
		}
	}
	if err := checkAccount(global, agent.Codex, "oa"); err == nil || !strings.Contains(err.Error(), "needs a home") {
		t.Errorf("codex account with no home = %v", err)
	}
}

// launchLine is the start command runnerSession builds for a claude agent
// under account (configured with env and home).
func launchLine(account string, env map[string]string, home string, l agent.Launch) string {
	global := &config.Global{Accounts: map[string]config.Account{}}
	if account != "" {
		global.Accounts[account] = config.Account{Agent: agent.Claude, Env: env, Home: home}
	}
	d := mustDriver(agent.Claude)
	return authPrefix(global, d, account) + d.Command(l)
}

func TestLaunchCommand(t *testing.T) {
	fresh := agent.Launch{Bin: "claude", Prompt: "fix vfs", Dirs: []string{"/notes"}, SessionID: "sid"}
	if got := launchLine("", nil, "", fresh); got != "claude --add-dir '/notes' --session-id 'sid' -- 'fix vfs'" {
		t.Errorf("no account = %q", got)
	}
	got := launchLine("acct", nil, "/x/co", fresh)
	want := unsetCreds + `CLAUDE_CONFIG_DIR='/x/co' claude --add-dir '/notes' --session-id 'sid' -- 'fix vfs'`
	if got != want {
		t.Errorf("with account = %q, want %q", got, want)
	}
	resume := agent.Launch{Bin: "claude", Dirs: []string{"/notes"}, SessionID: "sid", Resume: true}
	if got := launchLine("acct", nil, "/x/co", resume); !strings.HasSuffix(got, "claude --add-dir '/notes' --resume 'sid'") {
		t.Errorf("resume = %q", got)
	}
}

func TestRunnerSessionInjectsAccount(t *testing.T) {
	home := t.TempDir()
	t.Setenv("KOVAN_HOME", home)
	t.Setenv("HOME", t.TempDir())
	chome := filepath.Join(t.TempDir(), "company")
	write := "accounts:\n  company: {home: " + chome + "}\n"
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(write), 0o644); err != nil {
		t.Fatal(err)
	}

	m := &session.Manifest{Tmux: "t", Worktree: "/wt", Agent: "claude", Title: "g", Account: "company"}
	sess, err := runnerSession(m, launchFresh, "fix vfs")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(sess.Cmd, unsetCreds+"CLAUDE_CONFIG_DIR='"+chome+"' ") {
		t.Errorf("cmd should run on the account's home, got %q", sess.Cmd)
	}

	// No account → the CLI's own login, env untouched.
	plain, err := runnerSession(&session.Manifest{Tmux: "t", Worktree: "/wt", Agent: "claude", Title: "g"}, launchFresh, "g")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain.Cmd, "CLAUDE_CODE_OAUTH_TOKEN") || strings.Contains(plain.Cmd, "CLAUDE_CONFIG_DIR") {
		t.Errorf("no account should set no auth env, got %q", plain.Cmd)
	}
}

// TestAccountPicks pins the system entry: it heads the picker and maps to the
// empty account, which runs the agent on the CLI's own login.
func TestAccountPicks(t *testing.T) {
	if got := accountPicks(nil); got != nil {
		t.Errorf("no configured accounts should hide the field, got %v", got)
	}
	picks := accountPicks([]string{"company", "personal"})
	want := []string{systemAccount, "company", "personal"}
	if len(picks) != len(want) {
		t.Fatalf("picks = %v, want %v", picks, want)
	}
	for i := range want {
		if picks[i] != want[i] {
			t.Fatalf("picks = %v, want %v", picks, want)
		}
	}
	if got := accountValue(systemAccount); got != "" {
		t.Errorf("system entry = %q, want empty (no injection)", got)
	}
	if got := accountValue("company"); got != "company" {
		t.Errorf("named account = %q, want company", got)
	}
	// An unset account lands on the system entry rather than a named one.
	if idx := indexOf(picks, ""); idx != 0 {
		t.Errorf("unset account index = %d, want 0 (system)", idx)
	}
}

// TestLaunchCommandAccountEnv pins the per-account environment: entries are
// sorted for a stable command, after the token unset.
func TestLaunchCommandAccountEnv(t *testing.T) {
	env := map[string]string{
		"ZZ_LAST":                      "1",
		"ANTHROPIC_DEFAULT_OPUS_MODEL": "claude-opus-5[1m]",
	}
	fresh := agent.Launch{Bin: "claude", Prompt: "fix vfs", Dirs: []string{"/notes"}, SessionID: "sid"}
	got := launchLine("acct", env, "/x/co", fresh)
	want := unsetCreds + `ANTHROPIC_DEFAULT_OPUS_MODEL='claude-opus-5[1m]' CLAUDE_CONFIG_DIR='/x/co' ZZ_LAST='1' ` +
		`claude --add-dir '/notes' --session-id 'sid' -- 'fix vfs'`
	if got != want {
		t.Errorf("account env =\n%q\nwant\n%q", got, want)
	}
}

// TestAccountEnvLookup: only a named account carries env; the system entry ("")
// launches clean so it inherits the machine's login untouched.
func TestAccountEnvLookup(t *testing.T) {
	g := &config.Global{Accounts: map[string]config.Account{
		"company": {Home: "/x/co", Env: map[string]string{"K": "v"}},
	}}
	if got := accountEnv(g, "company"); got["K"] != "v" {
		t.Errorf("company env = %v", got)
	}
	if got := accountEnv(g, ""); got != nil {
		t.Errorf("system account env = %v, want nil", got)
	}
	if got := accountEnv(g, "missing"); got != nil {
		t.Errorf("unknown account env = %v, want nil", got)
	}
}
