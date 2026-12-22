# Pinned here, not in go.mod, so lint dependencies stay out of the build.
STATICCHECK := honnef.co/go/tools/cmd/staticcheck@v0.8.2

.DEFAULT_GOAL := check
.PHONY: check fmt fmt-check tidy-check vet lint test build dev samples web web-check web-dev e2e fuzz

# The Go code. Not web/node_modules, which has some too.
GOFILES := cmd internal web/embed.go web/embed_test.go

# Everything that must pass before work is called done.
check: fmt-check tidy-check vet lint test web-check

fmt:
	gofmt -w $(GOFILES)

fmt-check:
	@unformatted=$$(gofmt -l $(GOFILES)) || exit 1; \
	if [ -n "$$unformatted" ]; then \
		echo "These files need gofmt (run 'make fmt'):"; echo "$$unformatted"; exit 1; \
	fi

tidy-check:
	go mod tidy -diff

vet:
	go vet ./...
	go vet -tags loadtest ./cmd/omgmedia
	go vet -tags pretendonline ./internal/online

lint:
	go run $(STATICCHECK) ./...

# The race detector needs cgo, so this needs a C compiler. The build doesn't.
test:
	CGO_ENABLED=1 go test -race ./...

# Look for input that a parser can't handle, for half a minute each.
fuzz:
	packaging/test/fuzz.sh

# Install the web interface's packages when the lock file changes.
web/node_modules/.package-lock.json: web/package.json web/package-lock.json
	cd web && npm ci --no-fund --no-audit
	@touch $@

# Types, lint and unit tests of the web interface.
web-check: web/node_modules/.package-lock.json
	cd web && npm run --silent check

# Build the web interface, for embedding.
web: web/node_modules/.package-lock.json
	cd web && npm run --silent build

# Try the built server in browsers. Needs "npx playwright install chromium" in web/.
e2e: build
	cd web && npm run --silent e2e

# The static binary, in bin/, with the web interface inside.
build: web
	CGO_ENABLED=0 go build -trimpath -o bin/omgmedia ./cmd/omgmedia

# Run the server with its data in .dev/.
dev:
	go run ./cmd/omgmedia -data-dir .dev -log-level debug

# Serve the web interface with live reloading, on port 5173. Needs "make dev" too.
web-dev: web/node_modules/.package-lock.json
	cd web && npm run --silent dev

# Generate test media in testdata/media/.
samples:
	go run ./internal/testmedia/gensamples -out testdata/media
