# sbxwrap

A launcher for [Docker Sandboxes](https://docs.docker.com/ai/sandboxes/)
(`sbx`). `sbxwrap claude`, `sbxwrap codex` and `sbxwrap opencode` find the
sandbox bound to the current directory, create it when it is missing, and
attach. Around that it adds what sbx leaves to the user:

- an egress allowlist per sandbox, shipped as [kits](#kits) on top of a
  deny-all global policy ([Network policy](#network-policy));
- `--recreate`, which rebuilds a sandbox and
  [carries over](#what---recreate-carries-over) the agent's state, the hosts
  allowed by hand and the registered secrets;
- the host's Claude Code IDE plugin bridged into the sandbox
  ([IDE integration](#ide-integration-jetbrains--vs-code));
- sandboxes per branch ([`--worktree`](#per-branch-sandboxes---worktree)) and
  across repositories ([`--workspaces`](#multiple-workspaces));
- a sandboxed agent that can ask [hui](https://github.com/akiym/hui) to start
  further ones, each approved by you ([`--hui`](#starting-workers-through-hui---hui));
- `exec`, `policy`, `mcp`, `secret` and `update` for the sandbox of the
  current directory, without looking up its name;
- `du` and `backup` across all sandboxes: what each costs on disk, and the
  agents' logs saved before a sandbox is removed.

Template images, extra kits and setup hooks are not built in: they come from a
[profile](#profile), a directory read at run time, and sbxwrap works without
one.

sbxwrap is one of the commands of
[akitools](https://github.com/akiym/akitools), a single binary that runs each
command by the name it is called under. This is a personal tool, published as
it is. It is developed and used on macOS
and also run on linux/amd64; Windows is untested. sbx changes quickly and part
of what sbxwrap relies on is observed behaviour rather than documented
([`docs/sbx.md`](docs/sbx.md)), so a new sbx release can break it.

## Requirements

- `sbx` >= 0.53.0, for the `sbx df` behind `sbxwrap du` (last used with
  0.55.0). The kits are schema v3, and from 0.51 on sbx resolves
  `claude`, `codex` and `opencode` to published v3 kits
  (`docker.io/sbx/<agent>`), which cannot be combined with v1/v2 kits
- Go >= 1.27, to build
- Docker, only to build a profile's template images (`sbxwrap templates`)
- Optional: [ghtkn](https://github.com/suzuki-shunsuke/ghtkn) or the 1Password
  CLI (`op`) for [`sbxwrap secret`](#secrets-for-this-directory-sbxwrap-secret),
  and the Claude Code plugin of a JetBrains IDE or VS Code for the
  [IDE integration](#ide-integration-jetbrains--vs-code)

## Setup

1. Build the launcher:

   ```bash
   make build      # at the root of akitools: bin/darwin-arm64/akitools
   make build-all  # the same, plus bin/linux-amd64/akitools
   ```

   Both leave a `sbxwrap` symlink beside the binary, which runs it as
   `akitools sbxwrap`. For another platform, `go build -o sbxwrap .` at the
   root gives a binary that does the same under that name.

   The built-in kits (`internal/assets/kits/`) are embedded into the binary
   and unpacked into
   `<user cache dir>/sbxwrap/assets/<digest>` at launch, so the launcher works
   from anywhere — but editing a built-in kit only takes effect after a
   rebuild. A profile's kits are read from the profile directory instead; see
   [Profile](#profile).

2. Initialize the global network policy to deny-all (one-time; egress is
   granted per sandbox by the kits):

   ```bash
   sbx policy init deny-all
   ```

   If a global policy already exists, clear it first with `sbx policy reset`.

3. Put the directory holding `sbxwrap` on your `PATH`, then launch an agent
   from any project directory:

   ```bash
   sbxwrap claude
   sbxwrap codex
   sbxwrap opencode
   ```

   The launcher reuses the sandbox bound to the current directory and agent,
   creating one when missing. Without a [profile](#profile) that sandbox comes
   from sbx's own template for the agent (no `--template`, no `--pull never`)
   plus the built-in kits; a profile can name its own template image and add
   kits. Remaining arguments are passed through to the agent.

   For codex and opencode, `-r [id]` / `--resume [id]` is translated into that
   agent's own way of resuming a session: `codex resume [id]`, or
   `opencode -c` (no id) / `opencode -s id`. For claude, `-r` is not touched
   and works as claude's own flag. Resuming is for interactive sessions only;
   with codex and opencode it cannot be combined with the agent's own
   subcommands.

## Security notes

The isolation is sbx's: the sandbox boundary, the egress proxy and the
credential injection are all its work, and sbxwrap only decides what to ask of
it. Some of those decisions trade isolation for convenience:

- **The egress allowlist is broad.** `network-balanced` reproduces sbx's
  balanced policy: package registries, code hosting, cloud providers. An agent
  can send what it reads to any of those hosts. Trim the kit and rebuild for
  something stricter.
- **The kits add to the global policy.** They are an allowlist only on top of
  `sbx policy init deny-all` ([Setup](#setup)); under a more permissive global
  policy they restrict nothing.
- **A profile is trusted.** Its kits grant egress and write settings, and its
  hooks run in the sandbox on every launch. Keep it out of the directories you
  mount; sbxwrap warns when it is [inside a workspace](#profile-inside-a-workspace).
- **`--worktree` mounts the whole repository read-write**, not just the
  worktree, so agents on different branches can reach each other's trees
  ([Per-branch sandboxes](#per-branch-sandboxes---worktree)).
- **An agent can write its workspace's `.git`**, hooks and config included,
  and git runs what they name. sbxwrap's own git calls on the host switch
  hooks, `core.fsmonitor` and the repository's own filters off, which does not
  cover every setting git acts on (a partial clone's remote, for one), nor the
  git you run there yourself.
- **`--no-prompt allow`** removes the last confirmation Claude Code keeps in
  bypass mode ([`--no-prompt`](#permission-prompts-that-survive-bypass-mode---no-prompt)).
- **The IDE bridge reaches out of the sandbox on purpose.** A claude sandbox
  may connect to ten fixed ports on the host's loopback (52581–52590), where
  sbxwrap relays to the IDE plugin for the length of the session. The relay
  asks for a per-session token, but an agent in that sandbox can use whatever
  the plugin offers ([IDE integration](#ide-integration-jetbrains--vs-code)).
- **`--hui` lets an agent ask for other agents.** The endpoint takes only that
  one request, and hui asks you about each. A worker runs in the sandbox its
  directory already has, with that sandbox's secrets and network rules, so
  `--hui-allow ../web` lends the session what `web`'s sandbox may do
  ([Starting workers through hui](#starting-workers-through-hui---hui)).
- **The host's git identity is copied in.** `user.name` and `user.email` of
  the primary workspace are written into the sandbox
  ([Git identity](#git-identity)).
- **A ghtkn token is readable by any process of yours** on macOS, which is why
  the default secret is one that can only read public data
  ([Public reads with ghtkn](#public-reads-with-ghtkn)).

## One-off commands (`sbxwrap exec`)

`sbxwrap exec` runs a command in the sandbox bound to the current directory,
resolving it by agent order (claude, then codex, then opencode — first
match wins):

```bash
sbxwrap exec ls -la      # → sbx exec <sandbox> -- ls -la
sbxwrap exec             # → sbx exec -it <sandbox> -- bash -l (interactive shell)
```

Everything after `exec` is passed through untouched, and the process is
replaced by `sbx exec`, so interactive commands, signals, and exit codes
behave as if sbx had been invoked directly. When no sandbox exists for the
directory it fails rather than creating one.

## Network policy for this directory (`sbxwrap policy`)

`sbxwrap policy` runs `sbx policy` scoped to the sandbox bound to the current
directory (resolved as for `sbxwrap exec`), so you never have to look up the
sandbox name. The name is slotted in wherever the sbx subcommand expects it:

```bash
sbxwrap policy allow network api.example.test     # → sbx policy allow network --sandbox <sandbox> api.example.test
sbxwrap policy rm network --resource api.example.test
sbxwrap policy ls --wide                          # → sbx policy ls <sandbox> --wide
sbxwrap policy log                                # → sbx policy log <sandbox>
sbxwrap policy approval ls                        # → sbx policy approval ls (no sandbox scope)
```

`allow`, `deny` and `rm` get `--sandbox` (unless you pass one yourself); `ls`
and `log` get the positional; everything else is passed through unchanged.
The process is replaced by `sbx`, as with `sbxwrap exec`.

## MCP servers for this directory (`sbxwrap mcp`)

sbx keeps three steps apart when an agent is to use an MCP server: `sbx mcp
add` registers it on the host, `sbx mcp load --sandbox` attaches it to a
running sandbox's gateway, and the sandbox still needs a network allow rule
to reach it. `sbxwrap mcp` does all three for the sandbox bound to the
current directory (resolved as for `sbxwrap exec`):

```bash
sbxwrap mcp add burp --url http://127.0.0.1:9876/mcp   # register, allow localhost:9876, load
sbxwrap mcp load burp                                  # a server registered earlier, or after --recreate
sbxwrap mcp ls                                         # → sbx mcp ls (passed through)
```

`add <name> [flags]` runs `sbx mcp add` with the flags untouched (it keeps
the terminal, since a remote server may start an OAuth flow) and then does
what `load` does. `load <name>` reads the server's URL from `sbx mcp
inspect`, allows its host for the sandbox, and runs `sbx mcp load`. A server
on this machine (`127.0.0.1`, `localhost`, `::1`, `host.docker.internal`) is
allowed as `localhost:<port>`, which is how the proxy sees the host's
loopback; any other host as `<host>:<port>`. A stdio server (`--command`)
runs on the host and gets no rule. A rule the sandbox already has is not
added twice. Everything else (`ls`, `rm`, `inspect`, `auth`, or `load` with
your own `--sandbox`) is passed through to `sbx mcp` unchanged.

The allow rule survives `--recreate` like any manual rule (see Network
policy), but sbx does not carry the loaded server over, so run `sbxwrap mcp
load <name>` again in the new sandbox. `add` for a name that is already
registered fails as it does in sbx; use `load` then.

## Secrets for this directory (`sbxwrap secret`)

`sbxwrap secret` registers a GitHub token for the sandbox bound to the
current directory (the first matching sandbox, as for `sbxwrap exec`).
sbxwrap never handles the token: it registers a *source* with `sbx secret
set github --sandbox <sandbox>`, and sbx resolves it on the host whenever
the sandbox reaches GitHub. Inside the sandbox `GH_TOKEN` holds a
placeholder and the proxy writes the real token into requests to
`api.github.com`, `github.com`, `raw.githubusercontent.com` and the other
hosts of sbx's github service, git included.

```bash
sbxwrap secret github                                            # public reads, via ghtkn, never asks
sbxwrap secret github --ref op://Personal/proj-x-github/token    # a project token from 1Password, op asks on every use
sbxwrap secret github --ref op://Personal/proj-x-github/token --refresh 10m   # op asks at most every 10 minutes
sbxwrap secret github --rm
```

| source                  | sbx registration                                                              |
|-------------------------|-------------------------------------------------------------------------------|
| default (`github`)      | `--command "'<abs path>/ghtkn' get -m 10m" --refresh 10m`                     |
| `--ref <ref>`           | `--ref <ref> --refresh <--refresh, default on-demand>`                        |

### Public reads with ghtkn

[ghtkn](https://github.com/suzuki-shunsuke/ghtkn) issues 8-hour GitHub App
user tokens. With an app that has no permissions, the token can only read
public repositories, which is all an agent researching public code needs
and lifts the unauthenticated rate limit to 5000/h. One-time setup on the
host:

1. `brew install suzuki-shunsuke/ghtkn/ghtkn --cask`
2. [Create a GitHub App](https://github.com/settings/apps/new?url=https://github.com/suzuki-shunsuke/ghtkn&device_flow_enabled=true&webhook_active=false&public=false)
   with Device Flow enabled, no webhook, every permission at "No access",
   "Only on this account", installed nowhere, and no client secret or
   private key.
3. `ghtkn init`, then put the app in `~/.config/ghtkn/ghtkn.yaml` (the
   first app is the default, which is what sbxwrap uses):

   ```yaml
   apps:
     - name: you/public-read
       client_id: <the app's Client ID>
   ```

4. `ghtkn auth` (approve in the browser).

With the default keyring backend a token is not refreshed: eight hours
after `ghtkn auth`, sbx can no longer resolve it, and `gh` in the sandbox
answers **401 Bad credentials** (the placeholder in `GH_TOKEN` goes out
unreplaced). Run `ghtkn auth` on the host again; sbx picks the new token up
within ten minutes. On macOS the keyring backend stores the token through
`/usr/bin/security`, so any process of yours can read it without a prompt;
that is acceptable only because the token can do nothing but read public
data, for at most eight hours.

### Project tokens from 1Password

For a sandbox that should write to a private repository, issue a
fine-grained personal access token limited to that repository, keep it in
1Password, and register it with `--ref`. sbx runs `op read` on the host
when the sandbox uses it, so 1Password asks for Touch ID: on every request
by default, or once per `--refresh` period. Registering asks once as well,
since sbx checks the reference.

### Recreate

`sbx rm` removes a sandbox's secrets with it, and `sbx secret ls` does not
show a service secret's source. sbxwrap therefore records what it
registered in `$XDG_CONFIG_HOME/sbxwrap/secrets.json` (references only,
never a value), and `--recreate` registers the recorded secrets that the
old sandbox still had on the new one, without resolving them, so op does
not ask during the launch. A secret sbx holds but sbxwrap did not register
(set with `sbx secret set`, say) is reported, not carried over. If that fails
the launch goes on with a warning naming the `sbxwrap secret` command to run.

After `--rm`, `GH_TOKEN` keeps its placeholder, so `gh` in that sandbox
answers 401 until a secret is registered again.

## Updating the agent in place (`sbxwrap update`)

`sbxwrap update` runs each agent's own self-update command in the sandboxes
bound to the current directory — every agent that has one, not just the
first match:

| agent    | runs                                                     |
|----------|----------------------------------------------------------|
| claude   | `sbx exec <sandbox> -- claude update`                    |
| codex    | `sbx exec <sandbox> -- env SBX_ALLOW_NPM=1 codex update` |
| opencode | `sbx exec <sandbox> -- opencode upgrade`                 |

codex's self-update is `npm install -g`. A profile may ship an npm wrapper
that refuses to run unless `SBX_ALLOW_NPM` is set, hence the `env` prefix;
without such a wrapper the variable is inert.

The launcher also runs the same command right after creating a sandbox
and before attaching to a stopped one (which is how a `--recreate`d sandbox
catches up on its first launch), so that
the agent is current whatever version the template image was built with. A
running sandbox is left alone, since it may be serving a session in another
window. A failure there is reported and the
launch goes on with the installed version; `sbxwrap update` catches it up
later. A stopped sandbox is started by `sbx exec`. Each sandbox is
attempted even if an earlier one fails, and the exit status is non-zero if
any did.

## Host disk usage per sandbox (`sbxwrap du`)

Shows how much host disk each sandbox occupies, stopped ones included:

```console
$ sbxwrap du
NAME            STATUS    ROOTFS  VOLUMES     TOTAL
claude-website  running    19.5G     5.1G     24.6G
claude-api      running    19.1G     4.0G     23.1G
images (templates, kits)                      11.8G
total                                         59.5G
```

- `ROOTFS` is the sandbox's writable root layer, `VOLUMES` its kit volumes
  (`~/.claude/{projects,sessions,todos,shell-snapshots,statsig}` for claude),
  `images` the template and kit images, which no single sandbox owns.
- Sizes are allocated bytes (what `du` reports), not the fixed apparent
  sizes of the sparse disk images.
- Nothing is started, but the sbx daemon has to be running.

The numbers are `sbx df`'s. `sbx df --verbose` lists the same containers and
volumes in separate tables (85 volume rows for 29 sandboxes on one host);
`sbxwrap du` adds each sandbox's volumes to its row, matching them by name.
See `docs/sbx.md` for the output this reads.

## Backing up agent logs (`sbxwrap backup`)

Removing a sandbox takes the agent's conversation logs with it. `sbxwrap
backup` copies them to the host first, then offers to remove the sandboxes it
backed up:

```console
$ sbxwrap backup
  claude/projects/-Users-you-src-api/11111111-2222-3333-4444-555555555555.jsonl
saved 1 files to ~/.local/share/akitools/sbx-backup
The following stopped sandboxes will be removed:
  claude-api
Do you want to continue? [y/N]:
```

- Without arguments it takes every stopped sandbox, not only the current
  directory's; `sbxwrap backup <sandbox>...` names them instead.
- `--keep` backs up without offering the removal. `--all` includes running
  sandboxes, which are backed up but never removed; their codex and opencode
  logs may be stale, as those reach the disk image when the sandbox stops.
- Saved are Claude Code's `~/.claude/projects`, Codex's `~/.codex/sessions`
  and the opencode database, under `claude/`, `codex/` and `opencode/` of
  `$XDG_DATA_HOME/akitools/sbx-backup` (`~/.local/share/...` by default).
  Files are merged into what earlier runs saved and are readable by the
  owner only: they hold whatever the sessions touched.
- Codex and opencode logs cannot be attributed to a sandbox, so they are
  saved for all sandboxes on every run.
- Nothing is started: the logs are read from the sandboxes' ext4 images on
  the host. This reads sbx's storage under `~/Library/Application Support`
  and so works on macOS only.
- The removal is skipped when stdin is not a terminal or a snapshot could
  not be read.

## Permission prompts that survive bypass mode (`--no-prompt`)

Claude Code in `bypassPermissions` mode (which a profile's managed settings
can turn on) still stops to ask before a dangerous `rm` and a few protected
writes. `--no-prompt` settles those for one session, either way:

```bash
sbxwrap claude --no-prompt allow   # dangerous rm runs without asking
sbxwrap claude --no-prompt deny    # whatever would have asked is refused instead
```

| Mode | What sbxwrap passes | Effect |
|---|---|---|
| `allow` | `sbx run --env CLAUDE_CODE_EVEN_MORE_DANGEROUSLY_SKIP_PERMISSIONS=1` | lifts the dangerous-`rm` check; Claude Code says so at startup |
| `deny` | `--settings '{"permissions":{"denyInsteadOfPrompting":true}}'` to claude | a prompt becomes a refusal the agent has to work around |

Without the flag nothing changes. It applies to the session being attached,
needs no recreate, and is claude-only — the other agents refuse it.

`allow` goes through the environment because Claude Code reads that variable
from its own process environment only; the same name in a settings `env`
block is ignored. Claude Code also disregards it when a Bash/Edit/Write
`ask` or `deny` rule, a `PermissionRequest` hook or
`blockReadsOutsideWorkingDirectories` is in play, and reports at startup which
way it went.

## Remote Control (`--rc`)

Claude Code's Remote Control relays a session to claude.ai and the mobile
app. Inside a sandbox it needs two things arranged, and a launch that asks
for it has sbxwrap arrange them:

```bash
sbxwrap claude --rc                 # short for claude's own --remote-control
sbxwrap claude --remote-control work
sbxwrap claude remote-control       # server mode
```

`--rc [name]` is rewritten to `--remote-control [name]`; either way the flag
reaches claude, which is what turns Remote Control on. Before attaching,
sbxwrap:

- reads the host's `claude.remoteControl` sbx setting and stops if it is
  off, naming the command that turns it on (`sbx settings set
  claude.remoteControl true`). Without the setting sbx's proxy puts the
  host's token on every request to `api.anthropic.com`, including the ones
  Remote Control authenticates with its own credentials, and the session is
  refused with a 401. The setting covers every sandbox on the host, which is
  why sbxwrap reads it and leaves changing it to you.
- sets aside the managed settings drop-ins the profile lists under
  `remote_control_suspend`. Claude Code refuses to start Remote Control
  while `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC` or
  `CLAUDE_CODE_DISABLE_FEATURE_FLAGS` is set (`DISABLE_TELEMETRY` alone is
  tolerated from Claude Code 2.1.283 on), and a variable from a managed
  settings `env` block cannot be overridden for one session. So a profile
  that sets one puts it in a drop-in of its own, and sbxwrap moves that file
  to `/etc/claude-code/managed-settings.d.suspended/`.

A launch without the flag moves the drop-ins back. The switch is the
sandbox's, not the session's: a second session attached to the same sandbox
reads the same settings, and `/remote-control` typed into a session works
only in a sandbox last launched with the flag. Nothing needs a recreate.

## Per-branch sandboxes (`--worktree`)

`--worktree <branch>` binds the sandbox to a git worktree for that branch
instead of `$PWD`, so a second agent can work on the same repository without
fighting over one working tree:

```bash
sbxwrap claude --worktree feat-x
```

The worktree is created beside the repository — `<repo>-worktrees/<branch>` —
if it is not there yet, along with the branch itself when it does not exist.
Putting it outside the repository keeps agents from reading `CLAUDE.md` out of
both trees, and keeps its mount from nesting inside the repository's.

The checkout is made by git on the host, in a repository an agent may have
written to, so it runs none of the repository's hooks (`post-checkout`) and
none of the filter drivers set in the repository's own git config; sbxwrap
names the filters it skipped, and the files they convert are in the worktree
as stored. A filter from your global git config (git-lfs) runs as usual.

A file is not carried into a directory that is a symlink on the branch: the
copy would land wherever the link points. sbxwrap reports the file and leaves
it out.

Untracked and gitignored files are carried across, with copy-on-write where
the filesystem supports it (`clonefile` on APFS, `--reflink` on Linux), so
`node_modules` and `.env` are there without a reinstall and without spending
the disk. Exclude what should not follow with:

```bash
git config --add sbxwrap.worktree.nocopy 'target/'
```

The repository is mounted alongside the worktree, read-write: the worktree's
`.git` is a pointer file naming `<repo>/.git/worktrees/<branch>`, and git
writes there whenever HEAD or the index moves. The agent can therefore see the
main working tree as well — this arrangement exists to stop agents colliding,
not to sandbox them from each other.

Nothing here removes a worktree. Clean up with `git worktree remove` and
`sbx rm` when the branch is done, and the choice of what is safe to delete
stays yours.

## Starting workers through hui (`--hui`)

In a pane of [hui](https://github.com/akiym/hui), `--hui` lets the agent ask
for workers: further agents, each in a sandbox and a hui space of its own.

```bash
cd ~/src/api
sbxwrap claude --hui --hui-allow ../web
```

Inside the sandbox the agent has a `hui` command:

```bash
hui targets                      # the directories it may use
hui spawn --dir web --title "Fix login" --prompt-file task.md
hui spawn --dir api --worktree fix-login --title "Fix login" --prompt-file -
hui wait 1                       # wait again for an answer that took too long
```

This is a request, not a launch. hui shows the directory, the title and the
whole prompt, and only when you approve does it run `sbxwrap claude
--existing ... -- <prompt>` on the host. The agent is not told about `hui` by
itself: mention it in the prompt or in `CLAUDE.md` (`hui --help` has the
rest).

What can be asked for is fixed at launch:

- Workers start in the current directory or one named by `--hui-allow`
  (comma-separated, repeatable), not below or beside them. An allowed
  directory must already have a claude sandbox created from it, running or
  stopped, or the launch fails.
- `--worktree <branch>` runs the worker in that branch's worktree, as
  [above](#per-branch-sandboxes---worktree). Only this can create a sandbox,
  and hui says so when it asks. The directory must be the root of the
  repository's main worktree.
- The session's own directory needs `--worktree`: without it the worker would
  share the session's sandbox and could make requests of its own. Workers get
  no `hui` access.
- There is no way to ask for another command, for sbxwrap flags or for mounts.
  Workers are claude only for now.
- One request waits for an answer at a time. It is withdrawn when the session
  ends; workers already running stay.

It needs `huictl` on the host's `PATH`. The launcher serves the endpoint on
the first free port of 52591–52600 on the host's loopback for the length of
the session, asks for a token written into the sandbox at launch, and allows
the port for the sandbox (`localhost:<port>`) until the session ends. The log
is `${XDG_STATE_HOME:-~/.local/state}/sbxwrap/hui-bridge/bridge-<port>.log`.
Use one `--hui` session per sandbox: a second one replaces the first one's
token.

`--existing`, which hui passes, also works by hand: the launch fails where the
agent has no sandbox yet instead of creating one.

## Multiple workspaces

For work that spans repositories, `--workspaces` mounts more directories
beside `$PWD`. Entries are comma-separated — not colon-separated, because sbx
already spells a read-only mount `<path>:ro` — and the flag may be repeated:

```bash
sbxwrap claude --workspaces=../other-repo,../docs:ro
```

The flag belongs to sbxwrap and is stripped before the remaining arguments
are passed through to the agent. Anything after a bare `--` is never
interpreted by sbxwrap.

Paths may be relative and are resolved against `$PWD`; one that does not exist
aborts the launch rather than quietly producing a sandbox without it.

Each workspace is mounted at its host path inside the sandbox — `../docs`
above appears as `/Users/you/docs`, not under the home directory — so relative
paths between the repositories keep working and nothing has to be rewritten.

Workspaces are fixed when the sandbox is **created**, like kits and templates.
Passing the flag for a sandbox that already exists prints a warning and
changes nothing — recreate (`sbx rm <name>`) to change the set.

Note that the launcher finds a sandbox by looking for the current directory
among its workspaces. Launching from `../other-repo` above therefore attaches
to the same sandbox rather than creating one of its own, which is usually the
point but is worth knowing.

## Git identity

sbx seeds the sandbox's `~/.gitconfig` without `user.name` or `user.email`,
so a commit fails there in any repository that leans on the host's global
config instead of carrying an identity in its own `.git/config`. The
launcher therefore reads the identity the host would commit with in the
primary workspace (`git -C <workspace> config user.name` / `user.email`,
which honours an `includeIf` keyed on the directory) and writes it into the
sandbox right after creating one and before attaching to a stopped one.
Attaching to a running sandbox syncs nothing.

It goes to `~/.config/git/config`, not `~/.gitconfig`: sbx owns the latter,
and since git lets it win over the XDG file, an identity set by hand inside
the sandbox with `git config --global` keeps overriding the synced one. A
value missing on the host is left alone in the sandbox, and a failed sync is
reported without blocking the launch.

The sandbox has one global identity, taken from the primary workspace; a
repository added with `--workspaces` that the host commits to under another
identity needs it in its own `.git/config`.

## Development

Paths in this document are relative to `cmd/sbxwrap/`; the make targets are
akitools' own, run at its root.

```bash
mise install   # installs golangci-lint
make fmt       # golangci-lint fmt
make check     # golangci-lint fmt --diff, golangci-lint run
make test      # go test -race ./...
```

### Layout

```
cmd.go                The agent subcommands, exec, policy, mcp, secret, update
du.go, backup.go, templates.go, profilecmd.go
internal/
  assets/             Embeds the built-in kits and materialises them, with
                      the profile's, for `sbx create --kit`
    kits/               Built-in kits
      network-balanced/             Shared egress allowlist from the sbx balanced policy
      network-ai-services-<agent>/  Per-agent AI-service egress rules
      sbxwrap-claude/               Egress and settings for the IDE bridge
  launcher/           Shared find-or-create-then-attach flow
  profile/            Loads and checks the profile (sbxwrap.toml)
  hook/               Runs the profile's hooks right before attaching
  huibridge/          The endpoint behind --hui, and the sandbox's `hui` command
  idebridge/          Claude Code IDE bridge (lockfile discovery, in-process relay)
  netpolicy/          Persist manual per-sandbox network rules across recreates
  carryover/          Saves and restores the agent's home across --recreate
  backup/             Copies agent logs out of the sandboxes' ext4 images
  secret/             GitHub token sources registered with sbx
  worktree/           git worktrees for --worktree
  hostgit/            git on the host, against a repository a sandbox can write
  sbx/                sbx CLI calls against an existing sandbox
  templates/          docker build / sbx template load helpers
examples/
  profile/            A profile to start from
docs/
  sbx.md              What the launcher relies on from the sbx CLI
```

## Profile

Everything personal comes from a profile, a directory sbxwrap reads at run
time: which template image each agent uses, extra kits, the images' build
recipes, and hooks. It can live in a private repository of its own.
[`examples/profile/`](examples/profile/README.md) is one to start from, with a
table of what goes where.

It is looked for in `$SBXWRAP_PROFILE`, else
`${XDG_CONFIG_HOME:-~/.config}/sbxwrap/profile` (a symlink to a checkout
works). No directory there means no profile, and sbxwrap works without one.
When `$SBXWRAP_PROFILE` names a path that does not exist, or the profile path
is a symlink whose target is gone, sbxwrap also goes on without a profile, but
prints a notice saying so on stderr; a default location with nothing there
stays silent. A path that exists but is not a directory is an error. A
directory without a readable, valid `sbxwrap.toml` is an error, but only for
the agent subcommands, `templates` and `profile check`: `exec`, `policy`,
`mcp`, `secret`, `update`, `du` and `backup` never read the profile.

```
<profile>/
  sbxwrap.toml
  kits/<name>/spec.yaml
  kits/<name>/files/home/...
  docker/Dockerfile            # default for [[templates]]
  docker/...                   # default build context
  bin/, Makefile, ...          # anything a hook or your own build refers to
```

Everything but `sbxwrap.toml` is by convention: kits are looked up under
`kits/`, and a template's `dockerfile` and `context` default to
`docker/Dockerfile` and `docker`.

### `sbxwrap.toml`

Unknown keys are errors.

```toml
[agents.claude]                          # claude, codex or opencode
template = "my-sbx-templates:claude-code"
skills   = "off"
kits     = ["network-custom", "dotfiles", "claude-code"]

[[templates]]
name       = "my-sbx-templates:claude-code"
target     = "claude-code"
dockerfile = "docker/Dockerfile"         # optional
context    = "docker"                    # optional
build_args = ["AGENT=claude-code"]
secrets    = ["id=tg_api_key,env=TG_API_KEY"]

[[hooks]]
name   = "mytool"
agents = ["claude", "codex"]             # optional; every agent when omitted
copy   = [{ from = "bin/mytool", to = ".local/bin/mytool", mode = "0755" }]
run    = "..."
```

| Key | Meaning |
|---|---|
| `agents.<name>.template` | Template image for the agent's sandboxes. Passed as `sbx create --pull never --template <template>` (`--pull never` because the image exists only in sbx's local store). When omitted, neither flag is passed and sbx's own template is used |
| `agents.<name>.skills` | `off`, `readonly` or `readwrite`, passed as `sbx create --skills=<mode>` (sbx >= 0.43.0). When omitted the flag is not passed. `off` is for a template image that carries its own skills in `~/.claude/skills`, which sbx's shared skills store would otherwise be mounted over |
| `agents.<name>.kits` | Kits of the profile (directory names under `kits/`) to add for the agent |
| `agents.<name>.remote_control_suspend` | File names of managed settings drop-ins (in `/etc/claude-code/managed-settings.d/`) to set aside while the sandbox is launched for Remote Control; see [Remote Control](#remote-control---rc). Only claude has Remote Control, so the key does nothing for the other agents |
| `templates[].name`, `target` | Image tag, and the Dockerfile stage (`--target`) to build; both required |
| `templates[].dockerfile`, `context` | Relative to the profile, and inside it once symlinks are resolved; default `docker/Dockerfile` and `docker` |
| `templates[].build_args` | Each passed as `docker build --build-arg` |
| `templates[].secrets` | Each passed as `docker build --secret`. It must name its source: `env=<VAR>`, or `src=<file>` relative to the profile and inside it |
| `hooks[].name` | Required; used in warnings |
| `hooks[].agents` | Agents the hook runs for (`claude`, `codex`, `opencode`; any other name is an error); every agent when omitted |
| `hooks[].copy`, `run` | See [Hooks](#hooks) |

Kits reach `sbx create --kit` in this order: the built-in kits of the agent
(see `agentSpecs()` in `cmd.go`), then the profile's `kits` in the
order written. `kits` may only name kits that live in the profile: naming a
built-in one would pass it to sbx twice, so `sbxwrap profile check` reports it,
and a launch refuses any kit listed twice for an agent before anything is
removed (with `--recreate`, before the old sandbox goes).
Only a directory under the profile's `kits/` that holds a `spec.yaml` counts
as a kit. One named like a built-in kit, or like one of sbx's agents (`claude`,
`codex`, `opencode`, `copilot`, `cursor`, `devin`, `docker-agent`, `droid`,
`gemini`, `kiro`, `shell`; sbx refuses two kits of one name), is an error at
launch.

The profile's kits go through the same processing as the built-in ones (see
[Kits](#kits)) and are unpacked next to them in the same cache directory. They
are read from disk at each `sbx create`, so editing one takes effect on the
next create or `--recreate` without rebuilding sbxwrap.

A profile kit's files must stay inside the profile's `kits/`: a symlink to a
file is followed only when it resolves there (to another file of the kit,
say). A file, `spec.yaml` or kit directory whose symlink leads outside is
refused, and the launch fails naming it, because the kit's files end up in the
sandbox. A symlink to a directory inside a kit's `files/home` is not followed
at all, and fails the launch as well.

### `sbxwrap templates`

Builds each `[[templates]]` entry in order with `docker build -f
<profile>/<dockerfile> -t <name> --target <target> <profile>/<context>`, and
runs `sbx template load` only for images whose ID changed. The profile is built
from directly, and a Dockerfile, context or secret file that resolves outside
it fails the build. When a sandbox mounts the profile read-write, the command
warns that its agent can change what is built here. When there is no profile or it defines no templates it says
there is nothing to build and exits successfully. Whatever the build needs
beyond `secrets` and `build_args` (reading a key into the environment, say) is
the profile's own Makefile's job.

### `sbxwrap profile check`

Checks what needs the filesystem to see, printing `ok` or one line per problem
(exit status 1):

- `sbxwrap.toml` reads and has no unknown keys;
- every kit an agent names exists as `kits/<name>/spec.yaml`, is not a
  built-in kit's name, and passes `sbx kit validate` as materialised (with
  its `files/home` inlined), as `sbx create` receives it;
- no directory under `kits/` shares a built-in kit's name;
- a kit that ships `files/home` has exactly one `files: []` line in its
  `spec.yaml` (where the launcher puts the lifecycle `files`);
- each hook's `copy.from` exists, is a regular file, and stays inside the
  profile;
- each template's `dockerfile`, `context` and secret files exist and stay
  inside the profile.

Without a profile it says so and exits successfully.

### `--sync-dotfiles`

`sbxwrap <agent> --sync-dotfiles` copies the `files/home` of every profile kit
named for that agent, in the order of `kits`, over the existing sandbox's
home before attaching (see [Kits](#kits)). Without a profile there is nothing
to sync, and it says so.

## Hooks

A `[[hooks]]` entry brings a tool into the sandbox and sets it up without
changing sbxwrap. Hooks run on every launch, right before attaching, after the
IDE bridge, in the order they are written. `--recreate` does not attach, so no
hook runs then. Each hook does two things:

1. For each `copy` entry: create the parent directory of `to` in the sandbox,
   `sbx cp` `from` in, and `chmod` it to `mode`.
2. If `run` is set, run it in the sandbox as a bash script.

- `from` is relative to the profile. An absolute path is refused, and so is
  one whose symlink-resolved path leaves the profile — a hook must not be a way
  to take arbitrary host files into a sandbox. It must also be a regular
  file: a directory is refused.
- `to` is relative to the sandbox home (`/home/agent`), and may not contain
  `..`.
- `mode` is an octal string such as `"0755"`; it defaults to `0644`.
- The copy happens every launch, so updating the file in the profile reaches a
  running sandbox on the next attach.
- `run` gets three environment variables: `SBXWRAP_AGENT` (`claude`, `codex` or
  `opencode`), `SBXWRAP_SANDBOX`, and `SBXWRAP_WORKSPACE` (the primary
  workspace's path).
- A script's output is shown only when it fails, folded into the warning. A
  hook that fails (a missing `from`, a failed copy or script) prints a warning
  and stops there: its remaining steps are skipped, but the other hooks and the
  launch go on.
- Nothing is executed on the host.

For example, a tool the profile builds into its `bin/`, installed and then
initialised in the workspace when that is a git repository:

```toml
[[hooks]]
name = "mytool"
copy = [{ from = "bin/mytool", to = ".local/bin/mytool", mode = "0755" }]
run  = '''
"$HOME/.local/bin/mytool" install --agent "$SBXWRAP_AGENT"
cd "$SBXWRAP_WORKSPACE"
git rev-parse --show-toplevel >/dev/null 2>&1 || exit 0
exec "$HOME/.local/bin/mytool" init
'''
```

The binary has to run in the sandbox (Linux, the sandbox's architecture), not
on the host.

## Profile inside a workspace

On every launch sbxwrap checks whether the profile's real path is under a
workspace the sandbox mounts read-write (the primary one, `--workspaces`,
`--worktree`; a `:ro` mount does not count) and warns on stderr if so, then
goes on. The agent in that sandbox can then edit the profile, and what it
writes takes effect without a person in between: a changed kit (egress allow
rules, managed settings) on the next `sbx create` or `--recreate`, a changed
hook on the next attach. It is a warning rather than a refusal so that sbxwrap
stays usable in the repository that holds the profile. Keep the profile outside
your workspaces, as the default location does.

## Kits

Sandbox-scoped configuration lives in kits, passed by the launchers via `sbx
create --kit`: the built-in ones in `internal/assets/kits/`, and the profile's
in its `kits/`.
The kits are schema v3 mixins on top of the agent's own v3 kit (a profile's
`template` still swaps in its image). A kit is named after its directory, and
sbx refuses two kits of one name, so no kit directory may be named after an
agent — hence `sbxwrap-claude` here.

Schema v3 dropped v2's automatic `files/home/` injection: lifecycle `files`
entries carry their content inline. The kits keep their files under
`files/home/` all the same, and the launcher turns each one into a lifecycle
`files` entry when it materializes the kits (the profile's included), in place
of the `files: []` line their `spec.yaml` ends with (`.sh` files get mode
0755). Those files are written after the install hooks, so an install hook
cannot read them; one that needs a shipped file somewhere only root can write
(the `/etc` configs below) links it in instead.

- `network-balanced` — the shared egress allowlist reproduced from the
  sbx balanced policy (package managers, code hosting and containers, cloud
  infrastructure, OS packages, certificate validation; each section marked by
  a heading comment), passed to every agent. Extra rules on top of it belong
  in a profile kit. See Network policy below.
- `network-ai-services-{claude,codex}` — per-agent AI-service
  egress rules; each launcher passes only its own (pinned via
  `requires`). opencode has none.
- `sbxwrap-claude` — what the IDE bridge needs in a claude sandbox (see
  IDE integration): the `localhost:52581`–`52590` egress rules, and a managed
  settings drop-in
  (`/etc/claude-code/managed-settings.d/10-sbxwrap-ide.json`, linked to
  `files/home/.config/sbxwrap/claude/ide-settings.json`) setting only
  `CLAUDE_CODE_IDE_HOST_OVERRIDE`, `CLAUDE_CODE_AUTO_CONNECT_IDE` and
  `CLAUDE_CODE_IDE_SKIP_AUTO_INSTALL`. Claude Code merges the `env` of every
  drop-in, so it coexists with one a profile adds. It also puts a no-op at
  `/usr/local/bin/sbx-claude-hook` when nothing is there: sbx seeds Claude
  Code hooks that run that path without shipping it, and each one would
  otherwise report a failure (see `docs/sbx.md`). Not named `claude` because
  sbx refuses a kit named like the agent's own.

The agents' own config files (`~/.claude/settings.json`, `~/.codex/config.toml`)
are sandbox-managed and not for kits to write; a profile's kit can use the
system-wide layer each agent reads instead (a drop-in under
`/etc/claude-code/managed-settings.d/`, `/etc/codex/config.toml`).

Kits apply at sandbox **creation** only. `sbx kit add` cannot re-apply an
edited spec — it refuses a kit the sandbox already has, and refuses any kit
that ships lifecycle `files` at all. So after changing a kit, either recreate
the sandbox (`sbxwrap <agent> --recreate`, which also carries the manually
allowed network hosts over — see below) or push the change in by hand:
`sbx exec` for an install hook, `sbx cp` for a `files/home/` one.
For a profile's kits the launcher automates that `sbx cp`:
`sbxwrap <agent> --sync-dotfiles` overwrites the existing sandbox's copy of
the kits' home files before attaching, no recreate needed.
Network rules need the recreate. See `docs/sbx.md` for the recipes.

### What `--recreate` carries over

`--recreate` throws away the sandbox's root filesystem — packages installed
with apt, caches, anything else written outside the workspace — and keeps:

- **Manually allowed network rules**, with their protocols (TCP/UDP). Rules
  restricted by `--method`/`--path` are not carried over, with a warning:
  replaying them as plain allows would open the whole host.
- **The agent's home state**, saved by tar inside the old sandbox to
  `<user cache dir>/sbxwrap/carryover/` and unpacked into the new one:

  | agent    | carried over                                                  | left out                                                                 |
  |----------|---------------------------------------------------------------|--------------------------------------------------------------------------|
  | claude   | `~/.claude`                                                   | `settings.json`, `.config.json`, `.credentials.json`, `skills`, `plugins`, `ide`, server-fetched caches |
  | codex    | `~/.codex`                                                    | `config.toml`, `auth.json`, `packages`, temp/lock/log files, `skills/.system`, `version.json` |
  | opencode | `~/.local/share/opencode`, `~/.local/state/opencode`, `~/.config/opencode` | `auth.json`, `bin`, `log`, `opencode.json`                |

  Files the agent's kits ship are left out as well, so the new sandbox
  keeps the current versions. Plugins installed by hand need installing
  again. `~/.claude.json` is merged rather than copied: sbx seeds it on
  create, so its keys win, and the old file only adds what is missing
  (MCP servers, per-project entries and the keys inside each project's
  entry).
- **`/etc/sandbox-persistent.sh`**, appended to the new sandbox's copy
  (which starts empty). Lines pointing at tools installed outside the
  carried-over paths (nvm, sdkman, …) come along too; unless guarded by
  `[ -s … ]`, they print errors in every shell until the tool is installed again.

If saving fails the recreate stops before `sbx rm`. If restoring fails the
snapshot stays in the cache directory and the launcher prints the command
that applies it.

If the recreate fails between `sbx rm` and the restore — `sbx create`
failing is the usual way — the snapshot is left waiting. A snapshot records
the agent, sandbox and primary workspace it came from
(`<name>.meta.json`), and the next launch that creates the agent's sandbox
for that workspace (or under that sandbox name) restores the latest waiting
one, along with the secrets sbxwrap had recorded for the old sandbox.
Snapshots from before the record existed are matched by sandbox name. One
whose restore failed is marked kept, so it is not picked up again.

`--recreate` is a rebuild, not a session: once the new sandbox is restored
the launcher stops it (`sbx stop`) and exits without attaching, and any
agent arguments on the command line are ignored with a warning. The agent
update is left to the next launch, which finds the sandbox stopped and
updates before attaching, as for any stopped sandbox. The interactive
recreate offered when `--workspaces` differs from the existing sandbox's
does attach, since that launch asked for a session.

Validate a kit with:

```bash
sbx kit validate ./internal/assets/kits/network-balanced
sbxwrap profile check     # the profile's kits, config and hook sources
```

## IDE integration (JetBrains / VS Code)

`sbxwrap claude` bridges the host's Claude Code IDE plugin (IntelliJ IDEA and the
other JetBrains IDEs, or VS Code) into the sandbox, so `/ide`, auto-connect,
selection context, and IDE diffs work as if claude ran on the host.

How the pieces fit:

- The IDE plugin serves WebSocket MCP on `127.0.0.1:<random port>` and
  records the port and an auth token in `~/.claude/ide/<port>.lock`; both
  rotate on every IDE restart, but the sandbox allowlist is static.
- On every launch, `sbxwrap claude` binds the first free of ten fixed ports
  (52581–52590, one per concurrent session) and serves a relay from the
  launcher process itself for the lifetime of the session (logs under
  `${XDG_STATE_HOME:-~/.local/state}/sbxwrap/claude-code-relay/`).
  The relay resolves the host lockfile covering `$PWD` per connection and
  rewrites the `X-Claude-Code-Ide-Authorization` header to the IDE's current
  token — so the IDE can start after the session, restart, or rotate its
  port without stranding the running session. It only accepts connections
  that carry the session's generated token and no `Origin` header, so it
  doesn't become an auth bypass for the IDE server.
- The launcher then writes `~/.claude/ide/<fixed-port>.lock` inside the
  sandbox, carrying a session token generated at launch instead of the IDE's
  (without a `pid` field — a dead pid makes claude delete the file),
  and the built-in `sbxwrap-claude` kit sets `CLAUDE_CODE_IDE_HOST_OVERRIDE`
  (`host.docker.internal`) plus `CLAUDE_CODE_AUTO_CONNECT_IDE` in
  its managed settings drop-in
  (`/etc/claude-code/managed-settings.d/10-sbxwrap-ide.json`) and allows
  `localhost:52581-52590` egress — the proxy
  matches `host.docker.internal:<port>` against `localhost:<port>` rules.

Requirements: the Claude Code plugin installed in the IDE and the project
open there — opening the IDE after the session works too; claude connects
on its next attempt (or via `/ide`). A claude sandbox that was not created by
sbxwrap lacks the kit's egress rules and settings and needs
`sbxwrap claude --recreate`. If connecting
fails, check `relay-<port>.log` in the state directory above and
`sbx policy log <sandbox>` for blocked `localhost:<port>` entries.

## Network policy

The global sbx policy is plain `deny-all`; the kits grant each sandbox its
egress: the built-in `network-*` ones, plus whatever the profile adds.
The allowlist starts from the sbx `balanced` policy, reproduced explicitly in
`network-balanced` with a heading comment per category — remove entries
to make it stricter. AI-service rules live in
`network-ai-services-<agent>` so each agent only reaches its own
endpoints; agent-specific allow/deny rules belong
there (kit composition appends allow/deny lists across kits, and deny wins on
overlap).

Kit network rules enforce exact hosts (`host`, `host:port`) and single-label
wildcards (`*.example.test`). Multi-label (`**.example.test`) and mid-label
(`crl*.example.test`) wildcards are not enforced by kits yet; the original
wildcard rules are kept as comments in the `network-*` specs so they can
be re-enabled if kit support lands. Until then, add the concrete hosts you
need as exact entries (find blocked hosts with `sbx policy log <sandbox>`).

### Per-project hosts

A host one project needs doesn't belong in the shared kits. Allow it on the
running sandbox instead — it takes effect immediately, no recreate:

```bash
sbx policy allow network --sandbox <sandbox> api.example.test
```

sbx forgets these rules on `sbx rm`, so the launcher persists them: on every
attach (and when a bridged session ends) it snapshots the sandbox's manual
rules, allow and deny alike — recognized by `editable: true` in
`sbx policy ls --json`; kit rules are `kit:<sandbox>` and not editable — into
`${XDG_CONFIG_HOME:-~/.config}/sbxwrap/network.json`, keyed by the sandbox's
primary workspace, and replays them right after the next create, announcing
the restored hosts on stderr (a denied one as `deny <host>`). Removing a rule with `sbx policy rm` sticks:
the next snapshot drops it from the store too. Seeding an entry by hand
before the first launch also works.

The store lives outside the workspace on purpose — the agent can reach its
workspace, so a file there would let it grant itself egress.

`sbxwrap <agent> --recreate` ties the loop together: snapshot, `sbx rm`,
create from the current kits and template, restore. That is the way to apply
a kit or template change without losing the per-project hosts. One gap:
rules added during a codex/opencode session (no background bridge, so the
launcher process is replaced) are only snapshotted on the *next* launch —
relaunch once before a manual `sbx rm`, or use `--recreate`, which
snapshots first.

## License

[MIT](../../LICENSE)
