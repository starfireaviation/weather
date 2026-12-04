VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

.PHONY: run test vet lint build image clean

## run: serve on http://localhost:8080 with live data from aviationweather.gov
run:
	LOG_FORMAT=text LOG_LEVEL=debug go run -ldflags "-X main.version=$(VERSION)" ./cmd/weather

## test: unit tests (no network: they use the files in internal/awc/testdata)
test:
	go test -race ./...

vet:
	go vet ./...

## lint: the same checks CI runs
lint: vet
	go run honnef.co/go/tools/cmd/staticcheck@latest ./...
	go run golang.org/x/vuln/cmd/govulncheck@latest ./...

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/weather ./cmd/weather

## image: build the container image for this machine's platform
image:
	docker build --build-arg VERSION=$(VERSION) -t weather:$(VERSION) .

clean:
	rm -rf bin
