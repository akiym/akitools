# What sbxwrap leaves to the profile: getting build secrets into the
# environment, and building the tools that hooks copy into the sandbox.

# Where the token for the template build comes from. A REGISTRY_TOKEN already
# in the environment wins; otherwise it is read from a secret manager only
# when this target runs (1Password here: `op read`).
REGISTRY_TOKEN_REF ?= op://Personal/registry/token

.PHONY: templates
templates:
	@REGISTRY_TOKEN="$${REGISTRY_TOKEN:-$$(op read "$(REGISTRY_TOKEN_REF)")}" && \
	    export REGISTRY_TOKEN && sbxwrap templates

# A tool a hook copies in has to run in the sandbox: Linux, on the host's own
# architecture. MYTOOL_SRC is a checkout of it beside this profile.
MYTOOL_SRC ?= ../mytool
TOOL_GOARCH ?= $(shell go env GOARCH)

.PHONY: tools
tools:
	cd "$(MYTOOL_SRC)" && GOOS=linux GOARCH=$(TOOL_GOARCH) CGO_ENABLED=0 \
	    go build -trimpath -o "$(CURDIR)/bin/mytool" .

.PHONY: check
check:
	sbxwrap profile check
