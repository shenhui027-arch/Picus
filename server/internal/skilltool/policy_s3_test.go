package skilltool

import (
	"strings"
	"testing"
)

func TestS3SQLWhitelist(t *testing.T) {
	for _, tt := range []struct {
		protocol string
		allowed  []string
		refused  []string
	}{
		{ProtocolSQLServer, sqlServerTemplates[:], []string{
			"SELECT TOP (1) * FROM sys.dm_exec_sessions",
			"SELECT TOP (1) password_hash FROM sys.sql_logins",
			"SELECT TOP (1) name INTO dbo.copy FROM sys.databases",
			"SELECT TOP (1) * FROM sys.fn_xe_file_target_read_file('x',NULL,NULL,NULL)",
			"SELECT TOP (1) text FROM sys.dm_exec_sql_text(0x123)",
			"SELECT TOP (1) * FROM msdb.dbo.sysjobsteps",
			"EXEC sp_readerrorlog", "WAITFOR DELAY '00:00:01'",
			SQLServerVersionSQL + "; SELECT TOP (1) 1",
		}},
		{ProtocolOracle, oracleTemplates[:], []string{
			"BEGIN DBMS_LOCK.SLEEP(1); END;",
			"SELECT password FROM SYS.DBA_USERS FETCH FIRST 1 ROWS ONLY",
			"SELECT SQL_FULLTEXT FROM SYS.V_$SQLSTATS FETCH FIRST 1 ROWS ONLY",
			"SELECT VALUE FROM SYS.V_$PARAMETER WHERE NAME='wallet_root' FETCH FIRST 1 ROWS ONLY",
			"SELECT DBMS_RANDOM.VALUE FROM SYS.DUAL FETCH FIRST 1 ROWS ONLY",
			OracleVersionSQL + " FOR UPDATE",
		}},
	} {
		for _, query := range tt.allowed {
			request := Request{SQL: &SQLRequest{Statement: query}}
			if strings.Contains(query, "sys.dm_exec_sql_text(") {
				if CheckOperationRequest(tt.protocol, request) == nil {
					t.Error("默认放行了 SQL Server 文本投影")
				}
				request.SQL.IncludeSensitiveText = "true"
			}
			if v := CheckOperationRequest(tt.protocol, request); v != nil {
				t.Errorf("%s 的目录 SELECT 被拒绝：%s", tt.protocol, v.Reason)
			}
			request.SQL.Statement = "/* hint */ " + query
			if CheckRequest(tt.protocol, request) == nil {
				t.Errorf("%s 放行了注释", tt.protocol)
			}
		}
		for _, query := range tt.refused {
			if CheckRequest(tt.protocol, Request{SQL: &SQLRequest{Statement: query}}) == nil {
				t.Errorf("%s 放行了 %q", tt.protocol, query)
			}
		}
	}
	template := sqlServerTemplates[1]
	smaller := strings.Replace(template, "SELECT TOP (30)", "select top (2)", 1)
	expanded := strings.Replace(template, "SELECT TOP (30)", "SELECT TOP (31)", 1)
	if actual, v := S3SQLStatement(ProtocolSQLServer, &SQLRequest{Statement: smaller}); v != nil ||
		!strings.HasPrefix(actual, "SELECT TOP (2)") {
		t.Fatalf("未按目录形状改写 TOP：%q, %v", actual, v)
	}
	if _, v := S3SQLStatement(ProtocolSQLServer, &SQLRequest{Statement: expanded}); v == nil {
		t.Fatal("扩大了目录上限")
	}
}

func TestS3DiagnosticWhitelist(t *testing.T) {
	for _, tt := range []struct {
		protocol string
		values   map[string]string
		allowed  bool
	}{
		{ProtocolSQLServer, map[string]string{"template": "blocked_requests", "rows": "10"}, true},
		{ProtocolOracle, map[string]string{"template": "parameters", "rows": "2"}, true},
		{ProtocolOracle, map[string]string{"template": "private_tables"}, false},
		{ProtocolMongoDB, map[string]string{"command": "hello"}, true},
		{ProtocolMongoDB, map[string]string{"command": "serverStatus", "section": "workload"}, true},
		{ProtocolMongoDB, map[string]string{"command": "find"}, false},
		{ProtocolMongoDB, map[string]string{"command": "getParameter", "parameter": "*"}, false},
		{ProtocolMongoDB, map[string]string{"command": "currentOp", "seconds": "99999"}, false},
		{ProtocolMongoDB, map[string]string{"command": "serverStatus", "section": "repl"}, true},
		{ProtocolMongoDB, map[string]string{"command": "serverStatus", "section": "unknown"}, false},
		{ProtocolEtcd, map[string]string{"method": "GET", "path": "/health"}, true},
		{ProtocolEtcd, map[string]string{"method": "POST", "path": "/v3/maintenance/alarm", "body": "{\"action\":\"GET\"}"}, true},
		{ProtocolEtcd, map[string]string{"method": "POST", "path": "/v3/maintenance/alarm", "body": "{\"action\":\"DEACTIVATE\"}"}, false},
		{ProtocolEtcd, map[string]string{"method": "POST", "path": "/v3/maintenance/alarm", "body": "{\"action\":\"GET\",\"action\":\"GET\"}"}, false},
		{ProtocolEtcd, map[string]string{"method": "POST", "path": "/v3/kv/range"}, false},
		{ProtocolEtcd, map[string]string{"method": "POST", "path": "/v3/maintenance/snapshot"}, false},
		{ProtocolEtcd, map[string]string{"method": "GET", "path": "/%68ealth"}, false},
		{ProtocolRocketMQ, map[string]string{"code": "202", "ext_fields": "topic=it-orders"}, true},
		{ProtocolRocketMQ, map[string]string{"code": "15", "ext_fields": "topic=it-orders"}, false},
		{ProtocolRocketMQ, map[string]string{"code": "11"}, false},
		{ProtocolRocketMQ, map[string]string{"code": "202", "ext_fields": "topic=it-orders&extra=1"}, false},
		{ProtocolRocketMQ, map[string]string{"code": "202", "ext_fields": "topic=it-orders&topic=other"}, false},
		{ProtocolRocketMQ, map[string]string{"code": "307", "include_expensive": "true", "ext_fields": "consumerGroup=it-group&clientId=it-client&jstackEnable=true"}, false},
		{ProtocolRocketMQ, map[string]string{"code": "201"}, false},
		{ProtocolRocketMQ, map[string]string{"code": "201", "include_expensive": "true"}, true},
	} {
		request, err := DiagnosticRequest(tt.protocol, tt.values)
		allowed := err == nil && CheckRequest(tt.protocol, request) == nil
		if allowed != tt.allowed {
			t.Errorf("%s %v：得到 allowed=%v", tt.protocol, tt.values, allowed)
		}
	}
}

func TestS3VersionRanges(t *testing.T) {
	for _, tt := range []struct {
		component, raw, versions string
		want                     bool
	}{
		{"sqlserver", "15.0.4510.2", ">=15.0 <16", true},
		{"sqlserver", "16.0.4315.2", ">=15.0 <16", false},
		{"oracle", "23.26.4.0.0", ">=21 <22 || >=23 <24", true},
		{"oracle", "19.3.0.0.0", ">=21 <22 || >=23 <24", false},
		{"mongodb", "4.4.29", ">=4.4 <8", true},
		{"mongodb", "7.0.20", ">=4.4 <8", true},
		{"etcd", "3.5.17", ">=3.4 <3.6", true},
		{"etcd", "3.6.0", ">=3.4 <3.6", false},
		{"rocketmq", "407", ">=5.3.1", false},
		{"rocketmq", "475", ">=5.3.1", true},
		{"rocketmq", "V5_3_1", ">=5.3.1", true},
		{"rocketmq", "999", ">=5.3.1", false},
	} {
		v, ok := DetectedVersion(tt.component, tt.raw, nil)
		if got := ok && v.Matches(tt.versions); got != tt.want {
			t.Errorf("%s %s %s：得到 %v", tt.component, tt.raw, tt.versions, got)
		}
	}
}
