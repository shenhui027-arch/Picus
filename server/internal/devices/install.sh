#!/bin/sh
# Installs picus-edge on a Linux machine with systemd and connects it to the platform.
#   curl -fsSL <server>/api/v1/devices/edge/install.sh | sudo sh -s -- --server <server> --token <one-time token> [--insecure] [--allow-actions] [--action-units <list>] [--action-clean-dirs <list>] [--inspect-cert-targets <list>] [--allow-terminal --terminal-user <user> [--terminal-shell <path>] [--terminal-allow-root] [--terminal-allow-upload] [--terminal-allow-download] [--terminal-max-file-mb <n>] [--terminal-max-window-mb <n>]] [--collect-containers [--container-socket <path>]] [--no-skill-tools | --allow-skill-scripts] [--managed-prometheus-rules-dir <dir> [--managed-prometheus-reload <url>]] [--managed-alertmanager-file <file> [--managed-alertmanager-reload <url>]]
# Omit --token when reinstalling an enrolled Edge. To upgrade the binary and keep the existing settings:
#   curl -fsSL <server>/api/v1/devices/edge/install.sh | sudo sh -s -- --server <server> --upgrade [--insecure]
# Scope lists are comma-separated; units accept a trailing *, and action lists require --allow-actions.
# The change helper uses the same machine-owner grants as the Edge:
# --action-packages <list>, --action-package-dir <dir>, --action-config <format:/file=field|field>,
# --action-backup-dir <dir>, and --action-backup-max-mb <n> (default 512).
# Provision trusted packages in advance. The backup directory must be dedicated to root-owned recovery points.
# --allow-terminal lets people approved on the platform open an interactive shell here, as
# --terminal-user, which must never be root. --terminal-allow-root installs the root shell helper
# (see render_config) and lets an approver grant root sessions per approval. It is also required
# when --terminal-user belongs to a group that amounts to root. The Edge cannot verify the approval
# itself: whoever controls the server can open such a shell. The Edge then holds CAP_SETUID,
# CAP_SETGID and CAP_KILL; programs it starts do not. Ordinary shells inherit the unit's sandbox:
# system directories stay read-only, only that user's home is writable, sudo and su cannot raise
# privileges (NoNewPrivileges), while the user's own rights and groups apply as usual. Loosening
# it is the owner's edit to the unit.
# --terminal-allow-upload and --terminal-allow-download (each off by default; a terminal does not
# imply file transfer) let the same people move files within an approved terminal window. Files are
# read and written as --terminal-user, so that user's rights decide what is reachable, and only its
# home is writable inside the unit's sandbox. --terminal-max-file-mb (default 100) bounds one file,
# --terminal-max-window-mb (default 1024) all transfers of one window.
# --collect-containers (off by default) lists this machine's containers read-only through the
# container runtime's socket (--container-socket, or the first of the usual places that exists). The
# Edge joins the socket's group to reach it, and whoever can use that socket can usually do anything
# the runtime can (for Docker, that amounts to root).
# Skill tools are on by default. On the host, the Edge runs policy-checked command templates and
# built-in read-only operations in-process with its native clients. --no-skill-tools turns them off.
# The Edge runs hash-pinned shipped scripts by default. --allow-skill-scripts also trusts custom
# scripts approved on the platform; it cannot go with --no-skill-tools.
# Only scripts run as nobody and need CAP_SETUID, CAP_SETGID and CAP_KILL for that and for timeouts.
# Local connection settings may be placed in /etc/picus-edge/connections.yaml with mode 0600.
# Managed paths grant the platform permission, after approval, to overwrite picus-custom.yml in the
# declared rules directory or the declared Alertmanager config, then POST to a local reload URL.
# Restart records: the Edge follows the system journal to record every time a service goes down and
# is brought back, so it joins the systemd-journal group when there is one (journal readers see the
# logs of every service). --restart-hooks <list> (off by default; units, a trailing *, or "all")
# also installs the picus restart hook into those units: a drop-in picus-restart-hook.conf beside
# each unit (one service.d drop-in for "all" on systemd 244+) whose ExecStartPost=/ExecStopPost=
# lines send each start and stop directly to the native journal socket, falling back to standard
# output if that fails; the units themselves are not edited. Hooks require systemd 232 or later for
# exit results. Running the script without --restart-hooks removes every hook drop-in again.
# The Edge always holds CAP_SYS_PTRACE and CAP_DAC_READ_SEARCH to tell which process (on the host or
# in a container) holds each listening socket: whoever takes the Edge process over can read any file
# and inspect any process. Nothing the Edge starts holds them.
# The Edge only dials out to the server; the helpers use local Unix sockets.
# To remove the Edge (the device credential and state are kept unless --purge):
#   curl -fsSL <server>/api/v1/devices/edge/install.sh | sudo sh -s -- uninstall [--yes] [--purge [--confirm-purge <hostname>]]
# The server replaces the two placeholders below with the SHA-256 of the binaries it ships
# (an empty string when it ships none for that architecture).
SHA256_AMD64="__SHA256_AMD64__"
SHA256_ARM64="__SHA256_ARM64__"
set -eu

BIN=/usr/local/bin/picus-edge
STATE=/var/lib/picus-edge
USER_NAME=picus-edge
ETC_DIR=/etc/picus-edge
UNIT_DIR=/etc/systemd/system
RUN_DIR=/run
POLKIT_RULE=/etc/polkit-1/rules.d/50-picus-edge.rules
MANIFEST=$ETC_DIR/install-manifest

# BEGIN uninstall (the server's tests run this block on its own, with the paths above under a test root)
# The installer records in $MANIFEST what it created or changed, before it does so, and uninstall
# undoes exactly that: what was there before the Edge stays as it was. Unit files, sockets, the
# polkit rule, restart hooks and the binary carry the Edge's own names and need no record. The
# manifest belongs to root in /etc, which the Edge's sandbox cannot write, and it only grows: a rerun
# of the installer keeps what the first run found. Each line is "<kind> <value>".
manifest_add() {
  if [ ! -f "$MANIFEST" ]; then
    (umask 077; printf '%s\n' "# picus-edge 安装清单：install.sh uninstall 按这里的记录撤销安装时的改动，请勿修改。" > "$MANIFEST")
  fi
  grep -qxF -- "$1" "$MANIFEST" || printf '%s\n' "$1" >> "$MANIFEST"
}

# manifest_values <kind> prints the value of every line of that kind.
manifest_values() {
  [ -f "$MANIFEST" ] || return 0
  while IFS= read -r manifest_line; do
    case "$manifest_line" in "$1 "*) printf '%s\n' "${manifest_line#"$1 "}" ;; esac
  done < "$MANIFEST"
}

manifest_has() {
  manifest_values "$1" | LC_ALL=C grep -qxF -- "$2"
}

# manifest_owner_recorded <kind> <path>: whether an "<uid>:<gid> <path>" line of that kind exists.
manifest_owner_recorded() {
  manifest_values "$1" | sed 's/^[^ ]* //' | LC_ALL=C grep -qxF -- "$2"
}

# Run first, before the installer creates anything: what exists now was not the installer's.
manifest_prepare() {
  etc_existed=""
  [ ! -d "$ETC_DIR" ] || etc_existed=1
  install -d -m 0755 -o root -g root "$ETC_DIR"
  [ -n "$etc_existed" ] || manifest_add "created_dir $ETC_DIR"
  id -u "$USER_NAME" >/dev/null 2>&1 || manifest_add "created_user $USER_NAME"
  getent group "$USER_NAME" >/dev/null 2>&1 || manifest_add "created_group $USER_NAME"
  [ -e "$STATE" ] || manifest_add "created_dir $STATE"
}

# ACL entries are revoked by number, which still works once the user is gone.
manifest_record_uid() {
  manifest_add "uid $(id -u "$USER_NAME")"
}

# ---- ACLs ----
# The installer grants the Edge's uid access entries on a clean directory's whole tree ("tree") and
# default entries on its directories, and an access entry on the Alertmanager directory ("dir").
# setfacl also recomputes the mask, and makes a mask or a default ACL where there was none. So
# before the first grant on a path, the installer records for every file there whose ACL is more
# than its mode what the grant will change, "none" where absent:
#   acl_orig <tree|dir> <uid> <access entry> <mask> <default entry> <default mask> <has default ACL> <path>
# with the path as getfacl prints it (escaped, so on one line). Uninstall rewrites each file's ACL
# from the one it has then: the uid's entries and the masks get these values back, a mask or a
# default ACL the grant made goes, and every other entry, also one added since, stays.
ACL_RECORD_AWK='
function none(v) { return v == "" ? "none" : v }
function flush() {
  if (path != "" && (mask != "" || has_d))
    printf "acl_orig %s %s %s %s %s %s %d %s\n", kind, uid, none(ae), none(mask), none(de), none(dmask), has_d, path
  path = ""; ae = ""; mask = ""; de = ""; dmask = ""; has_d = 0
}
/^# file: / { flush(); path = substr($0, 9); next }
/^#/ { next }
/^$/ { flush(); next }
{
  line = $0
  sub(/[ \t]*#.*$/, "", line)
  d = substr(line, 1, 8) == "default:"
  if (d) { line = substr(line, 9); has_d = 1 }
  split(line, f, ":")
  if (f[1] == "user" && f[2] == uid) { if (d) de = f[3]; else ae = f[3] }
  else if (f[1] == "mask") { if (d) dmask = f[3]; else mask = f[3] }
}
END { flush() }'

# Reads the manifest, then getfacl output; prints the ACLs to put back, for setfacl --restore. The
# mask over the owning group and named entries is recomputed as setfacl would, unless one was recorded.
ACL_RESTORE_AWK='
function union(a, b,   r, i, c) {
  r = ""
  for (i = 1; i <= 3; i++) { c = substr(a, i, 1); if (c == "-") c = substr(b, i, 1); r = r c }
  return r
}
function reset() {
  path = ""; ub = ""; gb = ""; ob = ""; un = ""; gn = ""; mask = ""; named = 0; cls = "---"
  dub = ""; dgb = ""; dob = ""; dun = ""; dgn = ""; dnamed = 0; dcls = "---"; draw = ""; has_d = 0
}
function emit(   r, out, m, own, i) {
  # Masks come from the record whoever it names; entries only from the uid of this pass.
  split(path in rec ? rec[path] : "- none none none none 0", r, " ")
  own = r[1] == uid
  for (i = 1; i <= 5; i++) r[i] = r[i + 1]
  if (own && r[1] != "none") { un = un "user:" uid ":" r[1] "\n"; named++; cls = union(cls, r[1]) }
  out = "# file: " path "\n" ub "\n" un gb "\n" gn
  m = r[2] != "none" ? r[2] : (named ? cls : "")
  if (m != "") out = out "mask::" m "\n"
  out = out ob "\n"
  if (kind == "dir") {
    out = out draw
  } else if (has_d) {
    if (own && r[3] != "none") { dun = dun "default:user:" uid ":" r[3] "\n"; dnamed++; dcls = union(dcls, r[3]) }
    if (r[5] == 1 || dnamed) {
      out = out "default:" dub "\n" dun "default:" dgb "\n" dgn
      m = r[4] != "none" ? r[4] : (dnamed ? dcls : "")
      if (m != "") out = out "default:mask::" m "\n"
      out = out "default:" dob "\n"
    }
  }
  printf "%s\n", out
}
FILENAME == ARGV[1] {
  if ($1 == "acl_orig" && $2 == kind) {
    p = $0
    for (i = 1; i <= 8; i++) sub(/^[^ ]* /, "", p)
    if (!(p in rec)) rec[p] = $3 " " $4 " " $5 " " $6 " " $7 " " $8
  }
  next
}
FNR == 1 { reset() }
/^# file: / { path = substr($0, 9); next }
/^#/ { next }
/^$/ { if (path != "") emit(); reset(); next }
{
  line = $0
  sub(/[ \t]*#.*$/, "", line)
  d = substr(line, 1, 8) == "default:"
  if (d) { line = substr(line, 9); has_d = 1 }
  if (d && kind == "dir") { draw = draw "default:" line "\n"; next }
  split(line, f, ":")
  if (f[1] == "user" && f[2] == uid) next
  if (f[1] == "mask") next
  if (d) {
    if (f[1] == "user") { if (f[2] == "") dub = line; else { dun = dun "default:" line "\n"; dnamed++ } }
    else if (f[1] == "group") { if (f[2] == "") dgb = line; else { dgn = dgn "default:" line "\n"; dnamed++ } }
    else dob = line
    if (f[1] == "group" || (f[1] == "user" && f[2] != "")) dcls = union(dcls, f[3])
  } else {
    if (f[1] == "user") { if (f[2] == "") ub = line; else { un = un line "\n"; named++ } }
    else if (f[1] == "group") { if (f[2] == "") gb = line; else { gn = gn line "\n"; named++ } }
    else ob = line
    if (f[1] == "group" || (f[1] == "user" && f[2] != "")) cls = union(cls, f[3])
  }
}
END { if (path != "") emit() }'

# acl_record <tree|dir> <path>: before the first grant there, what the grant will change. Every path
# ever granted stays in the manifest, also after a rerun without it, and keeps its first record.
acl_record() {
  acl_uid=$(id -u "$USER_NAME")
  manifest_add "uid $acl_uid"
  manifest_has "acl_$1" "$2" && return 0
  acl_out=$(mktemp) || return 1
  acl_recursive=""
  [ "$1" != tree ] || acl_recursive=-R
  # shellcheck disable=SC2086 # -R or nothing
  if ! getfacl $acl_recursive -p -n -- "$2" > "$acl_out"; then
    rm -f "$acl_out"
    echo "无法读取 $2 的 ACL，未授权。" >&2
    exit 1
  fi
  awk -v kind="$1" -v uid="$acl_uid" "$ACL_RECORD_AWK" "$acl_out" >> "$MANIFEST"
  rm -f "$acl_out"
  manifest_add "acl_$1 $2"
}

acl_grant() {
  acl_uid=$(id -u "$USER_NAME")
  if [ "$1" = tree ]; then
    setfacl -R -m "u:$acl_uid:rwX" "$2"
    find "$2" -type d -exec setfacl -d -m "u:$acl_uid:rwX" {} +
  else
    setfacl -m "u:$acl_uid:rwx" "$2"
  fi
}

# acl_restore <tree|dir> <uid> <path> undoes acl_grant from the records.
acl_restore() {
  acl_work=$(mktemp -d) || return 1
  acl_recursive=""
  [ "$1" != tree ] || acl_recursive=-R
  # shellcheck disable=SC2086 # -R or nothing
  getfacl $acl_recursive -p -n -- "$3" > "$acl_work/now" &&
    awk -v kind="$1" -v uid="$2" "$ACL_RESTORE_AWK" "$MANIFEST" "$acl_work/now" > "$acl_work/restore" &&
    { [ ! -s "$acl_work/restore" ] || setfacl --restore="$acl_work/restore"; }
  acl_status=$?
  rm -rf "$acl_work"
  return "$acl_status"
}

remove_restart_hooks() {
  for restart_hook in "$UNIT_DIR"/service.d/picus-restart-hook.conf "$UNIT_DIR"/*.service.d/picus-restart-hook.conf; do
    if [ -e "$restart_hook" ] || [ -L "$restart_hook" ]; then
      rm -f "$restart_hook" || return 1
      rmdir "${restart_hook%/*}" 2>/dev/null || true
    fi
  done
  return 0
}

uninstall_warn() {
  printf '警告：%s\n' "$*" >&2
  UNINSTALL_INCOMPLETE=1
}

# Confirms like the platform's deploy/install.sh. This script usually arrives on standard input
# (curl … | sh -s), so the answer comes from the terminal.
uninstall_confirm() {
  if ! (: </dev/tty) 2>/dev/null; then
    echo "需要确认，但没有可用的终端。确认无误后加 --yes 重新执行（彻底删除用 --purge --confirm-purge $UNINSTALL_HOST）。" >&2
    exit 2
  fi
  printf '%s 输入 %s 继续：' "$1" "$2" > /dev/tty
  read -r uninstall_answer < /dev/tty || uninstall_answer=""
  if [ "$uninstall_answer" != "$2" ]; then
    echo "已取消。" >&2
    exit 1
  fi
}

# owned_by_edge <path>: a regular file (not a link) owned by one of the Edge's uids.
owned_by_edge() {
  [ -f "$1" ] && [ ! -L "$1" ] || return 1
  file_uid=$(stat -c %u -- "$1") || return 1
  case " $EDGE_UIDS " in *" $file_uid "*) return 0 ;; esac
  return 1
}

# The purge removes from a managed directory only the files the Edge wrote there: the rules file,
# its .picus-previous and leftover .picus-part temporaries, and only while the Edge's uid owns them.
remove_edge_files() {
  for edge_file in "$@"; do
    if owned_by_edge "$edge_file"; then
      rm -f -- "$edge_file" || uninstall_warn "无法删除 $edge_file"
    fi
  done
}

uninstall_main() {
  UNINSTALL_PURGE=""
  UNINSTALL_YES=""
  UNINSTALL_CONFIRM_PURGE=""
  UNINSTALL_INCOMPLETE=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --purge) UNINSTALL_PURGE=1; shift ;;
      --yes) UNINSTALL_YES=1; shift ;;
      --confirm-purge) [ $# -ge 2 ] || { echo "--confirm-purge 需要一个参数" >&2; exit 2; }; UNINSTALL_CONFIRM_PURGE=$2; shift 2 ;;
      *) echo "未知参数：$1。用法：install.sh uninstall [--yes] [--purge [--confirm-purge <主机名>]]" >&2; exit 2 ;;
    esac
  done
  if [ -n "$UNINSTALL_CONFIRM_PURGE" ] && [ -z "$UNINSTALL_PURGE" ]; then
    echo "--confirm-purge 要和 --purge 一起用。" >&2
    exit 2
  fi
  if [ "$(id -u)" -ne 0 ]; then
    echo "请用 root 运行（在命令前加 sudo）。" >&2
    exit 1
  fi
  for required_command in systemctl flock stat; do
    command -v "$required_command" >/dev/null 2>&1 || { echo "找不到 $required_command，无法卸载 picus-edge。" >&2; exit 1; }
  done
  # The same lock as install and upgrade: none of them may run while the other removes files.
  (umask 077; : >> "$RUN_DIR/picus-edge-install.lock")
  exec 9>"$RUN_DIR/picus-edge-install.lock"
  if ! flock -n 9; then
    echo "无法锁定 picus-edge 安装目录，请确认没有安装、升级或卸载正在运行。" >&2
    exit 1
  fi

  HAVE_MANIFEST=""
  if [ -e "$MANIFEST" ] || [ -L "$MANIFEST" ]; then
    if [ -L "$MANIFEST" ] || [ ! -f "$MANIFEST" ]; then
      echo "安装清单 $MANIFEST 不是普通文件，不按它卸载。" >&2
      exit 1
    fi
    # The installer writes it with mode 600, in a directory only root may write.
    manifest_mode=$(stat -c %a -- "$MANIFEST")
    case "$manifest_mode" in
      *[2367]? | *[2367])
        echo "安装清单 $MANIFEST 可被其他用户写入，不按它卸载。" >&2
        exit 1
        ;;
    esac
    HAVE_MANIFEST=1
  fi
  installed=$HAVE_MANIFEST
  for installed_path in "$BIN" "$UNIT_DIR/picus-edge.service" "$UNIT_DIR/picus-edge-restart.socket" "$UNIT_DIR/picus-edge-rootshell.socket" "$UNIT_DIR/picus-edge-change.socket"; do
    [ ! -e "$installed_path" ] || installed=1
  done
  if [ -z "$installed" ]; then
    rm -f "$RUN_DIR/picus-edge-install.lock"
    echo "这台机器上没有 picus-edge 的安装，无需卸载。"
    return 0
  fi

  UNINSTALL_HOST=$(uname -n)
  if [ -n "$UNINSTALL_PURGE" ]; then
    echo "将卸载 picus-edge，并删除设备凭据和状态目录 $STATE、配置目录 $ETC_DIR（含 connections.yaml）、Edge 写进受管目录的规则文件，以及专用用户 $USER_NAME。无法恢复：这台机器只能用新令牌重新接入。"
    if [ -n "$UNINSTALL_CONFIRM_PURGE" ]; then
      if [ "$UNINSTALL_CONFIRM_PURGE" != "$UNINSTALL_HOST" ]; then
        echo "--confirm-purge 给的是 $UNINSTALL_CONFIRM_PURGE，与主机名 $UNINSTALL_HOST 不一致。" >&2
        exit 2
      fi
    else
      uninstall_confirm "确定要彻底删除吗？" "$UNINSTALL_HOST"
    fi
  else
    echo "将停止并卸载 picus-edge：服务、辅助单元、重启钩子、授权和二进制。设备凭据、状态目录 $STATE、配置目录 $ETC_DIR 和用户 $USER_NAME 保留，重装后以同一台设备重连。"
    [ -n "$UNINSTALL_YES" ] || uninstall_confirm "继续吗？" y
  fi
  [ -n "$HAVE_MANIFEST" ] || uninstall_warn "没有安装清单 $MANIFEST：只删除按名字认得出的服务单元、授权规则和二进制，用户、目录、ACL 和受管路径都没有改动，需要时请手工处理。"

  # ---- Services: stop everything that runs, root sessions included, then remove the units ----
  for edge_unit in picus-edge.service picus-edge-restart.socket 'picus-edge-restart@*.service' \
    picus-edge-rootshell.socket 'picus-edge-rootshell@*.service' picus-edge-change.socket 'picus-edge-change@*.service' picus-edge-ptyprobe.service; do
    systemctl stop "$edge_unit" >/dev/null 2>&1 || true
  done
  if systemctl is-active --quiet picus-edge.service >/dev/null 2>&1; then
    echo "无法停止 picus-edge.service，未做任何删除。请检查 systemctl status picus-edge 后重试。" >&2
    exit 1
  fi
  for edge_unit in picus-edge.service picus-edge-restart.socket picus-edge-rootshell.socket picus-edge-change.socket; do
    if [ -e "$UNIT_DIR/$edge_unit" ]; then
      systemctl disable "$edge_unit" >/dev/null 2>&1 || true
    fi
    # disable cannot follow a link whose unit file is already gone.
    for edge_link in "$UNIT_DIR"/*.wants/"$edge_unit"; do
      if [ -L "$edge_link" ]; then
        rm -f "$edge_link" || uninstall_warn "无法删除 $edge_link"
      fi
    done
  done
  for edge_unit in picus-edge.service picus-edge-restart.socket picus-edge-restart@.service \
    picus-edge-rootshell.socket picus-edge-rootshell@.service picus-edge-change.socket picus-edge-change@.service; do
    rm -f "$UNIT_DIR/$edge_unit" || uninstall_warn "无法删除 $UNIT_DIR/$edge_unit"
  done
  rm -f "$RUN_DIR/systemd/system/picus-edge-ptyprobe.service" "$RUN_DIR/picus-edge-restart.sock" "$RUN_DIR/picus-edge-rootshell.sock" "$RUN_DIR/picus-edge-change.sock" ||
    uninstall_warn "无法删除 $RUN_DIR 下 picus-edge 的运行时文件"
  remove_restart_hooks || uninstall_warn "无法删除全部重启钩子（$UNIT_DIR/*.service.d/picus-restart-hook.conf）"
  rm -f "$POLKIT_RULE" || uninstall_warn "无法删除 $POLKIT_RULE"
  if manifest_has created_dir "${POLKIT_RULE%/*}"; then
    rmdir "${POLKIT_RULE%/*}" 2>/dev/null || true
  fi
  systemctl daemon-reload || uninstall_warn "systemctl daemon-reload 失败，已删除的单元可能还显示为已加载"
  for edge_unit in picus-edge.service 'picus-edge-restart@*.service' 'picus-edge-rootshell@*.service' 'picus-edge-change@*.service'; do
    systemctl reset-failed "$edge_unit" >/dev/null 2>&1 || true
  done
  rm -f "$BIN" "$BIN.previous" "$BIN.new" "$BIN.previous.tmp" || uninstall_warn "无法删除 $BIN"

  # ---- Grants: back to the ACLs from before the install (see acl_record) ----
  EDGE_UIDS=$(manifest_values uid | tr '\n' ' ')
  if edge_uid=$(id -u "$USER_NAME" 2>/dev/null); then
    case " $EDGE_UIDS " in *" $edge_uid "*) ;; *) EDGE_UIDS="$EDGE_UIDS $edge_uid" ;; esac
  fi
  # Loops read here-documents rather than pipes so that they run in this shell and their warnings count.
  acl_trees=$(manifest_values acl_tree)
  acl_dirs=$(manifest_values acl_dir)
  if [ -n "$acl_trees$acl_dirs" ] && { ! command -v setfacl >/dev/null 2>&1 || ! command -v getfacl >/dev/null 2>&1; }; then
    uninstall_warn "找不到 setfacl 或 getfacl，没有还原这些目录上的 ACL：$(printf '%s %s' "$acl_trees" "$acl_dirs" | tr '\n' ' ')"
  elif [ -n "$acl_trees$acl_dirs" ]; then
    for edge_uid in $EDGE_UIDS; do
      while IFS= read -r acl_path; do
        [ -n "$acl_path" ] && [ -d "$acl_path" ] || continue
        acl_restore tree "$edge_uid" "$acl_path" ||
          uninstall_warn "无法还原 $acl_path 上的 ACL（$USER_NAME，uid $edge_uid），请用 getfacl -R 检查"
      done <<EOF
$acl_trees
EOF
      while IFS= read -r acl_path; do
        [ -n "$acl_path" ] && [ -d "$acl_path" ] || continue
        acl_restore dir "$edge_uid" "$acl_path" ||
          uninstall_warn "无法还原 $acl_path 上的 ACL（$USER_NAME，uid $edge_uid），请用 getfacl 检查"
      done <<EOF
$acl_dirs
EOF
    done
  fi

  if [ -d "$UNIT_DIR/picus-edge.service.d" ]; then
    echo "保留了 $UNIT_DIR/picus-edge.service.d：这是本机自己加的 drop-in，不是安装脚本写的，不再需要时请手工删除。"
  fi

  rules_created=$(manifest_values rules_dir_created)
  rules_owned=$(manifest_values rules_dir_owner)
  if [ -z "$UNINSTALL_PURGE" ]; then
    while IFS= read -r rules_dir; do
      [ -n "$rules_dir" ] && [ -f "$rules_dir/picus-custom.yml" ] || continue
      echo "保留了 $rules_dir/picus-custom.yml，Prometheus 仍会加载这些规则；--purge 时删除。"
    done <<EOF
$rules_created
$(printf '%s\n' "$rules_owned" | sed 's/^[^ ]* //')
EOF
  else
    # ---- Managed paths: put back what the Edge took over, keep what is not the Edge's ----
    while IFS= read -r rules_dir; do
      [ -n "$rules_dir" ] && [ -d "$rules_dir" ] && [ ! -L "$rules_dir" ] || continue
      remove_edge_files "$rules_dir/picus-custom.yml" "$rules_dir/picus-custom.yml.picus-previous" "$rules_dir"/.*.picus-part
      if ! rmdir "$rules_dir" 2>/dev/null; then
        chown 0:0 "$rules_dir" || uninstall_warn "无法把 $rules_dir 的属主改回 root"
        echo "保留了 $rules_dir：安装脚本建的这个目录里还有别的文件，属主已改回 root。"
      fi
    done <<EOF
$rules_created
EOF
    while IFS= read -r owner_entry; do
      [ -n "$owner_entry" ] || continue
      rules_dir=${owner_entry#* }
      [ -d "$rules_dir" ] && [ ! -L "$rules_dir" ] || continue
      remove_edge_files "$rules_dir/picus-custom.yml" "$rules_dir/picus-custom.yml.picus-previous" "$rules_dir"/.*.picus-part
      dir_uid=$(stat -c %u -- "$rules_dir") || continue
      case " $EDGE_UIDS " in
        *" $dir_uid "*) chown "${owner_entry%% *}" "$rules_dir" || uninstall_warn "无法把 $rules_dir 的属主改回 ${owner_entry%% *}" ;;
      esac
    done <<EOF
$rules_owned
EOF
    # The Edge replaces the Alertmanager file with one it owns (keeping the group); hand the file and
    # its .picus-previous back to the original owner instead of leaving them to a deleted uid.
    am_owned=$(manifest_values am_file_owner)
    while IFS= read -r owner_entry; do
      [ -n "$owner_entry" ] || continue
      am_file=${owner_entry#* }
      am_uid=${owner_entry%% *}
      am_uid=${am_uid%%:*}
      for edge_file in "$am_file" "$am_file.picus-previous"; do
        if owned_by_edge "$edge_file"; then
          chown "$am_uid" "$edge_file" || uninstall_warn "无法把 $edge_file 的属主改回 $am_uid"
        fi
      done
      remove_edge_files "${am_file%/*}"/.*.picus-part
    done <<EOF
$am_owned
EOF

    # ---- Identity and state ----
    if manifest_has created_dir "$STATE"; then
      rm -rf "$STATE" || uninstall_warn "无法删除 $STATE"
    elif [ -e "$STATE" ]; then
      echo "保留了 $STATE：安装前就已存在。"
    fi
    if manifest_has created_user "$USER_NAME" && id -u "$USER_NAME" >/dev/null 2>&1; then
      if ! command -v userdel >/dev/null 2>&1; then
        uninstall_warn "找不到 userdel，没有删除用户 $USER_NAME"
      else
        userdel "$USER_NAME" || uninstall_warn "无法删除用户 $USER_NAME"
      fi
    fi
    # userdel usually takes the user's own group with it (USERGROUPS_ENAB).
    if manifest_has created_group "$USER_NAME" && getent group "$USER_NAME" >/dev/null 2>&1; then
      groupdel "$USER_NAME" || uninstall_warn "无法删除组 $USER_NAME"
    fi
    if [ -z "$UNINSTALL_INCOMPLETE" ]; then
      # The manifest goes last: a purge that stopped halfway can be run again.
      if manifest_has created_dir "$ETC_DIR"; then
        rm -rf "$ETC_DIR" || uninstall_warn "无法删除 $ETC_DIR"
      else
        rm -f "$MANIFEST" || uninstall_warn "无法删除 $MANIFEST"
        [ ! -d "$ETC_DIR" ] || echo "保留了 $ETC_DIR：安装前就已存在，里面的 connections.yaml 等文件不是安装脚本写的。"
      fi
    fi
  fi

  if [ -n "$UNINSTALL_INCOMPLETE" ]; then
    echo "卸载没有全部完成，见上面的警告；处理后可以再次执行 uninstall，已经撤销的部分会跳过。" >&2
    exit 1
  fi
  rm -f "$RUN_DIR/picus-edge-install.lock"
  if [ -n "$UNINSTALL_PURGE" ]; then
    echo "已彻底删除 picus-edge。控制台里这台机器会显示离线：在主机页点「移除设备」把它从平台上删掉。系统日志里 picus-edge 的历史记录不会删除。"
  else
    echo "已卸载 picus-edge，设备凭据保留在 $STATE。重新运行安装命令（不需要 --token）即以同一台设备重连。"
    echo "控制台里这台机器会显示离线。不再使用时，在主机页点「移除设备」，再执行 uninstall --purge 删掉本机的凭据和状态。"
  fi
}
# END uninstall

if [ "${1:-}" = uninstall ]; then
  shift
  uninstall_main "$@"
  exit 0
fi

SERVER=""
TOKEN=""
INSECURE=""
UPGRADE=""
INSTALL_ONLY=""
ALLOW_ACTIONS=""
ACTION_UNITS=""
ACTION_CLEAN_DIRS=""
ACTION_PACKAGES=""
ACTION_PACKAGE_DIR=""
ACTION_CONFIG=""
ACTION_BACKUP_DIR=""
ACTION_BACKUP_MAX_MB=512
CHANGE_GIVEN=""
INSPECT_CERT_TARGETS=""
UNITS_GIVEN=""
DIRS_GIVEN=""
CERTS_GIVEN=""
ALLOW_TERMINAL=""
TERMINAL_USER=""
TERMINAL_SHELL=""
TERMINAL_ROOT=""
TERMINAL_UPLOAD=""
TERMINAL_DOWNLOAD=""
TERMINAL_MAX_FILE_MB=""
TERMINAL_MAX_WINDOW_MB=""
COLLECT_CONTAINERS=""
NO_SKILL_TOOLS=""
ALLOW_SKILL_SCRIPTS=""
CONTAINER_SOCKET=""
RESTART_HOOKS=""
MANAGED_RULES_DIR=""
MANAGED_RULES_RELOAD=""
MANAGED_AM_FILE=""
MANAGED_AM_RELOAD=""
while [ $# -gt 0 ]; do
  case "$1" in
    --server | --insecure | --upgrade) ;;
    *) INSTALL_ONLY="$1" ;;
  esac
  case "$1" in
    --server) [ $# -ge 2 ] || { echo "--server 需要一个参数" >&2; exit 2; }; SERVER="$2"; shift 2 ;;
    --token) [ $# -ge 2 ] || { echo "--token 需要一个参数" >&2; exit 2; }; TOKEN="$2"; shift 2 ;;
    --insecure) INSECURE=1; shift ;;
    --upgrade) UPGRADE=1; shift ;;
    --allow-actions) ALLOW_ACTIONS=1; shift ;;
    --action-units) [ $# -ge 2 ] || { echo "--action-units 需要一个参数" >&2; exit 2; }; ACTION_UNITS="$2"; UNITS_GIVEN=1; shift 2 ;;
    --action-clean-dirs) [ $# -ge 2 ] || { echo "--action-clean-dirs 需要一个参数" >&2; exit 2; }; ACTION_CLEAN_DIRS="$2"; DIRS_GIVEN=1; shift 2 ;;
    --action-packages | --action-package-dir | --action-config | --action-backup-dir | --action-backup-max-mb)
      [ $# -ge 2 ] || { echo "$1 需要一个参数" >&2; exit 2; }
      case "$1" in
        --action-packages) ACTION_PACKAGES=$2 ;;
        --action-package-dir) ACTION_PACKAGE_DIR=$2 ;;
        --action-config) ACTION_CONFIG=$2 ;;
        --action-backup-dir) ACTION_BACKUP_DIR=$2 ;;
        --action-backup-max-mb) ACTION_BACKUP_MAX_MB=$2 ;;
      esac
      CHANGE_GIVEN=1
      shift 2 ;;
    --inspect-cert-targets) [ $# -ge 2 ] || { echo "--inspect-cert-targets 需要一个参数" >&2; exit 2; }; INSPECT_CERT_TARGETS="$2"; CERTS_GIVEN=1; shift 2 ;;
    --allow-terminal) ALLOW_TERMINAL=1; shift ;;
    --terminal-user) [ $# -ge 2 ] || { echo "--terminal-user 需要一个参数" >&2; exit 2; }; TERMINAL_USER="$2"; shift 2 ;;
    --terminal-shell) [ $# -ge 2 ] || { echo "--terminal-shell 需要一个参数" >&2; exit 2; }; TERMINAL_SHELL="$2"; shift 2 ;;
    --terminal-allow-root) TERMINAL_ROOT=1; shift ;;
    --terminal-allow-upload) TERMINAL_UPLOAD=1; shift ;;
    --terminal-allow-download) TERMINAL_DOWNLOAD=1; shift ;;
    --terminal-max-file-mb) [ $# -ge 2 ] || { echo "--terminal-max-file-mb 需要一个参数" >&2; exit 2; }; TERMINAL_MAX_FILE_MB="$2"; shift 2 ;;
    --terminal-max-window-mb) [ $# -ge 2 ] || { echo "--terminal-max-window-mb 需要一个参数" >&2; exit 2; }; TERMINAL_MAX_WINDOW_MB="$2"; shift 2 ;;
    --collect-containers) COLLECT_CONTAINERS=1; shift ;;
    --allow-skill-tools) echo "--allow-skill-tools 已删除：技能工具已默认开启，如需关闭用 --no-skill-tools。" >&2; exit 2 ;;
    --no-skill-tools) NO_SKILL_TOOLS=1; shift ;;
    --allow-skill-scripts) ALLOW_SKILL_SCRIPTS=1; shift ;;
    --container-socket) [ $# -ge 2 ] || { echo "--container-socket 需要一个参数" >&2; exit 2; }; CONTAINER_SOCKET="$2"; shift 2 ;;
    --restart-hooks) [ $# -ge 2 ] || { echo "--restart-hooks 需要一个参数" >&2; exit 2; }; RESTART_HOOKS="$2"; shift 2 ;;
    --managed-prometheus-rules-dir) [ $# -ge 2 ] || { echo "--managed-prometheus-rules-dir 需要一个参数" >&2; exit 2; }; MANAGED_RULES_DIR="$2"; shift 2 ;;
    --managed-prometheus-reload) [ $# -ge 2 ] || { echo "--managed-prometheus-reload 需要一个参数" >&2; exit 2; }; MANAGED_RULES_RELOAD="$2"; shift 2 ;;
    --managed-alertmanager-file) [ $# -ge 2 ] || { echo "--managed-alertmanager-file 需要一个参数" >&2; exit 2; }; MANAGED_AM_FILE="$2"; shift 2 ;;
    --managed-alertmanager-reload) [ $# -ge 2 ] || { echo "--managed-alertmanager-reload 需要一个参数" >&2; exit 2; }; MANAGED_AM_RELOAD="$2"; shift 2 ;;
    *) echo "未知参数：$1" >&2; exit 2 ;;
  esac
done
if [ -z "$SERVER" ]; then
  echo "用法：install.sh --server <平台地址> [--insecure] --upgrade，或 install.sh --server <平台地址> [--token <一次性令牌>] [安装参数…]，或 install.sh uninstall [--yes] [--purge [--confirm-purge <主机名>]]" >&2
  exit 2
fi
if [ -n "$UPGRADE" ] && [ -n "$INSTALL_ONLY" ]; then
  echo "--upgrade 不能与 $INSTALL_ONLY 一起使用。要修改授权或配置，请重新运行安装命令。" >&2
  exit 2
fi
if [ -z "$ALLOW_ACTIONS" ] && [ -n "$UNITS_GIVEN$DIRS_GIVEN$CHANGE_GIVEN" ]; then
  echo "--action-* 参数需要同时指定 --allow-actions。" >&2
  exit 2
fi
if [ -z "$ALLOW_TERMINAL" ] && { [ -n "$TERMINAL_USER" ] || [ -n "$TERMINAL_SHELL" ] || [ -n "$TERMINAL_ROOT" ] ||
  [ -n "$TERMINAL_UPLOAD" ] || [ -n "$TERMINAL_DOWNLOAD" ] || [ -n "$TERMINAL_MAX_FILE_MB" ] || [ -n "$TERMINAL_MAX_WINDOW_MB" ]; }; then
  echo "--terminal-user、--terminal-shell、--terminal-allow-root、--terminal-allow-upload、--terminal-allow-download、--terminal-max-file-mb 和 --terminal-max-window-mb 需要同时指定 --allow-terminal。" >&2
  exit 2
fi
for mb in "$TERMINAL_MAX_FILE_MB" "$TERMINAL_MAX_WINDOW_MB"; do
  if [ -n "$mb" ] && ! printf '%s\n' "$mb" | LC_ALL=C grep -Eq '^[1-9][0-9]{0,8}$'; then
    echo "--terminal-max-file-mb 和 --terminal-max-window-mb 必须是正整数（MB）：$mb" >&2
    exit 2
  fi
done
if [ -n "$CONTAINER_SOCKET" ] && [ -z "$COLLECT_CONTAINERS" ]; then
  echo "--container-socket 需要同时指定 --collect-containers。" >&2
  exit 2
fi
if [ -n "$ALLOW_SKILL_SCRIPTS" ] && [ -n "$NO_SKILL_TOOLS" ]; then
  echo "--allow-skill-scripts 不能与 --no-skill-tools 一起使用：脚本类工具建立在技能工具之上。" >&2
  exit 2
fi
if [ -n "$ALLOW_TERMINAL" ] && [ -z "$TERMINAL_USER" ]; then
  echo "--allow-terminal 需要用 --terminal-user 指定终端以哪个系统用户运行。" >&2
  exit 2
fi

# Validate before writing anything into systemd configuration or polkit JavaScript.
normalize_list() (
  list=$1
  kind=$2
  normalized=""
  while [ -n "$list" ]; do
    item=${list%%,*}
    case "$list" in
      *,*) list=${list#*,} ;;
      *) list="" ;;
    esac
    case "$item" in
      *'
'*) echo "清单项不能包含换行符。" >&2; exit 2 ;;
    esac
    item=$(printf '%s\n' "$item" | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')
    [ -n "$item" ] || continue
    case "$kind" in
      unit)
        if ! printf '%s\n' "$item" | LC_ALL=C grep -Eq '^[A-Za-z0-9][A-Za-z0-9@_.:-]*\*?$'; then
          echo "服务单元格式不正确：$item" >&2
          exit 2
        fi
        lower=$(printf '%s' "$item" | LC_ALL=C tr '[:upper:]' '[:lower:]')
        base=${lower%\*}
        case "$base" in
          systemd-* | dbus* | getty@* | picus-edge* | emergency | emergency.service | rescue | rescue.service)
            echo "不允许重启这个服务单元：$item" >&2
            exit 2
            ;;
        esac
        ;;
      dir)
        if ! printf '%s\n' "$item" | LC_ALL=C grep -Eq '^/[A-Za-z0-9._/@+-]+$'; then
          echo "清理目录格式不正确：$item" >&2
          exit 2
        fi
        case "$item" in
          / | *//* | */./* | */../* | */ | */. | */..)
            echo "清理目录必须是规范的绝对路径，不能是根目录：$item" >&2
            exit 2
            ;;
        esac
        if [ ! -d "$item" ]; then
          echo "清理目录不存在或不是目录：$item" >&2
          exit 2
        fi
        ;;
      cert)
        # Put ] first and - last in the POSIX character class so both are literals.
        if ! printf '%s\n' "$item" | LC_ALL=C grep -Eq '^[][A-Za-z0-9._:-]+:[0-9]+$'; then
          echo "证书目标格式不正确，应为 host:port：$item" >&2
          exit 2
        fi
        ;;
      package)
        if ! printf '%s\n' "$item" | LC_ALL=C grep -Eq '^[a-z0-9][a-z0-9+._-]{0,99}$'; then
          echo "系统包名格式不正确：$item" >&2
          exit 2
        fi
        ;;
      config)
        if ! printf '%s\n' "$item" | LC_ALL=C grep -Eq '^(nginx|redis|properties):[^=]+=([A-Za-z][A-Za-z0-9_.-]{0,63}\*?)(\|[A-Za-z][A-Za-z0-9_.-]{0,63}\*?)*$'; then
          echo "配置授权格式不正确：$item" >&2
          exit 2
        fi
        config_file=${item#*:}
        config_file=${config_file%=*}
        check_change_path "$config_file"
        if [ -z "${config_file%/*}" ]; then
          echo "配置文件不能直接位于根目录：$config_file" >&2
          exit 2
        fi
        ;;
    esac
    normalized=${normalized:+$normalized,}$item
  done
  printf '%s\n' "$normalized"
)
# Only characters which stay literal in a quoted systemd argument or path.
check_change_path() {
  case "$1" in
    / | *//* | */./* | */../* | */ | */. | */..)
      echo "变更路径必须是规范的绝对路径，不能是根目录：$1" >&2; exit 2 ;;
  esac
  case "$1" in
    *'
'*) echo "变更路径不能包含换行符。" >&2; exit 2 ;;
  esac
  if ! printf '%s\n' "$1" | LC_ALL=C grep -Eq '^/[A-Za-z0-9._/@+ -]+$' || [ "${#1}" -gt 1024 ]; then
    echo "变更路径格式不正确：$1" >&2
    exit 2
  fi
}
ACTION_UNITS=$(normalize_list "$ACTION_UNITS" unit)
ACTION_CLEAN_DIRS=$(normalize_list "$ACTION_CLEAN_DIRS" dir)
INSPECT_CERT_TARGETS=$(normalize_list "$INSPECT_CERT_TARGETS" cert)
ACTION_PACKAGES=$(normalize_list "$ACTION_PACKAGES" package)
ACTION_CONFIG=$(normalize_list "$ACTION_CONFIG" config)
[ -z "$ACTION_PACKAGE_DIR" ] || check_change_path "$ACTION_PACKAGE_DIR"
[ -z "$ACTION_BACKUP_DIR" ] || check_change_path "$ACTION_BACKUP_DIR"
# The root helper trusts artifacts and restore points only in a directory no other user can swap:
# every existing directory on the path must be owned by root and not writable by group or others.
check_trusted_dir() {
  dir=$1
  while :; do
    if [ -e "$dir" ]; then
      owner=$(stat -c '%u' "$dir" 2>/dev/null) || owner=""
      mode=$(stat -c '%a' "$dir" 2>/dev/null) || mode=""
      if [ "$owner" != 0 ] || [ -z "$mode" ] || [ $((0$mode & 022)) -ne 0 ]; then
        echo "$2 $1 不可信：$dir 须归 root 所有，且组和其他用户不可写。请改用 root 专有的目录（例如 /var/lib/picus-change/ 下），不要放在 Edge 的状态目录里。" >&2
        exit 2
      fi
    fi
    [ "$dir" = / ] && break
    dir=${dir%/*}
    [ -n "$dir" ] || dir=/
  done
}
[ -z "$ACTION_PACKAGE_DIR" ] || check_trusted_dir "$ACTION_PACKAGE_DIR" "制品目录"
[ -z "$ACTION_BACKUP_DIR" ] || check_trusted_dir "$ACTION_BACKUP_DIR" "备份目录"
case "$ACTION_BACKUP_MAX_MB" in
  *[!0-9]*) echo "--action-backup-max-mb 必须是整数。" >&2; exit 2 ;;
esac
if ! printf '%s\n' "$ACTION_BACKUP_MAX_MB" | LC_ALL=C grep -Eq '^(0|[1-9][0-9]{0,4})$' ||
  [ "$ACTION_BACKUP_MAX_MB" -gt 65536 ]; then
  echo "--action-backup-max-mb 必须是 0 到 65536 之间的整数（0 使用默认值）。" >&2
  exit 2
fi

SERVER=${SERVER%/}
case "$SERVER" in
  https://*) ;;
  http://*)
    if [ -z "$INSECURE" ]; then
      echo "平台地址是明文 http://：设备凭据会在网络上明文传输，应使用 https://。确在可信内网里演示时，才加 --insecure。" >&2
      exit 2
    fi
    ;;
  *) echo "平台地址不正确：$SERVER（应形如 https://picus.example.com）" >&2; exit 2 ;;
esac

# BEGIN managed_paths
# Keep this list in sync with edge.systemDir.
managed_system_dir() {
  case "$1" in
    /home/*/*) return 1 ;;
    /home/* | /usr/* | /boot/* | /dev/* | /proc/* | /sys/* | /run/* | /tmp/* | /root/* | \
    /var/tmp | /var/tmp/* | /etc/picus-edge | /etc/picus-edge/* | /var/lib/picus-edge | /var/lib/picus-edge/* | \
    /etc/systemd | /etc/systemd/system | /etc/default | /etc/sysconfig | /etc/security | \
    /etc/pam.d | /etc/ssh | /etc/sudoers.d | /etc/cron.d | /etc/profile.d | /etc/init.d | \
    /etc/polkit-1 | /etc/ssl | /etc/pki | /var/lib | /var/log | /var/spool | /var/cache | \
    /var/opt | /var/local | /var/mail | /var/run | /var/www) return 0 ;;
    /*/*) return 1 ;;
    *) return 0 ;; # The root and all top-level directories.
  esac
}

# Only an empty directory may have its owner changed.
managed_rules_dir_needs_owner() {
  if ! managed_owner=$(stat -c %U -- "$MANAGED_RULES_DIR"); then
    echo "无法读取规则目录 $MANAGED_RULES_DIR 的属主。" >&2
    exit 2
  fi
  [ "$managed_owner" != "$USER_NAME" ] || return 1
  if ! managed_entries=$(LC_ALL=C ls -A -- "$MANAGED_RULES_DIR"); then
    echo "无法读取规则目录 $MANAGED_RULES_DIR 的内容。" >&2
    exit 2
  fi
  [ -n "$managed_entries" ] || return 0
  echo "规则目录 $MANAGED_RULES_DIR 已存在且不归 picus-edge 所有，Edge 不会改它的属主；请用一个新的专用子目录" >&2
  exit 2
}

check_managed_paths() {
  if [ -n "$MANAGED_RULES_RELOAD" ] && [ -z "$MANAGED_RULES_DIR" ]; then
    echo "--managed-prometheus-reload 需要同时指定 --managed-prometheus-rules-dir。" >&2
    exit 2
  fi
  if [ -n "$MANAGED_AM_RELOAD" ] && [ -z "$MANAGED_AM_FILE" ]; then
    echo "--managed-alertmanager-reload 需要同时指定 --managed-alertmanager-file。" >&2
    exit 2
  fi
  for managed_arg in "$MANAGED_RULES_DIR" "$MANAGED_RULES_RELOAD" "$MANAGED_AM_FILE" "$MANAGED_AM_RELOAD"; do
    if [ "$managed_arg" != "$(printf '%s' "$managed_arg" | LC_ALL=C tr -d '[:cntrl:]')" ]; then
      echo "受管路径和重载 URL 不能含控制字符。" >&2
      exit 2
    fi
  done
  for managed_path in "$MANAGED_RULES_DIR" "$MANAGED_AM_FILE"; do
    case "$managed_path" in
      "") continue ;;
      / | *//* | */./* | */../* | */ | */. | */..)
        echo "受管路径必须是规范的绝对路径，且不能是根目录：$managed_path" >&2
        exit 2
        ;;
      /*) ;;
      *) echo "受管路径必须是绝对路径：$managed_path" >&2; exit 2 ;;
    esac
    component=$managed_path
    while [ -n "$component" ]; do
      if [ -L "$component" ]; then
        echo "受管路径不能含符号链接：$component" >&2
        exit 2
      fi
      component=${component%/*}
    done
  done

  if [ -n "$MANAGED_RULES_DIR" ]; then
    if managed_system_dir "$MANAGED_RULES_DIR"; then
      echo "规则目录 $MANAGED_RULES_DIR 是系统目录，请用专用子目录，例如 /etc/prometheus/rules.d/picus。" >&2
      exit 2
    fi
    if [ -e "$MANAGED_RULES_DIR" ]; then
      if [ ! -d "$MANAGED_RULES_DIR" ]; then
        echo "规则路径不是目录：$MANAGED_RULES_DIR" >&2
        exit 2
      fi
      managed_rules_dir_needs_owner || true
    fi
  fi
  MANAGED_AM_DIR=""
  if [ -n "$MANAGED_AM_FILE" ]; then
    MANAGED_AM_DIR=${MANAGED_AM_FILE%/*}
    MANAGED_AM_DIR=${MANAGED_AM_DIR:-/}
    if managed_system_dir "$MANAGED_AM_DIR"; then
      echo "Alertmanager 配置所在目录 $MANAGED_AM_DIR 是系统目录：Edge 会获得整个目录的写权限，请把配置放进专用目录（例如 /etc/alertmanager）" >&2
      exit 2
    fi
    if [ ! -f "$MANAGED_AM_FILE" ]; then
      echo "Alertmanager 配置必须是已存在的普通文件：$MANAGED_AM_FILE" >&2
      exit 2
    fi
  fi
}

prepare_managed_paths() {
  MANAGED_RULES_NOTE=""
  MANAGED_AM_NOTE=""
  if [ -n "$MANAGED_RULES_DIR" ]; then
    # Recorded first, for uninstall: a directory made here goes again, an existing one gets its owner back.
    if [ ! -e "$MANAGED_RULES_DIR" ]; then
      manifest_add "rules_dir_created $MANAGED_RULES_DIR"
      install -d -m 0755 -o "$USER_NAME" -g "$USER_NAME" "$MANAGED_RULES_DIR"
    elif managed_rules_dir_needs_owner; then
      manifest_add "rules_dir_owner $(stat -c %u:%g -- "$MANAGED_RULES_DIR") $MANAGED_RULES_DIR"
      chown "$USER_NAME:$USER_NAME" "$MANAGED_RULES_DIR"
    fi
    rw_dir=$(printf '%s' "$MANAGED_RULES_DIR" | sed 's/[\\"]/\\&/g; s/%/%%/g')
    RW_PATHS="$RW_PATHS \"$rw_dir\""
    rules_arg=$(printf '%s' "$rw_dir" | sed 's/\$/$$/g')
    EXEC_ARGS="$EXEC_ARGS --managed-prometheus-rules-dir \"$rules_arg\""
    if [ -n "$MANAGED_RULES_RELOAD" ]; then
      reload_arg=$(printf '%s' "$MANAGED_RULES_RELOAD" | sed 's/[\\"]/\\&/g; s/%/%%/g; s/\$/$$/g')
      EXEC_ARGS="$EXEC_ARGS --managed-prometheus-reload \"$reload_arg\""
    fi
    MANAGED_RULES_NOTE="Prometheus 受管规则文件：$MANAGED_RULES_DIR/picus-custom.yml。请把 $MANAGED_RULES_DIR/*.yml 加进 rule_files，并开启 --web.enable-lifecycle。"
  fi
  if [ -n "$MANAGED_AM_FILE" ]; then
    # The Edge's writes leave the file to picus-edge: keep its owner from before the first takeover.
    manifest_owner_recorded am_file_owner "$MANAGED_AM_FILE" ||
      manifest_add "am_file_owner $(stat -c %u:%g -- "$MANAGED_AM_FILE") $MANAGED_AM_FILE"
    acl_record dir "$MANAGED_AM_DIR"
    acl_grant dir "$MANAGED_AM_DIR"
    rw_dir=$(printf '%s' "$MANAGED_AM_DIR" | sed 's/[\\"]/\\&/g; s/%/%%/g')
    RW_PATHS="$RW_PATHS \"$rw_dir\""
    file_arg=$(printf '%s' "$MANAGED_AM_FILE" | sed 's/[\\"]/\\&/g; s/%/%%/g; s/\$/$$/g')
    EXEC_ARGS="$EXEC_ARGS --managed-alertmanager-file \"$file_arg\""
    if [ -n "$MANAGED_AM_RELOAD" ]; then
      reload_arg=$(printf '%s' "$MANAGED_AM_RELOAD" | sed 's/[\\"]/\\&/g; s/%/%%/g; s/\$/$$/g')
      EXEC_ARGS="$EXEC_ARGS --managed-alertmanager-reload \"$reload_arg\""
    fi
    MANAGED_AM_NOTE="已接管 $MANAGED_AM_FILE：平台经审批后会整份覆盖它，覆盖前保留 $MANAGED_AM_FILE.picus-previous。Edge 获得了 $MANAGED_AM_DIR 整个目录的写权限。"
  fi
}
# END managed_paths

# BEGIN skill_tools (the server's tests run this block on its own)
# plan_skill_tools adds the skill tools' flags and capabilities to EXEC_ARGS, CAPS and CAPS_COMMENT,
# and sets SKILL_TOOLS_NOTE, from NO_SKILL_TOOLS, ALLOW_SKILL_SCRIPTS and ALLOW_TERMINAL.
plan_skill_tools() {
  if [ -n "$NO_SKILL_TOOLS" ]; then
    EXEC_ARGS="$EXEC_ARGS --no-skill-tools"
    SKILL_TOOLS_NOTE="技能工具：已关闭（--no-skill-tools），调查里的技能工具在这台机器上一律不执行。要打开，去掉 --no-skill-tools 重新运行安装命令。"
    return
  fi

  SKILL_SCRIPTS_STATE="自定义脚本未授权（授权用 --allow-skill-scripts）"
  if [ -n "$ALLOW_SKILL_SCRIPTS" ]; then
    EXEC_ARGS="$EXEC_ARGS --allow-skill-scripts"
    SKILL_SCRIPTS_STATE="自定义脚本已授权"
  fi
  if [ -z "$ALLOW_TERMINAL" ]; then
    CAPS="${CAPS:+$CAPS }CAP_SETUID CAP_SETGID CAP_KILL"
    CAPS_COMMENT="${CAPS_COMMENT}# Skill script tools: CAP_SETUID and CAP_SETGID start scripts as nobody, CAP_KILL ends the process group at timeout.
"
  fi
  SKILL_TOOLS_NOTE="技能工具：默认开启（关闭用 --no-skill-tools）。在主机上，白名单内的只读操作由 Edge 原生客户端执行。连接地址和口令从 /etc/picus-edge/connections.yaml 读取（属主 root，权限 600）。Kafka、ZooKeeper、Redis、MySQL、PostgreSQL 可用本机默认端口。TiDB、StarRocks、Doris、tidb-pd、ProxySQL、ZooKeeper AdminServer、Prometheus、Alertmanager、Grafana、Loki、Tempo 和 otel-collector 必须登记。Docker 只读固定本机 socket，keepalived 只读本机状态，两者无需登记。哈希锁定的内置脚本默认放行，$SKILL_SCRIPTS_STATE。脚本以 nobody 身份限时、限输出运行。登记连接：sudo picus-edge connections add <名字> --component <组件> --address <host:port> --password-stdin，再用 sudo picus-edge connections test 测通。"
}
# END skill_tools

# Both the probe path and the EXIT trap clean up any probe unit that was written.
cleanup_pty_probe() {
  if [ -f /run/systemd/system/picus-edge-ptyprobe.service ]; then
    timeout 15 systemctl stop picus-edge-ptyprobe.service >/dev/null 2>&1 || true
    systemctl reset-failed picus-edge-ptyprobe.service >/dev/null 2>&1 || true
    rm -f /run/systemd/system/picus-edge-ptyprobe.service
    timeout 15 systemctl daemon-reload >/dev/null 2>&1 || true
  fi
}

fetch_verify() {
  case "$(uname -m)" in
    x86_64 | amd64) ARCH=amd64; WANT=$SHA256_AMD64 ;;
    aarch64 | arm64) ARCH=arm64; WANT=$SHA256_ARM64 ;;
    *) echo "不支持的 CPU 架构：$(uname -m)（只支持 x86_64 和 aarch64）" >&2; exit 1 ;;
  esac
  if [ -z "$WANT" ]; then
    echo "这个平台没有附带 $ARCH 的 Edge，无法安装。" >&2
    exit 1
  fi

  if command -v sha256sum >/dev/null 2>&1; then
    sha256() { sha256sum "$1" | cut -d ' ' -f 1; }
  elif command -v shasum >/dev/null 2>&1; then
    sha256() { shasum -a 256 "$1" | cut -d ' ' -f 1; }
  else
    echo "找不到 sha256sum 或 shasum，无法校验下载的文件，已中止。" >&2
    exit 1
  fi

  TMP=$(mktemp)
  RESTART_BACKUP=""
  if [ -n "$UPGRADE" ]; then
    trap 'rm -f "$TMP"' EXIT
  else
    trap 'cleanup_pty_probe; rm -f "$TMP"; if [ -n "$RESTART_BACKUP" ]; then rm -rf "$RESTART_BACKUP"; fi' EXIT
  fi

  echo "下载 picus-edge（$ARCH）"
  curl -fsSL "$SERVER/api/v1/devices/edge/download/$ARCH" -o "$TMP"
  GOT=$(sha256 "$TMP")
  if [ "$GOT" != "$WANT" ]; then
    rm -f "$TMP"
    echo "下载的文件校验失败（SHA-256 不一致），已中止，没有安装任何东西。" >&2
    exit 1
  fi
}

preflight_plan() {
  if [ "$(id -u)" -ne 0 ]; then
    echo "请用 root 运行（在命令前加 sudo）。" >&2
    exit 1
  fi
  if [ -z "$UPGRADE" ]; then
    check_managed_paths
  fi
  if ! command -v systemctl >/dev/null 2>&1; then
    echo "这台机器没有 systemd，安装脚本只支持 systemd。" >&2
    exit 1
  fi
  if [ ! -d /run/systemd/system ] || ! systemctl show -p Version >/dev/null 2>&1; then
    echo "systemd 管理器未运行或无法连接，无法安装 picus-edge。" >&2
    exit 1
  fi
  # Both paths replace the same binary and restart the same unit.
  if ! command -v flock >/dev/null 2>&1; then
    echo "找不到 flock，请先安装 util-linux。" >&2
    exit 1
  fi
  if [ -n "$UPGRADE" ] && ! command -v timeout >/dev/null 2>&1; then
    echo "找不到 timeout，请先安装 coreutils。" >&2
    exit 1
  fi
  (umask 077; : >> /run/picus-edge-install.lock)
  exec 9>/run/picus-edge-install.lock
  if ! flock -n 9; then
    echo "无法锁定 picus-edge 安装目录，请确认没有其他安装或升级正在运行。" >&2
    exit 1
  fi
  if [ -n "$UPGRADE" ]; then
    if [ ! -f "$BIN" ] || [ ! -f "$STATE/credential.json" ] ||
      [ "$(systemctl show -p LoadState picus-edge.service)" != "LoadState=loaded" ]; then
      echo "找不到 picus-edge 二进制、设备凭据或已加载的服务单元，请先安装 picus-edge。" >&2
      exit 1
    fi
    return
  fi
  if [ ! -f "$STATE/credential.json" ] && [ -z "$TOKEN" ]; then
    echo "未找到设备凭据，首次安装需要 --token <一次性令牌>。" >&2
    exit 2
  fi
  SYSTEMD_VERSION=$(systemctl --version 2>/dev/null | awk 'NR == 1 { print $2 }' | sed 's/[^0-9].*//')
  [ -n "$SYSTEMD_VERSION" ] || SYSTEMD_VERSION=0
  plan_unit_features "$SYSTEMD_VERSION"
  if ! command -v useradd >/dev/null 2>&1; then
    echo "找不到 useradd，无法创建专用用户 picus-edge。请先安装 shadow-utils（或 passwd）软件包。" >&2
    exit 1
  fi
  if [ -n "$ACTION_UNITS" ] && [ -n "$F_POLKIT_RESTART" ] && [ ! -d /etc/polkit-1 ] && ! command -v pkaction >/dev/null 2>&1; then
    echo "restart 需要 polkit 授权，没有 polkit 无法以非 root 重启服务。请先安装 polkit。" >&2
    exit 1
  fi
  if [ -n "$ACTION_CLEAN_DIRS" ] && { ! command -v setfacl >/dev/null 2>&1 || ! command -v getfacl >/dev/null 2>&1; }; then
    echo "清理目录需要 setfacl 和 getfacl 授权，请先安装 acl 软件包。" >&2
    exit 1
  fi
  if [ -n "$MANAGED_AM_FILE" ] && { ! command -v setfacl >/dev/null 2>&1 || ! command -v getfacl >/dev/null 2>&1; }; then
    echo "Alertmanager 配置目录需要 setfacl 和 getfacl 授权，请先安装 acl 软件包。" >&2
    exit 1
  fi

  # The Edge checks all of this again at every start (it reads /etc/passwd and /etc/shells itself,
  # so users only known to LDAP or SSSD are refused); checking here keeps a bad choice from becoming
  # a unit that never starts.
  TERMINAL_HOME=""
  if [ -n "$ALLOW_TERMINAL" ]; then
    if ! printf '%s\n' "$TERMINAL_USER" | LC_ALL=C grep -Eq '^[A-Za-z_][A-Za-z0-9_.-]*$'; then
      echo "终端用户名格式不正确：$TERMINAL_USER" >&2
      exit 2
    fi
    # A shell under the Edge's own account could read the device credential (the Edge refuses it too).
    if [ "$TERMINAL_USER" = picus-edge ]; then
      echo "终端用户不能是 picus-edge：终端里能读到设备凭据，请指定另一个系统用户。" >&2
      exit 2
    fi
    entry=$(awk -F: -v u="$TERMINAL_USER" '$1 == u { print; exit }' /etc/passwd)
    if [ -z "$entry" ]; then
      echo "/etc/passwd 里没有用户 $TERMINAL_USER（请先创建这个用户）。" >&2
      exit 2
    fi
    uid=$(printf '%s\n' "$entry" | cut -d: -f3)
    if [ "$uid" = 0 ]; then
      echo "终端用户 $TERMINAL_USER 是 root（uid 0）：终端用户必须是普通用户；需要 root 时加 --terminal-allow-root，由审批人逐次授权。" >&2
      exit 2
    fi
    # Groups whose members can take the host over count as root (the Edge's list is the same).
    gid=$(printf '%s\n' "$entry" | cut -d: -f4)
    privileged=$(awk -F: -v u="$TERMINAL_USER" -v g="$gid" '
      BEGIN { split("docker lxd incus-admin disk sudo wheel libvirt", l, " "); for (i in l) priv[l[i]] = 1 }
      {
        member = ($3 == g)
        n = split($4, m, ",")
        for (i = 1; i <= n; i++) if (m[i] == u) member = 1
        if (member && ($3 == 0 || ($1 in priv))) out = out (out == "" ? "" : ",") $1
      }
      END { if (g == 0 && out == "") out = "gid 0"; print out }' /etc/group)
    if [ -n "$privileged" ] && [ -z "$TERMINAL_ROOT" ]; then
      echo "终端用户 $TERMINAL_USER 属于等同 root 的组（$privileged）；确要这样运行终端，需同时指定 --terminal-allow-root。" >&2
      exit 2
    fi
    TERMINAL_HOME=$(printf '%s\n' "$entry" | cut -d: -f6)
    shell=${TERMINAL_SHELL:-$(printf '%s\n' "$entry" | cut -d: -f7)}
    if ! printf '%s\n' "$shell" | LC_ALL=C grep -Eq '^/[A-Za-z0-9._/+-]+$' || ! grep -qxF -- "$shell" /etc/shells 2>/dev/null; then
      echo "shell $shell 不在 /etc/shells 里（nologin、false 不能用）；用 --terminal-shell 指定一个登录 shell。" >&2
      exit 2
    fi
    if [ ! -f "$shell" ] || [ ! -x "$shell" ]; then
      echo "shell $shell 不是可执行文件。" >&2
      exit 2
    fi
    if ! printf '%s\n' "$TERMINAL_HOME" | LC_ALL=C grep -Eq '^/[A-Za-z0-9._/@+-]*$'; then
      echo "用户 $TERMINAL_USER 的 home 目录路径无法写进 systemd 单元：$TERMINAL_HOME" >&2
      exit 2
    fi
  fi

  # The Edge reaches the runtime as picus-edge, through the socket's group; a socket only root's group
  # may use would leave the switch on and the containers missing.
  CONTAINER_GROUP=""
  if [ -n "$COLLECT_CONTAINERS" ]; then
    if [ -z "$CONTAINER_SOCKET" ]; then
      for sock in __CONTAINER_SOCKETS__; do
        if [ -S "$sock" ]; then CONTAINER_SOCKET=$sock; break; fi
      done
      if [ -z "$CONTAINER_SOCKET" ]; then
        echo "没有在常见位置找到容器运行时的套接字；用 --container-socket 指定。" >&2
        exit 2
      fi
    fi
    case "$CONTAINER_SOCKET" in
      *'
'*) echo "容器运行时套接字路径不能包含换行符。" >&2; exit 2 ;;
    esac
    if ! printf '%s\n' "$CONTAINER_SOCKET" | LC_ALL=C grep -Eq '^/[A-Za-z0-9._/@+-]+$' || [ ! -S "$CONTAINER_SOCKET" ]; then
      echo "容器运行时套接字不存在或路径不正确：$CONTAINER_SOCKET" >&2
      exit 2
    fi
    if [ "$(stat -L -c %g "$CONTAINER_SOCKET")" = 0 ]; then
      echo "套接字 $CONTAINER_SOCKET 只对 root 组开放，以 picus-edge 运行的 Edge 连不上；先把它交给一个专用的组（如 docker）。" >&2
      exit 2
    fi
    CONTAINER_GROUP=$(stat -L -c %G "$CONTAINER_SOCKET")
    if [ "$CONTAINER_GROUP" = UNKNOWN ]; then
      echo "套接字 $CONTAINER_SOCKET 的属组（gid $(stat -L -c %g "$CONTAINER_SOCKET")）在 /etc/group 里没有名字，无法写进 systemd 单元；先给这个组起名或把套接字交给一个有名字的组。" >&2
      exit 2
    fi
  fi
}

register() {
  for required_command in rm install timeout; do
    command -v "$required_command" >/dev/null 2>&1 || { echo "找不到 $required_command，无法安装 picus-edge。" >&2; exit 1; }
  done

  # Validate the request here; resolve unit names after stopping the old service.
  if [ -n "$F_HOOK_EXIT" ]; then
    RESTART_HOOKS=$(printf '%s\n' "$RESTART_HOOKS" | sed 's/^[[:space:]]*//;s/[[:space:]]*$//')
    if [ "$RESTART_HOOKS" != all ]; then
      RESTART_HOOKS=$(normalize_list "$RESTART_HOOKS" unit)
      case ",$RESTART_HOOKS," in
        *,all,*) echo "all 必须单独使用，不能与服务单元清单混用。" >&2; exit 2 ;;
      esac
    fi
  fi

  manifest_prepare
  PRIVATE_DEVICES=yes
  if [ -n "$ALLOW_TERMINAL" ]; then
    if ! id -u "$USER_NAME" >/dev/null 2>&1; then
      useradd --system --user-group --no-create-home --shell /usr/sbin/nologin "$USER_NAME"
    fi
    # Check whether the service user can open the private devpts master on this machine.
    install -d -m 0755 /run/systemd/system
    cat > /run/systemd/system/picus-edge-ptyprobe.service <<EOF
[Service]
Type=oneshot
TimeoutStartSec=10
User=$USER_NAME
PrivateDevices=yes
ExecStart=/bin/sh -c 'exec 3<>/dev/ptmx'
EOF
    systemctl daemon-reload
    if ! timeout 15 systemctl start picus-edge-ptyprobe.service >/dev/null 2>&1; then
      PRIVATE_DEVICES=no
    fi
    cleanup_pty_probe
  fi

  # Stop a running copy first so the binary can be replaced; a fresh install has nothing to stop.
  systemctl stop picus-edge.service >/dev/null 2>&1 || true
  install -m 0755 "$TMP" "$BIN"

  if ! id -u "$USER_NAME" >/dev/null 2>&1; then
    useradd --system --user-group --no-create-home --shell /usr/sbin/nologin "$USER_NAME"
  fi
  manifest_record_uid
  install -d -m 0700 -o "$USER_NAME" -g "$USER_NAME" "$STATE"

  # The token is spent here and never written to disk; the service starts from the stored credential.
  if [ -f "$STATE/credential.json" ]; then
    echo "这台机器已经注册过（$STATE/credential.json），跳过注册。要重新接入，先删除这个文件。"
  else
    echo "向平台注册"
    set -- enroll --server "$SERVER" --state-dir "$STATE"
    [ -z "$INSECURE" ] || set -- "$@" --insecure
    # Enroll as the service user so the credential file belongs to it. The token goes through the
    # environment (a shell builtin export), so it never shows up in any process argument list.
    export PICUS_EDGE_TOKEN="$TOKEN"
    if command -v runuser >/dev/null 2>&1; then
      runuser -u "$USER_NAME" -- "$BIN" "$@"
    elif command -v su >/dev/null 2>&1; then
      su -s /bin/sh "$USER_NAME" -c 'exec "$0" "$@"' -- "$BIN" "$@"
    else
      "$BIN" "$@"
      chown -R "$USER_NAME:$USER_NAME" "$STATE"
    fi
    unset PICUS_EDGE_TOKEN
  fi
}

# Keep the old paths, contents and links until the replacement has passed daemon-reload.
backup_restart_hooks() {
  RESTART_BACKUP=$(mktemp -d) || return 1
  : > "$RESTART_BACKUP/paths" || return 1
  : > "$RESTART_BACKUP/written" || return 1
  for restart_hook in /etc/systemd/system/service.d/picus-restart-hook.conf /etc/systemd/system/*.service.d/picus-restart-hook.conf; do
    if [ -e "$restart_hook" ] || [ -L "$restart_hook" ]; then
      mkdir -p "$RESTART_BACKUP${restart_hook%/*}" || return 1
      cp -pP "$restart_hook" "$RESTART_BACKUP$restart_hook" || return 1
      printf '%s\n' "$restart_hook" >> "$RESTART_BACKUP/paths" || return 1
    fi
  done
  return 0
}

# Record each destination before install, so a partially written file is removed on failure too.
install_restart_hook() {
  install -d -m 0755 "${1%/*}" || return 1
  printf '%s\n' "$1" >> "$RESTART_BACKUP/written" || return 1
  install -m 0644 "$TMP" "$1" || return 1
}

apply_restart_hooks() {
  remove_restart_hooks || return 1
  if [ -n "$RESTART_HOOKS" ]; then
    cat > "$TMP" <<EOF || return 1
# Written by the picus-edge installer (--restart-hooks): records each start and stop of this
# service in the journal for Picus. Rerun the installer without --restart-hooks to remove it.
[Service]
ExecStartPost=-$BIN restart-hook start %n
ExecStopPost=-$BIN restart-hook stop %n
EOF
    if [ "$RESTART_HOOKS" = all ] && [ -n "$F_GLOBAL_DROPIN" ]; then
      install_restart_hook /etc/systemd/system/service.d/picus-restart-hook.conf || return 1
    else
      restart_remaining=$RESTART_UNITS
      while [ -n "$restart_remaining" ]; do
        restart_unit=${restart_remaining%%,*}
        case "$restart_remaining" in
          *,*) restart_remaining=${restart_remaining#*,} ;;
          *) restart_remaining="" ;;
        esac
        install_restart_hook "/etc/systemd/system/$restart_unit.d/picus-restart-hook.conf" || return 1
      done
    fi
  fi
  timeout 15 systemctl daemon-reload || return 1
}

restore_restart_hooks() {
  restart_restore_failed=""
  while IFS= read -r restart_hook; do
    rm -f "$restart_hook" || restart_restore_failed=1
    rmdir "${restart_hook%/*}" 2>/dev/null || true
  done < "$RESTART_BACKUP/written" || restart_restore_failed=1
  while IFS= read -r restart_hook; do
    if ! mkdir -p "${restart_hook%/*}"; then
      restart_restore_failed=1
      continue
    fi
    if ! rm -f "$restart_hook" || ! cp -pP "$RESTART_BACKUP$restart_hook" "$restart_hook"; then
      restart_restore_failed=1
    fi
  done < "$RESTART_BACKUP/paths" || restart_restore_failed=1
  timeout 15 systemctl daemon-reload || restart_restore_failed=1
  [ -z "$restart_restore_failed" ]
}

# BEGIN render_unit (the server's tests run this function on its own)
# Use version thresholds only for directives we cannot safely probe. Probe features such as PTY
# access directly, and use distribution names only in diagnostics.
plan_unit_features() {
  F_AMBIENT=""; [ "$1" -lt 229 ] || F_AMBIENT=1
  F_STRICT=""; [ "$1" -lt 232 ] || F_STRICT=1
  F_KERNEL_PROTECT=""; [ "$1" -lt 232 ] || F_KERNEL_PROTECT=1
  F_RESTRICT_NS=""; [ "$1" -lt 233 ] || F_RESTRICT_NS=1
  F_LOCK_PERSONALITY=""; [ "$1" -lt 235 ] || F_LOCK_PERSONALITY=1
  F_RESTRICT_SUIDSGID=""; [ "$1" -lt 242 ] || F_RESTRICT_SUIDSGID=1
  F_TASKSMAX=""; [ "$1" -lt 227 ] || F_TASKSMAX=1
  F_MEMORYMAX=""; [ "$1" -lt 231 ] || F_MEMORYMAX=1
  F_POLKIT_RESTART=""; [ "$1" -lt 226 ] || F_POLKIT_RESTART=1
  F_HOOK_EXIT=""; [ "$1" -lt 232 ] || F_HOOK_EXIT=1
  F_GLOBAL_DROPIN=""; [ "$1" -lt 244 ] || F_GLOBAL_DROPIN=1
}

# render_unit prints the unit from USER_NAME, BIN, STATE, EXEC_ARGS, RW_PATHS, PRIVATE_TMP,
# PRIVATE_DEVICES, CAPS, CAPS_COMMENT, GROUPS_LINE, LIMITS and the planned feature flags.
# PRIVATE_DEVICES is selected by the pty probe; when the private master cannot be opened, a closed
# device policy allows only the standard pseudo devices and ptys in the host's /dev.
#   229+: AmbientCapabilities= hands CAPS to the picus-edge user. Before 229 there is no way to give a
#         non-root service capabilities, so the Edge starts as root inside a bounding set of CAPS plus
#         CAP_SETUID and CAP_SETGID and switches to picus-edge itself (--run-as) before anything else.
#   232+: ProtectSystem=strict and ReadWritePaths= (everything read-only but RW_PATHS), and the
#         kernel protections. Before: ProtectSystem=full (/usr, /boot, /etc read-only) and
#         ReadWriteDirectories=; elsewhere the picus-edge user's own rights decide what it may write.
# unique_words prints its arguments once each, in the order they first appear: capabilities come
# from several options and a systemd unit must not name one twice.
unique_words() {
  _uw=
  for _w in "$@"; do
    case " $_uw " in *" $_w "*) ;; *) _uw="${_uw:+$_uw }$_w" ;; esac
  done
  printf "%s" "$_uw"
}
render_unit() {
  printf '%s\n' "[Unit]" "Description=Picus Edge" "After=network-online.target" "Wants=network-online.target" "" "[Service]"
  if [ -n "$F_AMBIENT" ]; then
    printf '%s\n' "User=$USER_NAME" "Group=$USER_NAME" "ExecStart=$BIN run --state-dir $STATE$EXEC_ARGS"
  else
    printf '%s\n' "# This systemd cannot hand capabilities to a non-root service: the Edge starts as root within" \
      "# CapabilityBoundingSet below and switches to $USER_NAME before it does anything else." \
      "ExecStart=$BIN run --run-as $USER_NAME --state-dir $STATE$EXEC_ARGS"
  fi
  printf '%s\n' "Restart=always" "RestartSec=5" \
    "# Exit status 3 means the platform no longer knows this machine; restarting would not help." \
    "RestartPreventExitStatus=3" "NoNewPrivileges=yes"
  if [ -n "$F_STRICT" ]; then
    printf '%s\n' "ProtectSystem=strict" "ReadWritePaths=$RW_PATHS"
  else
    printf '%s\n' "ProtectSystem=full" "ReadWriteDirectories=$RW_PATHS"
  fi
  printf '%s\n' "# read-only, not yes: yes replaces /home with an empty directory, so a separate /home partition's usage could not be read." \
    "ProtectHome=read-only" "PrivateTmp=$PRIVATE_TMP"
  if [ "$PRIVATE_DEVICES" = yes ]; then
    printf '%s\n' "PrivateDevices=yes"
  else
    printf '%s\n' "# The pty master cannot be opened in the service's private /dev." \
      "PrivateDevices=no" "DevicePolicy=closed" "DeviceAllow=/dev/ptmx rw" "DeviceAllow=char-pts rw"
  fi
  [ -z "$F_KERNEL_PROTECT" ] || printf '%s\n' "ProtectKernelTunables=yes" "ProtectKernelModules=yes" "ProtectControlGroups=yes"
  [ -z "$F_RESTRICT_NS" ] || printf '%s\n' "RestrictNamespaces=yes"
  [ -z "$F_LOCK_PERSONALITY" ] || printf '%s\n' "LockPersonality=yes"
  [ -z "$F_RESTRICT_SUIDSGID" ] || printf '%s\n' "RestrictSUIDSGID=yes"
  printf '%s' "$GROUPS_LINE"
  if [ -n "$LIMITS" ]; then
    printf '%s\n' "# Bounds for everything the terminal starts, which runs inside this service."
    [ -z "$F_TASKSMAX" ] || printf '%s\n' "TasksMax=512"
    if [ -n "$F_MEMORYMAX" ]; then printf '%s\n' "MemoryMax=1G"; else printf '%s\n' "MemoryLimit=1G"; fi
  fi
  printf '%s' "$CAPS_COMMENT"
  # shellcheck disable=SC2086 # one word per capability
  if [ -n "$F_AMBIENT" ]; then
    caps=$(unique_words $CAPS)
    printf '%s\n' "CapabilityBoundingSet=$caps" "AmbientCapabilities=$caps"
  else
    printf '%s\n' "CapabilityBoundingSet=$(unique_words $CAPS CAP_SETUID CAP_SETGID)"
  fi
  printf '%s\n' "# AF_NETLINK is how the network interfaces are listed." \
    "RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX AF_NETLINK" "" "[Install]" "WantedBy=multi-user.target"
}
# END render_unit

# BEGIN change_helper
plan_change_helper() {
  CHANGE_HELPER=""
  CHANGE_ARGS=""
  if [ -n "$ACTION_UNITS$ACTION_PACKAGES$ACTION_PACKAGE_DIR$ACTION_CONFIG$ACTION_BACKUP_DIR" ]; then
    CHANGE_HELPER=$RUN_DIR/picus-edge-change.sock
  fi
  if [ -n "$CHANGE_HELPER$CHANGE_GIVEN" ]; then
    CHANGE_ARGS=" --action-packages \"$ACTION_PACKAGES\" --action-package-dir \"$ACTION_PACKAGE_DIR\""
    CHANGE_ARGS="$CHANGE_ARGS --action-config \"$ACTION_CONFIG\" --action-backup-dir \"$ACTION_BACKUP_DIR\" --action-backup-max-mb $ACTION_BACKUP_MAX_MB"
  fi
}

render_change_socket() {
  cat <<EOF
[Unit]
Description=Picus Edge change helper socket

[Socket]
ListenStream=$CHANGE_HELPER
SocketUser=root
SocketGroup=$USER_NAME
SocketMode=0660
Accept=yes

[Install]
WantedBy=sockets.target
EOF
}

render_change_service() {
  change_paths=""
  remaining=$ACTION_CONFIG
  while [ -n "$remaining" ]; do
    grant=${remaining%%,*}
    case "$remaining" in *,*) remaining=${remaining#*,} ;; *) remaining="" ;; esac
    file=${grant#*:}
    file=${file%=*}
    dir=${file%/*}
    change_paths="$change_paths \"-$dir\""
  done
  [ -z "$ACTION_BACKUP_DIR" ] || change_paths="$change_paths \"$ACTION_BACKUP_DIR\""
  if [ -n "$ACTION_PACKAGES" ] && [ -n "$ACTION_PACKAGE_DIR" ]; then
    # These are optional because only the local distribution's package manager uses them.
    change_paths="$change_paths /usr /etc -/opt -/lib -/lib64 -/bin -/sbin -/var/lib/rpm -/var/lib/dnf -/var/lib/yum -/var/lib/dpkg -/var/lib/apt -/var/cache/dnf -/var/cache/yum -/var/cache/apt -/var/log -/run"
  fi
  cat <<EOF
[Unit]
Description=Picus Edge change helper

[Service]
User=root
Group=root
ExecStart=$BIN change-helper --action-units "$ACTION_UNITS"$CHANGE_ARGS
StandardInput=socket
StandardOutput=socket
StandardError=journal
ProtectHome=read-only
PrivateTmp=yes
RestrictAddressFamilies=AF_UNIX
TimeoutStopSec=10s
EOF
  # A package's own scriptlets run in rpm_script_t: with SELinux enforcing, NoNewPrivileges denies
  # that transition (nnp_transition) and every %pre fails with 127. The helper is root already, so
  # the flag only guards against setuid gains it does not need to make; keep it without packages.
  if [ -z "$ACTION_PACKAGES" ] || [ -z "$ACTION_PACKAGE_DIR" ]; then
    printf '%s\n' 'NoNewPrivileges=yes'
  fi
  if [ -n "$F_STRICT" ]; then
    printf '%s\n' 'ProtectSystem=strict'
    [ -z "$change_paths" ] || printf 'ReadWritePaths=%s\n' "${change_paths# }"
  else
    # systemd before 232 cannot reopen /usr itself below ProtectSystem=full (a granted
    # subdirectory such as /etc/nginx works, the protected mount point does not), and a package
    # transaction writes all over /usr and /etc: with packages granted, leave them writable.
    if [ -z "$ACTION_PACKAGES" ] || [ -z "$ACTION_PACKAGE_DIR" ]; then
      printf '%s\n' 'ProtectSystem=full'
    fi
    [ -z "$change_paths" ] || printf 'ReadWriteDirectories=%s\n' "${change_paths# }"
  fi
  if [ -n "$F_AMBIENT" ]; then
    printf '%s\n' 'RuntimeMaxSec=15min'
  else
    printf '%s\n' 'Type=oneshot' 'TimeoutStartSec=15min'
  fi
}
# END change_helper

render_config() {
  EXEC_ARGS=""
  RW_PATHS="$STATE"
  PRIVATE_TMP=yes
  # Telling which process holds a listening socket means reading other users' /proc/<pid>/fd:
  # CAP_DAC_READ_SEARCH lists those directories, CAP_SYS_PTRACE resolves their entries and a
  # process's network namespace (for the sockets inside containers). Without both, no database or
  # middleware on this machine is recognized. They also let whoever takes over the Edge process read any
  # file and inspect any process, as with the Kubernetes DaemonSet; nothing the Edge starts holds them.
  CAPS="CAP_SYS_PTRACE CAP_DAC_READ_SEARCH"
  CAPS_COMMENT="# CAP_DAC_READ_SEARCH and CAP_SYS_PTRACE map listening sockets to the processes (also inside containers) that hold them.
"
  [ -z "$ALLOW_ACTIONS" ] || EXEC_ARGS="$EXEC_ARGS --allow-actions"
  [ -z "$UNITS_GIVEN" ] || EXEC_ARGS="$EXEC_ARGS --action-units \"$ACTION_UNITS\""
  [ -z "$DIRS_GIVEN" ] || EXEC_ARGS="$EXEC_ARGS --action-clean-dirs \"$ACTION_CLEAN_DIRS\""
  [ -z "$CERTS_GIVEN" ] || EXEC_ARGS="$EXEC_ARGS --inspect-cert-targets \"$INSPECT_CERT_TARGETS\""
  plan_change_helper
  EXEC_ARGS="$EXEC_ARGS$CHANGE_ARGS"
  if [ -n "$CHANGE_HELPER" ]; then
    EXEC_ARGS="$EXEC_ARGS --change-helper $CHANGE_HELPER"
  fi
  systemctl stop picus-edge-change.socket >/dev/null 2>&1 || true
  systemctl stop 'picus-edge-change@*.service' >/dev/null 2>&1 || true
  if [ -n "$CHANGE_HELPER" ]; then
    if [ -n "$ACTION_BACKUP_DIR" ] && [ ! -e "$ACTION_BACKUP_DIR" ] && [ ! -L "$ACTION_BACKUP_DIR" ]; then
      install -d -m 0700 -o root -g root -- "$ACTION_BACKUP_DIR"
    fi
    render_change_socket > "$TMP"
    install -m 0644 -o root -g root "$TMP" "$UNIT_DIR/picus-edge-change.socket"
    render_change_service > "$TMP"
    install -m 0644 -o root -g root "$TMP" "$UNIT_DIR/picus-edge-change@.service"
  else
    systemctl disable picus-edge-change.socket >/dev/null 2>&1 || true
    rm -f "$UNIT_DIR/picus-edge-change.socket" "$UNIT_DIR/picus-edge-change@.service"
  fi

  ACTION_HELPER=""
  if [ -n "$ACTION_UNITS" ] && [ -z "$F_POLKIT_RESTART" ]; then
    ACTION_HELPER=/run/picus-edge-restart.sock
    EXEC_ARGS="$EXEC_ARGS --action-helper $ACTION_HELPER"
  fi

  # Stop the socket and all connection instances before replacing or removing the old allowlist.
  systemctl stop picus-edge-restart.socket >/dev/null 2>&1 || true
  systemctl stop 'picus-edge-restart@*.service' >/dev/null 2>&1 || true
  if [ -n "$ACTION_HELPER" ]; then
    cat > "$TMP" <<EOF
[Unit]
Description=Picus Edge restart helper socket

[Socket]
ListenStream=/run/picus-edge-restart.sock
SocketUser=$USER_NAME
SocketGroup=$USER_NAME
SocketMode=0600
Accept=yes

[Install]
WantedBy=sockets.target
EOF
    install -m 0644 -o root -g root "$TMP" /etc/systemd/system/picus-edge-restart.socket
    cat > "$TMP" <<EOF
[Unit]
Description=Picus Edge restart helper

[Service]
ExecStart=$BIN restart-helper --action-units "$ACTION_UNITS"
StandardInput=socket
StandardOutput=socket
StandardError=journal
NoNewPrivileges=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectHome=read-only
ProtectSystem=full
EOF
    install -m 0644 -o root -g root "$TMP" /etc/systemd/system/picus-edge-restart@.service
  else
    systemctl disable picus-edge-restart.socket >/dev/null 2>&1 || true
    rm -f /etc/systemd/system/picus-edge-restart.socket /etc/systemd/system/picus-edge-restart@.service
  fi

  systemctl stop picus-edge-rootshell.socket >/dev/null 2>&1 || true
  systemctl stop 'picus-edge-rootshell@*.service' >/dev/null 2>&1 || true
  if [ -n "$TERMINAL_ROOT" ] && [ -n "$ALLOW_TERMINAL" ]; then
    cat > "$TMP" <<EOF
[Unit]
Description=Picus Edge root shell helper socket

[Socket]
ListenStream=/run/picus-edge-rootshell.sock
SocketUser=$USER_NAME
SocketGroup=$USER_NAME
SocketMode=0600
Accept=yes
MaxConnections=8

[Install]
WantedBy=sockets.target
EOF
    install -m 0644 -o root -g root "$TMP" /etc/systemd/system/picus-edge-rootshell.socket
    cat > "$TMP" <<EOF
[Unit]
Description=Picus Edge root shell (one approved root session)

[Service]
# No sandbox on purpose: this is the root shell an approver granted. The helper ends it when the
# Edge hangs up or the grant's time is over; systemd then kills whatever is left in this instance.
ExecStart=$BIN root-shell
StandardInput=socket
StandardOutput=socket
StandardError=journal
EOF
    install -m 0644 -o root -g root "$TMP" /etc/systemd/system/picus-edge-rootshell@.service
  else
    systemctl disable picus-edge-rootshell.socket >/dev/null 2>&1 || true
    rm -f /etc/systemd/system/picus-edge-rootshell.socket /etc/systemd/system/picus-edge-rootshell@.service
  fi

  if [ -n "$ACTION_UNITS" ] && [ -n "$F_POLKIT_RESTART" ]; then
    [ -d "${POLKIT_RULE%/*}" ] || manifest_add "created_dir ${POLKIT_RULE%/*}"
    install -d -m 0755 /etc/polkit-1/rules.d
    {
      cat <<'EOF'
// Written by the picus-edge installer: lets the picus-edge user restart or reload only the units below.
polkit.addRule(function(action, subject) {
  var verb = action.lookup("verb");
  if (action.id !== "org.freedesktop.systemd1.manage-units" ||
      subject.user !== "picus-edge" || (verb !== "restart" && verb !== "reload")) {
    return;
  }
  var unit = action.lookup("unit");
  if (typeof unit !== "string" || !/\.service$/.test(unit)) {
    return;
  }
  // Never these, whatever a wildcard below matches (the Edge refuses them too).
  var low = unit.toLowerCase();
  if (/^(systemd-|dbus|getty@|picus-edge)/.test(low) || low === "emergency.service" || low === "rescue.service") {
    return;
  }
EOF
      printf '%s\n' "$ACTION_UNITS" | tr ',' '\n' | while IFS= read -r unit; do
        case "$unit" in
          *\*) printf '  if (unit.indexOf("%s") === 0) return polkit.Result.YES;\n' "${unit%\*}" ;;
          *)
            case "$unit" in *.service) ;; *) unit=$unit.service ;; esac
            printf '  if (unit === "%s") return polkit.Result.YES;\n' "$unit"
            ;;
        esac
      done
      printf '});\n'
    } > "$TMP"
    install -m 0644 "$TMP" /etc/polkit-1/rules.d/50-picus-edge.rules
  else
    rm -f /etc/polkit-1/rules.d/50-picus-edge.rules
  fi

  # Record every ACL the install changes before changing any: a clean directory may hold another one,
  # or the Alertmanager directory.
  [ -z "$MANAGED_AM_FILE" ] || acl_record dir "$MANAGED_AM_DIR"
  remaining=$ACTION_CLEAN_DIRS
  while [ -n "$remaining" ]; do
    dir=${remaining%%,*}
    case "$remaining" in
      *,*) remaining=${remaining#*,} ;;
      *) remaining="" ;;
    esac
    acl_record tree "$dir"
  done
  if [ -n "$ACTION_CLEAN_DIRS" ]; then
    PRIVATE_TMP=no
    remaining=$ACTION_CLEAN_DIRS
    while [ -n "$remaining" ]; do
      dir=${remaining%%,*}
      case "$remaining" in
        *,*) remaining=${remaining#*,} ;;
        *) remaining="" ;;
      esac
      acl_grant tree "$dir"
      RW_PATHS="$RW_PATHS $dir"
      if [ -k "$dir" ]; then
        case " $CAPS " in *" CAP_FOWNER "*) ;; *) CAPS="$CAPS CAP_FOWNER" ;; esac
        case "$CAPS_COMMENT" in *CAP_FOWNER*) ;; *) CAPS_COMMENT="$CAPS_COMMENT# Removing other users' files from sticky directories requires CAP_FOWNER.
" ;; esac
      fi
    done
  fi

  prepare_managed_paths

  GROUPS_LINE=""
  CONTAINERS_NOTE=""
  if [ -n "$COLLECT_CONTAINERS" ]; then
    EXEC_ARGS="$EXEC_ARGS --collect-containers --container-socket \"$CONTAINER_SOCKET\""
    GROUPS_LINE="# Container collection: the runtime socket's group, which can usually do anything the runtime can.
SupplementaryGroups=$CONTAINER_GROUP
"
    CONTAINERS_NOTE="容器采集已开启：picus-edge 加入了套接字 $CONTAINER_SOCKET 的属组 $CONTAINER_GROUP，能使用这个套接字的进程通常拥有容器运行时的全部权限（Docker 即等同 root）。要关闭，不带 --collect-containers 重新运行安装脚本。"
  fi

  plan_skill_tools

  LIMITS=""
  TERMINAL_NOTE=""
  if [ -n "$ALLOW_TERMINAL" ]; then
    EXEC_ARGS="$EXEC_ARGS --allow-terminal --terminal-user \"$TERMINAL_USER\""
    [ -z "$TERMINAL_SHELL" ] || EXEC_ARGS="$EXEC_ARGS --terminal-shell \"$TERMINAL_SHELL\""
    [ -z "$TERMINAL_ROOT" ] || EXEC_ARGS="$EXEC_ARGS --terminal-allow-root"
    [ -z "$TERMINAL_UPLOAD" ] || EXEC_ARGS="$EXEC_ARGS --terminal-allow-upload"
    [ -z "$TERMINAL_DOWNLOAD" ] || EXEC_ARGS="$EXEC_ARGS --terminal-allow-download"
    [ -z "$TERMINAL_MAX_FILE_MB" ] || EXEC_ARGS="$EXEC_ARGS --terminal-max-file-mb $TERMINAL_MAX_FILE_MB"
    [ -z "$TERMINAL_MAX_WINDOW_MB" ] || EXEC_ARGS="$EXEC_ARGS --terminal-max-window-mb $TERMINAL_MAX_WINDOW_MB"
    # Least privilege: the shell runs inside this unit's sandbox. Only the terminal user's home joins
    # the writable paths ("-": skipped if it does not exist); never "/".
    case "$TERMINAL_HOME" in
      "" | /) ;;
      *) RW_PATHS="$RW_PATHS -$TERMINAL_HOME" ;;
    esac
    # Starting the shell as another user takes CAP_SETUID and CAP_SETGID; killing what it leaves
    # behind takes CAP_KILL. The Edge clears its ambient and inheritable capabilities at startup, so
    # no program it starts (a shell, systemctl, lldpcli) holds any of them.
    CAPS="${CAPS:+$CAPS }CAP_SETUID CAP_SETGID CAP_KILL"
    CAPS_COMMENT="${CAPS_COMMENT}# The terminal: CAP_SETUID and CAP_SETGID start the shell as $TERMINAL_USER, CAP_KILL ends what it leaves behind.
"
    # Ordinary shells live in this unit's cgroup: these caps hold for the whole service (the Edge itself
    # needs a few dozen tasks and tens of MB), so a fork bomb or a runaway program in a terminal hits
    # them instead of taking the host down.
    LIMITS=1
    TASKS_LIMIT="512 个进程、"
    # TasksMax= came with systemd 227.
    [ -n "$F_TASKSMAX" ] || TASKS_LIMIT=""
    UPLOAD_STATE=未开启
    DOWNLOAD_STATE=未开启
    [ -z "$TERMINAL_UPLOAD" ] || UPLOAD_STATE=已开启
    [ -z "$TERMINAL_DOWNLOAD" ] || DOWNLOAD_STATE=已开启
    TERMINAL_NOTE="终端已开启：平台上人工审批后，可以在这台机器上以 $TERMINAL_USER 打开交互 shell，执行任意命令。
- 审批在平台上进行，Edge 无法核实：平台服务器一旦被攻破，就能在这台机器上以 $TERMINAL_USER 开 shell。
- picus-edge 进程本身因此持有 CAP_SETUID、CAP_SETGID、CAP_KILL（它启动的程序都不持有）。
- 普通 shell 继承 picus-edge 服务的沙箱：系统目录只读，只有 $TERMINAL_USER 的 home 可写；NoNewPrivileges 使 sudo、su 无法提权，
  但 $TERMINAL_USER 自身的权限和所属的组照常生效。整个服务最多 ${TASKS_LIMIT}1G 内存。"
    if [ -n "$TERMINAL_ROOT" ]; then
      TERMINAL_NOTE="$TERMINAL_NOTE
- 允许申请 root：审批人可以对单次申请授权 root，root shell 由 picus-edge-rootshell 助手起，不受 picus-edge 沙箱限制；到期或断开时助手结束整个会话。picus-edge 进程本身仍以 $USER_NAME 运行。"
    fi
    TERMINAL_NOTE="$TERMINAL_NOTE
- 文件传输：上传$UPLOAD_STATE，下载$DOWNLOAD_STATE；开启的方向以 $TERMINAL_USER 的身份读写文件，只在审批的时间窗内。
要放宽或关闭，由这台机器的主人修改 /etc/systemd/system/picus-edge.service 或重新运行安装脚本。"
  fi

  # ---- Restart records (journal access and the optional restart hook) ----
  # The Edge reads the system journal as picus-edge, through the systemd-journal group (programs it
  # starts hold none of its capabilities). SupplementaryGroups= adds up across lines, so this joins
  # whatever group container collection added. Before systemd 229 the Edge starts as root and keeps
  # the unit's supplementary groups when it switches to picus-edge (--run-as).
  RESTART_NOTE=""
  if LC_ALL=C grep -q '^systemd-journal:' /etc/group; then
    GROUPS_LINE="${GROUPS_LINE}# Restart records: reading the system journal.
SupplementaryGroups=systemd-journal
"
  else
    RESTART_NOTE="系统没有 systemd-journal 组，Edge 无法读取系统日志，控制台会将这台机器的服务显示为「无法观察重启」。"
  fi

  if [ -n "$RESTART_HOOKS" ] && [ -z "$F_HOOK_EXIT" ]; then
    RESTART_HOOKS=""
    RESTART_NOTE="${RESTART_NOTE}${RESTART_NOTE:+
}systemd 低于 232 时钩子拿不到退出结果，已跳过；重启照常被动观察"
  fi

  # Resolve every name before removing or writing any hook drop-in.
  RESTART_UNITS=""
  RESTART_COUNT=0
  if [ -n "$RESTART_HOOKS" ]; then
    if ! RESTART_FILES=$(timeout 15 systemctl list-unit-files --type=service --no-legend); then
      echo "无法列出服务单元，未更改重启钩子。" >&2
      exit 1
    fi
    RESTART_FILES=$(printf '%s\n' "$RESTART_FILES" | awk 'NF { print $1 }')
    if [ "$RESTART_HOOKS" = all ] && [ -n "$F_GLOBAL_DROPIN" ]; then
      RESTART_COUNT=$(printf '%s\n' "$RESTART_FILES" | awk 'NF { n++ } END { print n+0 }')
    else
      restart_remaining=$RESTART_HOOKS
      while [ -n "$restart_remaining" ]; do
        restart_pattern=${restart_remaining%%,*}
        case "$restart_remaining" in
          *,*) restart_remaining=${restart_remaining#*,} ;;
          *) restart_remaining="" ;;
        esac
        case "$restart_pattern" in
          all) restart_pattern='*' ;;
          *\*) ;;
          *)
            case "$restart_pattern" in *.service) ;; *) restart_pattern=$restart_pattern.service ;; esac
            if ! printf '%s\n' "$RESTART_FILES" | LC_ALL=C grep -Fxq -- "$restart_pattern"; then
              echo "服务单元没有对应的单元文件：$restart_pattern" >&2
              exit 2
            fi
            ;;
        esac
        for restart_unit in $RESTART_FILES; do
          case "$restart_unit" in $restart_pattern) ;; *) continue ;; esac
          restart_lower=$(printf '%s' "$restart_unit" | LC_ALL=C tr '[:upper:]' '[:lower:]')
          case "$restart_lower" in
            systemd-* | dbus* | getty@* | picus-edge* | emergency.service | rescue.service) continue ;;
          esac
          case ",$RESTART_UNITS," in *,"$restart_unit",*) continue ;; esac
          RESTART_UNITS=${RESTART_UNITS:+$RESTART_UNITS,}$restart_unit
          RESTART_COUNT=$((RESTART_COUNT + 1))
        done
      done
    fi
  fi

  if ! backup_restart_hooks; then
    echo "无法备份原来的重启钩子，未更改重启钩子。" >&2
    exit 1
  fi
  if ! apply_restart_hooks; then
    if restore_restart_hooks; then
      echo "重启钩子安装失败，已恢复原来的钩子" >&2
    else
      echo "重启钩子安装失败，恢复原来的钩子时也发生错误。" >&2
    fi
    exit 1
  fi
  if [ -n "$RESTART_HOOKS" ]; then
    RESTART_NOTE="${RESTART_NOTE}${RESTART_NOTE:+
}重启钩子已覆盖 $RESTART_COUNT 个服务单元，将在各单元下一次启动、停止时生效；daemon-reload 不会重启服务，服务原有的单元文件没有改动。不带 --restart-hooks 重新运行安装脚本即可移除。
服务若同时禁止本地套接字（RestrictAddressFamilies 不含 AF_UNIX）并丢弃标准输出，钩子记不下来，这些服务仍按被动观察记录。"
  fi
  # SELinux: the hook runs the picus-edge binary (bin_t) in the unit's own domain and sends to the
  # native journal socket, falling back to standard output if that is denied. A domain not allowed
  # to execute the binary fails the "-" line only.

  render_unit > /etc/systemd/system/picus-edge.service

  systemctl daemon-reload
}

start_selftest() {
  if [ -n "$ACTION_HELPER" ]; then
    systemctl enable picus-edge-restart.socket
    systemctl start picus-edge-restart.socket
  fi
  if [ -n "$CHANGE_HELPER" ]; then
    systemctl enable picus-edge-change.socket
    systemctl start picus-edge-change.socket
  fi
  if [ -n "$TERMINAL_ROOT" ] && [ -n "$ALLOW_TERMINAL" ]; then
    systemctl enable picus-edge-rootshell.socket
    systemctl start picus-edge-rootshell.socket
  fi
  systemctl enable picus-edge.service
  # Discard previous checks so only this startup can supply the results.
  rm -f "$STATE/terminal.json" "$STATE/journal.json"
  systemctl restart picus-edge.service
  if [ -n "$ACTION_UNITS" ]; then
    echo "Edge 可重启的服务单元（仅检查授权，不会重启服务）："
    # Expand wildcard scopes against installed and loaded units, excluding uninstantiated templates.
    # Skip matches denied by actioncatalog.DeniedUnit so they cannot reject the whole authorization check.
    # Keep each matching pattern beside its unit so both authorization paths report where it came from.
    # Case patterns inside $(...) take the leading parenthesis: bash 4.2 (CentOS 7) misparses them otherwise.
    CHECK_ENTRIES=$(printf '%s\n' "$ACTION_UNITS" | tr ',' '\n' | while IFS= read -r pattern; do
      case "$pattern" in
        (*\*)
          if unit_files=$(systemctl list-unit-files --type=service --no-legend 2>/dev/null) &&
             loaded_units=$(systemctl list-units --all --type=service --no-legend --plain 2>/dev/null); then
            matches=$(printf '%s\n%s\n' "$unit_files" "$loaded_units" | awk '{print $1}' | sort -u | while IFS= read -r unit; do
              case "$unit" in (*@.service) continue ;; esac
              case "$unit" in
                ($pattern)
                  case "$(printf '%s' "$unit" | tr '[:upper:]' '[:lower:]')" in
                    (systemd-*|dbus*|getty@*|picus-edge*|emergency.service|rescue.service)
                      printf 'skip %s: Edge 不会重启这类系统单元 （匹配 %s）\n' "$unit" "$pattern"
                      ;;
                    (*) printf 'check %s %s\n' "$unit" "$pattern" ;;
                  esac
                  ;;
              esac
            done)
            if [ -n "$matches" ]; then
              printf '%s\n' "$matches"
            else
              printf 'none %s: 当前没有匹配的单元\n' "$pattern"
            fi
          else
            printf 'unknown %s: 无法列出服务单元\n' "$pattern"
          fi
          ;;
        (*.service) printf 'check %s\n' "$pattern" ;;
        (*) printf 'check %s.service\n' "$pattern" ;;
      esac
    done)
    CHECK_UNITS=$(printf '%s\n' "$CHECK_ENTRIES" | awk '$1 == "check" && !seen[$2]++ {if (n++) printf ","; printf "%s", $2} END {print ""}')
    : > "$TMP"
    if [ -n "$CHECK_UNITS" ]; then
      if [ -z "$F_POLKIT_RESTART" ]; then
        set -- check-actions --action-units "$CHECK_UNITS"
        [ -z "$ACTION_HELPER" ] || set -- "$@" --action-helper "$ACTION_HELPER"
        if command -v runuser >/dev/null 2>&1; then
          runuser -u "$USER_NAME" -- "$BIN" "$@" > "$TMP" 2>&1 || true
        elif command -v su >/dev/null 2>&1; then
          su -s /bin/sh "$USER_NAME" -c 'exec "$0" "$@"' -- "$BIN" "$@" > "$TMP" 2>&1 || true
        else
          printf '%s\n' "unknown: 找不到 runuser 或 su，无法以 $USER_NAME 检查授权" > "$TMP"
        fi
      else
        # Only root may supply polkit details; check the Edge process rather than the installer.
        pid=$(systemctl show -p MainPID picus-edge.service)
        pid=${pid#MainPID=}
        if [ -z "$pid" ] || [ "$pid" = 0 ]; then
          printf '%s\n' "unknown: picus-edge.service 主进程未运行，无法检查授权" > "$TMP"
        else
          printf '%s\n' "$CHECK_UNITS" | tr ',' '\n' | while IFS= read -r unit; do
            code=0
            pkcheck --action-id org.freedesktop.systemd1.manage-units --process "$pid" \
              --detail unit "$unit" --detail verb restart >/dev/null 2>&1 || code=$?
            case "$code" in
              0) printf 'ok %s\n' "$unit" ;;
              1 | 2 | 3) printf 'denied %s\n' "$unit" ;;
              *) printf 'unknown %s: 授权检查退出码为 %s\n' "$unit" "$code" ;;
            esac
          done > "$TMP"
        fi
      fi
    fi
    { printf '%s\n' "$CHECK_ENTRIES" | sed '/^check /d'; cat "$TMP"; } | while IFS= read -r line; do
      unit=${line#* }
      unit=${unit%% *}
      unit=${unit%:}
      matches=$(printf '%s\n' "$CHECK_ENTRIES" | awk -v unit="$unit" '$1 == "check" && $2 == unit && $3 != "" {printf "（匹配 %s）", $3}')
      printf '  %s%s\n' "$line" "${matches:+ $matches}"
      case "$line" in
        denied\ *) echo "    授权被拒绝，对该单元执行重启动作会失败，请检查本机的服务重启授权。" ;;
      esac
    done
  fi
  # Read the journal check made inside the Edge's service, including its supplementary groups.
  JOURNAL_CHECKED=""
  for attempt in 1 2 3 4 5 6 7 8 9 10; do
    if [ -f "$STATE/journal.json" ]; then
      JOURNAL_MODE=$(sed -n 's/.*"mode"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$STATE/journal.json")
      JOURNAL_ERROR=$(sed -n 's/.*"reason"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$STATE/journal.json")
      case "$JOURNAL_MODE" in
        journal) echo "systemd 服务的重启记录：可用（读系统日志）" ;;
        properties)
          printf 'systemd 服务的重启记录：日志不可读（%s），改按单元属性观察，挂掉原因只能从退出状态推断\n' "$JOURNAL_ERROR"
          echo "要读日志：让 systemd-journal 组可读 /var/log/journal（例如 systemd-tmpfiles --create --prefix /var/log/journal，或 chgrp -R systemd-journal /var/log/journal 并给组读权限），然后重启 picus-edge；安装脚本不会改动日志权限。"
          ;;
      esac
      JOURNAL_CHECKED=1
      break
    fi
    sleep 1
  done
  [ -n "$JOURNAL_CHECKED" ] || echo "systemd 服务的重启记录：未能确认（Edge 尚未完成检查）"
  if [ -n "$ALLOW_TERMINAL" ]; then
    TERMINAL_CHECKED=""
    for attempt in 1 2 3 4 5 6 7 8 9 10; do
      if [ -f "$STATE/terminal.json" ]; then
        unavailable=$(sed -n 's/.*"unavailable"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$STATE/terminal.json")
        if [ -z "$unavailable" ]; then
          echo "终端：可用"
        else
          printf '终端：不可用（%s）\n' "$unavailable"
        fi
        TERMINAL_CHECKED=1
        break
      fi
      sleep 1
    done
    [ -n "$TERMINAL_CHECKED" ] || echo "终端：未能确认（Edge 尚未完成自检）"
  fi
  MISSING_HARDENING=""
  [ -n "$F_STRICT" ] || MISSING_HARDENING="ProtectSystem=strict"
  [ -n "$F_KERNEL_PROTECT" ] || MISSING_HARDENING="${MISSING_HARDENING:+$MISSING_HARDENING }ProtectKernelTunables ProtectKernelModules ProtectControlGroups"
  [ -n "$F_RESTRICT_NS" ] || MISSING_HARDENING="${MISSING_HARDENING:+$MISSING_HARDENING }RestrictNamespaces"
  [ -n "$F_LOCK_PERSONALITY" ] || MISSING_HARDENING="${MISSING_HARDENING:+$MISSING_HARDENING }LockPersonality"
  [ -n "$F_RESTRICT_SUIDSGID" ] || MISSING_HARDENING="${MISSING_HARDENING:+$MISSING_HARDENING }RestrictSUIDSGID"
  [ -z "$MISSING_HARDENING" ] || echo "systemd $SYSTEMD_VERSION 不支持以下加固项，未写入单元：$MISSING_HARDENING"
  [ "$PRIVATE_DEVICES" = yes ] || echo "这台机器的服务私有 /dev 里打不开伪终端，未启用 PrivateDevices；改用 DevicePolicy=closed，只放行标准伪设备与伪终端。"
  echo "完成。这台机器很快会出现在控制台的「全部设备」里。"
  echo "picus-edge 持有 CAP_SYS_PTRACE 和 CAP_DAC_READ_SEARCH，用来识别监听端口属于哪个进程（含容器里的进程），从而识别数据库与中间件；能控制这个进程的人可以读任意文件、查看任意进程，它启动的程序都不持有这两项能力。"
  [ -z "$TERMINAL_NOTE" ] || printf '%s\n' "$TERMINAL_NOTE"
  [ -z "$CONTAINERS_NOTE" ] || printf '%s\n' "$CONTAINERS_NOTE"
  [ -z "$SKILL_TOOLS_NOTE" ] || printf '%s\n' "$SKILL_TOOLS_NOTE"
  [ -z "$RESTART_NOTE" ] || printf '%s\n' "$RESTART_NOTE"
  [ -z "$MANAGED_RULES_NOTE" ] || printf '%s\n' "$MANAGED_RULES_NOTE"
  [ -z "$MANAGED_AM_NOTE" ] || printf '%s\n' "$MANAGED_AM_NOTE"
}

wait_for_connection() {
  expected_version=$1
  started=$(date +%s) || return 1
  deadline=$((started + 60))
  while [ "$(date +%s)" -lt "$deadline" ]; do
    if [ -f "$STATE/status.json" ] && report=$(cat "$STATE/status.json" 2>/dev/null); then
      reported_version=$(printf '%s\n' "$report" | sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')
      reported_pid=$(printf '%s\n' "$report" | sed -n 's/.*"pid"[[:space:]]*:[[:space:]]*\([0-9][0-9]*\)[[:space:]]*[,}].*/\1/p')
      if [ "$reported_version" = "$expected_version" ] && [ -n "$reported_pid" ] && [ "$reported_pid" != 0 ] &&
        now=$(date +%s) && remaining=$((deadline - now)) && [ "$remaining" -gt 0 ] &&
        timeout "$((remaining < 5 ? remaining : 5))" systemctl is-active --quiet picus-edge.service &&
        now=$(date +%s) && remaining=$((deadline - now)) && [ "$remaining" -gt 0 ] &&
        main_pid=$(timeout "$((remaining < 5 ? remaining : 5))" systemctl show -p MainPID picus-edge.service) &&
        [ "$main_pid" = "MainPID=$reported_pid" ] && [ "$(date +%s)" -lt "$deadline" ]; then
        link_status=$(printf '%s\n' "$report" | sed -n 's/.*"status"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')
        case "$link_status" in
          edge_outdated) echo "Edge 已连接，但协议版本低于平台要求（edge_outdated）。" ;;
          server_outdated) echo "Edge 已连接，但平台协议版本过旧（server_outdated）。" ;;
        esac
        return 0
      fi
    fi
    [ "$(date +%s)" -lt "$deadline" ] || break
    sleep 1
  done
  return 1
}

rollback_upgrade() {
  echo "升级未完成，正在回滚。" >&2
  if ! mv -f "$BIN.previous" "$BIN"; then
    echo "无法恢复 $BIN.previous，请手工回滚。" >&2
    return
  fi
  timeout 5 systemctl reset-failed picus-edge.service >/dev/null 2>&1 || true
  if rm -f "$STATE/status.json" && timeout -k 5 60 systemctl restart picus-edge.service &&
    wait_for_connection "$old_version"; then
    echo "已回滚到 $old_version，已重连。" >&2
  elif timeout 5 systemctl is-active --quiet picus-edge.service; then
    echo "已回滚到 $old_version，二进制已恢复，重连未确认，请在设备页确认" >&2
  else
    echo "已回滚到 $old_version，二进制已恢复，未能确认 picus-edge.service 正在运行，请检查 journalctl -u picus-edge。" >&2
  fi
}

upgrade() {
  old_version=$("$BIN" version)
  if [ "$(sha256 "$BIN")" = "$GOT" ]; then
    echo "已是最新版本 $old_version"
    return
  fi

  replacement_pending=0
  trap '
    trap "" INT TERM
    if [ "$replacement_pending" = 1 ] && [ ! -e "$BIN.new" ]; then
      rollback_upgrade
    fi
    rm -f "$TMP" "$BIN.new" "$BIN.previous.tmp"
  ' EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM

  install -m 0755 "$TMP" "$BIN.new"
  cp -p "$BIN" "$BIN.previous.tmp"
  if command -v chcon >/dev/null 2>&1; then
    chcon --reference="$BIN" "$BIN.previous.tmp" || true
    chcon --reference="$BIN" "$BIN.new" || true
  fi
  mv -f "$BIN.previous.tmp" "$BIN.previous"
  # Arm rollback before the rename. Once it consumes .new, the new binary is in place.
  replacement_pending=1
  mv -f "$BIN.new" "$BIN"

  if new_version=$("$BIN" version) && rm -f "$STATE/status.json" &&
    timeout -k 5 60 systemctl restart picus-edge.service &&
    wait_for_connection "$new_version"; then
    replacement_pending=0
    echo "已从 $old_version 升级到 $new_version，已重连。上一版本保存在 $BIN.previous。"
    return
  fi
  return 1
}

preflight_plan
fetch_verify
if [ -n "$UPGRADE" ]; then
  upgrade
  exit 0
fi
register
render_config
start_selftest
