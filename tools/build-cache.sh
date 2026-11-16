# Sourced by tools/release.sh and tools/gate.sh: keeps what image builds reuse, within a fixed disk budget.

# The cap on BuildKit's cache. Kept between builds, so the next build only redoes what changed; trimmed after
# each build to the least recently used entries above the cap (the engine's own gc does not count cache
# shared between builds, which is how an uncapped cache once filled the disk).
BUILD_CACHE_CAP=${BUILD_CACHE_CAP:-20gb}

# pull_base_images <Dockerfile>: the images the Dockerfile builds FROM, pulled as ordinary images when
# missing. Ordinary images are not build cache, so trimming the cache never forces them to be downloaded again.
pull_base_images() {
  local img
  for img in $(awk 'toupper($1) == "FROM" { print $2 }' "$1" | sort -u); do
    case $img in *:* | *@*) ;; *) continue ;; esac # a stage name, not an image
    docker image inspect "$img" > /dev/null 2>&1 || docker pull -q "$img" > /dev/null
  done
}

# trim_build_cache: down to $BUILD_CACHE_CAP. The flag is --max-used-space from Docker 27 on, --keep-storage before.
trim_build_cache() {
  if docker builder prune --help 2> /dev/null | grep -q -- '--max-used-space'; then
    docker builder prune -f --max-used-space "$BUILD_CACHE_CAP" > /dev/null 2>&1 || true
  else
    docker builder prune -f --keep-storage "$BUILD_CACHE_CAP" > /dev/null 2>&1 || true
  fi
}
