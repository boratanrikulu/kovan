# Getting started

From zero to a board full of working agents. Five minutes, three commands of
setup, then it's daily-driver territory.

## Install

```sh
brew install boratanrikulu/tap/kovan               # macOS
sudo dpkg -i kovan_*_linux_amd64.deb           # Linux
```

Linux gets `.deb` / `.rpm` / `.apk` packages on the
[releases](https://github.com/boratanrikulu/kovan/releases) page.

`kovan --version` prints the version you run, and the board shows it at the
end of its header: a release tag such as `v0.4.0`, or `dev (<commit>)` for a
build from a checkout. With two installs on PATH (Homebrew and `go install`),
the first one wins, and the hooks call whichever one ran `kovan setup`.

Prerequisites on PATH: `git`, `tmux`, and an agent CLI: `claude` (Claude
Code), `codex` (Codex), or both. `agent:` in `~/.kovan/config.yaml` picks the
default; each agent can pick its own.
macOS additionally gets desktop notifications and clipboard-image paste in
the brief editor; Linux runs fine without both.

## Wire the hooks (once per machine)

```sh
kovan setup
```

This merges a single kovan hook into each agent CLI's hooks file (backed up
first, idempotent, your existing hooks and settings untouched):
`~/.claude/settings.json` for Claude Code (which a Claude account's home links
to; setup makes that home, see
[accounts](configuration.md#accounts)), and `hooks.json` in `~/.codex` and
in every Codex account's home when Codex is installed or has an account. The
hook is how the board knows what every agent is doing: it stamps live state
(`working` / `needs-you` / `idle`) into each agent's manifest and enforces
the gates. It resolves whether a session belongs to kovan and leaves every
other session alone. Setup also links kovan's built-in skills into
`~/.claude/skills` and `~/.agents/skills` (see
[method layers](configuration.md#method-layers)).

Codex runs a new hook only once you trust it: open `codex` once with that home
and approve kovan's hook in `/hooks`. Until then a Codex agent runs ungated
and the board can't see its state. `kovan doctor` reports hooks that are
missing.

## Onboard a repo

```sh
cd your-repo
kovan init
```

kovan does the boring half itself: scaffolds `~/.kovan` (a fully commented
`config.yaml`), writes a commented per-repo starter to
`~/.kovan/projects/<repo>/config.yaml` (the repo itself stays clean), and
installs the hooks if you skipped `setup`. Then it launches your default agent CLI in the
repo with one job: read your existing AI files (`CLAUDE.md`, `AGENTS.md`,
scattered rules) and propose how they split into layers, universal rules
into the global method, private per-repo notes into the kovan store, public
facts staying in the repo. It waits for your go before writing anything.

**No AI files in the repo yet?** Then there's nothing to sort. `kovan init`
just sets the repo's defaults in `~/.kovan/projects/<repo>/config.yaml` with
you (worktree naming, task dir, account, domain, mode). The one extra step
happens only the first time you ever run it, when your global method is
empty: it interviews you about how you work and writes your first method
files under `~/.kovan/method/global/`. After that, later repos skip straight
to the `config.yaml` defaults. No magic, nothing invented for you.

Have a repo whose rules you like? `kovan init --reference ../that-repo`
points the onboarding at it.

## Start your first agent

### From the cockpit (the main way)

Run bare `kovan`, press `n`.

<!-- TODO(bora): screenshot of the new-agent form, ideally with a pasted
[[image #1]] token visible in the brief. -->

The form: an `id` (leave blank, one is generated), a `title`, a project
picker, where it runs (a new workspace, this checkout, or a tab in an
existing workspace), the base branch, the task mode, the account, a row
color. Then the brief: what you actually want done, written inline.
`ctrl+v` pastes a clipboard image into it (macOS), `ctrl+f` expands it
full-screen, `ctrl+d` submits. The agent spawns in its own worktree and tmux
session and starts working immediately.

### From the CLI

```sh
kovan start ABC-1 "fix the flaky vfs test"
```

Same thing, except the brief opens in `$EDITOR`. Useful flags:

| flag | what it does |
|---|---|
| `--mode review` | task mode: `code` (default), `review`, `analyze`, `write` |
| `--agent codex` | the agent CLI: `claude` or `codex` (default: the repo's, then the global `agent:`) |
| `--account personal` | which account the agent runs under (one of that CLI's) |
| `--from origin/release` | base branch for the new worktree |
| `--quick` | skip the brief, run the title as the goal |
| `--brief handoff.md` | the brief from a file (`-` for stdin) instead of `$EDITOR`; refused for an id whose docs already hold another brief |
| `--in-place` | run in this checkout, no separate worktree |
| `--in ABC-1` | join ABC-1's workspace as a tab, sharing its branch |

The brief becomes `context.md` in a durable store at
`~/.kovan/projects/<repo>/works/<id>/`, next to the mode's docs (`spec.md`
and `test-plan.md` for code, `review.md` for review, and so on) and
`learnings.md`. That store outlives the worktree: remove the agent, the
notes stay.

The default `code` mode is spec-first: the agent reads the brief, writes its
plan to `spec.md`, then stops and asks you to review before touching code. A
wrong assumption dies in the spec, not in a diff.

### Starting related work from an agent

The agent that did the last task already holds the context the next one
needs. Ask it: "start a new agent for ABC-2, it builds on this". Its
`kovan-spawn` skill (shipped with kovan, linked by `kovan setup`) settles the
id, title, mode and base with you, writes `handoff-ABC-2.md` into its own task
docs (the goal, the decisions and why, what was ruled out, `file:line`
pinned to a commit, open questions), shows it to you with the command, and
runs `kovan start ABC-2 "<title>" --brief <handoff>` on your go. The `spawn`
gate asks once more before the new agent starts. The new agent records its
parent: the board lists it after the parent's workspace, in the parent's
family, with a `↳` before its ID, and when both run on one login (the same
account and agent CLI) its method points at the parent's task docs, which it
may read. Run from inside an agent's
worktree, `kovan start` still works on the repo itself (its config, and a
new worktree next to the main checkout).

## The board

<!-- TODO(bora): GIF of the board — a few agents, one flipping to needs-you,
entering it, detaching back. This is the money shot. -->

Bare `kovan` is the cockpit: every agent across every project, refreshed
every 1.5s. Columns: state, permission mode, task mode, account, id, repo,
age, workspace (branch), title. States: `working` (busy), `idle` (turn done,
waiting for input), `needs-you` (blocked on a decision, colored to pop),
`stopped` (session gone). Under the board sits the selected agent's
AI-written summary and a live peek of its terminal.

The keys that matter:

| key | action |
|---|---|
| `j`/`k`, hover | move (the peek and summary follow) |
| `enter`, double-click | open the agent's own TUI (Claude Code or Codex); detach returns here |
| `n` | new agent |
| `S` | the monitor page: every running agent with its full summary |
| `m` | the method inspector: the exact files an agent runs under |
| `c` | edit an agent (title, mode, agent CLI, account, color); a new agent CLI restarts it with a handoff note |
| `/` | filter, `tab` active/archived, `p` pin, `a` archive |
| `v` | choose and reorder the board's columns (kept across restarts) |
| `e` `s` `t` `w` | open editor / git GUI / terminal / task notes on the agent |
| `?` | the rest |

The mouse works everywhere it should: hover selects, the wheel scrolls the
list or the peek, clicking the header switches active/archived, clicks focus
form fields and pick options. Inside an agent's tmux session, `prefix k`
opens the same editor/merge/terminal/notes menu. An agent told to work in a
second repo runs `kovan worktree add <repo>`, and both the menu and the board
keys then offer each of its worktrees.

## The daily loop

Hand over the goal, walk away. When an agent hits a gate (a push, a commit
on main) or finishes its turn, the board flips to `needs-you` or `idle` and
macOS notifies you. Glance at the summary to see what it wants, `enter` to
drop in, say "go" or steer, `ctrl+b d` to detach. The board is where you
live; the agents are where the work happens.

Done with an agent?

```sh
kovan remove ABC-1     # kill the session, drop the worktree, keep the branch
```

Or archive it from the board (`a`, once it's stopped): worktree and docs
kept, row moved out of sight, restorable any time by opening it. `kovan
status` prints the same board as plain text for scripts and CI
(`--filter`, `--archived`).

## Next

- [configuration](configuration.md) — gates, accounts, modes, tmux options,
  every knob with its default
- [design](design.md) — how it all works underneath
