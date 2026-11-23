package skilltool

import (
	"regexp"
	"strings"
)

// 只允许这条固定投影读取 provider 原串，禁止替换正则、输出列或增加表达式。
const galeraProviderQuery = `SELECT REGEXP_SUBSTR(@@GLOBAL.wsrep_provider_options, 'gcache\\.size = [^;]+') AS gcache_size, ` +
	`REGEXP_SUBSTR(@@GLOBAL.wsrep_provider_options, 'gcs\\.fc_limit = [^;]+') AS fc_limit, ` +
	`REGEXP_SUBSTR(@@GLOBAL.wsrep_provider_options, 'gcs\\.fc_factor = [^;]+') AS fc_factor, ` +
	`REGEXP_SUBSTR(@@GLOBAL.wsrep_provider_options, 'evs\\.suspect_timeout = [^;]+') AS evs_suspect, ` +
	`REGEXP_SUBSTR(@@GLOBAL.wsrep_provider_options, 'evs\\.inactive_timeout = [^;]+') AS evs_inactive, ` +
	`REGEXP_SUBSTR(@@GLOBAL.wsrep_provider_options, 'evs\\.auto_evict = [^;]+') AS evs_auto_evict, ` +
	`REGEXP_SUBSTR(@@GLOBAL.wsrep_provider_options, 'pc\\.weight = [^;]+') AS pc_weight, ` +
	`REGEXP_SUBSTR(@@GLOBAL.wsrep_provider_options, 'pc\\.ignore_quorum = [^;]+') AS pc_ignore_quorum, ` +
	`REGEXP_SUBSTR(@@GLOBAL.wsrep_provider_options, 'socket\\.ssl = [^;]+') AS socket_ssl, ` +
	`REGEXP_SUBSTR(@@GLOBAL.wsrep_provider_options, 'repl\\.max_ws_size = [^;]+') AS max_ws_size`

var mysqlVariableView = sqlWordSet("GLOBAL_VARIABLES SESSION_VARIABLES SYSTEM_VARIABLES VARIABLES_BY_THREAD VARIABLES_INFO PERSISTED_VARIABLES")

var mysqlVariableProjection = regexp.MustCompile(`(?i)^SELECT VARIABLE_NAME, *VARIABLE_VALUE FROM (?:INFORMATION_SCHEMA|PERFORMANCE_SCHEMA)\.(?:GLOBAL_VARIABLES|SESSION_VARIABLES) WHERE VARIABLE_NAME (?:IN *\(('[_a-z0-9]+'(?:, *'[_a-z0-9]+')*)\)|= ('[_a-z0-9]+'))(?: ORDER BY VARIABLE_NAME)?(?: LIMIT [0-9]+)?$`)

func safeMySQLVariableProjection(statement string) bool {
	query := mysqlVariableProjection.FindStringSubmatch(strings.Join(strings.Fields(statement), " "))
	if query == nil {
		return false
	}
	for _, name := range strings.Split(query[1]+query[2], ",") {
		if ExcludedGaleraVariable(strings.Trim(strings.TrimSpace(name), "'")) {
			return false
		}
	}
	return true
}

func disallowedGaleraShow(statement string) bool {
	words := strings.Fields(strings.TrimSuffix(strings.TrimSpace(statement), ";"))
	if len(words) < 4 || !strings.EqualFold(words[len(words)-2], "LIKE") {
		return false
	}
	name := strings.ToLower(strings.Trim(words[len(words)-1], "'"))
	return ExcludedGaleraVariable(name) || strings.HasPrefix(name, "wsrep") && strings.Contains(name, "%")
}

// ExcludedGaleraVariable 检查凭据、provider 原串和只用于启动或传输的路径设置。
func ExcludedGaleraVariable(name string) bool {
	name = strings.ToLower(name)
	switch name {
	case "wsrep_provider_options", "wsrep_sst_auth", "wsrep_provider_gcache_dir", "wsrep_provider_base_dir",
		"wsrep_data_home_dir", "wsrep_status_file", "wsrep_notify_cmd", "wsrep_provider_ist_recv_addr":
		return true
	}
	return strings.HasPrefix(name, "wsrep_provider_socket_ssl_")
}
