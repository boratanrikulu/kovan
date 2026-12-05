package app

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/boratanrikulu/kovan/internal/agent"
	"github.com/boratanrikulu/kovan/internal/config"
)

// systemAccount is the picker entry for no account at all: the agent runs on
// the CLI's own login (~/.claude for Claude Code).
const systemAccount = "default (system)"

// accountValue maps a picker entry to the name stored in the manifest. The
// system entry stores "", the CLI's own login.
func accountValue(pick string) string {
	if pick == systemAccount {
		return ""
	}
	return pick
}

// accountPicks lists the pickable accounts: the system entry first, then the
// configured ones. Empty when none are configured, which hides the field.
func accountPicks(configured []string) []string {
	if len(configured) == 0 {
		return nil
	}
	return append([]string{systemAccount}, configured...)
}

// resolveAccount picks the account by precedence: the explicit flag, then the
// repo default, then the global default, then "" (the logged-in account).
func resolveAccount(flag, repoDefault, globalDefault string) string {
	switch {
	case flag != "":
		return flag
	case repoDefault != "":
		return repoDefault
	default:
		return globalDefault
	}
}

// acctAgent is the CLI an account belongs to; unset is claude.
func acctAgent(acct config.Account) string {
	if acct.Agent == "" {
		return agent.Claude
	}
	return acct.Agent
}

// accountFor resolves an agent's account for driver d by precedence (the
// explicit choice, the repo default, the global default). A default that
// belongs to another CLI does not apply, so the agent runs under its CLI's own
// login; an explicit choice that does not fit is an error.
func accountFor(global *config.Global, d agent.Driver, explicit, repoDefault string) (string, error) {
	account := resolveAccount(explicit, repoDefault, global.DefaultAccount)
	acct, ok := global.Accounts[account]
	if account == "" || !ok || acctAgent(acct) == d.Name() {
		return account, nil
	}
	if account == explicit {
		return "", fmt.Errorf("account %q is a %s account; this agent runs %s", account, acctAgent(acct), d.Name())
	}
	return "", nil
}

// checkAccount reports whether an agent of CLI agentName can run under
// account: "" is the CLI's own login; a configured account must be that CLI's
// and needs a home, which runs on the login saved there.
func checkAccount(global *config.Global, agentName, account string) error {
	if account == "" {
		return nil
	}
	acct, ok := global.Accounts[account]
	if !ok {
		return fmt.Errorf("account %q: not configured in ~/.kovan/config.yaml", account)
	}
	if d := mustDriver(agentName); acctAgent(acct) != d.Name() {
		return fmt.Errorf("account %q is a %s account; this agent runs %s", account, acctAgent(acct), d.Name())
	}
	if acct.Home == "" {
		return fmt.Errorf("account %q: needs a home (its own %s dir, logged in once; ~/.claude counts for claude) in ~/.kovan/config.yaml", account, acctAgent(acct))
	}
	if acctAgent(acct) == agent.Claude {
		if err := checkClaudeHome(acct.Home); err != nil {
			return fmt.Errorf("account %q: %w", account, err)
		}
	}
	return nil
}

// checkClaudeHome refuses a Claude config dir that would put a login where it
// does harm: a relative one lands inside every worktree an agent runs in, and
// $HOME itself would rewrite the default login's ~/.claude.json.
func checkClaudeHome(home string) error {
	if home == "" {
		return nil
	}
	if !filepath.IsAbs(home) {
		return fmt.Errorf("home %q is not an absolute path; Claude Code would make it inside each worktree", home)
	}
	if home == "/" {
		return fmt.Errorf("home %q is the filesystem root", home)
	}
	real := realPath(linkTarget(home))
	if h, err := os.UserHomeDir(); err == nil {
		if sameDir(home, h) {
			return fmt.Errorf("home %q is your home directory; Claude Code would overwrite the default login's ~/.claude.json", home)
		}
		if claude := filepath.Join(h, ".claude"); home != claude && (under(home, claude) || under(real, claude)) {
			return fmt.Errorf("home %q is ~/.claude or inside it, which it links from", home)
		}
	}
	if kh, err := config.Dir(); err == nil && (under(home, kh) || under(real, kh)) {
		return fmt.Errorf("home %q is kovan's home %s or inside it; keep a login out of it", home, kh)
	}
	return nil
}

// realPath is path with every link in its existing part followed.
func realPath(path string) string {
	rest := ""
	for p := path; ; p = filepath.Dir(p) {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(r, rest)
		}
		if p == filepath.Dir(p) {
			return path
		}
		rest = filepath.Join(filepath.Base(p), rest)
	}
}

// sameDir reports whether a and b name one directory, under any spelling.
func sameDir(a, b string) bool {
	if a == filepath.Clean(b) {
		return true
	}
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	return err == nil && os.SameFile(ai, bi)
}

// under reports whether path is dir or sits below it, under any spelling of
// either: a symlinked or case-changed name of a parent counts.
func under(path, dir string) bool {
	for p := path; ; p = filepath.Dir(p) {
		if sameDir(p, dir) {
			return true
		}
		if p == filepath.Dir(p) {
			return false
		}
	}
}

// accountEnv is the extra environment an account's agents launch with, such
// as a pinned model.
func accountEnv(global *config.Global, account string) map[string]string {
	if account == "" {
		return nil
	}
	return global.Accounts[account].Env
}

// envPrefix renders extra environment as a command prefix, sorted so the launch
// command is stable across runs.
func envPrefix(env map[string]string) string {
	if len(env) == 0 {
		return ""
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + shellQuote(env[k]) + " ")
	}
	return b.String()
}
