BIN           = register
PREFIX       ?= $(HOME)/bin
LIBEXEC_DIR   = $(PREFIX)/libexec
BUILD_DIR     = $(CURDIR)/.build
SERVICES_DIR ?= $(HOME)/Library/Services
QA_DIR        = $(CURDIR)/quickaction
WORKFLOWS     = add-to-binder binder-of make-placeholder

# The metadata engine is a separate project. Pin the tag the checks run against;
# bump it deliberately rather than drifting to whatever main happens to be.
FILEANCHOR_REPO    ?= https://github.com/rhsev/fileanchor.git
FILEANCHOR_VERSION ?= 1.6.0

# The Markdown layer is read through grubber, so the album checks need it the
# same way half the suite needs the engine. Same rule: pin a tag.
GRUBBER_VERSION ?= v0.22.2

# What the two tags name today. A tag can be moved to other content, a commit
# and a SHA-256 cannot, so `make fileanchor` and `make grubber` stop when the
# download is something else. These change together with the versions above:
# the commit is `git ls-remote $(FILEANCHOR_REPO) refs/tags/<tag>`, the sums
# are the `digest` of each release asset, or `shasum -a 256` of the download.
FILEANCHOR_COMMIT ?= b852205dd6574f74a49fcbea10ed5ade338ce5cf
FILEANCHOR_SHA256_linux_amd64 ?= 3935f62ab65d77487b6525d5ad6aa7548318e8dd540fe21fabf161ac210d5661
FILEANCHOR_SHA256_linux_arm64 ?= 47b59bdfa65581af7b7b64187c3d096109729a4e0cfef636d596d0b18351b741
GRUBBER_SHA256_macos_amd64 ?= 28e632d4aa5d4e0aad22c9d6af161c7319a78538cf029ce181d78f7075bebaba
GRUBBER_SHA256_macos_arm64 ?= 4370f0ec853c143bfd300a34fd14948e6648406ab4feadb3109d417419d70354
GRUBBER_SHA256_linux_amd64 ?= 57409f435a8b50fd23e74e98952150648a8003eade169b29c3b08c5fb279c6e2
GRUBBER_SHA256_linux_arm64 ?= 70fd120478b7a81599c141fbcaec8fda5136f591891c789fcbf545d5e905e54b

# The licence text each tag carries. The release scripts put a copy into the
# bundle and stop when the download is another text.
FILEANCHOR_LICENSE_SHA256 ?= f1a4e45cd50ab42096f683026654fc75420fefe1f04dd6c196d4f19a516c045d
GRUBBER_LICENSE_SHA256 ?= 256c0db882aac967f5131cc8a6d1708ba8ffb3fc6a64181dd771817ca5397b0f

# Stamp the version from the tag rather than trusting a literal in main.go,
# which shipped 1.4.0 as 1.3.0. A dirty or untagged tree says so in --version.
VERSION := $(shell git describe --tags --dirty --always 2>/dev/null | sed 's/^v//')
# Outside a checkout (a source tarball) describe says nothing, and an empty
# -X would stamp an empty version; fall back to the variable's own default.
ifeq ($(VERSION),)
VERSION := dev
endif
LDFLAGS := -X main.registerVersion=$(VERSION)

# `make -s pin-NAME` prints a variable of this file. The scripts read the
# versions, the commit and the sums above with it (scripts/pins.sh).
pin-%:
	@echo $($*)

.PHONY: build fileanchor grubber link unlink install uninstall install-services uninstall-services install-fileref-app uninstall-fileref-app test test-fileref

build:
	go build -ldflags="$(LDFLAGS)" -o $(CURDIR)/$(BIN) ./cmd/register

# Release assets are named <tool>-<macos|linux>-<amd64|arm64>, while uname
# says Darwin or Linux and x86_64, arm64 or aarch64.
HOST_OS   = $(subst darwin,macos,$(shell uname -s | tr A-Z a-z))
HOST_ARCH = $(subst aarch64,arm64,$(subst x86_64,amd64,$(shell uname -m)))

# Linux has sha256sum, macOS has shasum.
SHA256SUM = $(shell command -v sha256sum >/dev/null 2>&1 && echo sha256sum || echo shasum -a 256)

# $(call fetch,URL,FILE,SHA256): download to FILE.part, compare the sum, and
# only then move it to FILE, so an unchecked download never sits at the path
# the tests and `make install` use. The sum is compared as text: `-c` on the
# sha256sum of macOS exits 0 for a line it cannot read.
define fetch
	@test -n "$(3)" || { echo "no SHA-256 known for $(1); set it in the Makefile next to the version" >&2; exit 1; }
	@mkdir -p $(dir $(2))
	@curl -fsSL -o $(2).part $(1)
	@test "$$($(SHA256SUM) < $(2).part | cut -d' ' -f1)" = "$(3)" || { echo "$(1): SHA-256 is not $(3)" >&2; rm -f $(2).part; exit 1; }
	@chmod 755 $(2).part
	@mv $(2).part $(2)
endef

# The fileanchor engine at the pinned tag. On macOS it is built from source
# and needs a Swift toolchain (Xcode or the Command Line Tools); arm64, 13 or
# later. On Linux the tag's release binary is fetched, like grubber's; the
# Linux engine needs kernel 6.6 or later.
fileanchor:
ifeq ($(HOST_OS),macos)
	@rm -rf $(BUILD_DIR)/fileanchor-src
	@git clone --depth 1 --branch $(FILEANCHOR_VERSION) $(FILEANCHOR_REPO) $(BUILD_DIR)/fileanchor-src
	@test "$$(git -C $(BUILD_DIR)/fileanchor-src rev-parse HEAD)" = "$(FILEANCHOR_COMMIT)" || { \
		echo "fileanchor $(FILEANCHOR_VERSION) is not commit $(FILEANCHOR_COMMIT)" >&2; exit 1; }
	@cd $(BUILD_DIR)/fileanchor-src && swift build -c release
	@install -m 755 $(BUILD_DIR)/fileanchor-src/.build/release/fileanchor $(BUILD_DIR)/fileanchor
	@echo "→ $(BUILD_DIR)/fileanchor ($(FILEANCHOR_VERSION))"
else
	$(call fetch,https://github.com/rhsev/fileanchor/releases/download/$(FILEANCHOR_VERSION)/fileanchor-$(HOST_OS)-$(HOST_ARCH),$(BUILD_DIR)/fileanchor,$(FILEANCHOR_SHA256_$(HOST_OS)_$(HOST_ARCH)))
	@echo "→ $(BUILD_DIR)/fileanchor ($$($(BUILD_DIR)/fileanchor --version))"
endif

# Fetch grubber's published release binary for this machine, not a source
# build. register imports grubber's package entry from the same tag (go.mod);
# the binary is what the commands that read notes run.
grubber:
	$(call fetch,https://github.com/rhsev/grubber/releases/download/$(GRUBBER_VERSION)/grubber-$(HOST_OS)-$(HOST_ARCH),$(BUILD_DIR)/grubber,$(GRUBBER_SHA256_$(HOST_OS)_$(HOST_ARCH)))
	@echo "→ $(BUILD_DIR)/grubber ($$($(BUILD_DIR)/grubber --version))"

# `install` copies, and stays that way: this repo is published, and an
# outsider's clone is not a stable location to point a symlink at. On the
# development machine use `make link` instead.
#
# `register` is a single self-contained Go binary. The engine is installed
# alongside it under libexec/, which is where the binary looks when neither
# $FILEANCHOR nor a `fileanchor` on PATH resolves. Run `make fileanchor` first,
# or install the engine yourself and skip that step. grubber goes the same way
# when `make grubber` has fetched it.
install: build
	install -d $(PREFIX)
	install -m 755 $(CURDIR)/$(BIN) $(PREFIX)/$(BIN)
	@if [ -x $(BUILD_DIR)/fileanchor ]; then \
		install -d $(LIBEXEC_DIR); \
		install -m 755 $(BUILD_DIR)/fileanchor $(LIBEXEC_DIR)/fileanchor; \
		echo "installed $(PREFIX)/register + $(LIBEXEC_DIR)/fileanchor"; \
	else \
		echo "installed $(PREFIX)/register"; \
		echo "note: no engine installed — put fileanchor on PATH, set \$$FILEANCHOR, or run 'make fileanchor && make install'"; \
	fi
	@if [ -x $(BUILD_DIR)/grubber ]; then \
		install -d $(LIBEXEC_DIR); \
		install -m 755 $(BUILD_DIR)/grubber $(LIBEXEC_DIR)/grubber; \
		echo "installed $(LIBEXEC_DIR)/grubber"; \
	fi

# Development machine: link once, then `make build` is all that deploying takes.
link: build
	@install -d $(PREFIX)
	@ln -sfn $(CURDIR)/$(BIN) $(PREFIX)/$(BIN)
	@echo "linked $(PREFIX)/$(BIN) -> $(CURDIR)/$(BIN)"

unlink:
	rm -f $(PREFIX)/$(BIN)

uninstall:
	rm -f $(PREFIX)/register
	rm -f $(LIBEXEC_DIR)/fileanchor
	-rmdir $(LIBEXEC_DIR) 2>/dev/null || true

# Finder Quick Actions. The workflows call the scripts in this repo (the repo
# path is substituted at install time); adjust the environment in
# ~/.config/fileregister/quickaction.env — see quickaction/README.md.
# enable-quickactions.sh writes the pbs activation entry (without it the actions
# register but stay invisible in the context menu) and restarts the Finder.
install-services:
	@for wf in $(WORKFLOWS); do \
		dest="$(SERVICES_DIR)/fileregister-$$wf.workflow"; \
		rm -rf "$$dest"; \
		cp -R "$(QA_DIR)/$$wf.workflow" "$$dest"; \
		sed -i '' "s|@@QA_DIR@@|$(QA_DIR)|g" "$$dest/Contents/document.wflow"; \
		echo "installed $$dest"; \
	done
	@$(QA_DIR)/enable-quickactions.sh $(foreach wf,$(WORKFLOWS),"$(SERVICES_DIR)/fileregister-$(wf).workflow")

uninstall-services:
	@for wf in $(WORKFLOWS); do rm -rf "$(SERVICES_DIR)/fileregister-$$wf.workflow"; done

# "Open Original.app" opens the original of a .ref placeholder on a double-click
# (FILEREF.md). It calls the script in this repo, like the Quick Actions.
APPS_DIR  ?= $(HOME)/Applications
LSREGISTER = /System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister

install-fileref-app:
	@mkdir -p "$(APPS_DIR)"
	@$(QA_DIR)/make-fileref-app.sh "$(APPS_DIR)"
	@$(LSREGISTER) -f "$(APPS_DIR)/Open Original.app"

uninstall-fileref-app:
	@$(LSREGISTER) -u "$(APPS_DIR)/Open Original.app" 2>/dev/null || true
	rm -rf "$(APPS_DIR)/Open Original.app"

# Unit tests plus self-contained golden tests (cmd/register/testdata/*.golden).
# Roughly half the suite drives a live engine and SKIPS without one, so run
# `make fileanchor` first for a meaningful pass. Regenerate golden files after an
# intended change with: go test -update ./...
test:
	go test ./...

# The placeholder scripts (FILEREF.md) against a register of their own. Needs
# a built ./register and a fileanchor engine; shows no dialog, opens nothing.
test-fileref: build
	$(QA_DIR)/test-fileref.sh
