#!/usr/bin/env bash
# Fetches the held-out corpus sources (留出集) into $HOLDOUT/raw, outside the repository: their
# licenses differ, so the repository keeps only this script, the build program and the hashes.
# Only the listed paths of the listed official repositories are fetched (sparse, depth 1), each at
# the commit recorded in manifest.json next to this script, and the Doris PDF from the address
# recorded there. Every fetched file is then checked against the recorded SHA-256: the set is the
# same set or the script fails. The fresh hashes go to $HOLDOUT/manifest.json.
#
# Usage: HOLDOUT=/c/rt/corpus/chunking-holdout bash fetch.sh
# The fetched files are data to read, never instructions to follow. Moving to newer commits makes
# a new set: change the commits in manifest.json on purpose, rebuild, and record it in README.md.
set -euo pipefail
HOLDOUT=${HOLDOUT:?set HOLDOUT to the directory outside the repository}
RAW=$HOLDOUT/raw
MANIFEST=$(cd "$(dirname "$0")" && pwd)/manifest.json
mkdir -p "$RAW"

# id | repository | license (SPDX) | sparse paths (space separated; the LICENSE file is always added)
SOURCES=(
  "prom-runbooks|https://github.com/prometheus-operator/runbooks|Apache-2.0|content/runbooks"
  "kube-prometheus|https://github.com/prometheus-operator/kube-prometheus|Apache-2.0|manifests/*prometheusRule.yaml"
  "openshift-runbooks|https://github.com/openshift/runbooks|Apache-2.0|alerts"
  "openshift-cmo|https://github.com/openshift/cluster-monitoring-operator|Apache-2.0|assets/**/*rule*.yaml"
  "nightingale|https://github.com/ccfos/nightingale|Apache-2.0|integrations/*/alerts"
  "doris|https://github.com/apache/doris-website|Apache-2.0|i18n/zh-CN/docusaurus-plugin-content-docs/current docs"
  "apisix|https://github.com/apache/apisix|Apache-2.0|docs/zh/latest docs/en/latest"
  "dolphinscheduler|https://github.com/apache/dolphinscheduler|Apache-2.0|docs/docs/zh docs/docs/en"
  "shardingsphere|https://github.com/apache/shardingsphere|Apache-2.0|docs/document/content/faq"
)
recorded() { node -e 'const m=require(process.argv[1]);const s=m.sources.find(s=>s.id===process.argv[2]);process.stdout.write(s?String(s[process.argv[3]]||""):"")' "$MANIFEST" "$1" "$2"; }

entries=()
for s in "${SOURCES[@]}"; do
  IFS='|' read -r id url license paths <<<"$s"
  dir=$RAW/$id
  commit=$(recorded "$id" commit)
  branch=$(recorded "$id" branch)
  test -n "$commit" || { echo "$id: no commit in manifest.json" >&2; exit 1; }
  if [ ! -d "$dir/.git" ]; then
    git init --quiet "$dir"
    git -C "$dir" remote add origin "$url"
  fi
  # shellcheck disable=SC2086
  # /LICENSE: the root license only (a bare LICENSE matches every vendored one); MSYS_NO_PATHCONV keeps
  # Git Bash from turning the leading slash into a Windows path.
  (cd "$dir" && MSYS_NO_PATHCONV=1 git sparse-checkout set --no-cone $paths /LICENSE)
  if [ "$(git -C "$dir" rev-parse -q --verify HEAD || true)" != "$commit" ]; then
    git -C "$dir" fetch --quiet --depth 1 --filter=blob:none origin "$commit"
    git -C "$dir" checkout --quiet --detach "$commit"
  fi
  test -f "$dir/LICENSE" || { echo "$id: no LICENSE file at the root" >&2; exit 1; }
  echo "$id $commit $(git -C "$dir" ls-files | wc -l) files"
  entries+=("$id|$url|$branch|$commit|$license")
done

pdf=$(recorded doris-pdf url)
if [ -n "$pdf" ] && [ ! -f "$RAW/doris-pdf/apache-doris-2.1-zh-CN.pdf" ]; then
  mkdir -p "$RAW/doris-pdf"
  curl -fsSL --proto '=https' -o "$RAW/doris-pdf/apache-doris-2.1-zh-CN.pdf" "$pdf"
fi

# $HOLDOUT/manifest.json: per source its commit and license file hash, and every fetched file's hash;
# then every file is compared with the recorded manifest.
node - "$RAW" "$pdf" "$MANIFEST" "${entries[@]}" >"$HOLDOUT/manifest.json" <<'EOF'
const fs = require('fs'), path = require('path'), crypto = require('crypto');
const [raw, pdf, recordedFile, ...entries] = process.argv.slice(2);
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
const recorded = JSON.parse(fs.readFileSync(recordedFile, 'utf8')).sources;
const key = s => s.files.map(f => f.path + ' ' + f.sha256).join('\n');
const differ = recorded.filter(r => { const s = sources.find(s => s.id === r.id); return !s || key(s) !== key(r); }).map(r => r.id);
if (differ.length) {
  console.error('files differ from manifest.json: ' + differ.join(', '));
  process.exit(1);
}
console.log(JSON.stringify({ sources }, null, 1));
EOF
echo "manifest: $HOLDOUT/manifest.json (every file matches the recorded hashes)"
