initialise:
	pre-commit --version || brew install pre-commit
	pre-commit install --install-hooks
	pre-commit run -a

# Builds the release archives into dist/ the way the release-snapshot check does, without signing
# or publishing.
build:
	goreleaser release --snapshot --clean --skip=sign,publish

BIN_DIR := $(or $(shell go env GOBIN),$(shell go env GOPATH)/bin)

# Stamp a local install with the version it was built from, the way goreleaser stamps a release
# (.goreleaser.yml); without these ldflags the binary reports the placeholder in pkg/common.
MODULE = $(shell go list -m)
GIT_SUMMARY = $(shell git describe --tags --always --dirty)
GIT_TAG = $(shell git describe --tags --abbrev=0 2>/dev/null)
GIT_BRANCH = $(shell git rev-parse --abbrev-ref HEAD)
GIT_COMMIT = $(shell git rev-parse HEAD)
VERSION_LDFLAGS = -X '$(MODULE)/pkg/common.SUMMARY=$(GIT_SUMMARY)' \
	-X '$(MODULE)/pkg/common.BRANCH=$(GIT_BRANCH)' \
	-X '$(MODULE)/pkg/common.VERSION=$(GIT_TAG)' \
	-X '$(MODULE)/pkg/common.COMMIT=$(GIT_COMMIT)'

# Installs whatsapp-mcp and, beside it, the backup launcher that setup copies into the state directory.
# The launcher runs whatsapp-mcp at the path fixed here, so it keeps working when whatsapp-mcp is rebuilt.
# -buildvcs=false leaves out Go's own git stamp, which changes when the clone has untracked files and so
# changes the binary's hash, voiding a macOS permission grant tied to it, with no change to the code.
# VERSION_LDFLAGS stamps the version and commit instead.
install:
	CGO_ENABLED=1 go install -buildvcs=false -ldflags "$(VERSION_LDFLAGS)" .
	CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags "-X main.target=$(BIN_DIR)/whatsapp-mcp" \
		-o "$(BIN_DIR)/whatsapp-mcp-backup" ./cmd/whatsapp-mcp-backup

# The targets below run `whatsapp-mcp setup`, the same command a Homebrew install uses, so there is
# one code path. `make setup` does everything; the others run one step each.
SETUP = "$(BIN_DIR)/whatsapp-mcp" setup

setup: install
	$(SETUP)

# Downloads the Whisper model, checking its size and SHA-256, unless it is already there.
model: install
	$(SETUP) --skip-clients --skip-backup

register: install
	$(SETUP) --skip-model --skip-backup --client claude-code

# Installs the hourly backup job. An existing launcher is kept, because its Full Disk Access grant
# belongs to that exact file.
backup-agent: install
	$(SETUP) --skip-model --skip-clients

AGENT_LABEL = com.swade1987.whatsapp-mcp.backup

# Runs the job now, restarting it if it is already running.
backup-now:
	launchctl kickstart -k gui/$$(id -u)/$(AGENT_LABEL)

# Builds the documentation site into site/, the way .github/workflows/docs.yml does. The home page is
# generated from README.md first. Needs Zensical: pip install -r .github/requirements/docs.txt
docs:
	python3 .github/scripts/docs-index.py
	zensical build --clean

# Serves the documentation site at http://localhost:8000 and rebuilds it when a page changes.
# The home page is generated once, so run this again after editing README.md.
docs-serve:
	python3 .github/scripts/docs-index.py
	zensical serve
