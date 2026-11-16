# Builds the single picus image: the console is compiled first and embedded into the Go binary.
# Build context is the repository root.

# Debian (glibc) rather than Alpine: musl 1.2.6 implements pwrite() with pwritev2(), which kernels before 4.6
# lack and Docker's seccomp profile there rejects with EPERM, so pnpm's SQLite store index fails with
# "disk I/O error" on such hosts. glibc calls pwrite64 directly. Only the static dist/ leaves this stage.
FROM node:22-bookworm-slim AS web
WORKDIR /src/web
RUN corepack enable
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM golang:1.24-alpine AS server
ARG GOPROXY=https://goproxy.cn,direct
ARG VERSION=dev
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
COPY --from=web /src/web/dist ./internal/web/dist
# timetzdata embeds the time zone database, so the runtime image needs no tzdata package;
# build.tags selects the syntax grammars linked in (see internal/knowledge/code_treesitter.go).
RUN CGO_ENABLED=0 go build -trimpath -tags "timetzdata,$(cat build.tags)" -ldflags "-s -w -X main.version=${VERSION}" -o /out/picus ./cmd/picus
# The Edge agent for managed machines, served by the platform for download and packaged as the edge image below.
RUN for arch in amd64 arm64; do \
      CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/edge/picus-edge-linux-$arch ./cmd/picus-edge || exit 1; \
    done

# Edge agent image (compose profile "demo"): a stand-in managed machine.
FROM alpine:3.21 AS edge
ARG TARGETARCH
COPY --from=server /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=server /out/edge/picus-edge-linux-${TARGETARCH} /usr/local/bin/picus-edge
RUN adduser -D -u 10002 picus-edge && mkdir -m 0700 /var/lib/picus-edge && chown picus-edge /var/lib/picus-edge
USER picus-edge
VOLUME /var/lib/picus-edge
ENTRYPOINT ["picus-edge"]
CMD ["run"]

FROM alpine:3.21
# /rules holds the custom alert rules; a new named volume mounted there takes this owner.
RUN adduser -D -u 10001 picus && mkdir /data /rules && chown picus /data /rules
COPY --from=server /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=server /out/picus /usr/local/bin/picus
# The server hands these out as the install package for managed machines.
COPY --from=server /out/edge/ /usr/local/share/picus/edge/
USER picus
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["picus"]
