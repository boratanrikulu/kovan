package app

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/boratanrikulu/kovan/internal/agent"
	"github.com/boratanrikulu/kovan/internal/config"
)

// claudeShared are the entries of ~/.claude that a Claude account's home links
// to, so its agents keep the method, hooks, plugins, skills, transcripts and
// memory. The login and what the org sends down stay per home: .claude.json
// (~/.claude.json for the default dir), remote-settings.json and
// policy-limits.json. plugins/synced keeps a folder per org and account, so
// sharing plugins mixes nothing.
var claudeShared = []string{"CLAUDE.md", "agents", "commands", "plugins", "projects", "settings.json", "skills"}

// claudeHomes lists the Claude config dirs accounts move their agents to.
func claudeHomes(global *config.Global) []string {
	d := mustDriver(agent.Claude)
	homes := map[string]bool{}
	for name := range global.Accounts {
		if h := homeOverride(global, d, name); h != "" {
			homes[h] = true
		}
	}
	return sortedKeys(homes)
}

// linkClaudeHome makes the Claude config dir dst, closed to other users since
// it holds a login, and links each shared entry of src into it. projects is
// made in src first when missing, so a fresh machine still shares it. An entry
// dst already has, other than that same link, is left alone and listed in
// kept. It returns the names it newly linked.
func linkClaudeHome(src, dst string) (linked, kept []string, err error) {
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return nil, nil, fmt.Errorf("claude home %s: %w", dst, err)
	}
	if info, err := os.Stat(dst); err == nil && info.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(dst, 0o700); err != nil {
			return nil, nil, fmt.Errorf("claude home %s: %w", dst, err)
		}
	}
	if err := os.MkdirAll(filepath.Join(src, "projects"), 0o700); err != nil {
		return nil, nil, fmt.Errorf("claude home %s: %w", dst, err)
	}
	for _, name := range claudeShared {
		from, to := filepath.Join(src, name), filepath.Join(dst, name)
		if _, err := os.Lstat(from); err != nil {
			continue
		}
		if _, err := os.Lstat(to); err == nil {
			if target, _ := os.Readlink(to); target != from {
				kept = append(kept, name)
			}
			continue
		}
		if err := os.Symlink(from, to); err != nil {
			return linked, kept, fmt.Errorf("claude home %s: %w", dst, err)
		}
		linked = append(linked, name)
	}
	return linked, kept, nil
}

// readyClaudeHome links a Claude account's home before anything launches on
// it. The first session on an unlinked home would make projects/ and the rest
// as its own, which linking then leaves alone. It prints nothing, since the
// board calls it too; the caller decides what an error means.
func readyClaudeHome(global *config.Global, d agent.Driver, account string) error {
	if d.Name() != agent.Claude {
		return nil
	}
	if acct := global.Accounts[account]; acctAgent(acct) == agent.Claude {
		// A refused home doesn't fall back to ~/.claude's login.
		if err := checkClaudeHome(acct.Home); err != nil {
			return fmt.Errorf("account %q: %w", account, err)
		}
	}
	if h := homeOverride(global, d, account); h != "" {
		_, _, err := linkClaudeHome(d.DefaultHome(), h)
		return err
	}
	return nil
}

// setupClaudeHomes readies each Claude account's home and says what is left to
// do: an entry the home keeps as its own, and a login it doesn't have yet. It
// returns the homes it couldn't ready, which the hook install then skips, so
// one bad home doesn't stop the hooks going in everywhere else.
func setupClaudeHomes(global *config.Global) map[string]bool {
	failed := map[string]bool{}
	def := mustDriver(agent.Claude).DefaultHome()
	for _, h := range claudeHomes(global) {
		linked, kept, err := linkClaudeHome(def, h)
		if err != nil {
			fmt.Fprintf(os.Stderr, "kovan: %v\n", err)
			failed[h] = true
			continue
		}
		if len(linked) > 0 {
			fmt.Printf("claude: linked %s from %s into %s.\n", strings.Join(linked, ", "), def, h)
		}
		for _, name := range kept {
			fmt.Printf("claude: %s already exists in %s; leaving it, so it doesn't follow %s.\n", name, h, filepath.Join(def, name))
		}
		first := firstRun(h)
		switch st, ok := claudeLogin(global, h); {
		case !ok:
			fmt.Printf("claude: couldn't read the login of %s; if it has none, run once and log in with the account it belongs to: %s\n", h, first)
		case !st.LoggedIn:
			fmt.Printf("claude: %s has no login yet; run once and log in with the account it belongs to: %s\n", h, first)
			fmt.Println("  That also runs Claude Code's first-run setup and trusts the task notes; /exit once logged in, without sending a prompt. Each repo's first agent on it asks to trust that repo; accept once per repo.")
		}
	}
	return failed
}

// firstRun is the one interactive run a new home needs before agents run on
// it: from kovan's home, so it also trusts the task notes kovan passes from
// there. `claude auth login` alone leaves Claude Code's first-run setup to the
// first agent, which then waits on it.
func firstRun(home string) string {
	kh, _ := config.Dir()
	return "cd " + shellQuote(kh) + " && CLAUDE_CONFIG_DIR=" + shellQuote(home) + " claude"
}

// renewLogin is the command that renews the login of a config dir.
func renewLogin(home string) string {
	if home == mustDriver(agent.Claude).DefaultHome() {
		return "claude auth login"
	}
	return "CLAUDE_CONFIG_DIR=" + shellQuote(home) + " claude auth login"
}

// A login ends at some point in a window: `claude auth status` reports its
// latest end, the earliest is loginWindow before it, and Claude Code warns
// from loginWarn before the latest. A use doesn't push the date back, so an
// unattended agent stops in that window.
const (
	loginWindow = 3 * 24 * time.Hour
	loginWarn   = 10 * 24 * time.Hour
)

// claudeAuth is the part of `claude auth status --json` kovan reads. The end
// date is kept raw, so a change of its type costs only the date.
type claudeAuth struct {
	LoggedIn  bool            `json:"loggedIn"`
	OrgID     string          `json:"orgId"`
	ExpiresAt json.RawMessage `json:"loginExpiresAt"`
}

// ending says when a login ends, if its window closes within loginWarn of now:
// "ends between Jan 2 and Jan 5", or "may have ended (…)" once it opened.
func (st claudeAuth) ending(now time.Time) (string, bool) {
	var at string
	if json.Unmarshal(st.ExpiresAt, &at) != nil {
		return "", false
	}
	latest, err := time.Parse(time.RFC3339Nano, at)
	if err != nil || latest.After(now.Add(loginWarn)) {
		return "", false
	}
	earliest := latest.Add(-loginWindow)
	window := "between " + earliest.Local().Format("Jan 2") + " and " + latest.Local().Format("Jan 2")
	if now.After(earliest) {
		return "may have ended (" + window + ")", true
	}
	return "ends " + window, true
}

// claudeLogin reads the login saved in a Claude config dir. It runs `claude
// auth status` in that dir, with no credential and no config dir from kovan's
// own environment, then sets the dir exactly as a launch on it would, so
// neither the caller's env nor its project settings answer for the dir. false
// when the CLI gives no answer it can parse. A logged-out dir exits 1 with its
// status on stdout.
func claudeLogin(g *config.Global, home string) (claudeAuth, bool) {
	d := mustDriver(agent.Claude)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, agentBin(g, agent.Claude), "auth", "status", "--json")
	cmd.WaitDelay = 2 * time.Second
	cmd.Dir = home
	cmd.Env = os.Environ()
	for _, k := range append(d.CredentialEnv(), d.HomeEnv()) {
		cmd.Env = withoutEnv(cmd.Env, k)
	}
	if home != d.DefaultHome() {
		cmd.Env = append(cmd.Env, d.HomeEnv()+"="+home)
	}
	out, _ := cmd.Output()
	var st claudeAuth
	if json.Unmarshal(out, &st) != nil {
		return claudeAuth{}, false
	}
	return st, true
}

// claudeHomeFindings flags the Claude accounts whose sessions report the wrong
// org, run on a login that is missing or about to end, or whose home drifts
// from ~/.claude. Claude Code reports the org of the login saved in its config
// dir: accounts that share a dir all report the one logged in there, and a dir
// with no login reports none. ~/.claude's login is always read: "default
// (system)" agents run on it, so its end is flagged and its org compared.
func claudeHomeFindings(g *config.Global) []config.Finding {
	byHome := claudeAccountsByHome(g)
	out := claudeShareFindings(g, byHome)
	if def := mustDriver(agent.Claude).DefaultHome(); byHome[def] == nil {
		byHome[def] = nil
	}
	orgHomes, logins := claudeLoginFindings(g, byHome)
	return append(append(out, logins...), claudeOrgFindings(byHome, orgHomes)...)
}

// claudeAccountsByHome maps each Claude config dir to the accounts on it,
// sorted. An account with no home or a refused one runs nowhere and is left
// out; doctor reports it under its home.
func claudeAccountsByHome(g *config.Global) map[string][]string {
	d := mustDriver(agent.Claude)
	byHome := map[string][]string{}
	for name, acct := range g.Accounts {
		if acctAgent(acct) != agent.Claude || acct.Home == "" || checkClaudeHome(acct.Home) != nil {
			continue
		}
		h := agentHome(g, d, name)
		byHome[h] = append(byHome[h], name)
	}
	for _, names := range byHome {
		sort.Strings(names)
	}
	return byHome
}

// claudeShareFindings flags accounts sharing a config dir, and an account's
// env that moves its dir where kovan can't follow it or carries a credential.
func claudeShareFindings(g *config.Global, byHome map[string][]string) []config.Finding {
	var out []config.Finding
	d := mustDriver(agent.Claude)
	for _, name := range slices.Sorted(maps.Keys(g.Accounts)) {
		acct := g.Accounts[name]
		if acctAgent(acct) != agent.Claude {
			continue
		}
		if acct.Env[d.HomeEnv()] != "" {
			out = append(out, config.Finding{Path: "accounts." + name + ".env." + d.HomeEnv(),
				Note: "moves the config dir where kovan can't follow: no hooks there, no transcripts found; set home: instead"})
		}
		for _, k := range d.CredentialEnv() {
			if acct.Env[k] != "" {
				out = append(out, config.Finding{Path: "accounts." + name + ".env." + k,
					Note: "puts a credential in the launch command, where it outranks the home's login; log the home in instead"})
			}
		}
	}
	for _, h := range slices.Sorted(maps.Keys(byHome)) {
		if names := byHome[h]; len(names) > 1 {
			out = append(out, config.Finding{Path: accountPaths(names), Note: fmt.Sprintf(
				"share the Claude config dir %s, so their sessions all report the org logged in there; give each a home of its own", h)})
		}
	}
	return out
}

// claudeLoginFindings reads each dir's login: it flags a home's mode and
// links, a dir with no login, a login that can't be read and one about to
// end, and returns the dirs logged in to each org.
func claudeLoginFindings(g *config.Global, byHome map[string][]string) (map[string][]string, []config.Finding) {
	var out []config.Finding
	add := func(path, note string) { out = append(out, config.Finding{Path: path, Note: note}) }
	def := mustDriver(agent.Claude).DefaultHome()
	orgHomes := map[string][]string{}
	for _, h := range slices.Sorted(maps.Keys(byHome)) {
		path, login := claudeHomeLabel(h, byHome[h], def), renewLogin(h)
		own := h != def
		used := own || len(byHome[h]) > 0 // a system login with no account isn't required
		if own {
			info, err := os.Stat(h)
			if err != nil {
				continue // its hooks check already says to run kovan setup
			}
			login = firstRun(h)
			if info.Mode().Perm()&0o077 != 0 {
				add(path, h+" can be read by other users and holds a login; chmod 700 it")
			}
			out = append(out, claudeLinkFindings(def, h)...)
		}
		st, ok := claudeLogin(g, h)
		switch {
		case !ok && used:
			add(path, "couldn't read the login of "+h+" (`claude auth status --json` gave no answer)")
		case !ok:
		case !st.LoggedIn:
			if used {
				add(path, h+" has no login, so its agents can't run and report no org; run once and log in: "+login)
			}
		default:
			if when, soon := st.ending(time.Now()); soon {
				add(path, fmt.Sprintf("the login of %s %s, and its agents' requests fail then; renew it: %s", h, when, renewLogin(h)))
			}
			if st.OrgID != "" {
				orgHomes[st.OrgID] = append(orgHomes[st.OrgID], h)
			}
		}
	}
	return orgHomes, out
}

// claudeOrgFindings flags two dirs logged in to one org.
func claudeOrgFindings(byHome, orgHomes map[string][]string) []config.Finding {
	var out []config.Finding
	def := mustDriver(agent.Claude).DefaultHome()
	for _, id := range slices.Sorted(maps.Keys(orgHomes)) {
		if len(orgHomes[id]) < 2 {
			continue
		}
		var labels []string
		for _, h := range orgHomes[id] {
			label := accountPaths(byHome[h])
			if len(byHome[h]) == 0 {
				label = claudeHomeLabel(h, nil, def)
			}
			labels = append(labels, label)
		}
		sort.Strings(labels)
		out = append(out, config.Finding{Path: strings.Join(labels, ", "),
			Note: "logged in to the same org " + id + ", so their sessions can't be told apart by org"})
	}
	return out
}

// claudeHomeLabel names a config dir in a finding: its accounts (an own home
// by its home key), or the system login for ~/.claude with no account on it.
func claudeHomeLabel(h string, names []string, def string) string {
	switch {
	case len(names) == 0:
		return "the default (system) login in " + h
	case h == def:
		return accountPaths(names)
	default:
		return "accounts." + names[0] + ".home"
	}
}

// accountPaths names accounts in a finding.
func accountPaths(names []string) string {
	return "accounts." + strings.Join(names, ", accounts.")
}

// claudeLinkFindings flags a shared entry of src that home lacks, holds as its
// own, or links somewhere else; each then drifts from ~/.claude's.
func claudeLinkFindings(src, home string) []config.Finding {
	var out []config.Finding
	for _, name := range claudeShared {
		want := filepath.Join(src, name)
		if _, err := os.Lstat(want); err != nil {
			continue
		}
		dst := filepath.Join(home, name)
		info, err := os.Lstat(dst)
		note := ""
		switch {
		case err != nil:
			note = "missing; run `kovan setup` to link it from " + src
		case info.Mode()&os.ModeSymlink == 0:
			note = "not a link to " + want + ", so it drifts from it; move it aside and run `kovan setup`"
		default:
			if target, _ := os.Readlink(dst); target != want {
				note = "links to " + target + ", not " + want
			}
		}
		if note != "" {
			out = append(out, config.Finding{Path: dst, Note: note})
		}
	}
	return out
}

// endingLogins names each login about to end, ~/.claude's included, with the
// command that renews it. A home not made yet has no login, so it is skipped
// without running claude.
func endingLogins(g *config.Global, now time.Time) []string {
	var out []string
	byHome := claudeAccountsByHome(g)
	if def := mustDriver(agent.Claude).DefaultHome(); byHome[def] == nil {
		byHome[def] = nil
	}
	for _, h := range slices.Sorted(maps.Keys(byHome)) {
		if _, err := os.Stat(h); err != nil {
			continue
		}
		st, ok := claudeLogin(g, h)
		if !ok || !st.LoggedIn {
			continue
		}
		if when, soon := st.ending(now); soon {
			who := strings.Join(byHome[h], ", ")
			if who == "" {
				who = "default (system)"
			}
			out = append(out, fmt.Sprintf("%s login %s; renew: %s", who, when, renewLogin(h)))
		}
	}
	return out
}
