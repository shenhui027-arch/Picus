# Picus change capture. This session keeps its command history in memory only.
__picus_nonce=$PICUS_CAPTURE_NONCE
unset PICUS_CAPTURE_NONCE
exec 3<&-
if [[ -r ~/.bashrc ]]; then
    source ~/.bashrc
fi
unset HISTFILE HISTCONTROL HISTIGNORE
if (( HISTSIZE < 1 )); then
    HISTSIZE=1
fi
set -o history
shopt -s cmdhist lithist

__picus_base64=$(type -P base64) || :
__picus_od=$(type -P od) || :
if ! "$__picus_base64" -w0 </dev/null >/dev/null 2>&1; then
    __picus_base64=
    [[ -n $__picus_od ]] || return 0
fi

__picus_b64() {
    [[ -n $1 ]] || return 0
    if [[ -n $__picus_base64 ]]; then
        printf '%s' "$1" | "$__picus_base64" -w0 2>/dev/null
        return
    fi
    local alphabet=ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/
    local out data i a b c x y n IFS=$' \t\n'
    data=$(printf '%s' "$1" | LC_ALL=C "$__picus_od" -An -v -tu1 2>/dev/null) || return 1
    local -a bytes
    # od emits only decimal bytes separated by whitespace.
    bytes=( $data )
    n=${#bytes[@]}
    for ((i=0; i<n; i+=3)); do
        a=${bytes[i]} b=${bytes[i+1]:-0} c=${bytes[i+2]:-0} x='=' y='='
        if (( i+1 < n )); then x=${alphabet:((b&15)*4+c/64):1}; fi
        if (( i+2 < n )); then y=${alphabet:((c&63)):1}; fi
        out+=${alphabet:a/4:1}${alphabet:((a&3)*16+b/16):1}$x$y
    done
    printf '%s' "$out"
}

__picus_ready=0
__picus_running=1 # A D without C at the first prompt announces that the hook loaded.
__picus_preexec() {
    [[ $__picus_ready == 1 && $1 != '__picus_prompt "$?"' ]] || return 0
    __picus_ready=0
    shopt -qo history || return 0
    local payload
    payload=$(
        entry=$(HISTTIMEFORMAT= builtin history 1)
        [[ $entry =~ ^[[:blank:]]*[0-9]+[[:blank:]]{2}(.*)$ ]] || exit 1
        __picus_b64 "${BASH_REMATCH[1]}"
    ) || return 0
    printf '\033]6973;%s;C;%s\a' "$__picus_nonce" "$payload"
    __picus_running=1
}

__picus_prompt() {
    local status=$1 payload
    __picus_ready=0
    if [[ $__picus_running == 1 ]]; then
        if payload=$(__picus_b64 "$PWD"); then
            printf '\033]6973;%s;D;%s;%s\a' "$__picus_nonce" "$status" "$payload"
        fi
        __picus_running=0
    fi
    return "$status"
}

__picus_arm() { __picus_ready=1; }

if [[ $(declare -p PROMPT_COMMAND 2>/dev/null) == 'declare -a '* ]] &&
   (( BASH_VERSINFO[0] > 5 || BASH_VERSINFO[0] == 5 && BASH_VERSINFO[1] >= 1 )); then
    PROMPT_COMMAND=('__picus_prompt "$?"' "${PROMPT_COMMAND[@]}" '__picus_arm')
else
    PROMPT_COMMAND='__picus_prompt "$?"'$'\n'"${PROMPT_COMMAND[0]}"$'\n''__picus_arm'
fi
__picus_previous_debug=$(trap -p DEBUG)
if [[ -n $__picus_previous_debug ]]; then
    __picus_previous_debug=${__picus_previous_debug#trap -- }
    __picus_previous_debug=${__picus_previous_debug% DEBUG}
    eval "__picus_previous_debug=$__picus_previous_debug"
fi
trap "__picus_preexec \"\$BASH_COMMAND\"${__picus_previous_debug:+; $__picus_previous_debug}" DEBUG
unset __picus_previous_debug
