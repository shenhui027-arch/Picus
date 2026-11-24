package skillclient

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
	"go.mongodb.org/mongo-driver/mongo/readpref"

	"picus/internal/skilltool"
)

type mongoDBDriver struct{}

func init() { Register(mongoDBDriver{}) }

func (mongoDBDriver) Protocol() string { return skilltool.ProtocolMongoDB }

func openMongoDB(ctx context.Context, t *Target) (*mongo.Client, error) {
	if len(t.Endpoints) != 1 || t.Dialer == nil {
		return nil, Errorf(KindNotRegistered, "MongoDB 需要一个单独登记的端点")
	}
	host, _, err := net.SplitHostPort(t.Endpoints[0])
	if err != nil {
		return nil, t.failure(ctx, err, KindConfig)
	}
	tlsConfig, _, err := TLSConfig(t, host, "disable")
	if err != nil {
		return nil, err
	}
	opts := options.Client().SetHosts(t.Endpoints).SetDirect(true).SetDialer(s3Dialer{ctx, t.Dialer}).
		SetRetryReads(false).SetRetryWrites(false).SetMaxPoolSize(1).SetAppName("picus-edge").
		SetReadPreference(readpref.SecondaryPreferred()).SetServerSelectionTimeout(remaining(ctx, t.Timeout))
	if tlsConfig != nil {
		opts.SetTLSConfig(tlsConfig)
	}
	if t.Username != "" {
		opts.SetAuth(options.Credential{Username: t.Username, Password: t.Password, AuthSource: "admin"})
		t.AddSecret(t.Password)
	} else if t.Password != "" {
		return nil, Errorf(KindConfig, "MongoDB 凭据须同时登记用户名")
	}
	client, err := mongo.Connect(ctx, opts)
	if err != nil {
		return nil, mongoFailure(ctx, t, err)
	}
	return client, nil
}

func mongoFailure(ctx context.Context, t *Target, err error) error {
	kind := KindServer
	var command mongo.CommandError
	switch {
	case errors.As(err, &command) && (command.HasErrorCode(13) || command.HasErrorCode(18)):
		kind = KindAuth
	case strings.Contains(strings.ToLower(err.Error()), "authentication failed"):
		kind = KindAuth
	}
	return s3Failure(ctx, t, err, kind)
}

func mongoReply(ctx context.Context, client *mongo.Client, database string, command bson.D) (map[string]any, error) {
	raw, err := client.Database(database).RunCommand(ctx, command, options.RunCmd().SetReadPreference(readpref.SecondaryPreferred())).Raw()
	if err != nil {
		return nil, err
	}
	if len(raw) > 8<<20 {
		return nil, ErrOutputFull
	}
	var document bson.M
	if err := bson.Unmarshal(raw, &document); err != nil {
		return nil, err
	}
	data, err := bson.MarshalExtJSON(document, false, false)
	if err != nil {
		return nil, err
	}
	value, err := s3JSON(data)
	return s3Map(value), err
}

var mongoStatusSections = []string{"connections", "wiredTiger", "mem", "extra_info", "tcmalloc", "asserts", "opcounters",
	"opcountersRepl", "metrics", "opLatencies", "flowControl", "globalLock", "locks", "repl", "network", "storageEngine", "transactions"}

var mongoStatusFields = map[string][]string{
	"connections": {"connections"},
	"cache":       {"wiredTiger", "mem", "extra_info", "asserts"},
	"workload":    {"opcounters", "opcountersRepl", "metrics", "opLatencies"},
	"locks":       {"globalLock", "locks", "transactions"},
	"flowControl": {"flowControl"},
	"repl":        {"repl"},
}

var mongoOpFields = []string{"opid", "op", "active", "secs_running", "microsecs_running", "waitingForLock", "numYields", "waitingForFlowControl"}

func mongoCommand(r *skilltool.MongoDBRequest, limit int, localOps bool) bson.D {
	cmd := bson.D{{Key: r.Command, Value: 1}}
	switch r.Command {
	case "getParameter":
		cmd = append(cmd, bson.E{Key: r.Parameter, Value: 1})
	case "getLog":
		cmd[0].Value = r.Log
	case "serverStatus":
		if r.Section == "repl" {
			cmd = append(cmd, bson.E{Key: "repl", Value: 1})
		}
		for _, field := range mongoStatusSections {
			if !slices.Contains(mongoStatusFields[r.Section], field) {
				cmd = append(cmd, bson.E{Key: field, Value: 0})
			}
		}
	case "dbStats":
		cmd = append(cmd, bson.E{Key: "scale", Value: 1})
	case "aggregate", "currentOp":
		seconds := r.MinRuntimeSeconds
		if r.Command == "currentOp" {
			seconds = r.Seconds
		}
		n, _ := strconv.Atoi(seconds)
		if n == 0 {
			n = 5
		}
		limit = min(limit, 50)
		project := bson.D{{Key: "_id", Value: 0}}
		for _, field := range mongoOpFields {
			project = append(project, bson.E{Key: field, Value: 1})
		}
		op := bson.M{"allUsers": true, "idleConnections": false}
		if localOps {
			op["localOps"] = true
		}
		pipeline := mongo.Pipeline{
			{{Key: "$currentOp", Value: op}},
			{{Key: "$match", Value: bson.M{"active": true, "$or": bson.A{
				bson.M{"secs_running": bson.M{"$gte": n}}, bson.M{"waitingForLock": true},
			}}}},
			{{Key: "$sort", Value: bson.M{"secs_running": -1}}},
			{{Key: "$limit", Value: limit}},
			{{Key: "$project", Value: project}},
		}
		cmd = bson.D{{Key: "aggregate", Value: 1}, {Key: "pipeline", Value: pipeline},
			{Key: "cursor", Value: bson.M{"batchSize": limit + 1}}, {Key: "maxTimeMS", Value: 5000},
			{Key: "comment", Value: "picus-readonly"}}
	}
	return cmd
}

func mongoProjection(r *skilltool.MongoDBRequest, data map[string]any) any {
	switch r.Command {
	case "hello":
		return s3Pick(data, "isWritablePrimary", "ismaster", "secondary", "arbiterOnly", "hidden",
			"setName", "hosts", "passives", "arbiters", "primary", "me", "msg", "localTime", "maxWireVersion", "minWireVersion")
	case "buildInfo":
		return s3Pick(data, "version", "gitVersion", "modules", "storageEngines")
	case "replSetGetStatus":
		result := s3Pick(data, "set", "date", "myState", "term", "syncSourceHost", "majorityVoteCount",
			"writeMajorityCount", "votingMembersCount", "optimes")
		if members, ok := data["members"].([]any); ok {
			for i, member := range members {
				members[i] = s3Pick(s3Map(member), "_id", "name", "health", "state", "stateStr",
					"uptime", "optime", "optimeDate", "lastHeartbeat", "lastHeartbeatRecv", "pingMs", "syncSourceHost", "self")
			}
			result["members"] = members
		}
		return result
	case "serverStatus":
		result := s3Pick(data, mongoStatusFields[r.Section]...)
		if wt, ok := result["wiredTiger"]; ok {
			result["wiredTiger"] = s3Pick(s3Map(wt), "cache")
		}
		if metrics, ok := result["metrics"]; ok {
			result["metrics"] = s3Pick(s3Map(metrics), "queryExecutor", "document")
		}
		if extra, ok := result["extra_info"]; ok {
			result["extra_info"] = s3Pick(s3Map(extra), "page_faults")
		}
		if repl := s3Map(result["repl"]); repl != nil {
			fields := s3Pick(repl, "setName", "setVersion", "isWritablePrimary", "ismaster", "secondary", "primary", "me", "rbid")
			if progress, ok := repl["replicationProgress"].([]any); ok {
				for i, member := range progress {
					progress[i] = s3Pick(s3Map(member), "memberId", "host", "optime")
				}
				fields["replicationProgress"] = progress
			}
			result["repl"] = fields
		}
		return result
	case "getLog":
		result := s3Pick(data, "totalLinesWritten")
		if lines, ok := data["log"].([]any); ok {
			events := make([]any, 0, len(lines))
			// getLog 按时间正序返回。最近的事件优先进入输出预算。
			for i := len(lines) - 1; i >= 0; i-- {
				line, _ := lines[i].(string)
				value, err := s3JSON([]byte(line))
				if event := s3Map(value); err == nil && event != nil {
					events = append(events, s3Pick(event, "t", "s", "c", "id"))
				}
			}
			result["log"] = events
			if skipped := len(lines) - len(events); skipped > 0 {
				result["unparsedLines"] = skipped
			}
		}
		return result
	case "top":
		result := make(map[string]any)
		for namespace, value := range s3Map(data["totals"]) {
			if statistics := s3Map(value); statistics != nil {
				counters := s3Pick(statistics, "total", "readLock", "writeLock", "queries", "getmore",
					"insert", "update", "remove", "commands")
				for name, counter := range counters {
					counters[name] = s3Pick(s3Map(counter), "time", "count")
				}
				result[namespace] = counters
			}
		}
		return map[string]any{"totals": result, "time_unit": "microseconds"}
	case "aggregate", "currentOp":
		batch, _ := s3Map(data["cursor"])["firstBatch"].([]any)
		for i, item := range batch {
			batch[i] = s3Pick(s3Map(item), mongoOpFields...)
		}
		if batch == nil {
			batch = []any{}
		}
		return batch
	case "getParameter":
		return s3Pick(data, r.Parameter)
	case "getCmdLineOpts":
		parsed := s3Map(data["parsed"])
		storage := s3Map(parsed["storage"])
		return map[string]any{
			"net":               s3Pick(s3Map(parsed["net"]), "port", "bindIp"),
			"storage":           s3Pick(storage, "engine", "dbPath"),
			"wiredTigerCache":   s3Pick(s3Map(s3Map(storage["wiredTiger"])["engineConfig"]), "cacheSizeGB", "cacheSizePct"),
			"replication":       s3Pick(s3Map(parsed["replication"]), "replSetName", "oplogSizeMB"),
			"sharding":          s3Pick(s3Map(parsed["sharding"]), "clusterRole"),
			"security":          s3Pick(s3Map(parsed["security"]), "authorization"),
			"processManagement": s3Pick(s3Map(parsed["processManagement"]), "fork"),
		}
	case "dbStats":
		return s3Pick(data, "db", "collections", "views", "objects", "avgObjSize", "dataSize", "storageSize",
			"indexes", "indexSize", "totalSize", "fsUsedSize", "fsTotalSize", "scaleFactor")
	case "connectionStatus":
		return s3Pick(s3Map(data["authInfo"]), "authenticatedUsers", "authenticatedUserRoles")
	default:
		return map[string]any{}
	}
}

func (mongoDBDriver) Run(ctx context.Context, t *Target, call Call, out io.Writer) error {
	if v := skilltool.CheckRequest(skilltool.ProtocolMongoDB, call.Request); v != nil {
		return v
	}
	ctx, cancel := s3Timeout(ctx, t, 8*time.Second)
	defer cancel()
	client, err := openMongoDB(ctx, t)
	if err != nil {
		return err
	}
	defer client.Disconnect(ctx)
	r := call.Request.MongoDB
	database := "admin"
	if r.Command == "dbStats" && t.Database != "" {
		database = t.Database
	}
	localOps := call.Traits["mode"] == "mongos"
	if call.Traits["mode"] == "" && (r.Command == "aggregate" || r.Command == "currentOp" || r.Command == "top") {
		hello, err := mongoReply(ctx, client, "admin", mongoCommand(&skilltool.MongoDBRequest{Command: "hello"}, 1, false))
		if err != nil {
			return mongoFailure(ctx, t, err)
		}
		localOps = hello["msg"] == "isdbgrid"
	}
	if r.Command == "top" && localOps {
		return Errorf(KindNoVariant, "MongoDB top 仅支持直连 mongod")
	}
	data, err := mongoReply(ctx, client, database, mongoCommand(r, call.rowLimit(), localOps))
	if errors.Is(err, ErrOutputFull) {
		return outputError(t, ctx, s3Truncated(out))
	}
	if err != nil {
		return mongoFailure(ctx, t, err)
	}
	if version, ok := data["version"].(string); r.Command == "buildInfo" && ok {
		t.responseVersion = version
	}
	return outputError(t, ctx, writeS3JSON(out, t, mongoProjection(r, data), call.rowLimit()))
}

func (mongoDBDriver) Version(ctx context.Context, t *Target) (Detected, error) {
	ctx, cancel := s3Timeout(ctx, t, 5*time.Second)
	defer cancel()
	client, err := openMongoDB(ctx, t)
	if err != nil {
		return Detected{}, err
	}
	defer client.Disconnect(ctx)
	build, err := mongoReply(ctx, client, "admin", mongoCommand(&skilltool.MongoDBRequest{Command: "buildInfo"}, 1, false))
	if err != nil {
		return Detected{}, mongoFailure(ctx, t, err)
	}
	version, _ := build["version"].(string)
	if version == "" {
		return Detected{}, Errorf(KindProtocol, "MongoDB buildInfo 未返回版本")
	}
	detected := Detected{Raw: version, Traits: make(map[string]string)}
	hello, err := mongoReply(ctx, client, "admin", mongoCommand(&skilltool.MongoDBRequest{Command: "hello"}, 1, false))
	if err == nil {
		mode := "standalone"
		if hello["msg"] == "isdbgrid" {
			mode = "mongos"
		} else if hello["setName"] != nil {
			mode = "replica"
		}
		detected.Traits["mode"] = mode
	}
	t.responseVersion = version
	return detected, nil
}

func (d mongoDBDriver) Probe(ctx context.Context, t *Target) (string, error) {
	detected, err := d.Version(ctx, t)
	if err != nil {
		return "", err
	}
	return probeSummary(t, "连接成功", "MongoDB", detected), nil
}
