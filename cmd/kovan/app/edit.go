package app

import (
	"fmt"
	"slices"
	"strings"

	"github.com/boratanrikulu/kovan/internal/agent"
	"github.com/boratanrikulu/kovan/internal/config"
	"github.com/boratanrikulu/kovan/internal/mode"
	"github.com/boratanrikulu/kovan/internal/session"
	"github.com/boratanrikulu/kovan/internal/taskdoc"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// editAgent updates an existing agent's editable fields (title, task mode,
// agent CLI, account, and row color) on its manifest, then re-applies their
// side effects: it scaffolds any docs the new mode adds, and a new agent CLI
// switches the tab over now (see switchAgent). The opening prompt already
// fired at launch, so a mode change shapes the standing instructions (the
// method composed at the next launch), not that first turn; the account takes
// effect on the next wake (its home and env are set at launch). Structural fields
// (id, branch, base, repo) are not editable. The warning is a switch's: set
// when the new CLI has no kovan hooks.
func editAgent(tmux, title, modeFlag, agentName, account, color string) (id, warning string, err error) {
	man, err := session.ReadByTmux(tmux)
	if err != nil {
		return "", "", fmt.Errorf("read agent: %w", err)
	}
	global, err := config.LoadGlobal()
	if err != nil {
		return "", "", err
	}
	home, err := config.Dir()
	if err != nil {
		return "", "", err
	}
	repoCfg, err := config.LoadRepo(home, man.Repo)
	if err != nil {
		return "", "", err
	}
	switching := agentName != "" && mustDriver(agentName).Name() != mustDriver(man.Agent).Name()
	// Validate before writing anything, so an unusable account or a switch that
	// cannot happen fails without half-applying the edit.
	if switching {
		if _, err := checkSwitch(global, agentName, account); err != nil {
			return "", "", err
		}
	} else if err := checkAccount(global, man.Agent, account); err != nil {
		return "", "", err
	}
	taskMode, err := mode.Load(home, modeFlag)
	if err != nil {
		return "", "", err
	}

	if err := session.Update(tmux, func(fresh *session.Manifest) error {
		fresh.Title, fresh.TaskMode, fresh.Color = title, taskMode.Name, color
		if !switching {
			fresh.Account = account
		}
		*man = *fresh
		return nil
	}); err != nil {
		return "", "", err
	}

	taskAbs := taskDocsDir(home, man.Repo, repoCfg.Task.Dir, man.ID)
	if err := taskdoc.Scaffold(taskAbs, man.ID, title, repoCfg.Task.Token, templatesDir(), taskMode.Docs); err != nil {
		return "", "", err
	}
	if switching {
		run, err := newRunner(global.Runner)
		if err != nil {
			return "", "", err
		}
		if warning, err = switchAgent(man, global, run, agentName, account); err != nil {
			return "", "", fmt.Errorf("switch to %s: %w", agentName, err)
		}
	}
	return man.ID, warning, nil
}

// editModel is the board's edit modal: the agent's title (free text), task mode,
// account, and row color, pre-filled from the selected row. id/branch/base are fixed.
type editModel struct {
	id       string
	repo     string
	tmux     string
	title    textinput.Model
	modes    []string
	mode     int
	agents   []string // every known agent CLI
	agent    int
	current  string   // the agent CLI the tab runs now
	accounts []string // the selected agent CLI's accounts
	account  int
	origAcct string // the tab's account, preselected while it fits the agent
	colors   []string
	color    int
	focus    int // 0 title, 1 mode, 2 agent, then account (when the agent has any), color last
}

// newEditForm builds the edit modal pre-filled from the selected board row.
func newEditForm(row boardRow) editModel {
	title := textinput.New()
	title.SetValue(row.Title)
	title.Focus()
	e := editModel{id: row.ID, repo: row.Repo, tmux: row.Tmux, title: title}
	if home, err := config.Dir(); err == nil {
		e.modes = mode.List(home)
		// An agent can carry a mode the list no longer offers, e.g. its directory
		// lost its prompt.md. Keep it as the current pick instead of falling back
		// to the first entry, which would rewrite the agent's mode on a save the
		// user made for some other field.
		if row.Mode != "" && !slices.Contains(e.modes, row.Mode) {
			e.modes = append([]string{row.Mode}, e.modes...)
		}
		e.mode = indexOf(e.modes, row.Mode)
	}
	e.current, e.origAcct = mustDriver(row.Agent).Name(), row.Account
	e.agents = agent.Names()
	e.agent = indexOf(e.agents, e.current)
	e.refilterAccounts()
	e.colors = append([]string{"none"}, rowTintNames...)
	if row.Color != "" {
		e.color = indexOf(e.colors, row.Color)
	}
	return e
}

// refilterAccounts lists the selected agent CLI's accounts, keeping the tab's
// own account selected when it belongs to that CLI.
func (e *editModel) refilterAccounts() {
	e.accounts, e.account = nil, 0
	g, err := config.LoadGlobal()
	if err != nil {
		return
	}
	e.accounts = accountsFor(g, e.selectedAgent())
	e.account = indexOf(e.accounts, e.origAcct)
}

func (e editModel) total() int {
	n := 4 // title + mode + agent + color
	if len(e.accounts) > 0 {
		n++
	}
	return n
}

func (e editModel) onTitle() bool { return e.focus == 0 }
func (e editModel) onMode() bool  { return e.focus == 1 }
func (e editModel) onAgent() bool { return e.focus == 2 }
func (e editModel) onAccount() bool {
	return len(e.accounts) > 0 && e.focus == 3
}

func (e editModel) selectedAgent() string {
	if len(e.agents) == 0 {
		return e.current
	}
	return e.agents[e.agent]
}

// switching reports whether saving moves the tab to another agent CLI.
func (e editModel) switching() bool { return e.selectedAgent() != e.current }
func (e editModel) onColor() bool   { return e.focus == e.total()-1 }

func (e editModel) selectedMode() string {
	if len(e.modes) == 0 {
		return ""
	}
	return e.modes[e.mode]
}

func (e editModel) selectedAccount() string {
	if len(e.accounts) == 0 {
		return ""
	}
	return accountValue(e.accounts[e.account])
}

// selectedColor is the manifest value: the palette name, or "" for none.
func (e editModel) selectedColor() string {
	if len(e.colors) == 0 || e.colors[e.color] == "none" {
		return ""
	}
	return e.colors[e.color]
}

func (e *editModel) setFocus(i int) {
	n := e.total()
	e.focus = (i%n + n) % n
	if e.onTitle() {
		e.title.Focus()
	} else {
		e.title.Blur()
	}
}

func (e editModel) update(msg tea.Msg) (editModel, tea.Cmd) {
	if key, ok := msg.(tea.KeyMsg); ok {
		switch key.String() {
		case "tab":
			e.setFocus(e.focus + 1)
			return e, nil
		case "shift+tab":
			e.setFocus(e.focus - 1)
			return e, nil
		}
		if e.onMode() && len(e.modes) > 0 {
			switch key.String() {
			case "left", "h":
				e.mode = (e.mode - 1 + len(e.modes)) % len(e.modes)
			case "right", "l":
				e.mode = (e.mode + 1) % len(e.modes)
			}
			return e, nil
		}
		if e.onAgent() && len(e.agents) > 0 {
			switch key.String() {
			case "left", "h":
				e.agent = (e.agent - 1 + len(e.agents)) % len(e.agents)
			case "right", "l":
				e.agent = (e.agent + 1) % len(e.agents)
			default:
				return e, nil
			}
			e.refilterAccounts()
			return e, nil
		}
		if e.onAccount() {
			switch key.String() {
			case "left", "h":
				e.account = (e.account - 1 + len(e.accounts)) % len(e.accounts)
			case "right", "l":
				e.account = (e.account + 1) % len(e.accounts)
			}
			return e, nil
		}
		if e.onColor() && len(e.colors) > 0 {
			switch key.String() {
			case "left", "h":
				e.color = (e.color - 1 + len(e.colors)) % len(e.colors)
			case "right", "l":
				e.color = (e.color + 1) % len(e.colors)
			}
			return e, nil
		}
	}
	if e.onTitle() {
		var cmd tea.Cmd
		e.title, cmd = e.title.Update(msg)
		return e, cmd
	}
	return e, nil
}

func (e editModel) view(status string) string {
	head := "edit " + e.id
	if e.repo != "" {
		head += " · " + e.repo
	}
	lines := []string{
		brandHeader(head),
		dimStyle.Render("change the title, mode, agent, account, or color; account applies on the next wake"),
		"",
		dimStyle.Render("title"), e.title.View(), "",
	}
	if len(e.modes) > 0 {
		lines = append(lines, dimStyle.Render("mode"), cycler(e.modes[e.mode], e.onMode()), "")
	}
	if len(e.agents) > 0 {
		label := e.selectedAgent()
		if g, err := config.LoadGlobal(); err == nil {
			label = agentLabel(g, label)
		}
		lines = append(lines, dimStyle.Render("agent"), cycler(label, e.onAgent()))
		if e.switching() {
			lines = append(lines, dimStyle.Render("  saving restarts it under "+e.selectedAgent()+": the conversation stays with "+e.current+", a handoff note carries it over"))
		}
		lines = append(lines, "")
	}
	if len(e.accounts) > 0 {
		lines = append(lines, dimStyle.Render("account"), cycler(e.accounts[e.account], e.onAccount()), "")
	}
	lines = append(lines, dimStyle.Render("color"), colorCycler(e.colors[e.color], e.onColor()), "")
	lines = append(lines, status, dimStyle.Render("ctrl+d save · tab next · esc cancel"))
	return strings.Join(lines, "\n")
}

// cycler renders a left/right-selectable value, emphasized when focused.
func cycler(value string, focused bool) string {
	if focused {
		return cursorStyle.Render("‹ "+value+" ›") + dimStyle.Render("   ←/→")
	}
	return "  " + value
}

// colorCycler is the cycler for the color field: the name is previewed with
// the stripe the row will carry.
func colorCycler(name string, focused bool) string {
	chip := colorPreview(name)
	if focused {
		return cursorStyle.Render("‹ ") + chip + cursorStyle.Render(" ›") + dimStyle.Render("   ←/→")
	}
	return "  " + chip
}
