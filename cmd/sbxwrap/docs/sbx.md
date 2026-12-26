# Notes on sbx

What sbxwrap relies on from the
[Docker Sandboxes](https://docs.docker.com/ai/sandboxes/) CLI, and why.

Paths are relative to `cmd/sbxwrap/`. The ones under `profile/` belong to the
author's own [profile](../README.md#profile), which is not part of this
repository: they stay as the record of what was measured with which kit.

**These notes are a snapshot, not a specification.** They were written against
`sbx version v0.37.0`; only the shared-skills-store section below was
re-checked on v0.37.1 and, for the `--skills` flag, against the v0.43.0
release notes, and it says so. A pass against the v0.47.0 documentation
and CLI reference (not a live CLI) corrected what had visibly drifted and
marks each such note with "v0.47 docs". Anything else dated v0.37.0 in the
text has not been revisited. Docker Sandboxes is young, `sbx kit` still announces
itself as EXPERIMENTAL, and the sandbox-template contract this repository
builds on is reverse-engineered rather than documented. Before relying on
anything below, check the official docs and `sbx <command> --help` — the help
text is the most current source there is, and much of what follows is quoted
from it.

Each section marks what was confirmed by running the CLI and what is inference
that still needs a real sandbox to settle.

## Check the official reference first

sbx ships often, and these notes only cover what this repository happened to
need at the time. **A flag or command these notes do not mention is not a
flag that does not exist.** They once listed `-e` under `sbx exec` and not
under `sbx run`, which read as "run cannot pass environment variables" and
nearly sent a feature down a workaround; `sbx run --env` was in the reference
all along.

So before saying what sbx can or cannot do — and before designing around a
limit — read the current reference for the command, not this file:

| What | Where |
|---|---|
| Flags and usage of one command | `https://docs.docker.com/reference/cli/sbx/<command>/` — subcommands nest: `…/sbx/policy/allow/network/` |
| Every command | <https://docs.docker.com/reference/cli/sbx/> |
| What changed, and in which version | <https://docs.docker.com/ai/sandboxes/release-notes/> |
| Concepts, kits, templates | <https://docs.docker.com/ai/sandboxes/> |
| The installed version's own word | `sbx <command> --help` on the host |

The reference describes the latest release, which can be ahead of the
installed `sbx`: when a flag matters, confirm it with `--help` on the host
too. From inside a sandbox there is no `sbx` binary, so the reference is the
only source there — docs.docker.com is reachable through the proxy. The pages
are HTML only (the `.md` variants carry just the title), so strip the tags
and read the "Options" table:

```bash
curl -s https://docs.docker.com/reference/cli/sbx/run/ | python3 -c '
import sys, re, html
t = re.sub(r"<script.*?</script>|<style.*?</style>", "", sys.stdin.read(), flags=re.S)
t = re.sub(r"\s+", " ", html.unescape(re.sub(r"<[^>]+>", " ", t)))
print(t[t.rfind("Options Option Default Description"):][:6000])'
```

What belongs in this file is what the reference does not say: behaviour
observed on a real sandbox, why the launchers call sbx the way they do, and
which version a quirk was seen on. Flag lists are not copied here; where a
section names flags, it is the ones this repository uses, not the full set.

## Where this repository depends on sbx behaviour

| Code | Depends on |
|---|---|
| `internal/launcher/launcher.go` | `sbx create --no-progress [--pull never --template] --kit [--skills=off] <agent>` (`--pull never --template` only for an agent whose profile entry sets `template`, `--skills` only when it sets `skills`; `--no-progress` replaced `--quiet` in v0.48; `--skills` formerly the hidden `--no-share-skills`; `--pull never` because the template exists only in sbx's local store); `sbx run --name [--env KEY=VALUE] -- <args>` (`--env` "applies to the agent session, so it takes effect on a re-attach too" per `sbx run --help` on v0.51.0; behind `sbxwrap claude --no-prompt allow`, the re-attach behaviour itself not yet observed on a live sandbox); `sbx exec <name> -- <cmd>` as a waited child (`RunInSandbox`, behind `sbxwrap update`, which relies on exec starting a stopped sandbox; also before attaching to a stopped sandbox); `sbx rm --force` (v0.38 made plain `rm` prompt, and it refuses without a terminal); `sbx stop <name>` after `--recreate`, so the next launch sees a stopped sandbox and updates the agent |
| `internal/launcher/launcher.go` (Remote Control) | `sbx settings get claude.remoteControl` printing a bare `true`/`false` (the reference says "print the evaluated value"; the output itself not yet observed on a host, so anything else is treated as "not off"); the proxy restoring Remote Control credentials only while that setting is on (docs.docker.com/ai/sandboxes/agents/claude-code/, "Remote control"). With it off, a request carrying any bearer — or none — to `api.anthropic.com` leaves the proxy with the host's token: observed 2026-12-15, `claude remote-control` registered (200) and then got 401 on every poll. Open upstream: docker/sbx-releases#917 (session MCP endpoint), #1001 (session list withheld, 502) |
| `internal/sbx/sbx.go` | `sbx exec SANDBOX -- bash -c <script>` (since v0.45 `-d` fails outright instead of running in the foreground); `sbx ls --json` shape (a bare array since v0.48) |
| `internal/netpolicy/netpolicy.go` | `sbx policy ls --json` rule shape (incl. `actions`); `sbx policy allow|deny network --sandbox --protocol` |
| `internal/secret/` | `sbx secret set <service> --sandbox <sb> -f [--no-verify] (--command <cmd> \| --ref <ref>) --refresh <dur\|on-demand>` (`--refresh` always explicit, `-f` because without a terminal sbx refuses to replace an existing secret); `sbx secret rm <service> --sandbox <sb> -f`; `sbx secret ls --sandbox <sb> --json` shape (`secrets[].{scope,type,name}`); `sbx rm` taking the sandbox's secrets with it |
| `internal/carryover/` | `sbx exec <name> -- bash -c` with stdout captured (tar of the home, `~/.claude.json`); `sbx exec -i <name> --` with stdin (tar -x, writing `~/.claude.json`); the home being `/home/agent` and the default exec user `agent` |
| `internal/idebridge/idebridge.go` | `sbx exec` to seed a file; the proxy matching `host.docker.internal:<port>` as `localhost:<port>` |
| `internal/hook/hook.go` | `sbx exec -i <name> -- bash -c` with a tar on stdin, GNU tar in the sandbox unlinking a file it replaces; `sbx exec <name> -- bash -c` for a hook without files |
| `internal/launcher/launcher.go` (before attaching) | sbx serving concurrent calls against one sandbox: on v0.57.0 every `sbx ls`/`policy ls`/`exec`/`cp` took 0.25–0.4s, four `sbx exec` in a row 1.4s and at once 0.5s, which is why the network rule snapshot, the Remote Control step and the pre-run hooks run side by side |
| `internal/templates/templates.go` | `sbx template load` |
| `du.go` | `sbx df --format json` shape (`containers[].{name,state,size}`, `volumes[].{name,size}`, `summaries[].{type,size}`) and the kit volume naming `sandbox-plugin-<sandbox>-<agent>-<hash>`. See "Disk usage" below |
| `top.go` | `sbx exec <name> -- top -bcn2 -d1 -w512` with stdout captured, on running sandboxes only; procps `top` in the image, its batch layout (`PID USER PR NI VIRT RES SHR S %CPU %MEM TIME+ COMMAND`, a `top - ` line opening each iteration) and working without a terminal (seen inside a sandbox, not yet through `sbx exec` from a host) |
| `backup.go`, `internal/backup/` | `sbx rm --force <name>`; the containerd root at `~/Library/Application Support/com.docker.sandboxes/sandboxes/sandboxd/containerd/root` (macOS) with kit volumes as ext4 images `com.docker.volume.driver.v1.block/images/sandbox-plugin-<sandbox>-claude-<hash>.img` (only for a sandbox from before the v3 kits, see "Disk usage") and each container's writable layer as `io.containerd.snapshotter.v1.erofs/snapshots/<N>/rwlayer.img` (ext4, the home under `/upper/home/agent` — `~/.claude/projects` included when the sandbox has no kit volumes — flushed on stop) |
| `internal/assets/kits/*/spec.yaml`, `profile/kits/*/spec.yaml` | kit schema v3 (since v0.51): `capabilities` with `network-policy@1` and `lifecycle@1` (install/startup hooks, `files`); `requires: ["<agent>"]`; the kit name taken from its directory; `files/home/` turned into lifecycle `files` by `internal/assets/assets.go`, for the profile's kits as well |

## Sandboxes

Confirmed from `--help` on v0.37.0. Only the flags this repository uses are
named; each command has more (see "Check the official reference first"):

- `sbx create [flags] AGENT PATH [PATH...]` — the sandbox name defaults to
  `<agent>-<workdir>`. `--kit` is repeatable and takes a directory, ZIP or OCI
  reference. `-p/--publish` publishes a port at creation time.
- `sbx run [flags] [AGENT] [PATH...] [-- AGENT_ARGS...]` — **everything after
  `--` belongs to the agent**, which is why seeding files inside a sandbox has
  to go through `sbx exec` and never `sbx run`.
  Flags before `--` are sbx's own, and `-e/--env KEY=VALUE` among them sets a
  variable for that agent session, on a re-attach as well as on create (from
  `--help` on v0.51.0, where it is also "baked into the sandbox when this run
  creates it" — which never happens here, since the launcher creates with
  `sbx create` and only attaches with `run`). The agent is started without a shell in between, so this is
  the only per-launch way to put a variable in its process environment.
- `sbx exec [flags] SANDBOX COMMAND [ARG...]` — "If the sandbox is stopped, it
  is started first." Flags mirror `docker exec`: `-d` detached, `-u` user,
  `-w` workdir, `-e` env. COMMAND is mandatory — there is no no-command
  default — and like `docker exec` no TTY is allocated without `-it`, so an
  interactive shell sits silent unless both are passed. The TUI's shell
  action spawns literally `bash -l` (observed from inside a sandbox: the
  process appears with PPID 0 and a pts, injected by the in-VM runtime agent
  rather than forked from anything) — no wrapper, no passwd-shell lookup, so
  it would simply fail on an image without bash. `sbxwrap exec` with no
  command mirrors it: `sbx exec -it <name> -- bash -l`.
- `sbx ls --json` lists agent, status, published ports and workspace; the
  schema is pinned by a real sample in `internal/sbx/sbx_test.go`. v0.48
  dropped the `{"sandboxes": [...]}` wrapper for a bare array (confirmed on
  the v0.48.0 CLI) and moved every field to `snake_case`; the fields read here
  were already lower-case single words. `internal/sbx.List`
  is the single reader — `findSandbox` takes `{name,agent,workspaces}` from it.
- Extra workspaces are trailing positional arguments, and `:ro` makes one
  read-only: `sbx create claude . /path/to/docs:ro`. sbxwrap's `--workspaces`
  flag feeds this. They are fixed at creation — there is no command to
  add a workspace to an existing sandbox.
- **A workspace is mounted at its host path**, not somewhere under the home
  directory, and that is also the shell's working directory. Two workspaces
  land side by side with no name mangling:

  ```
  bind-0123456789abcdef on /Users/you/src/app  type virtiofs (rw,relatime)
  bind-fedcba9876543210 on /Users/you/src/app2 type virtiofs (rw,relatime)
  ```

  The `/home/agent/workspace` that the template images create stays empty.
  Anything keyed on the working directory therefore agrees between host and
  sandbox, and `findSandbox` can compare `sbx ls` workspaces against the
  host's `$PWD` directly.
- `/etc/resolv.conf` and `/etc/hosts` were read-only virtiofs binds from the
  host on v0.37. That is why the sandbox's own hostname resolves to its IPv6
  address first. v0.45 made `/etc/hosts` writable for sandboxes created or
  recreated from then on (release notes; not observed here).
- `--clone` runs the agent on an in-container clone instead of a bind mount,
  reachable on the host through a `sandbox-<name>` git remote. Nothing here
  uses it; tools that read the host working tree would not see the agent's
  edits.

## Disk usage (`sbx df`)

Observed on v0.54.0 (macOS); `sbx df` arrived in v0.53.

- `sbx df --format json` answers `{summaries, images, containers, volumes}`,
  the same with or without `--verbose` (the flag only widens the table).
  `containers[]` is one entry per sandbox, **stopped ones too**:
  `{name, state, size, local_volumes, image, id, created_at}`. `volumes[]` is
  `{name, size, links}` and `summaries[]` one `{type, size, reclaimable,
  active, total_count}` each for `Images`, `Containers` and `Local Volumes`.
- Sizes are bytes actually allocated on the host, not the fixed apparent
  sizes of the sparse images (20G for a root layer, 50G/2G/512M for a kit
  volume): a container's `size` matched its `rwlayer.img`'s `st_blocks`, and
  the `Images` summary matched the snapshot layers plus the content store.
  The table prints decimal units (`GB`), the JSON plain bytes.
- Nothing is started by it (`sbx ls` read the same before and after), but
  the daemon has to be up.
- A volume does not say which sandbox it belongs to. Its name does:
  `sandbox-plugin-<sandbox>-<agent>-<12 hex>`, with `<agent>` the `agent`
  field of `sbx ls`. The hash is per mount point, not per sandbox — the five
  claude volumes carry the same five hashes on every sandbox.
- **A sandbox created on the v3 kits has no kit volumes.** On v0.57.0, of 39
  sandboxes only the 12 created before 2026-11-18 (the move to v0.51) had
  the five claude volumes; every later one reported `local_volumes: 0`, and
  inside one `~/.claude/projects` sat on the root overlay with nothing
  mounted under `~/.claude`. `sbx volume ls`, which lists volumes retained
  after `sbx rm` (since v0.56), was empty.
- Per-image `size` includes shared layers (`shared_size` + `unique_size`),
  so only the `Images` summary is a total.
- The help says unavailable measurements "show as unknown"; how that looks
  in the JSON was not observed.

## Secrets

Confirmed on v0.49.2 (macOS) with a throwaway sandbox, dummy values and
ghtkn v0.4.2, plus the credentials page of the docs:

- With the `github` service set, the sandbox's `GH_TOKEN` is a sentinel
  (`gho_sbxproxy...`) and the proxy **writes** the Authorization header for
  `api.github.com`, `github.com`, `raw.githubusercontent.com`,
  `gist.github.com`, `copilot.github.com` and `api.githubcopilot.com` — a
  `curl` with no header at all came back authenticated. Changes reach a
  running sandbox without a restart; a sandbox-scoped secret wins over a
  global one.
- `--command` / `--ref` store a source. The CLI resolves it once to verify
  (skipped with `--no-verify`); the daemon resolves it on use, running the
  command from a fresh temporary directory with the user's `HOME` and
  `XDG_*`.
- **A source left on the default cache period (`--refresh` omitted, 55m) is
  never resolved by the daemon, so nothing is injected.** An explicit
  duration (`--refresh 10m`) or `on-demand` works; `on-demand` resolves on
  every request.
- A second `set` on the same sandbox needs `-f` when stdin is not a
  terminal (`stdin is not a terminal; pass --force to skip the
  confirmation`).
- When the source fails, nothing is injected: a header-less `curl` goes out
  unauthenticated (limit 60), while `gh` sends the sentinel and gets **401
  Bad credentials**. Removing the secret leaves the sentinel in `GH_TOKEN`,
  so `gh` keeps getting 401.
- `sbx secret ls --json` returns `{"secrets":[{scope,type,name,secret}],
  "custom_secrets":[...]}`. For a service secret `secret` is a marker such
  as `(stored)`: neither the value nor the source is listed.
- **`sbx rm` removes the sandbox's scoped secrets.**
- Latency per request: about 0.05s with nothing injected, 0.25s with a
  cached source, 0.35s with `ghtkn get` run on demand.
- `set-custom` takes no value on stdin, only `--value`/`-t` on the command
  line.

## Ports

Confirmed from `sbx ports --help`:

- Spec format is `[[HOST_IP:]HOST_PORT:]SANDBOX_PORT[/PROTOCOL]`.
- Omitting `HOST_PORT` allocates an ephemeral host port.
- **Omitting `HOST_IP` binds loopback only** — `127.0.0.1` and `::1` both for
  `tcp`/`udp`, or just one with `tcp4`/`tcp6`. Naming `127.0.0.1:` explicitly
  therefore binds IPv4 *only*, which matters because macOS resolves
  `localhost` to `::1` as well.
- v0.47 docs: omitting `/PROTOCOL` now means `tcp4` (or `tcp6` for an IPv6
  `HOST_IP`), not dual-stack `tcp`; publish `tcp` explicitly for both
  families.
- "List, publish, or unpublish ports for **a running sandbox**" — a stopped
  one had to be woken (any `sbx exec` does it) before its ports could be
  touched. v0.47 docs: publishing now starts a stopped sandbox itself; the
  observations below predate that and have not been re-run.
- `--publish`/`--unpublish` are repeatable; `--json` prints the listing, as a
  bare array of `{host_ip, host_port, sandbox_port, protocol}` — the same
  objects `sbx ls --json` nests under `[].ports`.

**Published ports survive a stop/start cycle, but are invisible while the
sandbox is stopped.** Observed:

- Starting a sandbox replays its mappings. A collision fails the *whole*
  start, and so any `sbx exec` on a stopped sandbox:

  ```
  ERROR: failed to start sandbox: start runtime: request failed: 409 Conflict:
  republish port request[0]: port not available: mapping ports:
  Bind for 127.0.0.1:52593 failed: port is already allocated
  ```

- Yet a stopped sandbox reports *no* ports: `sbx ports <sb> --json` answers
  `[]` and its `sbx ls --json` entry has no `ports` key, even for one that
  listed a pair moments earlier. Confirmed by stopping a sandbox holding
  52595/52596 and re-running both commands.
- So the CLI cannot show the one reservation that breaks a start. Anything
  that publishes a fixed host port has to track its own ownership on the host
  side.
- Nor can such a mapping be dropped while stopped, `sbx ports` serving only
  a running sandbox: stray mappings have to be retired while it runs.

## Kits

### Schema v3 (v0.51.0)

Measured on v0.51.0 with probe kits beside this repository's template images.
Everything in the v2 notes below that the v3 kits no longer use is history.

- `sbx create claude` resolves `claude` to the published v3 workload
  `docker.io/sbx/claude:latest` (likewise `codex`, `opencode`, …; the
  `kit.shortcuts.<agent>` setting can repoint one). Any v1/v2 `--kit` next to
  it fails the create: `cannot mix v3 kits with v1/v2 kits in one sandbox`.
  The embedded v2 agent specs are gone.
- `--template` still replaces the workload's image: a sandbox created with
  `--template my-sbx-templates:claude-code` runs that image (Ubuntu, the
  image's claude), with the v3 kit's hooks and capabilities applied on top.
- Local directory kits load from `spec.yaml`. Decoding is strict and the
  descriptor has no `name:`; the kit is named after its directory, and a
  composition refuses two kits of one name — `kits/codex` collided with the
  `codex` agent kit (`duplicate kit name "codex"`).
- `requires: ["claude"]` is accepted against the agent kit's
  `provides: ["claude@<version>"]`.
- Lifecycle `files` are written once, at create, owned by the agent, with
  missing parent directories created agent-owned and `mode` honoured; a
  restart does not rewrite an edited one. A path outside the agent's reach
  (`/etc/...`) fails the whole create with nothing but `failed to apply kit
  to sandbox` — as does an install hook that exits non-zero.
- Install hooks run before the lifecycle files are written (the reverse of
  v2's files/home → setup.install). A hook may still symlink to a file that
  is about to land.
- The claude kit writes its guidance into `~/.claude/CLAUDE.md` between
  `<!-- sbx:guidance start -->` and `<!-- sbx:guidance end -->` and keeps
  whatever else the file holds, a kit's lifecycle file included.
  `agent-context` from a mixin lands as a pointer list in that file, not as
  content.
- sbx seeds `~/.gitconfig` with `core.excludesFile=~/.gitignore_template`
  (no longer `~/.gitignore_global`) and sets `GIT_CONFIG_*` to include
  `~/.gitconfig_ignore_scope` for the workspace. With the dotfiles kit's
  startup hook repointing `core.excludesFile`, the workspace repository
  ignores what `~/.config/git/ignore` lists.
- The seeded `~/.gitconfig` holds no `user.name`/`user.email`: the host's
  global identity does not reach the sandbox, and only a repository with its
  own in `.git/config` can commit. sbxwrap syncs the host's into
  `~/.config/git/config` (README, "Git identity").
- Install logs are kept at `/var/log/sbx-kits/<kit>/install-<n>.log`.

### Schema v2 (v0.38–v0.50)

- Kit schema v2 (sbx v0.38) as used here: `permissions.network.allow`/`deny`,
  `setup.install` (with `user:` and `description:`), and static files under
  `files/home/`. `kind: mixin` plus `requires.agent` pins a kit to one agent.
  v2 validation is strict — legacy v1 fields (`network.allowedDomains`,
  `commands.install`, …) are rejected during decode, not just deprecated.
- Mixin install commands were believed to run **after** the built-in agent
  kit's (the measured order is in "What order creation-time hooks actually
  run in" below: install runs before sbx's `$HOME` seeding). That once
  let `profile/kits/claude-code` merge into the `~/.claude/settings.json` the
  built-in kit rewrites on every create; it no longer touches that file (see
  the sandbox-managed paths below).
- Kits apply at sandbox **creation**. `sbx kit add SANDBOX REFERENCE`
  retrofits one, and its help says the container is recreated with the kit
  appended to the original list, preserving kit-owned volumes and the
  workspace. Sandboxes created before that feature shipped are refused.
- Network rules are matched by the egress proxy, and it matches
  `host.docker.internal:<port>` against a `localhost:<port>` rule — that is
  the whole mechanism behind the IDE bridge's egress entries in
  `internal/assets/kits/sbxwrap-claude/spec.yaml`.
- Only exact hosts (`host`, `host:port`) and single-label wildcards
  (`*.example.test`) are enforced; `**.example.test` and `crl*.example.test` are
  not — still "parsed; enforcement pending" in the v0.47 docs. The original
  wildcard rules are kept as comments in `internal/assets/kits/network-*` and
  `profile/kits/network-custom`. `sbx policy allow
  network` is the place that does take them (see Policy).
- Port publishing is **not** something a kit can pin: a kit may declare a
  container port but not a host port, so a fixed host port stays a runtime
  `sbx ports --publish` operation. (Read out of the binary, not observed.)
- Schema v2 adds `setup.startup`, run on every container start after sbx's
  `$HOME` seeding (measured on v0.38 — see "What order creation-time hooks
  actually run in"). Unlike install, a startup `command` is a string array
  run without a shell, and `user` defaults to `"1000"`. v0.47 docs add
  `background: true`, which stops a long command from holding up the later
  startup commands (none of them ever gate the agent's attach). `profile/kits/dotfiles` uses it for the `core.excludesFile`
  repoint, replacing the launcher-side `internal/dotfiles` hook.
- **A static file's mode is not part of the contract.** The kit reference says
  only that parent directories are created, existing files are overwritten and
  traversal is rejected; the sole `mode` fields in the whole schema belong to
  `setup.files` (default `"0644"`) and `volumes`. Sandboxes created around
  v0.39.0 got `~/.claude/statusline.sh` without its executable bit even though
  the kit directory carries 0755, and no release note between v0.38 and v0.39
  mentions modes at all — so this was implementation behaviour that changed,
  not a documented one. `profile/kits/claude-code` therefore chmods the script in an
  install command rather than trusting the copy. Anything else this repository
  ships through `files/home/` and expects to be executable needs the same.
- **sbx's seeded `~/.claude/settings.json` runs `/usr/local/bin/sbx-claude-hook`,
  which nothing provides.** Observed 2026-12-15 on a sandbox created the day
  before: the file, rewritten on attach, carried `Notification`, `Stop`,
  `StopFailure` and `UserPromptSubmit` hooks running `sbx-claude-hook claude`
  and a `statusLine` running `sbx-claude-hook claude-status`, while the path
  did not exist — and a recreate did not bring it. Claude Code prints "hook
  failed … not found" on every prompt. The release notes do not mention the
  binary, so what it is meant to do and what should install it are unknown.
  `internal/assets/kits/sbxwrap-claude` installs a no-op there when the path is absent; drop
  that once sbx ships the real one.
- **The built-in kits claim `~/.claude.json`, `~/.claude/settings.json`,
  `~/.claude/.config.json`, `~/.codex/config.toml` and
  `~/.config/opencode/opencode.json`.** The v0.47 docs list them as
  sandbox-managed and say not to target them with static files,
  `setup.files` or install commands. The docs point at Claude Code's
  `--settings` and OpenCode's `OPENCODE_CONFIG` instead. `profile/kits/claude-code`
  and `profile/kits/codex-config` used to merge into / append to those files; they now
  install into each agent's system-wide layer instead —
  `/etc/claude-code/managed-settings.d/50-sbxwrap.json` (above the user file)
  and `/etc/codex/config.toml` (below it). `--settings` was passed over
  because it has to be threaded through every way a session starts (`sbx
  run`, `sbx exec`, the sbx TUI), and Codex has no equivalent.
  Managed settings sources are first-wins, so if the account belongs to a
  claude.ai organization that delivers server-managed settings, the
  file-based drop-in is ignored entirely (including `permissions.defaultMode`);
  a personal account is unaffected.
- `requires.agent` (one built-in agent name) is enforced during composition.
  It was commented out of the agent-specific kits after a v0.35.0 rollback
  tripped over it and is back now that this repository requires v0.43.0.
- `sbx kit validate ./profile/kits/<kit>` checks a spec (since v0.47 it, `inspect`
  and `pull` need the daemon running); `inspect`, `pack`, `push`,
  `pull` handle artifacts. `inspect` is the quick way to see what a spec
  actually resolves to — a file count rather than a directory sync told us
  `profile/kits/claude-code` copies individual files, which ruled it out as the reason
  image-installed skills went missing. It reports `Files: 3 home, 0 workspace`
  today (`keybindings.json`, `statusline.sh` and
  `.config/sbxwrap/claude-code/managed-settings.json`); it read 3 before the
  `commit` skill moved to `profile/docker/skills/`, then 2 until the managed settings
  file was added.
- `validate` also flags deprecations. On v0.37.0 every `internal/assets/kits/network-*` spec
  here drew `deprecated field "network.allowedDomains": use
  'caps.network.allow' instead (kit-spec v2)` — the field ultimately shipped
  as `permissions.network.allow` in the v0.38 kit reference, and the specs
  here are migrated to `schemaVersion: "2"` accordingly.

### What order creation-time hooks actually run in

Measured on v0.38 (schema v2) with a probe kit whose install and startup
commands each dumped the state of `$HOME`, created alongside `profile/kits/dotfiles`:

```
the kit's own files/  →  setup.install  →  sbx's own seeding of $HOME  →  setup.startup
```

Two of those positions moved since the v0.37 measurement (which had
`commands.install` running before even its own kit's `files/`):

- **`files/` now land before install.** `~/.config/git/ignore` and the probe
  kit's own marker both existed at install time. Do not rely on the old
  inverse order.
- **`setup.startup` did not exist in v1.** It runs *after* sbx's seeding
  (`~/.gitconfig` and `~/.gitignore_global` existed, `core.excludesFile` was
  already seeded) — and again on **every** subsequent `start`, as the
  requested user with `$HOME` and `WORKSPACE_DIR` set. Dispatch is
  asynchronous: it does not gate the agent's attach, so a command probing
  right after `sbx exec` wakes a sandbox can observe the log before the hook
  finishes.

Unchanged at the moment an install command runs:

- `$HOME` is correct (`/home/agent`, uid 1000) and `WORKSPACE_DIR` is set —
  so the environment is not the problem people reach for first;
- **sbx has not seeded `$HOME` yet.** Neither `~/.gitconfig` nor
  `~/.gitignore_global` existed. sbx writes them *afterwards*.

The consequence: an install command **cannot durably set anything sbx also
writes**. `profile/kits/dotfiles` shipped a `git config --global core.excludesFile`
install command for months that succeeded every time and was overwritten
seconds later by sbx's `core.excludesFile=~/.gitignore_global`; the kit never
once worked. With v2 that repoint lives in the kit's `setup.startup`, which
lands after the seeding and re-asserts on every start; the launcher-side
workaround (`internal/dotfiles`) is gone.

The repoint no longer covers the primary workspace repository. Since v0.49.1
sbx writes a `# >>> sbx host ignore` block into `~/.gitignore_global` — a
snapshot of the paths the host ignored *that existed at creation*, not the
host's patterns — and points `core.excludesFile` back at that file for the
workspace gitdir through an `includeIf` in `~/.gitconfig`, repeated in
command-line scope via `GIT_CONFIG_COUNT`/`GIT_CONFIG_KEY_0=include.path`
(observed on a live sandbox; the documented part is only the snapshot, see
docs.docker.com/ai/sandboxes/workflows/git/#git-ignore-rules). No global
setting can beat command-line scope, so `profile/kits/dotfiles` also copies its
gitignore into `~/.gitignore_global` as a `# >>> sbxwrap dotfiles` block on
every start. Other repositories in the sandbox still get the repointed file.

The same trap did not catch `profile/kits/claude-code`, whose install command used to
merge into `~/.claude/settings.json` — verified applied on a live sandbox — so
sbx's settings seeding is evidently not a late blind overwrite the way the git
seeding is. Do not generalise from one to the other; measure. (The kit no
longer writes that file; see the sandbox-managed paths above.)

Note this also means the comment style "mixin install commands run after the
base kit's seeding, so the seeded file already exists here" — which appeared
in two specs in this repository — is wrong as stated.

### Applying a kit change to a sandbox that already exists

Kits are creation-time, so a spec edit does not reach a running sandbox on its
own. Three ways to avoid `sbx rm`:

- **Re-run the install command by hand.** For a change that is only a
  `setup.install` entry, this is the smaller hammer — nothing is recreated
  and there is no kit-list bookkeeping:

  ```bash
  sbx exec <sandbox> -- bash -c '<the kit command>'
  ```

  A stopped sandbox is started first. Note that this recipe no longer covers
  skills — they moved into the image. The settings files of
  `profile/kits/claude-code` and `profile/kits/codex-config` take both halves, `sbx cp` for the file
  and then the install command, as root:

  ```bash
  sbx cp ./profile/kits/claude-code/files/home/. <sandbox>:/home/agent/
  sbx exec -u root <sandbox> -- install -D -m 0644 \
    /home/agent/.config/sbxwrap/claude-code/managed-settings.json \
    /etc/claude-code/managed-settings.d/50-sbxwrap.json
  ```

  For codex, the same with `profile/kits/codex-config` and
  `/home/agent/.config/sbxwrap/codex/config.toml` → `/etc/codex/config.toml`.

- **`sbx cp ./profile/kits/<kit>/files/home/. <sandbox>:/home/agent/`** for a changed
  `files/` entry. `sbx cp` moves directories in either direction as long as
  exactly one side is `SANDBOX:PATH`.

- **`sbx kit add SANDBOX REFERENCE`** — but read the constraint below first;
  it does not do what it looks like it does. The reference is a directory,
  ZIP, OCI reference, or git URL:

  ```bash
  sbx kit add my-sandbox ./profile/kits/claude-code
  sbx kit add my-sandbox ./mcp-postgres.zip
  sbx kit add my-sandbox ghcr.io/myorg/mcp-postgres:1.0
  sbx kit add my-sandbox git+https://github.com/org/kits.git#dir=mcp-postgres
  ```

  The container is recreated with the kit appended to its original list, but
  kit-owned volumes (agent session state) and the workspace survive — a
  bind-mounted sandbox keeps its host-side mount. Sandboxes created before
  the kit-add recreate feature shipped are refused with a clear error.

  **`kit add` only takes a kit the sandbox does not already have, and only one
  without `files:`.** Both were observed on v0.37.0:

  ```
  400 Bad Request: compose agent from augmented kits: kit_artifacts:
  compose: duplicate kit name "network-custom" — each kit in a composition
  must have a unique name

  ERROR: kit "dotfiles" declares files, which the kit-add recreate flow does
  not yet apply; recreate the sandbox from scratch via `sbx rm` +
  `sbx create --kit` to use this kit
  ```

  So it cannot re-apply an edited spec at all: every kit in this repository
  is either already on the sandbox, ships files, or both. Adding a genuinely
  new, file-less kit is the only thing it does.

  The v0.47 docs now spell the limit out: `kit add` takes a mixin made only
  of `environment.variables`, `setup.install` and
  `permissions.network.allow`, and rejects static files, `setup.startup` and
  `setup.files`. Volumes cannot be attached either.

What is left for an existing sandbox, then:

| Kit content | Re-appliable? |
|---|---|
| `setup.install` | yes — run the command through `sbx exec` |
| `files/home/**` | yes — `sbx cp ./profile/kits/<kit>/files/home/. <sandbox>:/home/agent/` |
| `permissions.network`, `ports` | no — needs `sbx rm` and a fresh create |

Granting one extra host doesn't need a kit edit at all, though —
`sbx policy allow network --sandbox <sandbox> <host>` takes effect on the
running sandbox immediately (see Policy below).

## The shared skills store

Confirmed the hard way, and the least obvious thing here:

- sbx keeps a **persistent skills store shared across sandboxes**, managed by
  `sbx skills` and seeded from the host with `sbx skills import` (which scans
  `~/.agents/skills`, `~/.claude/skills`, and the Copilot/Cursor/Factory
  equivalents). It "lives under the sandbox state directory and is cleared by
  `sbx reset`" — so it outlives any individual sandbox.
- It was **bind-mounted over `~/.claude/skills`** inside the sandbox
  (v0.37.1; under v0.47 docs this describes `readwrite` only — see the
  modes below):

  ```
  bind-6c294a849079afb6 /home/agent/.claude/skills virtiofs rw,relatime 0 0
  ```

  Anything a template image writes to that path is therefore **masked at
  runtime** — the image build succeeds, the files are in the image, and the
  agent never sees them.
- The opt-out is `--skills=off`. Since v0.43.0 (2026-09-15) `sbx create` and
  `sbx run` take a documented tri-state `--skills=off|readonly|readwrite`,
  default `readonly` unless the `skills.defaultMode` setting says otherwise,
  and the mode is fixed at creation — recreate to change it. The v0.47
  reference describes `readonly` as "store linked in read-only, directory
  stays writable" and `readwrite` as "store mounted over it", so the masking
  above may now be limited to `readwrite` (not observed), and since v0.46 kit
  install/startup commands can write their own skills next to a read-only
  store. `--skills=off` stays: it also keeps the sandbox out of the store's
  shared trust boundary, and the image's skills do not depend on how a
  future release links the store in. The same release
  turned the earlier opt-out, `--no-share-skills`, into a deprecated alias of
  `--skills=off`, so passing it now prints:

  ```
  warning: --no-share-skills is deprecated; use --skills=off instead
    try: --skills=off
  ```

  Before v0.43.0 that alias was the only opt-out, and a **hidden flag on the
  agent subcommand** of `sbx create`: on v0.37.1 it appeared in neither
  `sbx create --help` nor `sbx create claude --help`, `sbx run` lacked it
  entirely, and only `sbx skills --help` mentioned it, in prose. It was
  confirmed by probing:

  ```console
  $ sbx create claude --no-share-skills /tmp/__probe__
  The selected workspace does not exist. Would you like to create it? (y/N):
  ```

  An unknown flag would have failed before that prompt. `--skills` is no
  longer tied to that position: the v0.47 reference lists it among `sbx
  create`'s own flags and its examples put it before the agent
  (`sbx run --skills=off claude`), which is where `internal/launcher` now
  passes it, next to `--template` and `--kit`. It passes the flag for
  claude and no other agent (through `skills = "off"` in the profile's
  `[agents.claude]`; without a profile it is not passed), which is what lets
  `profile/docker/Dockerfile` bake claude's skills into the image.
  If a future sbx drops the flag outright, `sbx create` fails loudly with
  `unknown flag` — that half of this dependency cannot rot silently. But if a
  future sbx keeps the flag while changing or ignoring its semantics
  (re-mounting the shared store anyway, say), `sbx create` still succeeds,
  the mount comes back, the image's skills are masked again, and claude
  simply has no skills with no error anywhere — that half can rot silently.
- It applies at **creation time only**. An existing sandbox keeps the mount
  until `sbxwrap claude --recreate`.
- Writing to the store from one sandbox affects every sandbox that has not
  opted out; Docker's own documentation calls the store a shared trust
  boundary. codex and opencode still share it here, but nothing in this
  repository writes to it any more, so they now only see whatever was already
  in the store (nothing, on a fresh host, or leftovers from before this
  change) and will see it stay empty forever after the next `sbx reset` —
  almost certainly harmless, since codex and opencode don't read
  `~/.claude/skills`, but worth knowing if that ever stops being true. (The
  v0.47 docs mount the store for codex at `~/.agents/skills` instead.)
- Several sibling paths were separate volumes rather than the shared store:
  `~/.claude/{projects,sessions,todos,shell-snapshots,statsig}` each mounted
  an ext4 device. A sandbox created on the v3 kits keeps them in the root
  layer instead (see "Disk usage"). Either way they go with the sandbox on
  `sbx rm` — whether a pre-v3 sandbox's volumes are retained since v0.56 was
  not observed — so `--recreate` carries them over through
  `internal/carryover` together with the rest of `~/.claude`.

## Templates

- `sbx template load` takes a tar from `docker image save`;
  `internal/templates` wraps that and skips the load when the image ID has not
  changed.
- A loaded template lives only in sbx's local store, and `sbx create`'s
  `--pull` defaults to `always`. The `sbx template` help prescribes
  `--pull never` for such templates, which `internal/launcher` passes.
- The images here extend `docker/sandbox-templates:<agent>`. v0.47 docs: the
  built-in agents default to the `-docker` variants instead (e.g.
  `claude-code-docker`), which add a private Docker Engine and need
  privileged mode; whether a `--template` image built on one gets that
  treatment has not been checked, so the podman setup in `profile/docker/Dockerfile`
  stays. The contract a
  template image must satisfy — an `agent` user at uid 1000 with passwordless
  sudo, `/etc/sandbox-persistent.sh` sourced by every shell, and so on — is
  not documented upstream beyond the user/sudo/home requirements; the rest
  was reverse-engineered. Expect it to drift.

## Policy

- The global policy here is `deny-all` (`sbx policy init deny-all`), with each
  sandbox's egress granted entirely by its `internal/assets/kits/network-*` kits (and the profile's `network-custom`). Kit
  composition appends allow and deny lists across kits, and deny wins on
  overlap.
- `sbx policy log <sandbox>` is the way to find what a sandbox tried to reach
  and was blocked from — the first thing to check when a bridge or a package
  manager fails.
- `sbx policy allow network --sandbox <sandbox> <hosts>` adds a rule scoped to
  one sandbox and it takes effect **immediately** — the one egress change that
  needs no recreate. Confirmed on v0.37.0:
  - In `sbx policy ls <sandbox> --json --type network`, a rule added this way
    carries a UUID `name`, `editable: true`, and
    `scope`/`sandbox_id` naming the sandbox; a kit's rule is one big entry
    named `kit:<sandbox>` with `editable: false`. `internal/netpolicy` keys on
    both to tell them apart.
  - `RESOURCES` is comma-separated, so several hosts fit in one rule. v0.47
    docs: policy rules take multi-label (`**.example.test`) wildcards, globs
    and character classes that kit specs cannot enforce yet, and reject
    malformed patterns (since v0.45) instead of storing a rule that matches
    nothing.
  - Since v0.45 a new rule covers TCP only; UDP needs `--protocol udp` (or
    `tcp,udp`). `sbx policy ls --json` shows the transports as `actions`
    (`net:connect:tcp`, `net:connect:udp`; v0.37 printed no `actions`).
    `internal/netpolicy` stores them and replays each protocol set with its
    own `--protocol`. A rule with any other action (`--method`/`--path`) is
    not replayed.
  - `sbx policy deny network` takes the same `--sandbox` and `--protocol`
    (CLI reference; not run against a live sandbox), and a manual deny shows
    up in `sbx policy ls --json` with `decision: deny`. `internal/netpolicy`
    stores and replays those as well.
  - **Sandbox-scoped rules are deleted with the sandbox** on `sbx rm` — they
    do not linger keyed by name. That is why the launcher snapshots them to
    `${XDG_CONFIG_HOME:-~/.config}/sbxwrap/network.json` and replays them
    after a create.
- Port publishing is ingress and is **not** governed by the policy. Anything
  published is reachable by any process on the host, so publish to loopback
  only and remember that a service in the sandbox may have no authentication of
  its own.
