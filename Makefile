# Common development tasks for Investor. Run `make help` to list them.

BIN  := bin/investor
INSTALL_DIR ?= $(HOME)/go/bin

# VERSION is the release tag this build is at (v0.1.0), or how far past it
# (v0.1.0-12-gabc1234, plus -dirty with uncommitted changes), for `investor version`.
VERSION := $(shell git describe --tags --match 'v[0-9]*.[0-9]*.[0-9]*' --always --dirty 2>/dev/null)
CONFIG ?= examples/firm.json
# Extra arguments for `make run`, e.g. make run ARGS='--runtime model --objective "Evaluate EUR/USD"'.
ARGS ?= --workflow research

.DEFAULT_GOAL := help
.PHONY: help build install run validate plan serve test vet fmt fmt-check check clean

help: ## List targets
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-10s %s\n", $$1, $$2}'

build: ## Build bin/investor, stamped with its git describe version
	go build -ldflags "-X main.gitDescribe=$(VERSION)" -o $(BIN) ./cmd/investor

# install copies the built binary to $(INSTALL_DIR) (~/go/bin), which is
# usually on PATH, so `investor` runs from anywhere.
install: build ## Build, then install investor to INSTALL_DIR (~/go/bin)
	mkdir -p "$(INSTALL_DIR)"
	install -m 0755 $(BIN) "$(INSTALL_DIR)/investor"

run: build ## Run a workflow (dry-run unless ARGS selects --runtime model)
	./$(BIN) run --config $(CONFIG) $(ARGS)

validate: build ## Validate the configuration and skills
	./$(BIN) validate --config $(CONFIG)

plan: build ## Print the workflow plan
	./$(BIN) plan --config $(CONFIG) $(ARGS)

serve: build ## Serve the HTTP API in the foreground
	./$(BIN) serve --config $(CONFIG)

test: ## Run tests with the race detector
	go test -race ./...

vet: ## Run go vet
	go vet ./...

fmt: ## Format Go code
	gofmt -w .

fmt-check: ## Fail if any Go file is not gofmt-formatted
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

check: fmt-check vet test ## Run the checks required before a PR

clean: ## Remove build output
	rm -rf bin
