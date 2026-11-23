package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/edgeproto"
)

// TCPInfo is a live caller-side snapshot. Construct one tool for each investigation,
// so parallel calls (including delegated work) share the same allowance.
func TCPInfo(api http.Handler) agent.Tool {
	var calls atomic.Uint32
	t := &toolset{api: api}
	return tool("get_tcp_info",
		brief("怀疑传输延迟时，读取调用端 Edge 上既有 TCP 连接的 RTT、重传和同机对照。"),
		"在调用方所在 Edge 的当前网络命名空间读取发往指定 IP 和端口的已建立 TCP 连接。只读快照，不发探测包。"+
			"每次最多列出 20 条样本，matched 是读到 TCP_INFO 的匹配连接数。other_destination_rtt 汇总同机同地址族、不同远端 IP 的连接 RTT，只有范围和样本数，不能代替同一端点的历史基线。"+
			"RTT 单位为微秒，total_retrans 是单连接累计值。observed_at 是本次采样时间，不是故障历史。"+
			"没有数据、scan_limited 或调用端位于另一网络命名空间时，都不能据此判定路径正常。每轮调查最多调用 3 次。",
		`{
  "type": "object",
  "additionalProperties": false,
  "required": ["host", "remote"],
  "properties": {
    "host": {"type": "string", "description": "调用方设备名或主机名，精确匹配。"},
    "remote": {"type": "string", "description": "实际远端 IP 和端口，例如 192.0.2.8:443 或 [2001:db8::8]:443，不填 DNS 名。"}
  }
}`, func(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
			var a struct {
				Host   string `json:"host"`
				Remote string `json:"remote"`
			}
			if err := decodeArgs(raw, &a); err != nil {
				return agent.ToolResult{}, err
			}
			a.Host, a.Remote = strings.TrimSpace(a.Host), strings.TrimSpace(a.Remote)
			if a.Host == "" || len(a.Host) > 255 || a.Remote == "" || len(a.Remote) > 64 {
				return agent.ToolResult{}, userError("请指定调用端主机名和远端 IP:端口")
			}
			if calls.Add(1) > 3 {
				return agent.ToolResult{}, userError("这轮调查的 TCP_INFO 快照已达 3 次上限")
			}
			out := struct {
				Host string `json:"host"`
				edgeproto.TCPInfoSnapshot
			}{Host: a.Host}
			if err := t.get(ctx, user, "/api/v1/devices/tcp-info", url.Values{"host": {a.Host}, "remote": {a.Remote}}, &out.TCPInfoSnapshot); err != nil {
				return agent.ToolResult{}, err
			}
			res, err := result(out, fmt.Sprintf("TCP_INFO：%s 到 %s 读到 %d 条连接的样本", a.Host, out.Remote, out.Matched))
			if out.Matched == 0 {
				res.Observation = agent.ObservationNoData
			}
			return res, err
		})
}
