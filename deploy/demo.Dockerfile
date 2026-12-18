# Builds the demo load generator (simulated services sending traces and logs). Build context is the repository root.

FROM golang:1.27-alpine AS build
ARG GOPROXY=https://goproxy.cn,direct
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/picus-demo ./cmd/picus-demo

FROM alpine:3.21
RUN adduser -D -u 10001 demo
COPY --from=build /out/picus-demo /usr/local/bin/picus-demo
USER demo
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 CMD pidof picus-demo >/dev/null || exit 1
ENTRYPOINT ["picus-demo"]
