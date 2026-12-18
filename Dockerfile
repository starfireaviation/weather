# syntax=docker/dockerfile:1
# Builds a small, static weather binary on the build machine's own platform and
# cross-compiles for the target (arm64 for the Turing Pi / Raspberry Pi
# nodes, amd64 for anything else), so no emulation is needed.

FROM --platform=$BUILDPLATFORM golang:1.27.5 AS build
ARG TARGETOS TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/weather ./cmd/weather

# distroless/static: no shell or package manager, CA certificates included
# (for aviationweather.gov), runs as uid 65532.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/weather /weather
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/weather"]
