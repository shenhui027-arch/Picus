package skillclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"picus/internal/skilltool"
)

type redisDriver struct{}

func init() { Register(redisDriver{}) }

func (redisDriver) Protocol() string { return skilltool.ProtocolRedis }

type redisArgs struct {
	raw, tls bool
	db       int
	command  []any
}

func parseRedisArgs(args []string) redisArgs {
	parsed := redisArgs{raw: true}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--raw":
			parsed.raw = true
		case "--no-raw":
			parsed.raw = false
		case "--tls":
			parsed.tls = true
		case "-n":
			i++
			parsed.db, _ = strconv.Atoi(args[i])
		default:
			for _, arg := range args[i:] {
				parsed.command = append(parsed.command, arg)
			}
			return parsed
		}
	}
	return parsed
}

func newRedis(ctx context.Context, t *Target, args redisArgs) (*redis.Client, error) {
	if t.ClientConfig != nil {
		return nil, Errorf(KindConfig, "redis does not take client_config")
	}
	mode := "disable"
	if args.tls {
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
		Addr: address, Username: t.Username, Password: t.Password, DB: args.db, Protocol: 2,
		DisableIdentity: true, DialTimeout: 5 * time.Second, ReadTimeout: timeout, WriteTimeout: timeout,
		PoolSize: 1, MaxRetries: -1, ContextTimeoutEnabled: true,
		Dialer: func(dctx context.Context, network, addr string) (net.Conn, error) {
			return tlsDial(ctx, dctx, t.Dialer, network, addr, cfg)
		},
	}), nil
}

func (redisDriver) Run(ctx context.Context, t *Target, op Op, out io.Writer) error {
	if op.Program != "redis-cli" || skilltool.CheckArgv(t.Component, op.Program, op.Args) != nil {
		return Errorf(KindConfig, "Redis command is not allowed")
	}
	args := parseRedisArgs(op.Args)
	client, err := newRedis(ctx, t, args)
	if err != nil {
		return err
	}
	defer client.Close()
	value, err := client.Do(ctx, args.command...).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return redisFailure(ctx, t, err)
	}

	if rows, ok := value.([]any); ok {
		switch {
		case len(args.command) == 3 && strings.EqualFold(args.command[0].(string), "SLOWLOG") && strings.EqualFold(args.command[1].(string), "GET"):
			return outputError(t, ctx, writeSlowLog(out, rows))
		case strings.EqualFold(args.command[0].(string), "ROLE"):
			if handled, err := writeRole(out, rows); handled {
				return outputError(t, ctx, err)
			}
		}
	}
	return outputError(t, ctx, writeRedis(out, value, args.raw, 0, 0))
}

func (redisDriver) Probe(ctx context.Context, t *Target) (string, error) {
	client, err := newRedis(ctx, t, redisArgs{})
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
	return "PING 返回 PONG", nil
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
		text = strings.ReplaceAll(v, "\r", "")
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
	for _, item := range entries {
		entry, ok := item.([]any)
		if !ok || len(entry) < 4 {
			return Errorf(KindProtocol, "invalid Redis SLOWLOG entry")
		}
		seconds, ok := entry[1].(int64)
		args, haveArgs := entry[3].([]any)
		if !ok || !haveArgs {
			return Errorf(KindProtocol, "invalid Redis SLOWLOG entry")
		}
		client, name := "-", "-"
		if len(entry) > 4 {
			client = oneLine(fmt.Sprint(entry[4]))
		}
		if len(entry) > 5 {
			name = oneLine(fmt.Sprint(entry[5]))
		}
		command := make([]string, 0, min(len(args), 300))
		length := 0
		for _, arg := range args {
			runes := []rune(oneLine(fmt.Sprint(arg)))
			runes = runes[:min(len(runes), 64, 300-length)]
			command = append(command, string(runes))
			length += len(runes) + 1
			if length >= 300 {
				break
			}
		}
		line := fmt.Sprintf("id=%v at=%s duration_us=%v client=%s name=%s cmd=%s\n",
			entry[0], time.Unix(seconds, 0).UTC().Format(time.RFC3339), entry[2], client, name, strings.Join(command, " "))
		if err := finishOutput(out, []byte(line)); err != nil {
			return err
		}
	}
	return nil
}

func writeRole(out io.Writer, fields []any) (bool, error) {
	if len(fields) == 0 {
		return false, nil
	}
	switch role, _ := fields[0].(string); role {
	case "master":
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
		for _, item := range replicas {
			replica, ok := item.([]any)
			if !ok || len(replica) != 3 {
				return true, Errorf(KindProtocol, "invalid Redis replica entry")
			}
			address := net.JoinHostPort(fmt.Sprint(replica[0]), fmt.Sprint(replica[1]))
			if err := finishOutput(out, []byte(fmt.Sprintf("replica=%s offset=%v\n", address, replica[2]))); err != nil {
				return true, err
			}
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

