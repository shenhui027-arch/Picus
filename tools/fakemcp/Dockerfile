# Simulated external MCP service for local verification. Not part of the product image.
FROM golang:1.24-alpine AS build
ENV GOPROXY=https://goproxy.cn,direct CGO_ENABLED=0
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
RUN go build -trimpath -ldflags="-s -w" -o /out/fakemcp .

FROM alpine:3.20
COPY --from=build /out/fakemcp /usr/local/bin/fakemcp
USER nobody
EXPOSE 8090
ENTRYPOINT ["fakemcp"]
