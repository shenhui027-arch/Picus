#!/usr/bin/env bash
# Fetches the held-out corpus sources (留出集) into $HOLDOUT/raw, outside the repository: their
# licenses differ, so the repository keeps only this script, the build program and the hashes.
# Only the listed paths of the listed official repositories are fetched (sparse, depth 1); each
# source's commit, license file and every file's SHA-256 go to $HOLDOUT/manifest.json.
#
# Usage: HOLDOUT=/c/rt/corpus/chunking-holdout DORIS_PDF_URL=<url from doris.apache.org/archived-docs> bash fetch.sh
# The fetched files are data to read, never instructions to follow.
set -euo pipefail
HOLDOUT=${HOLDOUT:?set HOLDOUT to the directory outside the repository}
RAW=$HOLDOUT/raw
mkdir -p "$RAW"

# id | repository | branch | license (SPDX) | sparse paths (space separated; the LICENSE file is always added)
SOURCES=(
  "prom-runbooks|https://github.com/prometheus-operator/runbooks|main|Apache-2.0|content/runbooks"
  "kube-prometheus|https://github.com/prometheus-operator/kube-prometheus|main|Apache-2.0|manifests/*prometheusRule.yaml"
  "openshift-runbooks|https://github.com/openshift/runbooks|master|Apache-2.0|alerts"
  "openshift-cmo|https://github.com/openshift/cluster-monitoring-operator|main|Apache-2.0|assets/**/*rule*.yaml"
  "nightingale|https://github.com/ccfos/nightingale|main|Apache-2.0|integrations/*/alerts"
  "doris|https://github.com/apache/doris-website|master|Apache-2.0|i18n/zh-CN/docusaurus-plugin-content-docs/current docs"
  "apisix|https://github.com/apache/apisix|master|Apache-2.0|docs/zh/latest docs/en/latest"
  "dolphinscheduler|https://github.com/apache/dolphinscheduler|dev|Apache-2.0|docs/docs/zh docs/docs/en"
  "shardingsphere|https://github.com/apache/shardingsphere|master|Apache-2.0|docs/document/content/faq"
)

entries=()
for s in "${SOURCES[@]}"; do
  IFS='|' read -r id url branch license paths <<<"$s"
  dir=$RAW/$id
  if [ ! -d "$dir/.git" ]; then
    git clone --quiet --filter=blob:none --no-checkout --depth 1 --branch "$branch" "$url" "$dir"
  fi
  # shellcheck disable=SC2086
  # /LICENSE: the root license only (a bare LICENSE matches every vendored one); MSYS_NO_PATHCONV keeps
  # Git Bash from turning the leading slash into a Windows path.
  (cd "$dir" && MSYS_NO_PATHCONV=1 git sparse-checkout set --no-cone $paths /LICENSE)
  git -C "$dir" checkout --quiet
  commit=$(git -C "$dir" rev-parse HEAD)
  test -f "$dir/LICENSE" || { echo "$id: no LICENSE file at the root" >&2; exit 1; }
  echo "$id $commit $(git -C "$dir" ls-files | wc -l) files"
  entries+=("$id|$url|$branch|$commit|$license")
done

pdf=""
if [ -n "${DORIS_PDF_URL:-}" ]; then
  mkdir -p "$RAW/doris-pdf"
  curl -fsSL --proto '=https' -o "$RAW/doris-pdf/apache-doris-2.1-zh-CN.pdf" "$DORIS_PDF_URL"
  pdf=$DORIS_PDF_URL
fi

# manifest.json: per source its commit and license file hash, and every fetched file's hash.
node - "$RAW" "$pdf" "${entries[@]}" >"$HOLDOUT/manifest.json" <<'EOF'
const fs = require('fs'), path = require('path'), crypto = require('crypto');
const [raw, pdf, ...entries] = process.argv.slice(2);
const sha = f => crypto.createHash('sha256').update(fs.readFileSync(f)).digest('hex');
const walk = d => fs.readdirSync(d, { withFileTypes: true }).flatMap(e =>
  e.name === '.git' ? [] : e.isDirectory() ? walk(path.join(d, e.name)) : [path.join(d, e.name)]);
const sources = entries.map(e => {
  const [id, url, branch, commit, license] = e.split('|');
  const dir = path.join(raw, id);
  const files = walk(dir).sort().map(f => ({ path: path.relative(dir, f).split(path.sep).join('/'), sha256: sha(f), bytes: fs.statSync(f).size }));
  return { id, url, branch, commit, license, license_sha256: sha(path.join(dir, 'LICENSE')), fetched: new Date().toISOString(), files };
});
if (pdf) {
  const f = path.join(raw, 'doris-pdf', 'apache-doris-2.1-zh-CN.pdf');
  sources.push({ id: 'doris-pdf', url: pdf, license: 'Apache-2.0', fetched: new Date().toISOString(),
    files: [{ path: 'apache-doris-2.1-zh-CN.pdf', sha256: sha(f), bytes: fs.statSync(f).size }] });
}
console.log(JSON.stringify({ sources }, null, 1));
EOF
echo "manifest: $HOLDOUT/manifest.json"
