# Runs after install.sh's uninstall block (see install_uninstall_test.go): the installer's paths
# under $ROOT, and stubs for everything that would change the real system. The stubs log to $CALLS;
# the Edge's user and group exist while $ROOT/fake/user and $ROOT/fake/group do, with uid $EDGE_UID
# (the test's own, so that the files the test writes count as the Edge's).
BIN=$ROOT/usr/local/bin/picus-edge
STATE=$ROOT/var/lib/picus-edge
USER_NAME=picus-edge
ETC_DIR=$ROOT/etc/picus-edge
UNIT_DIR=$ROOT/etc/systemd/system
RUN_DIR=$ROOT/run
POLKIT_RULE=$ROOT/etc/polkit-1/rules.d/50-picus-edge.rules
MANIFEST=$ETC_DIR/install-manifest
PATH=$ROOT/fake/bin:$PATH

id() {
  if [ $# -eq 1 ] && [ "$1" = -u ]; then
    echo 0
  elif [ $# -eq 2 ] && [ "$1" = -u ] && [ "$2" = "$USER_NAME" ]; then
    [ -e "$ROOT/fake/user" ] || return 1
    echo "$EDGE_UID"
  else
    command id "$@"
  fi
}
getent() { [ "$1" = group ] && [ "$2" = "$USER_NAME" ] && [ -e "$ROOT/fake/group" ]; }
useradd() { : > "$ROOT/fake/user"; : > "$ROOT/fake/group"; }
userdel() { echo "userdel $*" >> "$CALLS"; rm -f "$ROOT/fake/user"; }
groupdel() { echo "groupdel $*" >> "$CALLS"; rm -f "$ROOT/fake/group"; }
systemctl() {
  echo "systemctl $*" >> "$CALLS"
  [ "$1" != is-active ] || return 3
}
chown() { echo "chown $*" >> "$CALLS"; }
flock() { :; }
uname() { echo test-host; }
install() {
  [ "$1" = -d ] || return 1
  for install_dir; do :; done
  mkdir -p "$install_dir"
}

# fixture fresh|preexisting lays out what a full install leaves on the machine. "preexisting" puts
# /etc/picus-edge and the polkit rules directory there before the install.
fixture() {
  mkdir -p "$ROOT/fake/bin" "${BIN%/*}" "$UNIT_DIR/multi-user.target.wants" "$UNIT_DIR/sockets.target.wants" \
    "$RUN_DIR/systemd/system" "$ROOT/var/log/app/sub" "$ROOT/etc/alertmanager" "$ROOT/etc/prometheus/rules.d/shared" \
    "$UNIT_DIR/nginx.service.d"
  # find -exec runs setfacl itself, so these stubs are programs; the getfacl stub reports no ACLs.
  # TestEdgeUninstallRestoresACLs uses the real ones.
  printf '#!/bin/sh\necho "setfacl $*" >> "$CALLS"\n' > "$ROOT/fake/bin/setfacl"
  printf '#!/bin/sh\necho "getfacl $*" >> "$CALLS"\n' > "$ROOT/fake/bin/getfacl"
  chmod +x "$ROOT/fake/bin/setfacl" "$ROOT/fake/bin/getfacl"
  # On the machine before the install.
  echo old > "$ROOT/var/log/app/sub/a.log"
  echo 'route: {}' > "$ROOT/etc/alertmanager/alertmanager.yml"
  echo '[Service]' > "$UNIT_DIR/nginx.service.d/override.conf"
  if [ "$1" = preexisting ]; then
    mkdir -p "$ETC_DIR" "${POLKIT_RULE%/*}"
    echo 'connections: []' > "$ETC_DIR/connections.yaml"
    echo '// local' > "${POLKIT_RULE%/*}/49-local.rules"
  fi

  # What the installer records, in the order it does.
  manifest_prepare
  useradd
  manifest_record_uid
  [ -d "${POLKIT_RULE%/*}" ] || manifest_add "created_dir ${POLKIT_RULE%/*}"
  manifest_add "acl_tree $ROOT/var/log/app"
  manifest_add "rules_dir_created $ROOT/etc/prometheus/rules.d/picus"
  manifest_add "rules_dir_owner 123:456 $ROOT/etc/prometheus/rules.d/shared"
  manifest_add "am_file_owner 321:654 $ROOT/etc/alertmanager/alertmanager.yml"
  manifest_add "acl_dir $ROOT/etc/alertmanager"

  # What the installer and the Edge write.
  mkdir -p "$STATE" "${POLKIT_RULE%/*}" "$ROOT/etc/prometheus/rules.d/picus" "$UNIT_DIR/app.service.d" "$UNIT_DIR/picus-edge.service.d"
  echo '{}' > "$STATE/credential.json"
  [ -f "$ETC_DIR/connections.yaml" ] || echo 'connections: []' > "$ETC_DIR/connections.yaml"
  echo bin > "$BIN"
  echo old > "$BIN.previous"
  for unit in picus-edge.service picus-edge-restart.socket picus-edge-restart@.service picus-edge-rootshell.socket picus-edge-rootshell@.service picus-edge-change.socket picus-edge-change@.service; do
    echo '[Unit]' > "$UNIT_DIR/$unit"
  done
  ln -s "$UNIT_DIR/picus-edge.service" "$UNIT_DIR/multi-user.target.wants/picus-edge.service"
  ln -s "$UNIT_DIR/picus-edge-restart.socket" "$UNIT_DIR/sockets.target.wants/picus-edge-restart.socket"
  ln -s "$UNIT_DIR/picus-edge-rootshell.socket" "$UNIT_DIR/sockets.target.wants/picus-edge-rootshell.socket"
  ln -s "$UNIT_DIR/picus-edge-change.socket" "$UNIT_DIR/sockets.target.wants/picus-edge-change.socket"
  echo '[Service]' > "$UNIT_DIR/picus-edge.service.d/local.conf"
  echo '[Service]' > "$UNIT_DIR/nginx.service.d/picus-restart-hook.conf"
  echo '[Service]' > "$UNIT_DIR/app.service.d/picus-restart-hook.conf"
  : > "$RUN_DIR/picus-edge-restart.sock"
  : > "$RUN_DIR/picus-edge-rootshell.sock"
  : > "$RUN_DIR/picus-edge-change.sock"
  : > "$RUN_DIR/picus-edge-install.lock"
  echo '[Service]' > "$RUN_DIR/systemd/system/picus-edge-ptyprobe.service"
  echo 'polkit.addRule()' > "$POLKIT_RULE"
  for file in picus-custom.yml picus-custom.yml.picus-previous .picus-custom.yml.0123456789abcdef.picus-part; do
    echo 'groups: []' > "$ROOT/etc/prometheus/rules.d/picus/$file"
  done
  echo 'groups: []' > "$ROOT/etc/prometheus/rules.d/shared/picus-custom.yml"
  echo 'groups: []' > "$ROOT/etc/prometheus/rules.d/shared/node.yml"
  echo 'route: {}' > "$ROOT/etc/alertmanager/alertmanager.yml.picus-previous"
  : > "$ROOT/etc/alertmanager/.alertmanager.yml.0123456789abcdef.picus-part"
}

# acl_install <tree> <dir> grants as the installer does, a clean directory's tree and the
# Alertmanager directory, recording first; with the real setfacl and getfacl.
acl_install() {
  if [ ! -e "$ROOT/fake/user" ]; then
    mkdir -p "$ROOT/fake" "$ROOT/etc" "$ROOT/var/lib" "$RUN_DIR"
    manifest_prepare
    useradd
  fi
  manifest_record_uid
  acl_record dir "$2"
  acl_record tree "$1"
  acl_grant tree "$1"
  acl_grant dir "$2"
}

"$@"
