package skilltool

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// The lint of script tools. A sandbox on the host cannot stop a script from changing a component
// over the network (a client run with a deleting option), so a script is read before it may be
// enabled: by a person, and by this list of things a read-only script has no reason to hold.
// A hit keeps the tool from being enabled. It is a net for mistakes and plain abuse, not a proof:
// a script written to hide what it does is the reviewer's to catch, and the read-only account the
// component is reached with is the last line.

// LintFinding is one line of a script that holds something a read-only tool must not.
type LintFinding struct {
	Line int    `json:"line"` // 1-based
	Rule string `json:"rule"` // stable id, e.g. "file-remove", "kafka-write", "sql-write"
	Text string `json:"text"` // the line, trimmed, at most 200 characters
}

// LintScript reads a POSIX sh script and returns what it found, in line order, at most 50.
// Comments are ignored; a here-document and the lines continued with a backslash are read as
// what they are part of.
func LintScript(script []byte) []LintFinding {
	lines := strings.Split(string(script), "\n")
	programs := make(map[string][]string)
	lintScript(lines, programs, true)
	return lintScript(lines, programs, false)
}

func lintScript(lines []string, programs map[string][]string, collect bool) []LintFinding {
	var findings []LintFinding
	var pending []lintHereDoc
	var logical strings.Builder
	var quote byte
	var word bool
	var sqlTail string
	first := 1
	var firstText string
	for i, physical := range lines {
		line := i + 1
		physical = strings.TrimSuffix(physical, "\r")
		if first == line {
			firstText = physical
		}
		findingLine, text := line, physical
		add := func(rule string) {
			if collect {
				return
			}
			for j := len(findings) - 1; j >= 0 && findings[j].Line == findingLine; j-- {
				if findings[j].Rule == rule {
					return
				}
			}
			if len(findings) < 50 {
				findings = append(findings, LintFinding{Line: findingLine, Rule: rule, Text: lintFindingText(text)})
			}
		}
		if len(pending) != 0 {
			doc := pending[0]
			if doc.trimTabs {
				physical = strings.TrimLeft(physical, "\t")
			}
			if physical == doc.delimiter {
				pending = pending[1:]
				sqlTail = ""
			} else if !collect {
				if doc.expand && (strings.Contains(physical, "$(") || strings.ContainsRune(physical, '`')) {
					add("remote-code")
				}
				lintClientInput(physical, doc.sql, doc.redis, add)
				if doc.sql && strings.TrimSpace(physical) != "" {
					if sqlTail != "" && lintSQLWrite.MatchString(sqlTail+" "+physical) {
						add("sql-write")
					}
					sqlTail = lintSQLTail.FindString(physical)
				}
			}
		} else {
			part, nextQuote, nextWord, continued := lintLinePart(physical, quote, word)
			logical.WriteString(part)
			if continued && i+1 < len(lines) {
				quote, word = nextQuote, nextWord
				continue
			}
			findingLine, text = first, firstText
			pending = lintShellLine(logical.String(), programs, collect, add)
			logical.Reset()
			quote, word = 0, false
		}
		if len(findings) == 50 {
			break
		}
		first = i + 2
	}
	return findings
}

func lintFindingText(line string) string {
	line = strings.TrimSpace(line)
	count := 0
	for i := range line {
		if count == 200 {
			return line[:i]
		}
		count++
	}
	return line
}

// lintLinePart strips shell comments before deciding whether a newline is escaped.
func lintLinePart(line string, quote byte, word bool) (string, byte, bool, bool) {
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == quote && quote != 0:
			quote = 0
		case quote == '\'':
			continue
		case c == '\\':
			if i+1 == len(line) {
				return line[:i], quote, word, true
			}
			word = true
			i++
		case quote == '"':
			continue
		case c == '#' && !word:
			return line[:i], 0, false, false
		case c == '\'' || c == '"':
			quote, word = c, true
		default:
			word = !strings.ContainsRune(" \t;|&()<>{}", rune(c))
		}
	}
	return line, 0, false, false
}

type lintToken struct {
	text       string
	raw        string
	op         bool
	quoted     bool
	assignment bool
	at         int
}

// lintShellTokens unquotes words and records literal command substitutions separately.
func lintShellTokens(line string) [][]lintToken {
	var groups [][]lintToken
	i := 0
	var scan func(byte) []lintToken
	scan = func(end byte) []lintToken {
		var tokens []lintToken
		var word strings.Builder
		var inWord, quoted, assignment bool
		var quote byte
		var parens, wordStart int
		flush := func() {
			if inWord {
				tokens = append(tokens, lintToken{
					text: word.String(), raw: line[wordStart:i], quoted: quoted, assignment: assignment,
				})
				word.Reset()
				inWord, quoted, assignment = false, false, false
			}
		}
		for i < len(line) {
			c := line[i]
			if end != 0 && quote == 0 && c == end && parens == 0 {
				flush()
				i++
				break
			}
			if !inWord {
				wordStart = i
			}
			switch {
			case c == quote && quote != 0:
				quote = 0
			case quote == '\'':
				word.WriteByte(c)
			case c == '\\' && i+1 < len(line) &&
				(quote == 0 || strings.ContainsRune("$`\"\\", rune(line[i+1]))):
				i++
				word.WriteByte(line[i])
				inWord, quoted = true, true
			case c == '"' || c == '\'' && quote == 0:
				quote, inWord, quoted = c, true, true
			case c == '`' || c == '$' && strings.HasPrefix(line[i:], "$("):
				stop := byte('`')
				if c == '$' {
					i++
					stop = ')'
				}
				i++
				substitution := scan(stop)
				groups = append(groups, substitution)
				word.WriteByte('$')
				inWord = true
				continue
			case quote != 0:
				word.WriteByte(c)
			case c == '#' && !inWord:
				i = len(line)
				continue
			case c == ' ' || c == '\t':
				flush()
			case c == '=':
				if !quoted && !assignment {
					assignment = lintAssignmentName.MatchString(word.String())
				}
				word.WriteByte(c)
				inWord = true
			case strings.ContainsRune(";|&()<>", rune(c)) ||
				!inWord && strings.ContainsRune("{}", rune(c)) &&
					(i+1 == len(line) || strings.ContainsRune(" \t;|&()<>{}", rune(line[i+1]))):
				start := i
				if (c == '>' || c == '<') && inWord && !quoted &&
					strings.Trim(word.String(), "0123456789") == "" {
					word.Reset()
					inWord = false
				}
				flush()
				switch c {
				case '(':
					parens++
				case ')':
					if parens > 0 {
						parens--
					}
				default:
					if i+1 < len(line) {
						next := line[i+1]
						if c == next || c == '<' && (next == '&' || next == '>') ||
							c == '>' && (next == '&' || next == '|') {
							i++
							if c == '<' && next == '<' && i+1 < len(line) && line[i+1] == '-' {
								i++
							}
						}
					}
				}
				tokens = append(tokens, lintToken{text: line[start : i+1], op: true, at: start})
			default:
				word.WriteByte(c)
				inWord = true
			}
			i++
		}
		flush()
		return tokens
	}
	top := scan(0)
	return append(groups, top)
}

type lintHereDoc struct {
	delimiter string
	at        int
	trimTabs  bool
	expand    bool
	sql       bool
	redis     bool
}

func lintShellLine(line string, programs map[string][]string, collect bool, add func(string)) []lintHereDoc {
	var docs []lintHereDoc
	for _, tokens := range lintShellTokens(line) {
		var words []lintToken
		from := len(docs)
		var pipeDownload, pipeZooKeeper bool
		var pipelineSQL, pipelineRedis bool
		finish := func(pipe bool) {
			if collect {
				lintAssignments(words, programs)
				words = words[:0]
				return
			}
			var download, zkWord bool
			argv := make([]string, len(words))
			for i, token := range words {
				argv[i] = token.text
			}
			checked := make([]bool, len(words))
			var checkCommand func(int)
			checkCommand = func(i int) {
				for ; i < len(words); i++ {
					if checked[i] {
						return
					}
					checked[i] = true
					token := words[i]
					if token.assignment || !token.quoted &&
						lintWord("if elif then else while until do !", token.text) {
						continue
					}
					if token.text == "" {
						return
					}
					names := []string{token.text}
					if strings.HasPrefix(token.text, "$") || strings.HasPrefix(token.text, "`") {
						names = nil
						word, quote := lintUnquote(token.raw)
						if quote != '\'' && strings.HasPrefix(word, "$") {
							variable := word[1:]
							if strings.HasPrefix(word, "${") && strings.HasSuffix(word, "}") {
								variable = word[2 : len(word)-1]
							}
							names = programs[variable]
						}
						if len(names) == 0 {
							add("remote-code")
							return
						}
					}
					args := argv[i+1:]
					for _, program := range names {
						name := path.Base(program)
						lintCommand(name, args, line, add)
						pipelineSQL = pipelineSQL || lintWord(lintSQLClients, name)
						pipelineRedis = pipelineRedis || name == "redis-cli"
						download = download || name == "curl" || name == "wget"
						zkWord = zkWord || lintWord("echo printf", name) && lintZooKeeperWord.MatchString(strings.Join(args, " "))
						if pipeDownload && lintWord("sh bash", name) {
							add("remote-code")
						}
						if pipeZooKeeper && name == "nc" {
							add("zookeeper-write")
						}
						if lintWord("sudo env nohup timeout exec command xargs", name) {
							checkCommand(i + 1 + lintWrapperArgs(name, args))
						}
					}
					return
				}
			}
			checkCommand(0)
			if !pipe {
				for i := from; i < len(docs); i++ {
					docs[i].sql, docs[i].redis = pipelineSQL, pipelineRedis
				}
				from = len(docs)
				pipelineSQL, pipelineRedis = false, false
			}
			words = words[:0]
			pipeDownload, pipeZooKeeper = pipe && download, pipe && zkWord
		}
		for i := 0; i < len(tokens); i++ {
			token := tokens[i]
			if !token.op {
				words = append(words, token)
				continue
			}
			if token.text[0] != '<' && token.text[0] != '>' {
				finish(token.text == "|")
				continue
			}
			target := ""
			present := i+1 < len(tokens) && !tokens[i+1].op
			if present {
				i++
				target = tokens[i].text
			}
			switch token.text {
			case ">", ">>", ">|", "<>":
				if !lintWord("/dev/null /dev/stderr /dev/stdout", target) {
					add("file-write")
				}
			case ">&":
				if !lintWord("1 2", target) {
					add("file-write")
				}
			case "<<", "<<-":
				if present {
					docs = append(docs, lintHereDoc{
						delimiter: target, at: token.at, trimTabs: token.text == "<<-", expand: !tokens[i].quoted,
					})
				}
			}
		}
		finish(false)
	}
	slices.SortStableFunc(docs, func(a, b lintHereDoc) int { return a.at - b.at })
	return docs
}

// lintAssignments records every literal candidate and invalidates a variable when any
// assignment can give it a value the lint cannot determine.
func lintAssignments(words []lintToken, programs map[string][]string) {
	record := func(token lintToken) {
		name, raw, _ := strings.Cut(token.raw, "=")
		if known, seen := programs[name]; seen && len(known) == 0 {
			return
		}
		names := lintAssignmentPrograms(raw)
		if len(names) == 0 {
			programs[name] = nil
			return
		}
		for _, program := range names {
			if !slices.Contains(programs[name], program) {
				programs[name] = append(programs[name], program)
			}
		}
	}
	for i, token := range words {
		switch {
		case token.assignment:
			record(token)
			continue
		case !token.quoted && lintWord("if elif then else while until do !", token.text):
			continue
		}
		args := words[i+1:]
		switch token.text {
		case "export", "readonly", "local":
			for _, arg := range args {
				if arg.assignment {
					record(arg)
				}
			}
		case "for":
			if len(args) != 0 && lintAssignmentName.MatchString(args[0].text) {
				programs[args[0].text] = nil
			}
		case "read", "unset":
			for _, arg := range args {
				if lintAssignmentName.MatchString(arg.text) {
					programs[arg.text] = nil
				}
			}
		}
		break
	}
}

func lintUnquote(word string) (string, byte) {
	if len(word) >= 2 && (word[0] == '"' || word[0] == '\'') && word[0] == word[len(word)-1] {
		return word[1 : len(word)-1], word[0]
	}
	return word, 0
}

func lintAssignmentPrograms(raw string) []string {
	value, quote := lintUnquote(raw)
	if lintProgramName.MatchString(value) {
		return []string{value}
	}
	if quote == '\'' || !strings.HasPrefix(value, "$(") || !strings.HasSuffix(value, ")") {
		return nil
	}
	var names []string
	for probe := range strings.SplitSeq(value[2:len(value)-1], "||") {
		fields := strings.FieldsFunc(probe, func(r rune) bool { return r == ' ' || r == '\t' })
		if len(fields) != 3 || fields[0] != "command" || fields[1] != "-v" {
			return nil
		}
		name, _ := lintUnquote(fields[2])
		if !lintProgramName.MatchString(name) {
			return nil
		}
		names = append(names, name)
	}
	return names
}

const lintSQLClients = "mysql mariadb psql mysqladmin clickhouse-client sqlplus mongosh mongo"

var (
	lintAssignmentName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	lintProgramName    = regexp.MustCompile(`^[A-Za-z0-9_./][A-Za-z0-9_./+-]*$`)
	lintZooKeeperWord  = regexp.MustCompile(`\b(?:kill|srst|crst|stmk)\b`)
	lintZooKeeperWrite = regexp.MustCompile(`\b(?:create|delete|deleteall|rmr|set|setAcl|setquota|delquota|reconfig|addauth)\b`)
	lintRedisWrite     = regexp.MustCompile(`(?i)\b(?:FLUSHALL|FLUSHDB|DEL|UNLINK|SET|SETEX|SETNX|MSET|APPEND|INCR|DECR|EXPIRE|PERSIST|RENAME|HSET|HDEL|LPUSH|RPUSH|LPOP|RPOP|SADD|SREM|ZADD|ZREM|XADD|XDEL|EVAL|EVALSHA|SCRIPT|SHUTDOWN|SAVE|BGSAVE|BGREWRITEAOF|REPLICAOF|SLAVEOF|FAILOVER|MIGRATE|RESTORE|DEBUG|MONITOR|KEYS|SWAPDB|ACL|MODULE|CONFIG\s+(?:SET|REWRITE|RESETSTAT)|CLIENT\s+(?:KILL|PAUSE)|SLOWLOG\s+RESET|LATENCY\s+RESET|MEMORY\s+PURGE)\b`)
	lintRedisCluster   = regexp.MustCompile(`(?i)\bCLUSTER\s+([a-z0-9_-]+)\b`)
	lintSQLWrite       = regexp.MustCompile(`(?i)\b(?:INSERT|UPDATE|DELETE|REPLACE|DROP|ALTER|CREATE|TRUNCATE|GRANT|REVOKE|KILL|CALL|LOAD|COPY|VACUUM|REINDEX|SET\s+(?:GLOBAL|PERSIST)|pg_terminate_backend|pg_cancel_backend|pg_reload_conf|INTO\s+OUTFILE)\b`)
	lintSQLTail        = regexp.MustCompile(`(?i)\b(?:SET|INTO)\s*$`)
)

func lintClientInput(text string, sql, redis bool, add func(string)) {
	if sql && lintSQLWrite.MatchString(text) {
		add("sql-write")
	}
	if redis {
		if lintRedisWrite.MatchString(text) {
			add("redis-write")
		}
		for _, match := range lintRedisCluster.FindAllStringSubmatch(text, -1) {
			if !lintWord("INFO NODES SLOTS SHARDS MYID", strings.ToUpper(match[1])) {
				add("redis-write")
				break
			}
		}
	}
}

func lintCommand(name string, args []string, line string, add func(string)) {
	last := ""
	if len(args) != 0 {
		last = args[len(args)-1]
	}
	switch name {
	case "sudo", "su", "doas", "chroot", "nsenter", "setcap":
		add("privilege")
	case "rm", "rmdir", "unlink", "shred", "truncate":
		add("file-remove")
	case "find":
		if lintOption(args, "-delete -exec -execdir -ok -okdir -fprint -fprintf -fls") {
			add("file-remove")
		}
	case "mv", "cp", "dd", "tee", "install", "ln", "touch", "mkdir", "chmod", "chown", "chgrp",
		"mkfs", "mount", "umount", "unzip", "rsync", "scp":
		add("file-write")
	case "sed", "perl":
		if lintShortOption(args, "i", "eEf") || lintOption(args, "--in-place") {
			add("file-write")
		}
	case "tar":
		oldStyleWrite := len(args) != 0 && !strings.HasPrefix(args[0], "-") && strings.ContainsAny(args[0], "xc")
		if oldStyleWrite || lintShortOption(args, "xc", "fCTbgX") || lintOption(args, "--extract --get --create") {
			add("file-write")
		}
	case "kill", "pkill", "killall", "reboot", "shutdown", "halt", "poweroff", "init", "crontab", "at":
		add("process")
	case "systemctl":
		sub := lintSubcommand(args, "-H --host -M --machine -t --type --state -p --property --job-mode --root --signal")
		if !lintWord("status show is-active is-enabled is-failed list-units list-unit-files cat", sub) {
			add("process")
		}
	case "service":
		if last != "status" {
			add("process")
		}
	case "apt", "apt-get", "dpkg", "yum", "dnf", "pip", "pip3", "npm", "gem":
		add("package")
	case "rpm":
		if end := slices.Index(args, "--"); end >= 0 {
			args = args[:end]
		}
		if (lintShortOption(args, "iUeF", "") || lintOption(args, "--install --upgrade --erase --freshen")) &&
			!lintShortOption(args, "q", "") && !lintOption(args, "--query") {
			add("package")
		}
	case "curl":
		lintCurl(args, add)
	case "wget":
		if lintShortOption(args, "oO", "ePhUt") || lintOption(args, "--output") {
			add("remote-code")
		}
		if lintOption(args, "--post-data --post-file --method") {
			add("network-write")
		}
	case "eval", "source", ".", "ssh":
		add("remote-code")
	case "base64":
		if lintShortOption(args, "d", "w") || lintOption(args, "--decode") {
			add("remote-code")
		}
	case "nc", "ncat", "socat":
		if lintShortOption(args, "el", "wpiqs") {
			add("remote-code")
		}
	case "zkCli.sh", "zkCli", "zookeeper-shell":
		if lintZooKeeperWrite.MatchString(line) || lintZooKeeperWrite.MatchString(strings.Join(args, " ")) {
			add("zookeeper-write")
		}
	case "mysqldump", "pg_dump", "pg_restore", "mysqlimport":
		add("sql-write")
	case "mysqladmin":
		i := lintLeadingOptions(args, "-h --host -P --port -u --user -S --socket --protocol --connect-timeout --defaults-file --defaults-extra-file")
		if i == len(args) || slices.ContainsFunc(args[i:], func(sub string) bool {
			return !lintWord("status extended-status processlist variables ping version", sub)
		}) {
			add("sql-write")
		}
	case "redis-cli":
		if lintOption(args, "--pipe --eval --rdb -x") {
			add("redis-write")
		}
	case "docker", "podman", "nerdctl", "crictl":
		sub := lintSubcommand(args, "-H --host -c --context -l --log-level --config --namespace -n --address -a --containerd --root --runtime-endpoint --image-endpoint")
		if !lintWord("ps inspect logs stats top images version info port events pods inspectp statsp", sub) {
			add("container-write")
		}
	case "kubectl":
		sub := lintSubcommand(args, "-n --namespace --context --kubeconfig --cluster --user -s --server --token --as --as-group --request-timeout")
		if !lintWord("get describe logs top version api-resources explain cluster-info events", sub) {
			add("container-write")
		}
	case "helm":
		sub := lintSubcommand(args, "-n --namespace --kube-context --kubeconfig --kube-apiserver --kube-token --registry-config --repository-config")
		if !lintWord("list ls status get history version", sub) {
			add("container-write")
		}
	default:
		if strings.HasPrefix(name, "mkfs.") {
			add("file-write")
		}
	}
	if lintWord("sh bash python python3 perl ruby node", name) && lintShortOption(args, "ce", "IOW") {
		add("remote-code")
	}
	if kafka := strings.TrimSuffix(name, ".sh"); strings.HasPrefix(kafka, "kafka-") {
		if lintWord("kafka-console-producer kafka-reassign-partitions kafka-delete-records kafka-leader-election kafka-acls kafka-storage kafka-server-stop", kafka) ||
			kafka == "kafka-configs" && !lintOption(args, "--describe") ||
			lintOption(args, "--delete --alter --create --execute --reset-offsets --delete-offsets --add --remove --add-config --delete-config --generate --election-type") {
			add("kafka-write")
		}
	}
	if sql, redis := lintWord(lintSQLClients, name), name == "redis-cli"; sql || redis {
		lintClientInput(line, sql, redis, add)
		lintClientInput(strings.Join(args, " "), sql, redis, add)
	}
}

func lintWord(list, word string) bool {
	return word != "" && !strings.ContainsRune(word, ' ') && strings.Contains(" "+list+" ", " "+word+" ")
}

func lintOption(args []string, list string) bool {
	for _, arg := range args {
		name, _, _ := strings.Cut(arg, "=")
		if lintWord(list, name) {
			return true
		}
	}
	return false
}

// lintShortOption handles clustered flags while skipping known option values.
func lintShortOption(args []string, wanted, withValue string) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		if len(arg) < 2 || arg[0] != '-' || arg[1] == '-' {
			continue
		}
		for j := 1; j < len(arg); j++ {
			flag := rune(arg[j])
			if strings.ContainsRune(wanted, flag) {
				return true
			}
			if strings.ContainsRune(withValue, flag) {
				if j+1 == len(arg) {
					i++
				}
				break
			}
		}
	}
	return false
}

func lintCurl(args []string, add func(string)) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			return
		case strings.HasPrefix(arg, "--"):
			name, method, inline := strings.Cut(arg, "=")
			switch {
			case name == "--output":
				add("remote-code")
			case strings.HasPrefix(name, "--data") || lintWord("--form --upload-file", name):
				add("network-write")
			case name == "--request":
				if !inline && i+1 < len(args) {
					i++
					method = args[i]
				}
				if !lintWord("GET HEAD", method) {
					add("network-write")
				}
			}
		case strings.HasPrefix(arg, "-"):
			for j := 1; j < len(arg); j++ {
				flag := rune(arg[j])
				switch flag {
				case 'o', 'O':
					add("remote-code")
				case 'd', 'F', 'T':
					add("network-write")
				case 'X':
					method := arg[j+1:]
					if method == "" && i+1 < len(args) {
						i++
						method = args[i]
					}
					if !lintWord("GET HEAD", method) {
						add("network-write")
					}
				}
				if strings.ContainsRune("oXFdTAbeHmuxCUw", flag) {
					if flag != 'X' && j+1 == len(arg) {
						i++
					}
					break
				}
			}
		}
	}
}

func lintSubcommand(args []string, withValue string) string {
	i := lintLeadingOptions(args, withValue)
	if i == len(args) {
		return ""
	}
	return args[i]
}

func lintLeadingOptions(args []string, withValue string) int {
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") && args[i] != "-" {
		option := args[i]
		i++
		if option == "--" {
			break
		}
		if i < len(args) && lintWord(withValue, option) {
			i++
		}
	}
	return i
}

func lintWrapperArgs(name string, args []string) int {
	switch name {
	case "sudo":
		return lintLeadingOptions(args, "-u --user -g --group -h --host -C -p --prompt -r --role -t --type -D --chdir")
	case "env":
		i := lintLeadingOptions(args, "-u --unset -C --chdir")
		for i < len(args) {
			name, _, ok := strings.Cut(args[i], "=")
			if !ok || !lintAssignmentName.MatchString(name) {
				break
			}
			i++
		}
		return i
	case "timeout":
		i := lintLeadingOptions(args, "-k --kill-after -s --signal")
		if i < len(args) {
			i++
		}
		return i
	case "exec":
		return lintLeadingOptions(args, "-a")
	case "command":
		i := lintLeadingOptions(args, "")
		if lintShortOption(args[:i], "vV", "") {
			return len(args)
		}
		return i
	case "xargs":
		return lintLeadingOptions(args, "-a --arg-file -d --delimiter -E -I -L -n --max-args -P --max-procs -s --max-chars")
	default:
		return lintLeadingOptions(args, "")
	}
}
