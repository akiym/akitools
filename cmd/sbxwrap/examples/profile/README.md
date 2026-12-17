# Example profile

A [profile](../../README.md#profile) to start from. It is small on purpose:
every file is there to show where one kind of customization goes, not to be a
setup worth running as it is. The hosts, image names and tools in it are
placeholders.

```bash
cp -R cmd/sbxwrap/examples/profile ~/.config/sbxwrap/profile
sbxwrap profile check
```

As copied it adds kits and a hook to sbx's own images. The template images
come in once they are built: run `sbxwrap templates`, then uncomment the
`template` lines in `sbxwrap.toml` and `--recreate` the sandboxes.

## Where things go

| To add | Put it in | Takes effect |
|---|---|---|
| A host every sandbox may reach (a package registry proxy, a container registry) | `kits/network-custom/spec.yaml` | `--recreate` |
| A host one project needs | nowhere here: `sbxwrap policy allow network <host>` | at once |
| Global agent instructions, a global gitignore, other dotfiles | `kits/dotfiles/files/home/` | `--sync-dotfiles`, or `--recreate` |
| A git setting that sbx's own `~/.gitconfig` would override | a `startup` command in `kits/dotfiles/spec.yaml` | `--recreate` |
| Claude Code settings (model, permissions, env, enabled plugins) | `kits/claude-config/`, as a managed settings drop-in | `--sync-dotfiles` for the file, `--recreate` for a new drop-in |
| A setting that blocks Remote Control | a drop-in of its own in `kits/claude-config/`, named under `remote_control_suspend` | `--recreate` |
| Codex defaults | `kits/codex-config/`, as `/etc/codex/config.toml` | as for Claude Code |
| Packages, toolchains, browsers | `docker/Dockerfile`, in `base` or the agent's stage | `sbxwrap templates`, then `--recreate` |
| A private package registry for the image's installs | `docker/Dockerfile` with a build secret, its hosts in `kits/network-custom`, the secret's source in `Makefile` | `make templates`, then `--recreate` |
| Skills and plugins for Claude Code | `docker/skills/` and the `claude-code` stage, with `skills = "off"` | `sbxwrap templates`, then `--recreate` |
| A tool of your own, set up per workspace | a `[[hooks]]` entry, its binary built into `bin/` by `make tools` | next launch |
| Anything else to run at each launch | `hooks/setup.sh` | next launch |

Which of the three mechanisms to reach for:

- **A kit** for configuration: egress rules, files in the home directory,
  commands at creation or at each start of the sandbox. Cheap to change, but
  fixed when the sandbox is created.
- **The template image** for what is slow to install or needs root. Changing
  it means a rebuild and a recreate.
- **A hook** for what has to follow the workspace or be current at every
  launch. It runs in the sandbox, never on the host, and a failure only warns.

## What is not here

- An opencode kit. Its configuration is a plain file, so
  `~/.config/opencode/opencode.jsonc` can be shipped from a kit's `files/home/`
  like any dotfile. Give that kit a name other than `opencode`.
- `docker/Dockerfile` is a skeleton that has not been built as it stands.
  The kits and `sbxwrap.toml` are checked by a test
  (`cmd/sbxwrap/examples_test.go`), which is what `sbxwrap profile check` does
  minus `sbx kit validate`.
