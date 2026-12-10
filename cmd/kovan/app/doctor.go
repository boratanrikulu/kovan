package app

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/boratanrikulu/kovan/internal/agent"
	"github.com/boratanrikulu/kovan/internal/config"
	"github.com/boratanrikulu/kovan/internal/mode"
	"github.com/boratanrikulu/kovan/internal/skills"
	"github.com/boratanrikulu/kovan/internal/taskdoc"
	"github.com/spf13/cobra"
)

var doctorCmd = &cobra.Command{
	Use:   "doctor",
	Short: "Check your config files against what this binary understands",
	Long: `Compares ~/.kovan/config.yaml (and, inside a repo, that repo's
~/.kovan/projects/<repo>/config.yaml) with the current binary: keys it no
longer reads, keys added since the file was written, and values it would
reject or silently ignore. It also checks the Claude accounts: two sharing one
config dir, a credential or config dir set through an account's env, each
home's mode and links, and each login (read with ` + "`claude auth status`" + `,
~/.claude's included): missing, ending within 10 days, or two dirs on one org.
Report only; the files are never modified. Exits 1 when something needs
attention.

With --sync the files are rewritten in place: template documentation is
refreshed, every line you set is kept exactly as written, and dead keys are
removed only after you confirm each one. A .bak sibling is written first.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		var decide func(config.Finding) bool
		if doctorSyncFlag {
			if !isTerminal(os.Stdin) || !isTerminal(os.Stdout) {
				return fmt.Errorf("doctor --sync is interactive; run it on a terminal")
			}
			decide = promptRemoval
		}
		clean, err := runDoctor(cmd.OutOrStdout(), decide)
		if err != nil {
			return err
		}
		if !clean {
			os.Exit(1)
		}
		return nil
	},
}

var doctorSyncFlag bool

func init() {
	doctorCmd.Flags().BoolVar(&doctorSyncFlag, "sync", false,
		"rewrite the files: refresh docs, keep your settings, confirm removals")
}

// stdinPrompts is shared across prompts so buffered input is not lost between
// questions.
var stdinPrompts = bufio.NewReader(os.Stdin)

// promptRemoval asks on the terminal whether one dead key should go. Default
// is no: an unanswered or mistyped prompt keeps the key.
func promptRemoval(f config.Finding) bool {
	fmt.Printf("remove %s (%s)? [y/N] ", f.Path, f.Note)
	line, _ := stdinPrompts.ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	}
	return false
}

// runDoctor reports on both config files; a non-nil decide also syncs them,
// asking decide about each dead key.
func runDoctor(w io.Writer, decide func(config.Finding) bool) (clean bool, err error) {
	home, err := config.Dir()
	if err != nil {
		return false, err
	}
	global, globalClean := doctorGlobal(w, home, decide)
	repoClean := doctorRepo(w, home, global, decide)
	return globalClean && repoClean, nil
}

// doctorGlobal reports on ~/.kovan/config.yaml and returns the loaded config
// for the repo checks that reference it (nil when it cannot be loaded).
func doctorGlobal(w io.Writer, home string, decide func(config.Finding) bool) (*config.Global, bool) {
	path := filepath.Join(home, "config.yaml")
	rep, data := checkFile(path, config.CheckGlobal)
	var global *config.Global
	if data != nil && rep.ParseErr == "" {
		if g, err := config.LoadGlobal(); err == nil {
			global = g
			rep.Values = append(rep.Values, globalValueFindings(g, home)...)
		}
	}
	printReport(w, path, rep)
	clean := reportClean(rep)
	if decide != nil {
		clean = syncStep(w, path, rep, data, config.SyncGlobal, config.CheckGlobal, decide)
	}
	return global, clean
}

func doctorRepo(w io.Writer, home string, global *config.Global, decide func(config.Finding) bool) bool {
	repo, err := openRepo()
	if err != nil {
		return true // not inside a repo: nothing to check
	}
	repoName := filepath.Base(repo.Root)
	path := config.RepoConfigPath(home, repoName)
	rep, data := checkFile(path, config.CheckRepo)
	if data != nil && rep.ParseErr == "" {
		if r, err := config.LoadRepo(home, repoName); err == nil {
			rep.Values = append(rep.Values, repoValueFindings(r, global, home)...)
		}
	}
	fmt.Fprintln(w)
	printReport(w, path, rep)
	clean := reportClean(rep)
	if decide != nil {
		clean = syncStep(w, path, rep, data, config.SyncRepo, config.CheckRepo, decide)
	}
	// a .kovan.yaml still sitting in the repo is dead weight: nothing reads it
	if legacy := filepath.Join(repo.Root, ".kovan.yaml"); statExists(legacy) {
		fmt.Fprintf(w, "  %s is no longer read; move its settings to %s\n", legacy, path)
		clean = false
	}
	return clean
}

func statExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// syncStep rewrites one config file: decide is asked about each dead key, the
// original is kept as a .bak sibling, and the merged file replaces it. The
// returned clean is the post-sync state; value problems survive a sync because
// user-set values are never changed.
func syncStep(w io.Writer, path string, rep *config.Report, data []byte,
	sync func([]byte, map[string]bool) []byte,
	recheck func([]byte) *config.Report,
	decide func(config.Finding) bool) bool {
	if rep.Missing || rep.ParseErr != "" {
		return reportClean(rep)
	}
	remove := map[string]bool{}
	if !rep.Pristine {
		asked := map[string]bool{}
		for _, f := range append(append([]config.Finding{}, rep.Dead...), rep.Stale...) {
			if asked[f.Path] {
				continue
			}
			asked[f.Path] = true
			remove[f.Path] = decide(f)
		}
	}
	out := sync(data, remove)
	if bytes.Equal(out, data) {
		// a clean report already said "ok"; only a declined removal leaves
		// something behind worth naming
		if !reportClean(rep) || len(rep.Stale) > 0 || len(rep.New) > 0 {
			fmt.Fprintln(w, "  nothing changed")
		}
		return reportClean(rep)
	}
	if err := writeWithBackup(path, data, out); err != nil {
		fmt.Fprintln(w, "  sync failed:", err)
		return false
	}
	fmt.Fprintf(w, "  synced (backup at %s.bak)\n", path)
	return reportClean(recheck(out)) && len(rep.Values) == 0
}

func writeWithBackup(path string, old, new []byte) error {
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	if err := os.WriteFile(path+".bak", old, mode); err != nil {
		return fmt.Errorf("write backup: %w", err)
	}
	if err := os.WriteFile(path, new, mode); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

func checkFile(path string, check func([]byte) *config.Report) (*config.Report, []byte) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return &config.Report{Missing: true}, nil
	}
	if err != nil {
		return &config.Report{ParseErr: err.Error()}, nil
	}
	return check(data), data
}

// reportClean is the exit-code rule: problems (unparseable file, dead active
// keys, bad values) fail; staleness (stale comments, new keys) only informs.
func reportClean(rep *config.Report) bool {
	return rep.ParseErr == "" && len(rep.Dead) == 0 && len(rep.Values) == 0
}

// globalValueFindings flags values the code would reject or silently ignore,
// mirroring the exact comparisons the consuming code makes.
func globalValueFindings(g *config.Global, home string) []config.Finding {
	var out []config.Finding
	add := func(path, note string) { out = append(out, config.Finding{Path: path, Note: note}) }
	if g.Runner != "tmux" {
		add(fmt.Sprintf("runner: %q", g.Runner), "unknown runner; only tmux is supported, agents will not start")
	}
	for _, gate := range []struct{ path, action string }{
		{"gates.push", g.Gates.Push},
		{"gates.read_only", g.Gates.ReadOnly},
		{"gates.write_paths", g.Gates.WritePaths},
		{"gates.spawn", g.Gates.Spawn},
		{"gates.default_branch.action", g.Gates.DefaultBranch.Action},
	} {
		if gate.action != "ask" && gate.action != "off" {
			add(fmt.Sprintf("%s: %q", gate.path, gate.action), `not "ask" or "off"; this silently disables the gate`)
		}
	}
	for i, p := range g.Gates.Patterns {
		if _, err := regexp.Compile(p.Match); err != nil {
			add(fmt.Sprintf("gates.patterns[%d].match: %q", i, p.Match), "invalid regexp; this pattern is silently skipped")
		}
		switch p.Action {
		case "", "ask", "deny", "off":
		default:
			add(fmt.Sprintf("gates.patterns[%d].action: %q", i, p.Action), `not "ask", "deny" or "off"; sent verbatim to the agent CLI, which rejects it`)
		}
	}
	if g.DefaultMode != "" {
		if _, err := mode.Load(home, g.DefaultMode); err != nil {
			add(fmt.Sprintf("default_mode: %q", g.DefaultMode), err.Error())
		}
	}
	for _, name := range unloadableModeDirs(home) {
		add("modes/"+name, "no prompt.md and no built-in of that name: the mode cannot load, "+
			"so it is not offered, and an agent already on it runs with its posture and write_paths unenforced")
	}
	out = append(out, modeDocFindings(home)...)
	if g.DefaultAccount != "" {
		if _, ok := g.Accounts[g.DefaultAccount]; !ok {
			add(fmt.Sprintf("default_account: %q", g.DefaultAccount), "not configured under accounts")
		}
	}
	for name, acct := range g.Accounts {
		if _, err := agent.For(acctAgent(acct)); err != nil {
			add(fmt.Sprintf("accounts.%s.agent: %q", name, acct.Agent), err.Error())
			continue
		}
		if err := checkAccount(g, acctAgent(acct), name); err != nil {
			add("accounts."+name+".home", err.Error())
		}
	}
	return append(out, agentFindings(g)...)
}

// agentFindings flags agent CLI settings the code would refuse at start: an
// unknown name, a binary that is not installed, and hooks `kovan setup` has
// not installed (without them the board shows no live state and no gate
// fires). It also flags Claude accounts set up so that their sessions report
// the wrong org (claudeHomeFindings).
func agentFindings(g *config.Global) []config.Finding {
	var out []config.Finding
	add := func(path, note string) { out = append(out, config.Finding{Path: path, Note: note}) }
	if _, err := agent.For(g.Agent); err != nil {
		add(fmt.Sprintf("agent: %q", g.Agent), err.Error())
	} else if !installed(g, g.Agent) {
		add(fmt.Sprintf("agent: %q", g.Agent), fmt.Sprintf("%s is not on PATH; agents will not start", agentBin(g, g.Agent)))
	}
	for name := range g.Agents {
		if _, err := agent.For(name); err != nil {
			add("agents."+name, err.Error())
		}
	}
	for name := range g.Monitor.Models {
		if _, err := agent.For(name); err != nil {
			add("monitor.models."+name, err.Error())
		}
	}
	for _, t := range hookTargets(g) {
		if !hooksInstalled(t.path, t.d) {
			add(t.path, fmt.Sprintf("kovan's %s hooks are missing or stale; run `kovan setup`", t.d.Name()))
		}
	}
	for _, name := range agent.Names() {
		for _, skill := range skills.Names() {
			path := filepath.Join(mustDriver(name).GlobalSkillsDir(), skill)
			if _, err := os.Stat(filepath.Join(path, "SKILL.md")); err != nil {
				add(path, fmt.Sprintf("kovan's built-in %s skill is not linked for %s; run `kovan setup`", skill, name))
			}
		}
	}
	return append(out, claudeHomeFindings(g)...)
}

// hooksPresent reports whether path holds a kovan hook for every event d needs,
// whatever binary it points at.
func hooksPresent(path string, d agent.Driver) bool {
	hooks, ok := hooksFileOf(path)
	if !ok {
		return false
	}
	for _, ev := range d.HookEvents() {
		groups, _ := hooks[ev].([]any)
		if !hasGateRun(groups) {
			return false
		}
	}
	return true
}

func hasGateRun(groups []any) bool {
	for _, g := range groups {
		gm, _ := g.(map[string]any)
		hs, _ := gm["hooks"].([]any)
		for _, h := range hs {
			hm, _ := h.(map[string]any)
			if cmd, _ := hm["command"].(string); isGateRun(cmd) {
				return true
			}
		}
	}
	return false
}

// hooksFileOf reads the hooks object of a CLI's hooks file.
func hooksFileOf(path string) (map[string]any, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	root := map[string]any{}
	if json.Unmarshal(data, &root) != nil {
		return nil, false
	}
	hooks, _ := root["hooks"].(map[string]any)
	return hooks, true
}

// hooksInstalled reports whether path already holds kovan's current hook for
// every event d needs.
func hooksInstalled(path string, d agent.Driver) bool {
	command, err := gateRunCommand(d)
	if err != nil {
		return false
	}
	hooks, ok := hooksFileOf(path)
	if !ok {
		return false
	}
	for _, ev := range d.HookEvents() {
		groups, _ := hooks[ev].([]any)
		if _, changed := ensureGateRun(groups, command); changed {
			return false
		}
	}
	return true
}

func repoValueFindings(r *config.Repo, global *config.Global, home string) []config.Finding {
	var out []config.Finding
	add := func(path, note string) { out = append(out, config.Finding{Path: path, Note: note}) }
	if r.Worktree.IDPattern != "" {
		if _, err := regexp.Compile(r.Worktree.IDPattern); err != nil {
			add(fmt.Sprintf("worktree.id_pattern: %q", r.Worktree.IDPattern), "invalid regexp; kovan start will refuse every typed id")
		}
	}
	if r.Agent != "" {
		if _, err := agent.For(r.Agent); err != nil {
			add(fmt.Sprintf("agent: %q", r.Agent), err.Error())
		}
	}
	if r.Mode != "" {
		if _, err := mode.Load(home, r.Mode); err != nil {
			add(fmt.Sprintf("mode: %q", r.Mode), err.Error())
		}
	}
	if r.Domain != "" {
		if _, err := os.Stat(filepath.Join(home, "method", "domains", r.Domain)); err != nil {
			add(fmt.Sprintf("domain: %q", r.Domain), "no ~/.kovan/method/domains/"+r.Domain+"; the domain layer silently contributes nothing")
		}
	}
	if r.Color != "" {
		if _, ok := rowTints[r.Color]; !ok {
			add(fmt.Sprintf("color: %q", r.Color), "not a palette color (red/orange/yellow/green/cyan/blue/magenta/grey); silently ignored")
		}
	}
	if r.Account != "" && global != nil {
		if _, ok := global.Accounts[r.Account]; !ok {
			add(fmt.Sprintf("account: %q", r.Account), "not configured in ~/.kovan/config.yaml accounts")
		}
	}
	return out
}

func printReport(w io.Writer, header string, rep *config.Report) {
	fmt.Fprintln(w, header)
	if rep.Missing {
		fmt.Fprintln(w, "  not present, defaults apply")
		return
	}
	if rep.ParseErr != "" {
		fmt.Fprintln(w, "  cannot parse:", rep.ParseErr)
		return
	}
	empty := true
	for _, sec := range []struct {
		title    string
		findings []config.Finding
	}{
		{"no longer read", rep.Dead},
		{"stale comments", rep.Stale},
		{"new since your config was written", rep.New},
		{"check values", rep.Values},
	} {
		if len(sec.findings) == 0 {
			continue
		}
		empty = false
		fmt.Fprintln(w, "  "+sec.title)
		for _, f := range sec.findings {
			if f.Note == "" {
				fmt.Fprintln(w, "    "+f.Path)
				continue
			}
			fmt.Fprintf(w, "    %-36s%s\n", f.Path, f.Note)
		}
	}
	if empty {
		fmt.Fprintln(w, "  ok — matches the current schema")
	}
}

// unloadableModeDirs names the directories under ~/.kovan/modes that look like a
// mode but cannot load: no prompt.md, and no built-in of that name to layer
// over. They are easy to create by dropping in a method.md alone, and the cost
// is quiet: the posture gates fail open for any agent already on that mode.
func unloadableModeDirs(home string) []string {
	entries, err := os.ReadDir(filepath.Join(home, "modes"))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := mode.Load(home, e.Name()); err != nil {
			out = append(out, e.Name())
		}
	}
	return out
}

// modeDocFindings flags a mode whose docs name a template that does not exist,
// builtin or under ~/.kovan/templates. Nothing catches this until an agent is
// started or edited, and the error then names an internal path.
func modeDocFindings(home string) []config.Finding {
	var out []config.Finding
	for _, name := range mode.List(home) {
		md, err := mode.Load(home, name)
		if err != nil {
			continue // already reported as an unloadable dir
		}
		for _, doc := range md.Docs {
			if _, err := taskdoc.Template(doc, filepath.Join(home, "templates")); err != nil {
				out = append(out, config.Finding{
					Path: "modes/" + name + " docs: " + doc,
					Note: "no such template, builtin or in ~/.kovan/templates; starting or editing an agent on this mode fails",
				})
			}
		}
	}
	return out
}
