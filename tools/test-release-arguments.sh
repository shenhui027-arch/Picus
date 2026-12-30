#!/usr/bin/env bash
# Exercise the real Bash entry points without a Docker daemon or release files.
set -euo pipefail
root=$(git rev-parse --show-toplevel)
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
cd "$work"
mkdir tools bin
export PATH="$PWD/bin:$PATH"
cat > bin/git <<'EOF'
#!/usr/bin/env bash
case "$*" in
  'rev-parse --show-toplevel') pwd ;;
  'rev-parse HEAD') echo fixture ;;
  'status --porcelain -- server tools') ;;
  *) exit 2 ;;
esac
EOF
cat > bin/python3 <<'EOF'
#!/usr/bin/env bash
if [[ $1 == -B && $2 == tools/verify_release.py ]]; then
  shift 2
  printf '%s\n' "$@" > forwarded
fi
EOF
cat > bin/docker <<'EOF'
#!/usr/bin/env bash
case "$1 $2" in
  'inspect -f') echo none ;;
  'exec -i') shift 9; printf '%s\n' "$@" >> cycles ;;
esac
EOF
chmod +x bin/*
echo 'printf "%s\n" "$ONLY" "$#" "$@" > selection' > tools/skill-clients-it.sh
echo 1.2.3 > tools/release-version
: > tools/verify-package-cycle.sh

bash "$root/tools/gate.sh" --integration core
[[ $(cat selection) == $'\n0' ]]
bash "$root/tools/gate.sh" --integration s2b 'Test(A|B) / part'
[[ $(cat selection) == $'s2b\n1\nTest(A|B) / part' ]]

bash "$root/tools/verify-install.sh" --release 'new record' 'old dir' --carry-reason 'same source' --integration 'run 1'
diff -u <(printf '%s\n' 'new record' --offline 'old dir' --bash "$BASH" --carry-reason 'same source' --integration 'run 1') forwarded
args=(amd64 1.2.2 1.2.3 old-server old-images new-server new-images healthz)
bash "$root/tools/verify-install.sh" --matrix 'old dir' 'new dir' "${args[@]}"
diff -u <(printf '%s\n' fresh "${args[@]}" upgrade "${args[@]}") cycles
