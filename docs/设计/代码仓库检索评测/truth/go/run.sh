#!/bin/sh
# 在 golang:1.24-alpine 容器内运行：/src 为本目录，/repo 为只读仓库，参数 $1=仓库名
cd /src && GOFLAGS=-mod=mod go build -o /tmp/truthgo . && cd /repo && /tmp/truthgo /repo "$1"
