package skillclient

import (
	"slices"
	"strconv"
	"strings"

	"picus/internal/skilltool"
)

// CommandCall translates arguments already approved by skilltool.CheckArgv.
func CommandCall(component, program string, args []string) (Call, error) {
	info, _ := skilltool.LookupComponent(component)
	switch info.Protocol {
	case skilltool.ProtocolRedis:
		if program != "redis-cli" {
			break
		}
		var call Call
		for i := 0; i < len(args); i++ {
			switch args[i] {
			case "--raw":
				call.RedisNoRaw = false
			case "--no-raw":
				call.RedisNoRaw = true
			case "--tls":
				call.RedisTLS = true
			case "-n":
				i++
				call.RedisDB, _ = strconv.Atoi(args[i])
			default:
				call.Request.Redis = args[i:]
				return call, nil
			}
		}
	case skilltool.ProtocolMySQL:
		if program != "mysql" && program != "mariadb" {
			break
		}
		r := &skilltool.SQLRequest{Format: "batch"}
		flags, options := commandOptions(args, "-e", "--execute", "-D", "--database")
		// The argv policy allows only one statement. Keep the last database option as the CLI did.
		r.Statement = options["-e"]
		if r.Statement == "" {
			r.Statement = options["--execute"]
		}
		r.Database = options["database"]
		switch {
		case flags["-E"] || flags["--vertical"]:
			r.Format = "vertical"
		case flags["-t"] || flags["--table"]:
			r.Format = "table"
		case flags["-N"] || flags["--skip-column-names"]:
			r.Format = "batch-noheader"
		}
		return Call{Request: skilltool.Request{SQL: r}}, nil
	case skilltool.ProtocolPostgres:
		if program != "psql" {
			break
		}
		flags, options := commandOptions(args, "-c", "-d")
		r := &skilltool.SQLRequest{Statement: options["-c"], Database: options["-d"], Format: "aligned"}
		switch {
		case flags["-x"]:
			r.Format = "expanded"
		case flags["-t"]:
			r.Format = "tuples"
		case flags["-A"]:
			r.Format = "unaligned"
		}
		return Call{Request: skilltool.Request{SQL: r}}, nil
	case skilltool.ProtocolKafka:
		return kafkaCommandCall(strings.TrimSuffix(program, ".sh"), args)
	}
	return Call{}, Errorf(KindConfig, "command is not supported for %s", component)
}

func commandOptions(args []string, options ...string) (map[string]bool, map[string]string) {
	flags := make(map[string]bool)
	values := make(map[string]string)
	for i := 0; i < len(args); i++ {
		name, value, inline := strings.Cut(args[i], "=")
		switch {
		case !slices.Contains(options, name):
			flags[name] = true
			continue
		case !inline:
			i++
			value = args[i]
		}
		if name == "-D" || name == "--database" {
			name = "database"
		}
		values[name] = value
	}
	return flags, values
}

func kafkaCommandCall(program string, args []string) (Call, error) {
	flags, options := commandOptions(args, "--bootstrap-server", "--group", "--topic", "--timeout", "--broker-list", "--topic-list")
	r := &skilltool.KafkaRequest{Params: make(map[string]string)}
	param := func(name, value string) {
		if value != "" {
			r.Params[name] = value
		}
	}
	switch program {
	case "kafka-consumer-groups":
		if flags["--list"] {
			r.Type = "list_groups"
			break
		}
		r.Type = "group_lag"
		if flags["--state"] || flags["--members"] {
			r.Type = "describe_group"
			if !flags["--state"] {
				param("members", "true")
				if flags["--verbose"] {
					param("verbose", "true")
				}
			}
		}
		group := options["--group"]
		if flags["--all-groups"] {
			group = "*"
		}
		param("group", group)
	case "kafka-topics":
		param("topic", options["--topic"])
		if flags["--list"] {
			r.Type = "list_topics"
			if flags["--exclude-internal"] {
				param("internal", "false")
			}
			break
		}
		r.Type = "describe_topic"
		for _, filter := range []struct{ flag, request string }{
			{"--under-replicated-partitions", "under_replicated"},
			{"--unavailable-partitions", "unavailable_partitions"},
			{"--under-min-isr-partitions", "under_min_isr"},
			{"--at-min-isr-partitions", "at_min_isr"},
		} {
			if flags[filter.flag] {
				if r.Type != "describe_topic" {
					return Call{}, Errorf(KindConfig, "Kafka request takes one partition filter")
				}
				r.Type = filter.request
			}
		}
		if flags["--exclude-internal"] {
			return Call{}, Errorf(KindConfig, "Kafka --exclude-internal requires --list for a native request")
		}
	case "kafka-log-dirs":
		r.Type = "log_dirs"
		param("broker", options["--broker-list"])
		param("topic", options["--topic-list"])
	case "kafka-broker-api-versions":
		r.Type = "api_versions"
	case "kafka-metadata-quorum":
		r.Type = "describe_quorum"
		view := "status"
		if flags["--replication"] {
			view = "replication"
		}
		param("view", view)
	default:
		return Call{}, Errorf(KindConfig, "Kafka program is not supported")
	}
	return Call{Request: skilltool.Request{Kafka: r}}, nil
}

// BuiltinCall translates arguments already approved by skilltool.CheckBuiltin.
func BuiltinCall(component, name string, args map[string]string) (Call, error) {
	info, _ := skilltool.LookupComponent(component)
	switch {
	case info.Protocol == skilltool.ProtocolZooKeeper && name == skilltool.BuiltinFourLetter:
		return Call{Request: skilltool.Request{FourLetter: args["word"]}}, nil
	case info.Protocol == skilltool.ProtocolHTTP && name == skilltool.BuiltinHTTPGet:
		r := &skilltool.HTTPRequest{Path: args["path"]}
		for key, value := range args {
			if key != "path" {
				if r.Query == nil {
					r.Query = make(map[string]string)
				}
				r.Query[key] = value
			}
		}
		return Call{Request: skilltool.Request{HTTP: r}}, nil
	default:
		return Call{}, Errorf(KindConfig, "builtin is not supported for %s", component)
	}
}
