package discover

import "testing"

func TestNormMAC(t *testing.T) {
	for in, want := range map[string]string{
		"00:1b:21:3a:4b:5c": "00:1b:21:3a:4b:5c",
		"00:1B:21:3A:4B:5C": "00:1b:21:3a:4b:5c",
		"00-1B-21-3A-4B-5C": "00:1b:21:3a:4b:5c",
		"001b.213a.4b5c":    "00:1b:21:3a:4b:5c",
		"001B213A4B5C":      "00:1b:21:3a:4b:5c",
		"00:00:00:00:00:00": "", // all zero
		"ff:ff:ff:ff:ff:ff": "", // broadcast
		"01:00:5e:00:00:fb": "", // multicast
		"zz:1b:21:3a:4b:5c": "", // invalid
	} {
		got, ok := normMAC(in)
		if ok != (want != "") || got != want {
			t.Errorf("normMAC(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
}

func TestMiddlewareForProcess(t *testing.T) {
	for in, want := range map[string]string{
		"mysqld":                    "mysql",
		"MySQLd":                    "mysql",
		"/usr/sbin/mysqld":          "mysql",
		`C:\Redis\redis-server.exe`: "redis",
		"redis-server":              "redis",
		"redis-sentinel":            "redis-sentinel",
		"postgres":                  "postgresql",
		"clickhouse-serv":           "clickhouse", // comm truncated to 15 bytes
		"kafka.Kafka":               "kafka",
		"beam.smp":                  "rabbitmq",
		"nginx":                     "nginx",
		"java":                      "", // Kafka, ZooKeeper, Elasticsearch usually look like this: not guessed
		"mysqld_safe":               "", // the wrapper does not listen
		"sshd":                      "",
		"":                          "",
	} {
		sub, label, ok := MiddlewareForProcess(in)
		if ok != (want != "") || sub != want {
			t.Errorf("MiddlewareForProcess(%q) = %q, %v; want %q", in, sub, ok, want)
		}
		if ok && label == "" {
			t.Errorf("MiddlewareForProcess(%q): no display name", in)
		}
	}
	if MiddlewareLabel("mysql") != "MySQL" || MiddlewareLabel("unknown-thing") != "unknown-thing" {
		t.Error("MiddlewareLabel: known subtypes get their display name, others stay as they are")
	}
}
