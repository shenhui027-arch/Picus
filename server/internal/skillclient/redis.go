package skillclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"picus/internal/skilltool"
)

type redisDriver struct{}

func init() { Register(redisDriver{}) }

func (redisDriver) Protocol() string { return skilltool.ProtocolRedis }

func newRedis(ctx context.Context, t *Target, call Call) (*redis.Client, error) {
	if t.ClientConfig != nil {
		return nil, Errorf(KindConfig, "redis does not take client_config")
	}
	mode := "disable"
	if call.RedisTLS {
		if t.TLS == "disable" {
			return nil, Errorf(KindConfig, "redis --tls conflicts with tls: disable")
		}
		mode = "verify"
	}
	address := t.Endpoints[0]
	host, _, _ := net.SplitHostPort(address)
	cfg, _, err := TLSConfig(t, host, mode)
	if err != nil {
		return nil, err
	}
	timeout := remaining(ctx, t.Timeout)
	return redis.NewClient(&redis.Options{
		Addr: address, Username: t.Username, Password: t.Password, DB: call.RedisDB, Protocol: 2,
		DisableIdentity: true, DialTimeout: 5 * time.Second, ReadTimeout: timeout, WriteTimeout: timeout,
		PoolSize: 1, MaxRetries: -1, ContextTimeoutEnabled: true,
		Dialer: func(dctx context.Context, network, addr string) (net.Conn, error) {
			return tlsDial(ctx, dctx, t.Dialer, network, addr, cfg)
		},
	}), nil
}

func (redisDriver) Run(ctx context.Context, t *Target, call Call, out io.Writer) error {
	component := t.Component
	if component == "" {
		component = skilltool.ProtocolRedis
	}
	if err := checkCall(component, call); err != nil {
		return err
	}
	args := call.Request.Redis
	command := make([]any, len(args))
	for i, arg := range args {
		command[i] = arg
	}
	client, err := newRedis(ctx, t, call)
	if err != nil {
		return err
	}
	defer client.Close()
	value, err := client.Do(ctx, command...).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return redisFailure(ctx, t, err)
	}

	if value == nil && !call.RedisNoRaw {
		return nil
	}
	limit := call.rowLimit()
	rows, array := value.([]any)
	boundedLog := len(args) > 1 && (strings.EqualFold(args[0], "COMMANDLOG") ||
		strings.EqualFold(args[0], "ACL") && strings.EqualFold(args[1], "LOG"))
	if boundedLog && !array {
		return Errorf(KindProtocol, "invalid Redis log response")
	}
	if array {
		count := len(rows)
		var writeErr error
		switch {
		case len(args) >= 2 && strings.EqualFold(args[0], "SLOWLOG") && strings.EqualFold(args[1], "GET"):
			writeErr = writeSlowLog(out, rows[:min(count, limit)])
		case strings.EqualFold(args[0], "COMMANDLOG"):
			metric := "bytes"
			if strings.EqualFold(args[3], "slow") {
				metric = "duration_us"
			}
			writeErr = writeRedisCommandLog(out, rows[:min(count, limit)], metric)
		case len(args) >= 2 && strings.EqualFold(args[0], "ACL") && strings.EqualFold(args[1], "LOG"):
			writeErr = writeRedisACLLog(out, rows[:min(count, limit)])
		case len(args) >= 2 && strings.EqualFold(args[0], "CONFIG") && strings.EqualFold(args[1], "GET"):
			count = len(rows) / 2
			rows = rows[:2*min(count, limit)]
			redactRedisConfig(rows)
			writeErr = writeRedis(out, rows, !call.RedisNoRaw, 0, 0)
		case strings.EqualFold(args[0], "ROLE"):
			if handled, err := writeRole(out, rows, limit); handled {
				return outputError(t, ctx, err)
			}
			fallthrough
		default:
			return outputError(t, ctx, writeRedisArray(out, rows, !call.RedisNoRaw, limit))
		}
		if writeErr == nil && count > limit {
			writeErr = truncateRows(out, limit)
		}
		return outputError(t, ctx, writeErr)
	}
	if info, ok := value.(string); ok && strings.EqualFold(args[0], "INFO") {
		value = maskRedisInfo(info)
	}
	return outputError(t, ctx, writeRedis(out, value, !call.RedisNoRaw, 0, 0))
}

func (redisDriver) Probe(ctx context.Context, t *Target) (string, error) {
	client, err := newRedis(ctx, t, Call{})
	if err != nil {
		return "", err
	}
	defer client.Close()
	pong, err := client.Ping(ctx).Result()
	if err != nil {
		return "", redisFailure(ctx, t, err)
	}
	if pong != "PONG" {
		return "", Errorf(KindProtocol, "unexpected PING response")
	}
	version := redisVersion(ctx, client)
	return probeSummary(t, "PING 返回 PONG", "Redis", version), nil
}

func (redisDriver) Version(ctx context.Context, t *Target) (Detected, error) {
	client, err := newRedis(ctx, t, Call{})
	if err != nil {
		return Detected{}, err
	}
	defer client.Close()
	return redisVersion(ctx, client), nil
}

func redisVersion(ctx context.Context, client *redis.Client) Detected {
	conn := client.Conn()
	defer conn.Close()
	// These INFO sections are fixed read-only requests on the same Redis connection.
	info := func(section string) map[string]string {
		if skilltool.CheckRequest(skilltool.ComponentRedis, skilltool.Request{Redis: []string{"INFO", section}}) != nil {
			return nil
		}
		text, err := conn.Info(ctx, section).Result()
		if err != nil {
			return nil
		}
		fields := make(map[string]string)
		for line := range strings.SplitSeq(text, "\n") {
			key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
			if ok {
				fields[key] = strings.TrimSpace(value)
			}
		}
		return fields
	}
	return redisInfoVersion(info("server"), info("replication"), info("cluster"))
}

func redisInfoVersion(server, replication, cluster map[string]string) Detected {
	version := Detected{Traits: make(map[string]string)}
	switch {
	case strings.EqualFold(server["server_name"], "valkey"), server["valkey_version"] != "":
		version.Raw, version.Traits["flavor"] = server["valkey_version"], "valkey"
	case server["redis_version"] != "":
		version.Raw, version.Traits["flavor"] = server["redis_version"], "redis"
	}
	switch replication["role"] {
	case "primary", "master":
		version.Traits["role"] = "master"
	case "slave", "replica":
		version.Traits["role"] = "replica"
	}
	switch cluster["cluster_enabled"] {
	case "0":
		version.Traits["mode"] = "standalone"
	case "1":
		version.Traits["mode"] = "cluster"
	}
	return version
}

func redactRedisConfig(rows []any) {
	for i := 0; i+1 < len(rows); i += 2 {
		if key, ok := rows[i].(string); ok {
			if value, ok := rows[i+1].(string); ok {
				rows[i+1] = MaskConfigValue(key, value)
			}
		}
	}
}

func maskRedisInfo(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if name, value, ok := strings.Cut(line, ":"); ok {
			lines[i] = name + ":" + MaskConfigValue(name, value)
		}
	}
	return strings.Join(lines, "\n")
}

func writeRedisArray(out io.Writer, rows []any, raw bool, limit int) error {
	if err := writeRedis(out, rows[:min(len(rows), limit)], raw, 0, 0); err != nil {
		return err
	}
	if len(rows) > limit {
		return truncateRows(out, limit)
	}
	return nil
}

func redisFailure(ctx context.Context, t *Target, err error) error {
	lower := strings.ToLower(err.Error())
	kind := KindServer
	if strings.Contains(lower, "wrongpass") || strings.Contains(lower, "noauth") ||
		strings.Contains(lower, "invalid password") || strings.Contains(lower, "invalid username-password") {
		kind = KindAuth
	} else if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		kind = KindProtocol
	}
	return t.failure(ctx, err, kind)
}

func writeRedis(out io.Writer, value any, raw bool, depth, index int) error {
	if depth >= 128 {
		return Errorf(KindProtocol, "Redis response is nested too deeply")
	}
	prefix := strings.Repeat("  ", depth)
	if !raw && index != 0 {
		prefix += strconv.Itoa(index) + ") "
	}
	var text string
	switch v := value.(type) {
	case []any:
		if len(v) == 0 && !raw {
			return finishOutput(out, []byte(prefix+"(empty array)\n"))
		}
		if !raw && index != 0 {
			if err := finishOutput(out, []byte(prefix+"\n")); err != nil {
				return err
			}
		}
		next := depth + 1
		if index == 0 {
			next = depth
		}
		for i, item := range v {
			if err := writeRedis(out, item, raw, next, i+1); err != nil {
				return err
			}
		}
		return nil
	case nil:
		if !raw {
			text = "(nil)"
		}
	case string:
		text = MaskConnectionStrings(strings.ReplaceAll(v, "\r", ""))
		if !raw {
			text = strconv.Quote(text)
		}
	case int64:
		text = strconv.FormatInt(v, 10)
		if !raw {
			text = "(integer) " + text
		}
	default:
		text = fmt.Sprint(v)
	}
	return finishOutput(out, []byte(prefix+text+"\n"))
}

func writeSlowLog(out io.Writer, entries []any) error {
	return writeRedisCommandLog(out, entries, "duration_us")
}

func writeRedisCommandLog(out io.Writer, entries []any, metric string) error {
	for _, item := range entries {
		entry, ok := item.([]any)
		if !ok || len(entry) < 4 {
			return Errorf(KindProtocol, "invalid Redis command log entry")
		}
		seconds, ok := entry[1].(int64)
		args, haveArgs := entry[3].([]any)
		if !ok || !haveArgs {
			return Errorf(KindProtocol, "invalid Redis command log entry")
		}
		client, name := "-", "-"
		if len(entry) > 4 {
			client = oneLine(fmt.Sprint(entry[4]))
		}
		if len(entry) > 5 {
			name = oneLine(fmt.Sprint(entry[5]))
		}
		// Arguments can contain business values and credentials, even for failed commands.
		command := "-"
		if len(args) != 0 {
			command = oneLine(fmt.Sprint(args[0]))
		}
		line := fmt.Sprintf("id=%v at=%s %s=%v client=%s name=%s cmd=%s\n",
			entry[0], time.Unix(seconds, 0).UTC().Format(time.RFC3339), metric, entry[2], client, name, command)
		if err := finishOutput(out, []byte(line)); err != nil {
			return err
		}
	}
	return nil
}

func writeRole(out io.Writer, fields []any, limit int) (bool, error) {
	if len(fields) == 0 {
		return false, nil
	}
	switch role, _ := fields[0].(string); role {
	case "master", "primary":
		if len(fields) != 3 {
			return true, Errorf(KindProtocol, "invalid Redis ROLE response")
		}
		replicas, ok := fields[2].([]any)
		if !ok {
			return true, Errorf(KindProtocol, "invalid Redis ROLE response")
		}
		if err := finishOutput(out, []byte(fmt.Sprintf("role=master offset=%v\n", fields[1]))); err != nil {
			return true, err
		}
		for _, item := range replicas[:min(len(replicas), limit)] {
			replica, ok := item.([]any)
			if !ok || len(replica) != 3 {
				return true, Errorf(KindProtocol, "invalid Redis replica entry")
			}
			address := net.JoinHostPort(fmt.Sprint(replica[0]), fmt.Sprint(replica[1]))
			if err := finishOutput(out, []byte(fmt.Sprintf("replica=%s offset=%v\n", address, replica[2]))); err != nil {
				return true, err
			}
		}
		if len(replicas) > limit {
			return true, truncateRows(out, limit)
		}
		return true, nil
	case "slave", "replica":
		if len(fields) != 5 {
			return true, Errorf(KindProtocol, "invalid Redis ROLE response")
		}
		address := net.JoinHostPort(fmt.Sprint(fields[1]), fmt.Sprint(fields[2]))
		return true, finishOutput(out, []byte(fmt.Sprintf("role=slave master=%s state=%v offset=%v\n", address, fields[3], fields[4])))
	}
	return false, nil
}

func writeRedisACLLog(out io.Writer, entries []any) error {
	allowed := []string{"count", "reason", "context", "username", "age-seconds", "entry-id", "timestamp-created", "timestamp-last-updated"}
	for _, item := range entries {
		entry, ok := item.([]any)
		if !ok || len(entry)%2 != 0 {
			return Errorf(KindProtocol, "invalid Redis ACL LOG entry")
		}
		var fields []string
		for i := 0; i < len(entry); i += 2 {
			name, ok := entry[i].(string)
			if ok && slices.Contains(allowed, name) {
				fields = append(fields, name+"="+oneLine(fmt.Sprint(entry[i+1])))
			}
		}
		if len(fields) > 0 {
			if err := finishOutput(out, []byte(strings.Join(fields, " ")+"\n")); err != nil {
				return err
			}
		}
	}
	return nil
}
