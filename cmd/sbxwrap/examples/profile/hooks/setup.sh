#!/usr/bin/env bash
# Runs inside the sandbox, as the agent's user, on every launch. sbxwrap sets
# SBXWRAP_AGENT, SBXWRAP_SANDBOX and SBXWRAP_WORKSPACE. Output is shown only
# when the script fails, and a failure is a warning: the launch goes on.
set -eu

cd "$SBXWRAP_WORKSPACE"

# Per-workspace setup goes here: installing the toolchain a project pins,
# registering a tool with the agent, and so on.
