# Builds the single picus image: the console is compiled first and embedded into the Go binary.
# Build context is the repository root.

FROM node:22-alpine AS web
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
# timetzdata embeds the time zone database, so the runtime image needs no tzdata package.
RUN CGO_ENABLED=0 go build -trimpath -tags timetzdata -ldflags "-s -w -X main.version=${VERSION}" -o /out/picus ./cmd/picus

FROM alpine:3.21
RUN adduser -D -u 10001 picus && mkdir /data && chown picus /data
COPY --from=server /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=server /out/picus /usr/local/bin/picus
USER picus
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["picus"]
