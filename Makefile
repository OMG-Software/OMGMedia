# Pinned here, not in go.mod, so lint dependencies stay out of the build.
STATICCHECK := honnef.co/go/tools/cmd/staticcheck@v0.8.2

.DEFAULT_GOAL := check
.PHONY: check fmt fmt-check tidy-check vet lint test build dev samples

# Everything that must pass before work is called done.
check: fmt-check tidy-check vet lint test

fmt:
	gofmt -w cmd internal

fmt-check:
	@unformatted=$$(gofmt -l cmd internal) || exit 1; \
	if [ -n "$$unformatted" ]; then \
		echo "These files need gofmt (run 'make fmt'):"; echo "$$unformatted"; exit 1; \
	fi

tidy-check:
	go mod tidy -diff

vet:
	go vet ./...

lint:
	go run $(STATICCHECK) ./...

# The race detector needs cgo, so this needs a C compiler. The build doesn't.
test:
	CGO_ENABLED=1 go test -race ./...

# The static binary, in bin/.
build:
	CGO_ENABLED=0 go build -trimpath -o bin/omgmedia ./cmd/omgmedia

# Run the server with its data in .dev/.
dev:
	go run ./cmd/omgmedia -data-dir .dev -log-level debug

# Generate test media in testdata/media/.
samples:
	go run ./internal/testmedia/gensamples -out testdata/media
