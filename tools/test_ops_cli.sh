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
"$cli" version >version.txt
grep -F '0.1.5 (compose)' version.txt
grep -Fxq 'Build commit: unknown' version.txt
grep -Fxq 'Package manifest digest: unknown' version.txt
commit=$(printf 'dirty-%040d' 123)
digest=$(printf 'sha256:%064d' 456)
printf '%s\n' "$commit" >"$home/BUILD_COMMIT"
printf '%s\n' "$digest" >"$home/PACKAGE_MANIFEST_DIGEST"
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
grep -Fxq "Build commit: $commit" report.txt
grep -Fxq "Package manifest digest: $digest" report.txt
if grep -F 'private-' report.txt; then exit 1; fi
printf '%s\n' 'private-extra-line' >>"$home/BUILD_COMMIT"
rm "$home/PACKAGE_MANIFEST_DIGEST"
ln -s "$home/install.sh" "$home/PACKAGE_MANIFEST_DIGEST"
cli_test_ready=degraded "$cli" doctor >doctor.txt
grep -Fxq '[DEGRADED] status' doctor.txt
grep -Fxq 'Build commit: unknown' doctor.txt
grep -Fxq 'Package manifest digest: unknown' doctor.txt
if grep -F 'private-' doctor.txt; then exit 1; fi
if cli_test_ready=down "$cli" doctor >doctor.txt; then exit 1; fi
grep -Fxq '[FAIL] status' doctor.txt
touch "$home/NATIVE"
if "$cli" upgrade 'candidate pkg' 2>/dev/null; then exit 1; fi
if "$cli" rollback 2>/dev/null; then exit 1; fi
"$cli" logs --tail 5
check logs --tail 5
# Run the native installer's real file stage, without users, units or services.
(
  eval "$(sed -n '/^die() /p; /^install_files() (/,/^)/p' "$repo/deploy/native/install.sh")"
  pkg=$work/native-package
  mkdir -p "$pkg/bin" "$pkg/lib" "$pkg/conf"
  cp "$cli" "$pkg/bin/picus"
  cp "$repo/deploy/native/install.sh" "$pkg/"
  cp "$home/VERSION" "$home/EDGE_VERSION" "$pkg/"
  echo amd64 >"$pkg/NATIVE"
  echo fixture >"$pkg/LICENSE"
  echo fixture >"$pkg/bin/picus-server"
  printf '%s\n' "$commit" >"$pkg/BUILD_COMMIT"
  sums() { (cd "$pkg" && sha256sum VERSION EDGE_VERSION NATIVE LICENSE install.sh bin/* "$@" >SHA256SUMS); }
  home=$work/native-site
  sums
  if install_files 2>/dev/null; then exit 1; fi
  [ ! -e "$home" ]
  sums BUILD_COMMIT
  install_files
  cmp "$pkg/BUILD_COMMIT" "$home/BUILD_COMMIT"
  sum=$(sha256sum <"$pkg/SHA256SUMS")
  sh "$home/bin/picus" version >version.txt
  grep -Fxq 'Picus 0.1.5 (native)' version.txt
  grep -Fxq "Build commit: $commit" version.txt
  grep -Fxq "Package manifest digest: sha256:${sum%% *}" version.txt
  rm "$pkg/BUILD_COMMIT"
  sums
  home=$work/legacy-native-site
  install_files
  sh "$home/bin/picus" version | grep -Fxq 'Build commit: unknown'
)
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
