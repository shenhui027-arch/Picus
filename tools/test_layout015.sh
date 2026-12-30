#!/bin/sh
# Exercises the installed launcher contract with a local Docker double.
set -eu
repo=$(cd "$(dirname "$0")/.." && pwd -P)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
pkg=$work/release
site="$work/old installation"
mkdir -p "$pkg/bin" "$site" "$work/bin"
cp "$repo"/deploy/compose*.yaml "$repo/deploy/install.sh" "$repo/deploy/application.template.yaml" "$pkg/"
cp -R "$repo/deploy/catalog.d" "$repo/deploy/config" "$pkg/"
for name in picus start.sh stop.sh restart.sh status.sh; do
  printf '%s\n' '#!/bin/sh' 'echo ok' > "$pkg/bin/$name"
done
printf '%s\n' '0.1.5' > "$pkg/VERSION"
(cd "$pkg" && sha256sum VERSION >SHA256SUMS)
echo 'host: localhost' > "$site/application.yaml"
printf '%s\n' COMPOSE_PROJECT_NAME=testing COMPOSE_FILE=compose.yaml > "$site/.compose.env"

# Use the real layout writer but do not run the installer's OS checks or create containers.
(
  eval "$(sed '/^CMD=/,$d' "$pkg/install.sh")"
  PKG=$pkg DIR=$site CMD=install VERSION=0.1.5
  sum=$(sha256sum < "$PKG/SHA256SUMS")
  VERIFIED_MANIFEST=sha256:${sum%% *}
  printf '%040d\n' 1 > "$DIR/BUILD_COMMIT"
  printf 'sha256:%064d\n' 2 > "$DIR/PACKAGE_MANIFEST_DIGEST"
  check_layout
  check_cli "$PKG"
  copy_release keep
  [ ! -e "$DIR/BUILD_COMMIT" ] && [ "$(cat "$DIR/PACKAGE_MANIFEST_DIGEST")" = "$VERIFIED_MANIFEST" ] || exit 1
  echo edited >> "$DIR/conf/application.yaml"
  copy_release keep
  grep -Fxq edited "$DIR/application.yaml"
  [ -x "$DIR/bin/picus" ] && [ -d "$DIR/logs/picus" ]
  [ -f "$DIR/conf/application.example.yaml" ] && [ -d "$DIR/conf/catalog.d" ]
  [ -d "$DIR/conf/observability" ] && [ -f "$DIR/lib/compose/compose.yaml" ]
  cmp "$DIR/run/compose.env" "$DIR/.compose.env"
  ln -s "$DIR/application.yaml" "$DIR/BUILD_COMMIT.tmp"
  if (check_layout) 2>/dev/null; then exit 1; fi
  rm "$DIR/BUILD_COMMIT.tmp"
)
cat > "$work/bin/docker" <<'DOCKER'
#!/bin/sh
set -eu
printf '%s\n' "$*" >> "$activity"
case " $* " in
  *' config --services '*) printf '%s\n' picus-config picus postgres grafana ;;
  *' config compose-env '*) cat "$snapshot"; printf '%s\n' "COMPOSE_PROJECT_NAME=$project"; echo secret >&2 ;;
  *' config get logging.file.enabled '*) echo "$logging" ;;
  *' --entrypoint tail '*) echo 'file output' ;;
  *' logs '*) echo 'docker output' ;;
  *' ps --status running --services '*) echo grafana ;;
  *' ps -aq '*) echo grafana-id ;;
  *' exec -T picus wget '*'/readyz '*) printf '%s\n' '{"status":"ready"}' ;;
  *' exec -T picus picus users reset-password '*) exit 0 ;;
  *' exec -T '*|*' ps -q '*) exit 1 ;;
esac
DOCKER
chmod +x "$work/bin/docker"
export activity=$work/activity snapshot=$work/before project=testing logging=false
export PATH="$work/bin:$PATH"
cp "$site/.compose.env" "$snapshot"
run() { sh "$site/install.sh" "$@"; }
reject() { if run "$@" > "$work/output" 2>&1; then echo "unexpected success: $*" >&2; exit 1; fi; }
run config-check > "$work/output" 2>&1
if grep -q secret "$work/output"; then exit 1; fi
project=wrong reject config-check
cmp "$snapshot" "$site/.compose.env"
[ ! -e "$site/.compose.env.next" ]
run status grafana
run start grafana
run restart grafana
run stop grafana
run reset-password operator
grep -q 'users reset-password operator$' "$activity"
grep -q 'restart --no-deps grafana$' "$activity"
reject start picus-config
reject stop unknown
reject logs --tail -3
reject logs --since --help
reject logs unknown
run logs --tail 17 --since 30m -f picus | grep -q 'docker output'
grep -q 'logs --tail 17 --since 30m -f picus$' "$activity"
logging=true
run logs --tail all picus | grep -q 'file output'
grep -q ' -n +1 /var/log/picus/picus.log$' "$activity"
reject logs --since 30m picus
: > "$activity"
mv "$site/logs/picus" "$site/logs/saved"
ln -s "$pkg" "$site/logs/picus"
reject start
rm "$site/logs/picus"
mv "$site/logs/saved" "$site/logs/picus"
rm "$site/conf/application.yaml"
echo conflict > "$site/conf/application.yaml"
reject apply
grep -q edited "$site/application.yaml"
[ ! -s "$activity" ]
echo 'layout and Compose management checks passed'
