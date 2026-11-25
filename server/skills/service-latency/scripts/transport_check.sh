#!/bin/sh
# Read only the current network namespace. No traffic is generated.
export LC_ALL=C
port=$1
direction=$2
shift 2
remote=
threshold=20
while [ "$#" -gt 0 ]; do
    case "$1" in
        --remote-ip) remote=$2 ;;
        --threshold-ms) threshold=$2 ;;
        *) exit 2 ;;
    esac
    shift 2
done
case "$port" in ''|*[!0-9]*) exit 2 ;; esac
case "$threshold" in ''|*[!0-9]*) exit 2 ;; esac
case "$remote" in *[!0-9A-Fa-f:.]*) exit 2 ;; esac
[ "$port" -ge 1 ] && [ "$port" -le 65535 ] && [ "$threshold" -ge 1 ] || exit 2
case "$direction" in
    client|server) ;;
    *) exit 2 ;;
esac

source=proc
byte_order=1
if command -v ss > /dev/null 2>&1; then
    source=ss
else
    byte_order=$(printf '\001\000' | od -An -tu2)
fi
awk_program=$(cat <<'AWK'
# Convert an IP to the representation used by /proc/net/tcp{,6}.
function words(s, out,    fields,n,i) {
    if (s == "") return ""
    n = split(s, fields, ":")
    for (i = 1; i <= n; i++) {
        if (fields[i] !~ /^[0-9a-f]+$/ || length(fields[i]) > 4) return "!"
        out = out substr("0000", 1, 4-length(fields[i])) fields[i]
    }
    return out
}
function ipv4(s,    f,i,out) {
    if (split(s, f, /\./) != 4) return "!"
    for (i = 1; i <= 4; i++) {
        if (f[i] !~ /^[0-9]+$/ || f[i] > 255) return "!"
        out = out sprintf("%02x", f[i])
    }
    return out
}
function reverse_word(s) {
    if (byte_order != 1) return s
    return substr(s,7,2) substr(s,5,2) substr(s,3,2) substr(s,1,2)
}
function proc_ip(s,    v4,sep,left,right,i,out) {
    s = tolower(s)
    if (s ~ /\./) {
        sep = match(s, /[^:]*$/)
        v4 = ipv4(substr(s, sep))
        if (v4 == "!") return "!"
        if (sep == 1) return reverse_word(v4)
        s = substr(s, 1, sep-1) substr(v4, 1, 4) ":" substr(v4, 5)
    }
    sep = index(s, "::")
    left = words(sep ? substr(s, 1, sep-1) : s)
    right = sep ? words(substr(s, sep+2)) : ""
    if (left == "!" || right == "!" || (sep && length(left right) >= 32)) return "!"
    if (sep) left = left substr("00000000000000000000000000000000", 1, 32-length(left right)) right
    if (length(left) != 32) return "!"
    for (i = 1; i <= 32; i += 8) out = out reverse_word(substr(left, i, 8))
    return out
}
function matches_peer(ip) {
    return remote == "" || "x" ip == "x" peer_hex || (mapped != "" && "x" ip == "x" mapped)
}
function on_target_port(endpoint) {
    sub(/^.*:/, "", endpoint)
    return endpoint+0 == port
}
function median(key, n,    low,high,k,i,j,pivot,temp) {
    low = 1; high = n; k = int((n+1)/2)
    while (low < high) {
        pivot = values[key,int((low+high)/2)]
        i = low; j = high
        while (i <= j) {
            while (values[key,i] < pivot) i++
            while (values[key,j] > pivot) j--
            if (i <= j) {
                temp = values[key,i]; values[key,i++] = values[key,j]; values[key,j--] = temp
            }
        }
        if (k <= j) high = j
        else if (k >= i) low = i
        else break
    }
    return values[key,k]
}
function observe(metric, value,    key) {
    key = sample ":" metric
    values[key,++count[key]] = value
    sum[key] += value
    if (value > max_value[key]) max_value[key] = value
}
function stats(metric,    key,n) {
    key = sample ":" metric
    n = count[key]
    if (!n) return "null"
    return sprintf("{\"count\":%d,\"avg\":%.3f,\"p50\":%.3f,\"max\":%.3f}", n, sum[key]/n, median(key,n), max_value[key]+0)
}
BEGIN {
    hex_port = sprintf("%04X", port)
    if (remote != "") {
        peer_hex = toupper(proc_ip(remote))
        if (length(peer_hex) == 8)
            mapped = toupper(proc_ip("::ffff:" remote))
    }
}
$1 == "SAMPLE" { sample = $2; socket = ""; next }
$1 == "READ_FAILED" { failed = 1; next }
source == "proc" && $1 ~ /^[0-9]+:$/ && $4 == "01" {
    endpoint = direction == "client" ? $3 : $2
    split($3, peer, ":")
    if (substr(endpoint, length(endpoint)-3) == hex_port && matches_peer(peer[1])) matched[sample]++
    next
}
source == "ss" && NF >= 2 && $(NF-1) ~ /:[0-9]+$/ && $NF ~ /:[0-9]+$/ {
    socket = ""
    local_port = on_target_port($(NF-1))
    peer_port = on_target_port($NF)
    target = direction == "client" ? peer_port : local_port
    if (!target && (local_port || peer_port)) next
    if (target && remote != "") {
        peer_ip = $NF
        sub(/:[0-9]+$/, "", peer_ip)
        sub(/^\[/, "", peer_ip); sub(/\]$/, "", peer_ip)
        sub(/%.+$/, "", peer_ip)
        if (!matches_peer(toupper(proc_ip(peer_ip)))) next
    }
    socket = $(NF-1) SUBSEP $NF
    if (target) matched[sample]++
    next
}
source == "ss" && socket != "" && NF {
    rtt = min_rtt = -1; total = 0
    for (i = 1; i <= NF; i++) {
        if ($i ~ /^rtt:[0-9.]+\/[0-9.]+$/) {
            split(substr($i,5), pair, "/")
            rtt = pair[1]+0
            if (rtt <= 0) continue
            if (target) {
                observe("rtt", rtt); observe("rttvar", pair[2]+0)
            } else observe("host_rtt", rtt)
        } else if (target && $i ~ /^(minrtt|min_rtt):[0-9.]+$/) {
            split($i, pair, ":"); min_rtt = pair[2]+0
            observe("min_rtt", min_rtt)
        } else if (target && $i ~ /^retrans:[0-9]+\/[0-9]+$/) {
            split($i, pair, "/"); total = pair[2]+0
        }
    }
    if (target && rtt >= 0) {
        if (rtt > 0 && min_rtt > 0) observe("delta", rtt > min_rtt ? rtt-min_rtt : 0)
        if (last_sample[socket] == sample-1 && sample > 1 && total >= last_total[socket]) {
            retrans[sample] += total-last_total[socket]
            pairs[sample]++
        }
        last_sample[socket] = sample; last_total[socket] = total
    }
    socket = ""
}
END {
    printf "{\"source\":\"%s\",\"samples\":[", source
    for (sample = 1; sample <= 3; sample++) {
        if (matched[sample] > peak) peak = matched[sample]
        rtts += count[sample ":rtt"]
        key = sample ":delta"
        if (count[key]) values["sample_deltas",++deltas] = median(key,count[key])
        host_key = sample ":host_rtt"
        rtt_key = sample ":rtt"
        if (count[rtt_key]) values["sample_rtts",++rtt_samples] = median(rtt_key,count[rtt_key])
        host_count = count[host_key]+0
        baseline = host_diff = "null"
        if (host_count >= 3) {
            baseline = sprintf("%.3f", median(host_key,host_count))
            if (count[rtt_key]) {
                host_diff = sprintf("%.3f", median(rtt_key,count[rtt_key])-baseline)
                host_baselines[sample] = baseline
                host_deltas[sample] = host_diff+0
                values["host_deltas",++host_samples] = host_deltas[sample]
            }
        }
        printf "%s{\"matched\":%d,\"rtt\":%s,\"rttvar\":%s,\"min_rtt\":%s,\"retrans_delta\":%s,\"retrans_pairs\":%d,\"host_rtt_count\":%d,\"host_baseline_rtt_ms\":%s,\"rtt_minus_host_ms\":%s}", \
            sample == 1 ? "" : ",", matched[sample]+0, stats("rtt"), stats("rttvar"), stats("min_rtt"), \
            pairs[sample] ? sprintf("%d", retrans[sample]) : "null", pairs[sample]+0, host_count, baseline, host_diff
    }
    status = "ok"
    if (failed) status = "socket_read_failed"
    else if (peer_hex == "!") status = "invalid_remote_ip"
    else if (!peak) status = "no_connections"
    else if (source == "proc" || !rtts) status = "rtt_unavailable"
    rtt_ms = min_diff = baseline = host_diff = elevated = basis = "null"
    if (status == "ok") {
        rtt_ms = sprintf("%.3f", median("sample_rtts",rtt_samples))
        min_diff = deltas ? sprintf("%.3f", median("sample_deltas",deltas)) : "null"
        if (host_samples) {
            # Keep the baseline from the snapshot that supplied the median paired difference.
            host_diff = sprintf("%.3f", median("host_deltas",host_samples))
            for (sample = 1; sample <= 3; sample++)
                if (sample in host_deltas && host_deltas[sample] == host_diff+0) {
                    baseline = host_baselines[sample]
                    break
                }
        }
        # A nearly equal minimum may already include the fault on a new socket.
        if (!deltas || min_diff+0 < 1) status = "no_link_baseline"
        else {
            elevated = min_diff+0 >= threshold ? "true" : "false"
            basis = "\"min_rtt\""
        }
    }
    printf "],\"status\":\"%s\",\"matched\":%d,\"threshold_ms\":%d,\"rtt_ms\":%s,\"rtt_minus_min_ms\":%s,", \
        status, peak, threshold, rtt_ms, min_diff
    printf "\"host_baseline_rtt_ms\":%s,\"rtt_minus_host_ms\":%s,\"elevated\":%s,\"basis\":%s}\n", \
        baseline, host_diff, elevated, basis
}
AWK
)
for i in 1 2 3; do
    printf 'SAMPLE %s\n' "$i"
    if [ "$source" = ss ]; then
        ss -tin state established 2>/dev/null || printf 'READ_FAILED\n'
    else
        cat /proc/net/tcp 2>/dev/null || printf 'READ_FAILED\n'
        if [ -e /proc/net/tcp6 ]; then
            cat /proc/net/tcp6 2>/dev/null || printf 'READ_FAILED\n'
        fi
    fi
    if [ "$i" -lt 3 ]; then sleep 1; fi
done | awk -v source="$source" -v direction="$direction" -v port="$port" \
    -v remote="$remote" -v threshold="$threshold" -v byte_order="$byte_order" "$awk_program"
