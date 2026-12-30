# Builds the single picus image: the console is compiled first and embedded into the Go binary.
# Build context is the repository root.

# BEGIN EDGE
ARG EDGE_GO_IMAGE=golang:1.27-alpine
ARG EDGE_BASE_IMAGE=alpine:3.21

FROM --platform=$BUILDPLATFORM ${EDGE_GO_IMAGE} AS edge-build
ARG GOPROXY=https://goproxy.cn,direct
ENV CGO_ENABLED=0 GOOS=linux GOAMD64=v1 GOARM64=v8.0 GOWORK=off GOTOOLCHAIN=local
WORKDIR /src/server
COPY server/ ./
ARG EDGE_VERSION=dev
RUN --mount=type=cache,id=picus-gomod,target=/go/pkg/mod --mount=type=cache,id=picus-gobuild,target=/root/.cache/go-build \
    set -eu; \
    for arch in amd64 arm64; do \
      GOARCH=$arch go build -mod=readonly -buildvcs=false -pgo=off -trimpath -ldflags "-s -w -X main.version=${EDGE_VERSION}" \
        -o /out/edge/picus-edge-linux-$arch ./cmd/picus-edge; \
    done; \
    mkdir -p -m 0700 /out/state/picus-edge; \
    if [ "$EDGE_VERSION" != dev ]; then printf '%s\n' "$EDGE_VERSION" > /out/edge/EDGE_VERSION; fi

# Release builds supply this context to the platform build and all Edge image exporters.
FROM scratch AS edge-binaries
COPY --from=edge-build /out/edge/ /binaries/
COPY --from=edge-build /etc/ssl/certs/ca-certificates.crt /ca-certificates.crt
COPY --from=edge-build /out/state/ /state/

# Edge agent image (also used by the compose demo profile).
FROM ${EDGE_BASE_IMAGE} AS edge
ARG TARGETARCH
COPY --chown=0:0 --chmod=0644 --from=edge-binaries /ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --chown=0:0 --chmod=0755 --from=edge-binaries /binaries/picus-edge-linux-${TARGETARCH} /usr/local/bin/picus-edge
COPY --chown=10002:10002 --chmod=0700 --from=edge-binaries /state/ /var/lib/
USER 10002:10002
VOLUME /var/lib/picus-edge
ENTRYPOINT ["picus-edge"]
CMD ["run"]
# END EDGE

# Debian (glibc) rather than Alpine: musl 1.2.6 implements pwrite() with pwritev2(), which kernels before 4.6
# lack and Docker's seccomp profile there rejects with EPERM, so pnpm's SQLite store index fails with
# "disk I/O error" on such hosts. glibc calls pwrite64 directly. Only the static dist/ leaves this stage.
FROM node:22-bookworm-slim AS web
WORKDIR /src/web
RUN corepack enable
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
# The package store lives in a build cache mount, so later builds download only what changed.
RUN --mount=type=cache,id=picus-pnpm-store,target=/pnpm-store pnpm install --frozen-lockfile --store-dir /pnpm-store
COPY web/ ./
# Keep the chunk-derived inventory out of the embedded console and public assets.
RUN pnpm build && mv dist/.vite/licenses.json /web-licenses.json

FROM golang:1.27-alpine AS server
ARG GOPROXY=https://goproxy.cn,direct
ARG VERSION=dev
ARG BUILD_COMMIT
ARG COMMIT_TIME
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
# Modules and compiled packages live in build cache mounts, so later builds fetch and compile only what changed.
RUN --mount=type=cache,id=picus-gomod,target=/go/pkg/mod go mod download
COPY server/ ./
COPY --from=web /src/web/dist ./internal/web/dist
# timetzdata embeds the time zone database, so the runtime image needs no tzdata package;
# build.tags selects the syntax grammars linked in (see internal/knowledge/code_treesitter.go).
RUN --mount=type=cache,id=picus-gomod,target=/go/pkg/mod --mount=type=cache,id=picus-gobuild,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -tags "timetzdata,$(cat build.tags)" \
      -ldflags "-s -w -X main.version=${VERSION} -X picus/internal/httpapi.buildCommit=${BUILD_COMMIT} -X picus/internal/httpapi.buildTime=${COMMIT_TIME}" \
      -o /out/picus ./cmd/picus

# Inspect the binaries actually copied into the platform, including cached Edge
# releases. Keep only dependency identities, toolchain, architecture and digest.
RUN --mount=type=bind,from=edge-binaries,source=/binaries,target=/edge \
    set -eu; mkdir /out/distribution; \
    for file in /out/picus /edge/picus-edge-linux-amd64 /edge/picus-edge-linux-arm64; do \
      go version -m "$file" > /tmp/buildinfo; \
      sha256sum < "$file" | cut -d ' ' -f1 > "/out/distribution/${file##*/}"; \
      awk 'NR == 1 {print "go", $NF} $1 == "dep" {print $2, $3} \
        $1 == "build" && $2 ~ /^GOARCH=/ {print $2} \
        $1 == "=>" {print "Unsupported module replacement: " $2 > "/dev/stderr"; exit 1}' \
        /tmp/buildinfo >> "/out/distribution/${file##*/}"; \
    done

# The platform and both Edge images use the same release-pinned runtime index.
FROM ${EDGE_BASE_IMAGE}
# /rules holds the custom alert rules; a new named volume mounted there takes this owner.
RUN adduser -D -u 10001 picus && mkdir /data /rules && chown picus:picus /data /rules
COPY --from=server /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=server /out/picus /usr/local/bin/picus
COPY --from=server /out/distribution/ /usr/local/share/picus/distribution/
COPY --from=web /web-licenses.json /usr/local/share/picus/distribution/web.json
# The server hands these out as the install package for managed machines.
COPY --from=edge-binaries /binaries/ /usr/local/share/picus/edge/
# The built-in skills (skills.builtin_dir); an upgrade replaces them with the image.
COPY --from=server /src/server/skills/ /usr/local/share/picus/skills/
USER picus
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=3s --start-period=15s --retries=6 CMD wget -q -O - http://127.0.0.1:8080/readyz | grep -Fxq -e '{"status":"ready"}' -e '{"status":"degraded"}' || exit 1
ENTRYPOINT ["picus"]
