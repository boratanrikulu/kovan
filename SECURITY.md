# Security

## Reporting

Email `me@bora.sh`, or use GitHub's private vulnerability reporting on this
repository. Best-effort response; this is a personal project. Only the latest
`main` is supported (0.x, no backports).

## How kovan handles logins

kovan can run each agent under a chosen account. An account is a home of the
agent CLI's own (a Claude Code config dir, `~/.claude` included, or a Codex
`CODEX_HOME`), logged in once by you, with the CLI's own login flow. kovan
never handles a credential: it sets the home for the agent's launch and
records only the account *name* in the session manifest. A launch under an
account first unsets the environment variables Claude Code would use ahead of
the home's login (the provider switches `CLAUDE_CODE_USE_BEDROCK`, `_VERTEX`,
`_FOUNDRY`, `_ANTHROPIC_AWS`, `_ANTHROPIC_GOOGLE_CLOUD` and `_MANTLE`,
`ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_API_KEY`, `CLAUDE_CODE_OAUTH_TOKEN`,
`ANTHROPIC_PROFILE`, `ANTHROPIC_FEDERATION_RULE_ID`), and an inherited
`CLAUDE_CONFIG_DIR` when the account's home is `~/.claude`. Configuration can
still win over the login: an `apiKeyHelper` or a credential in a settings
file's `env` (`~/.claude/settings.json` is linked into every home, so it
applies to every account; a repo's `.claude/settings.json` applies to its
agents), and an active Anthropic profile under `~/.config/anthropic`. The
account's own `env` is applied after the unsets, so a credential put there
wins, and lands in the launch command; `kovan doctor` flags it.

## What kovan touches on your machine

- `kovan setup` merges hook entries into `~/.claude/settings.json` (the file
  is backed up first; existing keys and hooks are preserved). The hooks call
  `kovan gate run` on Claude Code tool events.
- The hook resolves whether a session belongs to kovan and exits silently for
  every other Claude session. It never emits an `allow` decision, so it can
  loosen nothing; gates only escalate to `ask` (or `deny` for your own regex
  patterns).
- For a Claude account with a `home` other than `~/.claude`, `kovan setup`, `kovan init` and any
  launch on it make that dir, or tighten an existing one, to mode 0700, and
  link shared entries of `~/.claude` into it: `CLAUDE.md`, `settings.json`,
  `skills`, `agents`, `commands`, `plugins`, `projects` (creating
  `~/.claude/projects` if missing). The login stays per dir and is never
  linked. `kovan setup`, `kovan init` and `kovan doctor` run
  `claude auth status` in that dir (doctor in `~/.claude` too), with none of
  those variables in its environment, to read which org it is logged in to
  and when that login ends; the board does the same once as it starts, for
  homes that exist.
- `kovan setup`, `kovan init` and `kovan method link` symlink kovan's
  built-in skills (written from the binary to `~/.kovan/builtin/skills/`,
  never through a link placed there) into `~/.claude/skills/` and
  `~/.agents/skills/`. They replace only a link to this kovan home's copy
  or a link whose target is gone; any other entry of the same name is left
  alone.
- An agent started from another agent records it as its parent. Its method
  points at the parent's task docs, and its launch lets it read (not write)
  that dir, only when both run on one login: the same account and the same
  agent CLI.
- Everything else lives under `~/.kovan/` and the git worktrees kovan creates.

## What the gates are, and are not

The gates are a supervision layer for cooperative agents, not a sandbox. The
command matcher sees through common shapes (chains, subshells, quoting,
`sudo`/`env`/`bash -c` wrappers), but a shell alias or a `$VAR` binary
carries no command to recognize; that gap is documented. If you need a hard
security boundary against an adversarial process, use OS-level sandboxing.
kovan's gates assume the agent is not trying to deceive you.
