# syntax=docker/dockerfile:1

# A skeleton for the template images: one shared stage, one stage per agent.
# `sbxwrap templates` builds each [[templates]] entry of sbxwrap.toml with its
# `target` and `build_args`, and loads the images that changed into sbx.
#
# Keep agent configuration out of the image and in kits, so that changing it
# does not take a rebuild. What belongs here is what is slow or needs root:
# packages, toolchains, browsers, skills and plugins.
#
# The images do not need to update the agent: sbxwrap runs the agent's own
# update command after creating a sandbox. An image that only changes when
# this file does keeps old layers from piling up under existing sandboxes.

ARG AGENT

FROM docker/sandbox-templates:${AGENT} AS base

# Tooling every agent gets. The image's user is `agent`, with passwordless sudo.
RUN sudo apt-get update -qq \
    && sudo apt-get install -y -qq --no-install-recommends jq \
    && sudo rm -rf /var/lib/apt/lists/*

RUN mkdir -p "$HOME/.local/bin"
ENV PATH="/home/agent/.local/bin:$PATH"

# A private package registry or proxy is set up here. The token is a build
# secret (`secrets = ["id=registry_token,env=REGISTRY_TOKEN"]` on the template
# in sbxwrap.toml), so it never ends up in a layer; allow the registry's hosts
# in kits/network-custom so the sandbox can reach them afterwards.
#
# RUN --mount=type=secret,id=registry_token,env=REGISTRY_TOKEN \
#     npm config set registry https://npm.registry.example.test/ \
#     && npm config set //npm.registry.example.test/:_authToken "$REGISTRY_TOKEN"

# Third-party binaries are best fetched in a stage of their own with
# `ADD --checksum=sha256:... <url> /file` and copied in from there, rather
# than piped from curl into a shell.

FROM base AS claude-code

# Skills baked into the image. ~/.claude/skills is where sbx mounts its shared
# skills store, which would hide these: hence `skills = "off"` for claude in
# sbxwrap.toml. Changing a skill takes `sbxwrap templates` and a --recreate.
COPY --chown=agent:agent skills/ /home/agent/.claude/skills/

# Plugins can be installed here too. One enabled in ~/.claude/settings.json is
# lost when sbx rewrites that file, so enable it under `enabledPlugins` in the
# managed settings of kits/claude-config instead.

FROM base AS codex

FROM base AS opencode
