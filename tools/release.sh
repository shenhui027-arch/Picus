#!/usr/bin/env bash
# Builds a release package under dist/: the platform image, the Edge image (for the Kubernetes DaemonSet),
# install.sh, the application.yaml template, the compose files, config and SHA256SUMS.
# With --bundle it also saves every image the package needs into one file, for offline installs.
# Usage: tools/release.sh <version> [--bundle]
set -euo pipefail
ROOT=$(git rev-parse --show-toplevel)
cd "$ROOT"

usage() { echo "用法：tools/release.sh <版本号，如 1.2.0> [--bundle]" >&2; exit 2; }
V=${1:-}
[ -n "$V" ] || usage
shift
BUNDLE=""
for arg in "$@"; do
  case $arg in --bundle) BUNDLE=1 ;; *) echo "未知参数：$arg" >&2; usage ;; esac
done
# A fixed version only: install.sh pins exactly this tag and upgrade compares it.
[[ $V =~ ^[0-9]+\.[0-9]+\.[0-9]+([-.][0-9A-Za-z.]+)?$ ]] || { echo "版本号格式不正确（不能用 latest）：$V" >&2; exit 2; }

case $(docker info --format '{{.Architecture}}') in
  x86_64 | amd64) ARCH=amd64 ;;
  aarch64 | arm64) ARCH=arm64 ;;
  *) echo "不支持的构建机架构：$(docker info --format '{{.Architecture}}')" >&2; exit 1 ;;
esac

docker build -f deploy/Dockerfile --build-arg VERSION="$V" ${GOPROXY:+--build-arg GOPROXY="$GOPROXY"} -t "picus/picus:$V" .
# Same build arguments, so the Edge target reuses the stages just built.
docker build -f deploy/Dockerfile --target edge --build-arg VERSION="$V" ${GOPROXY:+--build-arg GOPROXY="$GOPROXY"} -t "picus/picus-edge:$V" .

NAME=picus-$V-linux-$ARCH
OUT=dist/$NAME
rm -rf "$OUT" "$OUT.tar.gz"
mkdir -p "$OUT/images"
cp deploy/install.sh deploy/application.template.yaml deploy/compose.yaml deploy/compose.release.yaml deploy/compose.external-observability.yaml \
  deploy/compose.datadir.yaml "$OUT/"
chmod 755 "$OUT/install.sh"
cp -R deploy/config "$OUT/config"
# The rule tests and the development stack's settings are not part of an installation.
rm -rf "$OUT/config/rules/tests" "$OUT/config/dev"
echo "$V" > "$OUT/VERSION"
docker save "picus/picus:$V" | gzip > "$OUT/images/picus-$V.tar.gz"
# Kept apart from the platform image: it is what gets copied to the cluster nodes or an internal registry.
docker save "picus/picus-edge:$V" | gzip > "$OUT/images/picus-edge-$V.tar.gz"
# install.sh checks these before installing. They catch a damaged or edited copy; they are not a signature.
# Git Bash marks binary mode with " *", which busybox sha256sum -c may not read: keep the plain form.
# shellcheck disable=SC2094  # find leaves SHA256SUMS out, so the file being written is never read
(cd "$OUT" && find . -type f ! -name SHA256SUMS | sed 's#^\./##' | LC_ALL=C sort | xargs sha256sum | sed 's/ \*/  /' > SHA256SUMS)
tar -C dist -czf "dist/$NAME.tar.gz" "$NAME"
echo "发布包：dist/$NAME.tar.gz"

if [ -n "$BUNDLE" ]; then
  sh "$OUT/install.sh" bundle --output "dist/picus-$V-images-$ARCH.tar.gz"
fi

# The images are in the package now; the copies in Docker and the build cache are not kept, or the Docker disk
# grows with every release (the engine's own gc does not count cache shared between builds).
docker image rm -f "picus/picus:$V" "picus/picus-edge:$V" >/dev/null 2>&1 || true
docker builder prune -af >/dev/null 2>&1 || true
