package skillclient

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

var keepalivedToken = regexp.MustCompile("\"(?:\\\\.|[^\"\\\\])*\"|'(?:\\\\.|[^'\\\\])*'|[{}]|[^\\s{}#!]+")
var keepalivedEmail = regexp.MustCompile("(?i)[a-z0-9.!#$%&'*+/=?^_{|}~-]+@[a-z0-9.-]+")

func keepalivedConfigTokens(line string) []string {
	indices := keepalivedToken.FindAllStringIndex(line, -1)
	tokens := make([]string, 0, len(indices))
	end := 0
	for _, index := range indices {
		if strings.ContainsAny(line[end:index[0]], "#!") {
			break
		}
		tokens = append(tokens, line[index[0]:index[1]])
		end = index[1]
	}
	return tokens
}

func readKeepalivedConfig(ctx context.Context, processes []keepalivedProcess) ([]string, error) {
	root := keepalivedConfig
	for _, p := range processes {
		if path := keepalivedArg(p.cmdline, "-f", "--use-file"); path != "" {
			root = keepalivedProcessPath(p, path)
			break
		}
	}

	seen := make(map[string]bool)
	remaining := keepalivedMaxBytes
	var result []string
	var read func(string) error
	read = func(path string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if seen[path] {
			return nil
		}
		if len(seen) == keepalivedMaxFiles {
			return Errorf(KindProtocol, "Keepalived configuration exceeds 20 files")
		}
		seen[path] = true
		f, err := openKeepalivedRegular(path)
		if err != nil {
			return Errorf(KindConfig, "cannot open a Keepalived configuration file")
		}
		defer f.Close()
		var stat unix.Stat_t
		if err := unix.Fstat(int(f.Fd()), &stat); err != nil || stat.Uid != 0 || stat.Mode&0o022 != 0 {
			return Errorf(KindConfig, "Keepalived configuration must be root-owned and protected")
		}
		data, err := io.ReadAll(io.LimitReader(f, int64(remaining)+1))
		if err != nil {
			return Errorf(KindProtocol, "cannot read a Keepalived configuration file")
		}
		if len(data) > remaining {
			return Errorf(KindProtocol, "Keepalived configuration exceeds 256 KiB")
		}
		remaining -= len(data)
		text := strings.ReplaceAll(string(data), "\\\r\n", " ")
		text = strings.ReplaceAll(text, "\\\n", " ")
		for line := range strings.SplitSeq(text, "\n") {
			tokens := keepalivedConfigTokens(line)
			if len(tokens) != 2 || tokens[0] != "include" {
				result = append(result, line)
				continue
			}
			include := strings.Trim(tokens[1], "\"'")
			if !filepath.IsAbs(include) {
				include = filepath.Join(filepath.Dir(path), include)
			} else if strings.HasPrefix(root, "/proc/") {
				// Resolve absolute keepalived includes in the daemon's mount namespace.
				prefix, _, found := strings.Cut(root, "/root/")
				if !found {
					prefix, _, found = strings.Cut(root, "/cwd/")
				}
				if found {
					include = prefix + "/root" + include
				}
			}
			matches, err := filepath.Glob(include)
			if err != nil {
				return Errorf(KindConfig, "invalid Keepalived include pattern")
			}
			if len(matches) == 0 {
				return Errorf(KindConfig, "a Keepalived include matched no configuration file")
			}
			for _, name := range matches {
				if err := read(name); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := read(root); err != nil {
		return nil, err
	}
	return result, nil
}

func maskKeepalivedConfig(config []string) []string {
	result := make([]string, 0, len(config))
	for _, line := range config {
		tokens := keepalivedConfigTokens(line)
		for i := 0; i < len(tokens); i++ {
			key := strings.ToLower(tokens[i])
			command := key == "script" || strings.HasPrefix(key, "notify")
			if !command && !strings.HasPrefix(key, "smtp_") && !sensitiveObservabilityKey(key) {
				continue
			}
			end := i + 1
			for end < len(tokens) && tokens[end] != "}" && tokens[end] != "{" {
				end++
			}
			if end == i+1 {
				continue
			}
			display := "***"
			if command {
				args := keepalivedConfigTokens(strings.Trim(tokens[i+1], "\"'"))
				if len(args) > 0 {
					display = filepath.Base(strings.Trim(args[0], "\"'"))
				}
			}
			tokens = append(tokens[:i+2], tokens[end:]...)
			tokens[i+1] = display
			i++
		}
		indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
		if len(tokens) != 0 {
			result = append(result, indent+keepalivedEmail.ReplaceAllString(maskDiagnosticText(strings.Join(tokens, " ")), "***"))
		}
	}
	return result
}

func writeKeepalivedVIPs(out io.Writer, lines []string, limit int) error {
	interfaces, err := net.Interfaces()
	if err != nil {
		return Errorf(KindProtocol, "cannot list local network interfaces")
	}
	local := make(map[netip.Addr][]string)
	for _, iface := range interfaces {
		addrs, err := iface.Addrs()
		if err != nil {
			return Errorf(KindProtocol, "cannot read local interface addresses")
		}
		for _, addr := range addrs {
			host, _, _ := strings.Cut(addr.String(), "/")
			if ip, err := netip.ParseAddr(host); err == nil {
				ip = ip.WithZone("").Unmap()
				local[ip] = append(local[ip], iface.Name)
			}
		}
	}
	instances, vips := parseKeepalivedVIPs(lines, local)
	if len(vips) > limit || len(instances) > limit {
		markTruncated(out)
		vips = vips[:min(len(vips), limit)]
		instances = instances[:min(len(instances), limit)]
	}
	return writeHTTPBodyValue(out, map[string]any{"instances": instances, "vips": vips})
}

func parseKeepalivedVIPs(lines []string, local map[netip.Addr][]string) ([]map[string]string, []map[string]any) {
	instances := make([]map[string]string, 0)
	vips := make([]map[string]any, 0)
	type block struct {
		kind     string
		instance map[string]string
	}
	stack := []block{{}}
	var pending block
	for _, line := range lines {
		tokens := keepalivedConfigTokens(line)
		for len(tokens) != 0 {
			switch tokens[0] {
			case "{":
				stack = append(stack, pending)
				pending = block{}
				tokens = tokens[1:]
				continue
			case "}":
				if len(stack) > 1 {
					stack = stack[:len(stack)-1]
				}
				pending = block{}
				tokens = tokens[1:]
				continue
			}

			n := 0
			for n < len(tokens) && tokens[n] != "{" && tokens[n] != "}" {
				n++
			}
			fields := tokens[:n]
			tokens = tokens[n:]
			current := stack[len(stack)-1]
			pending = block{kind: fields[0], instance: current.instance}
			switch {
			case fields[0] == "vrrp_instance" && len(fields) >= 2:
				pending.instance = map[string]string{"name": maskDiagnosticText(fields[1])}
				instances = append(instances, pending.instance)
			case current.kind == "vrrp_instance" && current.instance != nil && len(fields) >= 2:
				switch fields[0] {
				case "state", "interface", "priority", "virtual_router_id":
					current.instance[fields[0]] = maskDiagnosticText(fields[1])
				}
			case current.kind == "virtual_ipaddress":
				address := strings.Trim(fields[0], "\"'")
				host, _, _ := strings.Cut(address, "/")
				ip, err := netip.ParseAddr(host)
				if err != nil {
					continue
				}
				found := local[ip.WithZone("").Unmap()]
				if found == nil {
					found = []string{}
				}
				record := map[string]any{"address": address, "present": len(found) != 0, "interfaces": found}
				if current.instance != nil {
					record["instance"] = current.instance["name"]
				}
				for i := 1; i+1 < len(fields); i++ {
					switch fields[i] {
					case "dev", "label", "scope":
						record[fields[i]] = maskDiagnosticText(fields[i+1])
						i++
					}
				}
				vips = append(vips, record)
			}
		}
	}
	return instances, vips
}

func keepalivedLogs(ctx context.Context, processes []keepalivedProcess, limit int, filter string) ([]string, bool, error) {
	var candidates []string
	for _, p := range processes {
		if !p.trusted {
			continue
		}
		for _, fd := range []string{"1", "2"} {
			candidates = append(candidates, filepath.Join(p.proc, "fd", fd))
		}
	}
	for _, p := range processes {
		if path := keepalivedArg(p.cmdline, "-g", "--log-file"); path != "" {
			candidates = append(candidates, keepalivedProcessPath(p, path))
		}
	}
	candidates = append(candidates, "/var/log/keepalived.log")
	matches, _ := filepath.Glob("/var/log/keepalived/*.log")
	candidates = append(candidates, matches...)
	candidates = append(candidates, "/var/log/messages", "/var/log/syslog")
	available := false
	var instanceMarkers []string
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		f, err := openKeepalivedRegular(candidate)
		if err != nil {
			continue
		}
		info, err := f.Stat()
		if err != nil {
			f.Close()
			continue
		}
		backing, _ := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", f.Fd()))
		shared := keepalivedSharedLog(candidate) || keepalivedSharedLog(backing)
		start := max(0, info.Size()-keepalivedMaxBytes)
		data, err := io.ReadAll(io.NewSectionReader(f, start, info.Size()-start))
		f.Close()
		if err != nil {
			continue
		}
		available = true
		text := string(data)
		if start != 0 {
			_, text, _ = strings.Cut(text, "\n")
		}
		if shared && instanceMarkers == nil {
			instanceMarkers = []string{}
			if config, err := readKeepalivedConfig(ctx, processes); err == nil {
				instances, _ := parseKeepalivedVIPs(config, nil)
				for _, instance := range instances {
					if name := strings.Trim(instance["name"], "\"'"); name != "" {
						instanceMarkers = append(instanceMarkers, "("+name+")")
					}
				}
			}
		}
		var rows []string
		for _, row := range strings.Split(text, "\n") {
			if keepalivedLogMatch(row, filter, shared, instanceMarkers) {
				rows = append(rows, maskDiagnosticText(strings.TrimRight(row, "\r")))
			}
		}
		if len(rows) != 0 {
			return rows[max(0, len(rows)-limit):], start != 0 || len(rows) > limit, nil
		}
	}
	if available {
		return nil, false, nil
	}
	return nil, false, Errorf(KindConfig, "no readable regular file for Keepalived logs")
}

func keepalivedSharedLog(path string) bool {
	path = filepath.Clean(strings.TrimSuffix(path, " (deleted)"))
	name, _, _ := strings.Cut(filepath.Base(path), ".")
	return (name == "messages" || name == "syslog") && strings.HasSuffix(filepath.Dir(path), "/var/log")
}

var (
	keepalivedLogState = regexp.MustCompile(
		`(?i)\b(?:(?:enter(?:ing|ed)|transition(?:ing|ed)?|switch(?:ing|ed)?|chang(?:ing|ed))\b.*\b(?:master|backup|fault|init)|` +
			`entering\b.*\bstate|transition\s+to|(?:higher|lower)\s+prio(?:rity)?|received|removing\s+vips|sending\s+gratuitous|fault|advert(?:isement)?s?)\b`)
	keepalivedLogError = regexp.MustCompile("(?i)\\b(?:error|warn|fault|fail|bogus|invalid|denied|unable)\\w*\\b")
)

func keepalivedLogMatch(line, filter string, shared bool, instanceMarkers []string) bool {
	if strings.TrimSpace(line) == "" {
		return false
	}
	if shared {
		text := strings.ToLower(line)
		if !strings.Contains(text, "keepalived") && !strings.Contains(text, "vrrp") &&
			!slices.ContainsFunc(instanceMarkers, func(marker string) bool { return strings.Contains(line, marker) }) {
			return false
		}
	}
	switch filter {
	case "state":
		return keepalivedLogState.MatchString(line)
	case "errors":
		return keepalivedLogError.MatchString(line)
	default:
		return true
	}
}
