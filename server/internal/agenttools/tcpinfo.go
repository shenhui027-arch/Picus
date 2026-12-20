package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/devices"
	"picus/internal/edgeproto"
)

// TCPInfoLimit is shared by the coordinator, delegates and the coverage check.
const TCPInfoLimit = 3

func (t *toolset) tcpInfo(replay replayAnswer) agent.Tool {
	const name = "get_tcp_info"
	var calls atomic.Uint32
	return tool(name, "网络", []string{"连接状态", "网络延迟", "TCP", "RTT", "retransmission"},
		brief("怀疑传输延迟时，读取 Edge 上既有 TCP 连接的 RTT 和重传。"),
		"在 Edge 的当前网络命名空间读取已建立的 TCP 连接。调用端可按 remote 匹配；服务端可按 local_port 匹配监听端口下的已建立连接，样本含双方地址。两个条件同时指定时取交集。只读快照，不发探测包。"+
			"每次最多列出 20 条样本，matched 是读到 TCP_INFO 的匹配连接数。other_destination_rtt 汇总同机同地址族、不同远端 IP 的连接 RTT，只有范围和样本数，不能代替同一端点的历史基线。"+
			"未命中远端时可能返回 same_remote_port_candidates（最多 5 条同对端端口连接）与 rtt_outlier（同地址族的 RTT 异常线索）。按相对连接最小 RTT 的增量、再按当前 RTT 排序。用两端地址与已确认的服务或代理映射核对候选；候选不能直接归因。调用端不可见时，请在代理或服务端用实际监听 local_port 取样。"+
			"RTT 单位为微秒，total_retrans 是单连接累计值。observed_at 是本次采样时间，不是故障历史。"+
			"没有数据、scan_limited 或实际端点位于另一网络命名空间时，都不能据此判定路径正常。每轮调查最多调用 3 次。",
		`{
  "type": "object",
  "additionalProperties": false,
  "required": ["host"],
  "anyOf": [{"required": ["remote"]}, {"required": ["local_port"]}],
  "properties": {
    "host": {"type": "string", "description": "设备名、主机名或 device:<id>，精确匹配。"},
    "remote": {"type": "string", "description": "实际远端 IP 和端口，例如 192.0.2.8:443 或 [2001:db8::8]:443，不填 DNS 名。"},
    "local_port": {"type": "integer", "minimum": 1, "maximum": 65535, "description": "本机端口，例如服务监听的 443。"}
  }
}`, func(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
			var a struct {
				Host      string  `json:"host"`
				Remote    string  `json:"remote"`
				LocalPort *uint16 `json:"local_port"`
			}
			if err := decodeArgs(raw, &a); err != nil {
				return agent.ToolResult{}, err
			}
			a.Host, a.Remote = strings.TrimSpace(a.Host), strings.TrimSpace(a.Remote)
			if a.Host == "" || len(a.Host) > 255 || len(a.Remote) > 64 || (a.LocalPort == nil && a.Remote == "") || (a.LocalPort != nil && *a.LocalPort == 0) {
				return agent.ToolResult{}, userError("请指定主机名和远端 IP:端口或本机端口")
			}
			if calls.Add(1) > TCPInfoLimit {
				return agent.ToolResult{}, userError("这轮调查的 TCP_INFO 快照已达 3 次上限")
			}
			if replay != nil {
				return replay(name)(ctx, user, raw)
			}
			out := struct {
				Host   string           `json:"host"`
				Device devices.ToolHost `json:"device"`
				edgeproto.TCPInfoSnapshot
			}{Host: a.Host}
			q := url.Values{"host": {a.Host}, "remote": {a.Remote}}
			if a.LocalPort != nil {
				q.Set("local_port", strconv.Itoa(int(*a.LocalPort)))
			}
			reply := struct {
				Device   *devices.ToolHost          `json:"device"`
				Snapshot *edgeproto.TCPInfoSnapshot `json:"snapshot"`
			}{Device: &out.Device, Snapshot: &out.TCPInfoSnapshot}
			if err := t.get(ctx, user, "/api/v1/devices/tcp-info", q, &reply); err != nil {
				return agent.ToolResult{}, err
			}
			scope := "到 " + out.Remote
			if out.LocalPort != 0 {
				scope = fmt.Sprintf("本机端口 %d", out.LocalPort)
				if out.Remote != "" {
					scope += " 到 " + out.Remote
				}
			}
			summary := fmt.Sprintf("TCP_INFO：%s %s 读到 %d 条连接的样本", a.Host, scope, out.Matched)
			if out.Matched == 0 && (out.RTTOutlier != nil || len(out.SameRemotePort) > 0) {
				summary += "，另有待按端口和运行形态核对的候选"
			}
			res, err := result(out, summary)
			if out.Matched == 0 {
				res.Observation = agent.ObservationNoData
			}
			return res, err
		})
}
