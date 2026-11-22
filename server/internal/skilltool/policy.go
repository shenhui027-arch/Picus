package skilltool

import (
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The read-only policy of command and builtin tools. It is an allowlist per component: which
// programs may run, which options each takes, which read-only subcommand must be there, which
// statements a SQL client may be given. What is not listed is refused, so a destructive option
// needs no entry to be kept out.
//
// The server applies it to a declaration when a skill is loaded (CheckReadOnly), and the Edge
// applies it again to the arguments it rendered itself, right before it runs them (CheckArgv,
// CheckBuiltin): a server that was taken over, or one of another version, cannot make an Edge run
// what its own copy of the policy refuses.
//
// Script tools are outside it. Nothing can prove a shell script read-only; they are held by the
// review that enables them, the owner's switch on the Edge, the sandbox and the lint (lint.go).

// Violation says why a tool is not read-only.
type Violation struct {
	Field  string // "command.programs[0]", "command.args[4]", "builtin.args.word"
	Reason string // short, without quoting argument values
	Rule   string // protocol-level policy rule; empty for legacy tools
}

func (v *Violation) Error() string { return v.Field + ": " + v.Reason }

// BuiltinFourLetter is the ZooKeeper four-letter-word operation: Args "word".
const BuiltinFourLetter = "zookeeper.four_letter"

// BuiltinHTTPGet performs an allowlisted read-only GET.
const BuiltinHTTPGet = "http.get"

// FourLetterWords are the words BuiltinFourLetter may send: those that only report.
var FourLetterWords = []string{"ruok", "mntr", "stat", "srvr", "conf", "cons", "isro", "wchs", "dirs"}

// CheckReadOnly judges the declaration of a command or builtin tool. A placeholder stands for a
// value: it is never an option, a subcommand or a statement. Embedded SQL and HTTP placeholders
// are checked across their allowed template variants.
// It returns nil for a script tool.
func CheckReadOnly(t Tool) *Violation {
	params := make(map[string]Param, len(t.Params))
	for _, p := range t.Params {
		params[p.Name] = p
	}
	switch t.Kind() {
	case KindScript:
		return nil
	case KindOp:
		return checkOperation(t, params)
	case KindDiagnostic:
		return checkDiagnostic(t)
	case KindBuiltin:
		return checkBuiltin(t.Component, t.Builtin.Name, t.Builtin.Args, params)
	case KindCommand:
		if len(t.Command.Programs) == 0 {
			return &Violation{Field: "command.programs", Reason: "a program is required"}
		}
		for i, program := range t.Command.Programs {
			if v := checkArgv(t.Component, program, t.Command.Args, params, i); v != nil {
				return v
			}
		}
		return nil
	default:
		return &Violation{Field: "kind", Reason: "invalid tool kind"}
	}
}

// CheckArgv judges the final arguments of one program of a component, as the Edge is about to
// run them. program is a file name as in Command.Programs; a trailing ".sh" is ignored for Kafka.
func CheckArgv(component, program string, args []string) *Violation {
	return checkArgv(component, program, args, nil, 0)
}

// CheckBuiltin judges the final arguments of a builtin.
func CheckBuiltin(component, name string, args map[string]string) *Violation {
	return checkBuiltin(component, name, args, nil)
}

// CheckSQL judges one statement against the registered component's SQL dialect.
// It returns "" when the statement only reads system views, else a short reason in English.
func CheckSQL(component, statement string) string {
	return checkSQL(component, statement)
}

// FixedArgs configures the CLI session before a container tool's declared arguments.
func FixedArgs(component, program string, _ int) []string {
	if component == ComponentKafka {
		program = strings.TrimSuffix(program, ".sh")
	}
	if !slices.Contains(commandPolicies[program].components, component) {
		return nil
	}
	switch program {
	case "redis-cli":
		return []string{"--no-auth-warning"}
	case "mysql", "mariadb":
		return []string{
			"--no-auto-rehash",
			"--connect-timeout=5",
			"--local-infile=0",
			"--init-command=SET SESSION TRANSACTION READ ONLY",
		}
	case "psql":
		return []string{"-X", "-v", "ON_ERROR_STOP=1", "--no-password"}
	default:
		return nil
	}
}

type commandPolicy struct {
	components []string
	flags      string
	options    string
	required   string
}

var mysqlPolicy = commandPolicy{
	components: []string{ComponentMySQL, "tidb", "starrocks", "doris"},
	flags:      "--batch -B --table -t --vertical -E --skip-column-names -N",
	options:    "-e --execute -D --database",
}

var commandPolicies = map[string]commandPolicy{
	"kafka-consumer-groups": {
		components: []string{ComponentKafka},
		flags:      "--describe --list --all-groups --members --offsets --state --verbose",
		options:    "--bootstrap-server --group --timeout",
		required:   "--describe --list",
	},
	"kafka-topics": {
		components: []string{ComponentKafka},
		flags:      "--describe --list --under-replicated-partitions --unavailable-partitions --under-min-isr-partitions --at-min-isr-partitions --exclude-internal",
		options:    "--bootstrap-server --topic",
		required:   "--describe --list",
	},
	"kafka-log-dirs": {
		components: []string{ComponentKafka},
		flags:      "--describe",
		options:    "--bootstrap-server --broker-list --topic-list",
		required:   "--describe",
	},
	"kafka-broker-api-versions": {
		components: []string{ComponentKafka},
		options:    "--bootstrap-server",
	},
	"kafka-metadata-quorum": {
		components: []string{ComponentKafka},
		flags:      "--status --replication",
		options:    "--bootstrap-server",
	},
	"redis-cli": {
		components: []string{ComponentRedis},
		flags:      "--raw --no-raw --tls",
		options:    "-n",
	},
	"mysql":   mysqlPolicy,
	"mariadb": mysqlPolicy,
	"psql": {
		components: []string{ComponentPostgres},
		flags:      "-A -t -x",
		options:    "-c -d",
	},
}

var (
	kafkaHostPattern = regexp.MustCompile("^[A-Za-z0-9_][A-Za-z0-9_.-]*$")
	databasePattern  = regexp.MustCompile(databaseNamePattern)
)

func argvViolation(index int, reason string) *Violation {
	return &Violation{Field: fmt.Sprintf("command.args[%d]", index), Reason: reason}
}

func checkArgv(component, program string, args []string, params map[string]Param, programIndex int) *Violation {
	if component == ComponentKafka {
		program = strings.TrimSuffix(program, ".sh")
	}
	policy, ok := commandPolicies[program]
	if !ok || !slices.Contains(policy.components, component) {
		return &Violation{Field: fmt.Sprintf("command.programs[%d]", programIndex), Reason: "program is not allowed for the component"}
	}

	type positional struct {
		index int
		value string
	}
	var positions []positional
	haveBootstrap, haveAction, haveStatement := false, false, false
	flags, options := strings.Fields(policy.flags), strings.Fields(policy.options)
	required := strings.Fields(policy.required)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "" || strings.ContainsRune(arg, 0) {
			return argvViolation(i, "argument is empty or contains a NUL byte")
		}
		if !strings.HasPrefix(arg, "-") {
			if params != nil && arg != "{{address}}" && strings.Contains(arg, "{{address}}") {
				return argvViolation(i, "address must be a whole argument")
			}
			positions = append(positions, positional{i, arg})
			continue
		}

		if component == ComponentRedis && len(positions) != 0 {
			return argvViolation(i, "Redis options must precede the command")
		}
		option, value, inline := arg, "", false
		if strings.HasPrefix(arg, "--") {
			option, value, inline = strings.Cut(arg, "=")
		}
		if !inline && slices.Contains(flags, option) {
			haveAction = haveAction || slices.Contains(required, option)
			continue
		}
		if !slices.Contains(options, option) {
			return argvViolation(i, "option is not allowed for "+program)
		}

		if !inline {
			if i+1 == len(args) || strings.HasPrefix(args[i+1], "-") {
				return argvViolation(i, "option requires a value")
			}
			i++
			value = args[i]
		}
		if value == "" || strings.HasPrefix(value, "-") || strings.ContainsRune(value, 0) {
			return argvViolation(i, "invalid option value")
		}

		placeholder, whole := wholePlaceholder(value)
		if params != nil && strings.Contains(value, "{{address}}") &&
			(!whole || inline || placeholder != AddressPlaceholder) {
			return argvViolation(i, "address must be a whole argument")
		}
		switch option {
		case "--bootstrap-server":
			if params != nil && value != "{{address}}" || params == nil && !validKafkaAddress(value) {
				return argvViolation(i, "bootstrap server must use the component address")
			}
			haveBootstrap = true
		case "-n":
			if params != nil && whole {
				p := params[placeholder]
				if p.Type != TypeInt || p.Min < 0 || p.Max > 15 {
					return argvViolation(i, "Redis database requires an int parameter bounded by 0 and 15")
				}
			} else if n, err := strconv.Atoi(value); err != nil || n < 0 || n > 15 {
				return argvViolation(i, "Redis database must be an integer from 0 to 15")
			}
		case "-D", "--database", "-d":
			_, declared := params[placeholder]
			if !databasePattern.MatchString(value) && !(whole && declared) {
				return argvViolation(i, "invalid database name")
			}
		case "-e", "--execute", "-c":
			if haveStatement {
				return argvViolation(i, "exactly one SQL statement is allowed")
			}
			if reason := checkSQLTemplate(component, value, params); reason != "" {
				return argvViolation(i, reason)
			}
			haveStatement = true
		}
	}

	switch component {
	case ComponentKafka:
		if !haveBootstrap {
			return &Violation{Field: "command.args", Reason: "bootstrap server is required"}
		}
		if len(required) != 0 && !haveAction {
			return &Violation{Field: "command.args", Reason: "a read-only Kafka action is required"}
		}
		if program == "kafka-metadata-quorum" {
			if len(positions) != 1 || positions[0].value != "describe" {
				return &Violation{Field: "command.args", Reason: "the only allowed Kafka quorum subcommand is describe"}
			}
			return nil
		}
	case ComponentRedis:
		values := make([]string, len(positions))
		for i, arg := range positions {
			values[i] = arg.value
		}
		if index, reason := checkRedis(values, params); reason != "" {
			if index >= 0 && index < len(positions) {
				return argvViolation(positions[index].index, reason)
			}
			return &Violation{Field: "command.args", Reason: reason}
		}
		return nil
	}
	if info, ok := LookupComponent(component); ok && info.SQL != nil && !haveStatement {
		return &Violation{Field: "command.args", Reason: "exactly one SQL statement is required"}
	}
	if len(positions) > 0 {
		return argvViolation(positions[0].index, "positional arguments are not allowed")
	}
	return nil
}

func validKafkaAddress(value string) bool {
	for endpoint := range strings.SplitSeq(value, ",") {
		host, port, err := net.SplitHostPort(endpoint)
		if err != nil {
			return false
		}
		if strings.HasPrefix(endpoint, "[") {
			ip, err := netip.ParseAddr(host)
			if err != nil || !ip.Is6() {
				return false
			}
		} else if !kafkaHostPattern.MatchString(host) {
			return false
		}
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil || number == 0 {
			return false
		}
	}
	return true
}

type builtinPolicy struct {
	protocols []string
	check     func(component string, args map[string]string, params map[string]Param) *Violation
}

var builtinPolicies = map[string]builtinPolicy{
	BuiltinFourLetter: {protocols: []string{ProtocolZooKeeper}, check: checkFourLetter},
	BuiltinHTTPGet:    {protocols: []string{ProtocolHTTP}, check: checkHTTPGet},
}

func checkBuiltin(component, name string, args map[string]string, params map[string]Param) *Violation {
	info, ok := LookupComponent(component)
	policy := builtinPolicies[name]
	if !ok || !slices.Contains(policy.protocols, info.Protocol) {
		return &Violation{Field: "builtin.name", Reason: "built-in operation is not allowed for the component"}
	}
	return policy.check(component, args, params)
}

func checkFourLetter(_ string, args map[string]string, params map[string]Param) *Violation {
	word, ok := args["word"]
	if !ok || len(args) != 1 {
		return &Violation{Field: "builtin.args", Reason: "exactly one word argument is required"}
	}
	if param, whole := wholePlaceholder(word); params != nil && whole {
		p := params[param]
		if p.Type == TypeEnum && len(p.Values) > 0 && !slices.ContainsFunc(p.Values, func(v string) bool {
			return !slices.Contains(FourLetterWords, v)
		}) {
			return nil
		}
	} else if slices.Contains(FourLetterWords, word) {
		return nil
	}
	return &Violation{Field: "builtin.args.word", Reason: "ZooKeeper word is not allowed"}
}

var redisConfigNames = strings.Fields("maxmemory maxmemory-policy maxclients timeout tcp-keepalive save appendonly appendfsync slowlog-log-slower-than slowlog-max-len repl-backlog-size min-replicas-to-write databases hz client-output-buffer-limit latency-monitor-threshold maxmemory-samples maxmemory-clients latency-tracking latency-tracking-info-percentiles min-replicas-max-lag replica-serve-stale-data replica-ignore-maxmemory stop-writes-on-bgsave-error repl-diskless-sync activedefrag tcp-backlog cluster-node-timeout cluster-require-full-coverage")

func checkRedis(args []string, params map[string]Param) (int, string) {
	if len(args) == 0 {
		return -1, "a read-only Redis command is required"
	}
	command := strings.ToUpper(args[0])
	if len(args) == 1 {
		switch command {
		case "INFO", "DBSIZE", "ROLE", "LASTSAVE", "PING":
			return 0, ""
		}
	} else if len(args) == 2 {
		subcommand := strings.ToUpper(args[1])
		switch command {
		case "INFO":
			if name, whole := wholePlaceholder(args[1]); params != nil && whole {
				if p := params[name]; p.Type == TypeEnum && len(p.Values) != 0 && !slices.ContainsFunc(p.Values, func(v string) bool {
					return !redisInfoSections[strings.ToUpper(v)]
				}) {
					return 0, ""
				}
			} else if redisInfoSections[subcommand] {
				return 0, ""
			}
			return 1, "invalid Redis INFO section"
		case "SLOWLOG":
			if subcommand == "LEN" {
				return 0, ""
			}
		case "CLIENT":
			if subcommand == "LIST" {
				return 0, ""
			}
		case "LATENCY":
			if subcommand == "LATEST" || subcommand == "DOCTOR" {
				return 0, ""
			}
		case "MEMORY":
			if subcommand == "STATS" || subcommand == "DOCTOR" {
				return 0, ""
			}
		case "CLUSTER":
			if subcommand == "INFO" || subcommand == "NODES" {
				return 0, ""
			}
		}
	} else if len(args) == 3 {
		value := args[2]
		name, whole := wholePlaceholder(value)
		switch {
		case command == "SLOWLOG" && strings.EqualFold(args[1], "GET"):
			if params != nil && whole {
				p := params[name]
				if p.Type == TypeInt && p.Min >= 1 && p.Max <= 128 {
					return 0, ""
				}
			} else if n, err := strconv.Atoi(value); err == nil && n >= 1 && n <= 128 {
				return 0, ""
			}
			return 2, "Redis SLOWLOG GET requires an integer from 1 to 128"
		case command == "LATENCY" && strings.EqualFold(args[1], "HISTORY"):
			if _, declared := params[name]; params == nil || !whole || declared || name == AddressPlaceholder {
				return 0, ""
			}
			return 2, "invalid Redis latency event"
		case command == "CONFIG" && strings.EqualFold(args[1], "GET"):
			allowed := func(v string) bool { return slices.Contains(redisConfigNames, strings.ToLower(v)) }
			if params != nil && whole {
				p := params[name]
				if p.Type == TypeEnum && len(p.Values) > 0 && !slices.ContainsFunc(p.Values, func(v string) bool {
					return !allowed(v)
				}) {
					return 0, ""
				}
			} else if allowed(value) {
				return 0, ""
			}
			return 2, "Redis configuration name is not allowed"
		}
	}
	return 0, "Redis command is not allowed"
}
