#!/usr/bin/env bash
# Keep Git on the host, including in linked worktrees. The checker only needs
# the mounted files and a stream of NUL-separated paths followed by a tar.
quality_check() (
  set -o pipefail
  local ref ref_id base status
  ref="${PICUS_QUALITY_BASE:-master}"
  ref_id=$(git rev-parse --verify --quiet --end-of-options "$ref^{commit}") || {
    status=$?
    [ "$status" -eq 1 ] || return "$status"
    echo "WARN quality 基线 $ref 不可用，改用 HEAD。可用 PICUS_QUALITY_BASE 指定本地提交。"
    ref_id=$(git rev-parse --verify HEAD) || return 1
  }
  base=$ref_id
  if [ -z "${PICUS_QUALITY_BASE:-}" ]; then
    base=$(git merge-base "$ref_id" HEAD) || {
      status=$?
      [ "$status" -eq 1 ] || return "$status"
      echo "WARN quality $ref 与 HEAD 找不到共同祖先，改用 HEAD。请检查浅克隆历史。"
      base=$(git rev-parse --verify HEAD) || return 1
    }
    ref='merge-base(master,HEAD)'
  fi
  echo "quality 基线 $ref $base，比较当前工作树"
  {
    git ls-files -z --cached --others --exclude-standard -- server web &&
      printf '\0' &&
      git archive --format=tar "$base" -- server web
  } | "$@"
)

if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
  cd "$(git rev-parse --show-toplevel)" || exit 2
  quality_check go run tools/quality.go
fi
