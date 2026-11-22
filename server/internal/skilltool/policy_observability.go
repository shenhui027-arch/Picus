package skilltool

import (
	"encoding/json"
	"io"
	"slices"
	"strconv"
	"strings"
)

const (
	dockerStatus = "^(created|restarting|running|removing|paused|exited|dead)$"
	dockerHealth = "^(starting|healthy|unhealthy|none)$"
)

func checkDockerQuery(route string, query map[string]string) *Violation {
	refuse := func(field, reason string) *Violation {
		return refuseRequest("http.path", "http.query."+field, reason)
	}
	switch route {
	case "/containers/json":
		if raw := query["filters"]; raw != "" {
			if query["status"] != "" || query["health"] != "" || !validDockerFilters(raw) {
				return refuse("filters", "filters 必须是只含 status、health 或 name 的 JSON 对象")
			}
		}
	case "/containers/{id}/logs":
		if stream := query["stream"]; stream != "" {
			if query["stdout"] != "" || query["stderr"] != "" {
				return refuse("stream", "stream 不能与 stdout 或 stderr 混用")
			}
		} else if query["stdout"] != "true" && query["stderr"] != "true" {
			return refuse("stdout", "stdout 或 stderr 至少有一个为 true")
		}
	case "/events":
		seconds, _ := strconv.Atoi(query["since"])
		if seconds < -86400 {
			return refuse("since", "事件窗口最多回看 86400 秒")
		}
	}
	return nil
}

func validDockerFilters(raw string) bool {
	decoder := json.NewDecoder(strings.NewReader(raw))
	first, err := decoder.Token()
	if err != nil || first != json.Delim('{') {
		return false
	}
	seen := make(map[string]bool)
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		pattern := map[string]string{"status": dockerStatus, "health": dockerHealth, "name": httpIdentifier}[key]
		if err != nil || !ok || pattern == "" || seen[key] {
			return false
		}
		seen[key] = true
		var values []string
		if err := decoder.Decode(&values); err != nil || len(values) != 1 || !matchHTTPPattern(pattern, values[0]) {
			return false
		}
	}
	_, err = decoder.Token()
	return err == nil && len(seen) != 0 && decoder.Decode(new(any)) == io.EOF
}

func checkLokiQuery(route string, query map[string]string) *Violation {
	if route == "/loki/api/v1/index/stats" || route == "/loki/api/v1/index/volume" {
		start, _ := strconv.Atoi(query["start"])
		end, _ := strconv.Atoi(query["end"])
		if start <= end {
			return refuseRequest("http.path", "http.query.start", "start 的距今秒数必须大于 end")
		}
	}
	return nil
}

func checkKeepalivedRequest(r *KeepalivedRequest) *Violation {
	switch r.Type {
	case "process", "vip", "config":
		if r.Lines == "" && r.Filter == "" {
			return nil
		}
	case "log":
		if matchHTTPPattern(httpLimit200, r.Lines) && slices.Contains([]string{"all", "state", "errors"}, r.Filter) {
			return nil
		}
	}
	return refuseRequest("keepalived.request", "keepalived", "只支持 process、vip、config 或带 1–200 行及 all/state/errors 筛选的 log")
}
