---
name: kovan-spawn
description: Start a new kovan agent for related work, briefed with a handoff written from this session. Use when the user asks to start or spawn a new agent, task or ticket that builds on the current work, so the context does not have to be explained again.
---

# Start a related kovan agent

The new agent starts cold. The handoff you write from this session becomes its brief, so the
user does not repeat the context. Start an agent only when the user asks for one.

## 1. Settle the details

Ask the user for what they did not give:

- **id**: the ticket or task id. Never invent a ticket id.
- **title**: a short label; it names the board row and the branch.
- **repo**: this one by default. For another repo, run the start from that repo's checkout
  (the `repo_root` of its agents in `~/.kovan/sessions/*.yaml` names it).
- **mode**: the repo's default, unless the work is a review, an analysis or writing
  (`--mode review|analyze|write`).
- **base**: the repo's default branch, unless the new work builds on this branch; then
  `--from <this branch>`. If the new agent needs work that is not committed yet, ask the user
  before committing it.
- **account**: the one the user names, else the target repo's: `account:` in
  `~/.kovan/projects/<repo>/config.yaml`, else `default_account` in `~/.kovan/config.yaml`.
  Put it in the command as `--account <name>` (leave the flag out only when there is none), so
  the user's go and the gate both show it. Yours is the ACCOUNT column of your id in
  `kovan status`. If the two differ, say so: the handoff carries this task's context to the
  other account, so leave this task's docs out of it and ask the user what may go in.

## 2. Write the handoff

Write `handoff-<new-id>.md` next to your own brief (`context.md`, in this task's docs). In a
session with no task docs, ask the user where to put it. It is the new agent's whole brief, so
it has to stand alone:

- the goal, in a few sentences;
- the decisions made so far, each with its reason;
- what was tried or ruled out, and why;
- `file:line` pointers, pinned to a commit (`git rev-parse --short HEAD`);
- the open questions the new agent must settle with the user;
- the tests or checks it should expect to run;
- absolute paths to the sources it should read, and this task's docs when both run under the
  same account.

Leave out what the new agent will not need.

## 3. Get the go, then start

Show the user the handoff and the command, and wait for their explicit go:

    kovan start <id> "<title>" --brief <absolute path of the handoff> [--account <name>] [--mode <mode>] [--from <branch>]

Inside a kovan agent, kovan's spawn gate then asks the user once more, unless they turned it
off. Under Codex the command is denied first: tell the user, and run it again once they reply
with `kovan-allow`. The gate is a second check, never the go. If the command fails because your
sandbox won't let it write outside your workspace, give the user the command to run themselves.

Inside a kovan agent, kovan also records this agent as the new one's parent: the board lists
the new agent in this one's family and, when both run under the same account and CLI, its
method points at this task's docs, which it may read.

If kovan says the id already has a brief, tell the user and leave that brief alone.

## 4. Report

Tell the user the new id, the account it runs under, and how to reach it: `kovan open <id>`, or
the board. Do not start the new agent's work in this session; it has its own.
