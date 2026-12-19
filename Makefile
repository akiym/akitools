CURRENT_REVISION = $(shell git rev-parse --short HEAD)
BUILD_LDFLAGS = "-s -w -X main.revision=$(CURRENT_REVISION)"

COMMANDS = \
	binary2png \
	ccwrap \
	cmdsbx \
	command-wrapper \
	docidx \
	gistwrapper \
	git-branch-recent \
	git-sign \
	htmlmd \
	jwt \
	noln \
	o \
	random_string \
	sbx-backup \
	sbxwrap \
	shellcode \
	tobin \
	tohex \
	wag \
	wfind

.PHONY: all
all: build

.PHONY: build
build: bin-darwin

.PHONY: build-all
build-all: bin-darwin bin-linux

# Linking belongs to each platform's build: a link made for a platform that was
# not built would point at a missing or stale binary.
define link-commands
	for c in $(COMMANDS); do ln -sf akitools $(1)/$$c; done
endef

.PHONY: bin-darwin
bin-darwin:
	GOOS=darwin GOARCH=arm64 go build -ldflags=$(BUILD_LDFLAGS) -o bin/darwin-arm64/akitools
	$(call link-commands,bin/darwin-arm64)

.PHONY: bin-linux
bin-linux:
	GOOS=linux GOARCH=amd64 go build -ldflags=$(BUILD_LDFLAGS) -o bin/linux-amd64/akitools
	$(call link-commands,bin/linux-amd64)

# -race needs cgo, i.e. a C compiler and libc headers on the machine.
.PHONY: test
test:
	go test -race ./...

# golangci-lint comes from PATH; the version is pinned in mise.toml.
.PHONY: fmt
fmt:
	golangci-lint fmt

# `run` does not check formatting, hence both steps.
.PHONY: check
check:
	golangci-lint fmt --diff
	golangci-lint run

.PHONY: clean
clean:
	rm -rf bin/*
