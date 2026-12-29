#!/bin/sh
# Exercise the actual packaged entrypoints with a recording backend.
set -eu
repo=$(cd "$(dirname "$0")/.." && pwd -P)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
home=$work/'custom site'
mkdir "$home"
cp -R "$repo/deploy/bin" "$home/"
chmod +x "$home"/bin/*
echo 0.1.5 >"$home/VERSION"
echo 0.1.5 >"$home/EDGE_VERSION"
cat >"$home/install.sh" <<'EOF'
set -eu
printf '%s\n' "$@" > "$record"
case $1 in
  status)
    echo 'private-stdout'; echo 'private-stderr' >&2
    case ${cli_test_ready:-} in
      degraded) echo '[DEGRADED] private-data-source' ;;
      down) exit 1 ;;
    esac ;;
  config-check) [ -n "${cli_test_ready:-}" ] || exit 1 ;;
esac
EOF
record=$work/argv; export record
cd "$work"
cli=$home/bin/picus
check() {
  printf '%s\n' "$@" --dir "$home" >expected
  cmp expected "$record"
}
"$cli" version | grep -F '0.1.5 (compose)'
"$home/bin/restart.sh" postgres
check restart postgres
"$cli" logs -f --tail 0 --since '2026-12-01 08:20:00' picus
check logs -f --tail 0 --since '2026-12-01 08:20:00' picus
"$cli" config show; check config-show
"$cli" config diff; check config-diff
"$cli" config apply; check apply
mkdir 'candidate pkg'
cp "$home/install.sh" 'candidate pkg/'
touch 'candidate pkg/SHA256SUMS'
"$cli" upgrade check 'candidate pkg' --min-free-mib 2048
check upgrade-check --min-free-mib 2048
"$cli" rollback check; check rollback-check
if "$cli" status --dir /other 2>/dev/null; then exit 1; fi
if "$cli" doctor >doctor.txt; then exit 1; fi
archive=$("$cli" support-bundle)
tar xzf "$archive"
grep -Fq '[FAIL] config-check' report.txt
grep -Fq '[OK] status' report.txt
if grep -F 'private-' report.txt; then exit 1; fi
cli_test_ready=degraded "$cli" doctor >doctor.txt
grep -Fxq '[DEGRADED] status' doctor.txt
if grep -F 'private-' doctor.txt; then exit 1; fi
if cli_test_ready=down "$cli" doctor >doctor.txt; then exit 1; fi
grep -Fxq '[FAIL] status' doctor.txt
touch "$home/NATIVE"
if "$cli" upgrade 'candidate pkg' 2>/dev/null; then exit 1; fi
"$cli" logs --tail 5
check logs --tail 5
# Exercise the native probe without installing a unit or invoking systemctl.
sed -n '/^readiness_url() {/,/^}/p; /^probe() {/,/^}/p' "$repo/deploy/native/install.sh" >native-probe.sh
. ./native-probe.sh
get() { echo 0.0.0.0:5280; }
curl() {
  for arg do :; done
  [ "$arg" = http://127.0.0.1:5280/readyz ] || return 1
  printf '%s\n %s' "$body" "$code"
}
readiness_url
code=200
body='{"status":"ready"}'
probe
body='{"status":"degraded"}'
probe | grep -q '^\[DEGRADED\] '
for body in '{"status":"ok"}' '{"status":"not_ready"}' '<html>Picus</html>'; do
  if probe; then exit 1; fi
done
body='{"status":"ready"}'
code=302
if probe; then exit 1; fi
echo 'PASS ops CLI'
