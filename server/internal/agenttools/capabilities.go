package agenttools

import (
	"context"
	"encoding/json"
	"maps"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/telemetry"
)

// Activate the metric dialect catalog before constructing this tool's description (see cmd/picus/startup_order_test.go).
func (t *toolset) getMetricCapabilities() agent.Tool {
	return tool("get_metric_capabilities", "指标", []string{"Prometheus", "VictoriaMetrics", "指标发现", "metrics"},
		brief("写 PromQL 前查看指标口径、标签名和设备选择器，确认主机、容器、Pod、进程有哪些指标。"),
		"查看当前指标数据源的探测结果。主机看 "+strings.Join(telemetry.DialectDisplays(telemetry.ObjectHost), " 和 ")+
			"，容器看 "+strings.Join(telemetry.DialectDisplays(telemetry.ObjectContainer), " 和 ")+" 或 kubelet，"+
			"Pod 与工作负载看 "+strings.Join(telemetry.DialectDisplays(telemetry.ObjectPod), " 和 ")+
			"，进程看 "+strings.Join(telemetry.DialectDisplays(telemetry.ObjectProcess), " 和 ")+" 和 systemd 单元指标。"+
			"写 PromQL 前先调用本工具获取实际可用的指标名和标签名。给出 device（设备名或设备 ID 字符串）时，也会返回设备绑定和示例选择器。",
		`{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "device": {"type": "string", "description": "可选，设备名或设备 ID 字符串。"}
  }
}`, func(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
			var args struct {
				Device string `json:"device"`
			}
			if err := decodeArgs(raw, &args); err != nil {
				return agent.ToolResult{}, err
			}
			var caps telemetry.Capabilities
			if err := t.get(ctx, user, "/api/v1/telemetry/capabilities", nil, &caps); err != nil {
				return agent.ToolResult{}, err
			}
			out := struct {
				Source      string                 `json:"source"`
				ProbedAt    time.Time              `json:"probed_at"`
				Objects     []map[string]any       `json:"objects"`
				Binding     *telemetry.HostBinding `json:"binding,omitempty"`
				Selector    string                 `json:"selector,omitempty"`
				Conclusions []string               `json:"conclusions,omitempty"`
			}{Source: caps.Source, ProbedAt: caps.ProbedAt, Objects: make([]map[string]any, 0, len(caps.Objects))}

			if caps.Error != "" {
				out.Conclusions = append(out.Conclusions, "指标能力探测失败："+caps.Error)
			}
			if caps.DevicesErrorCode != "" {
				out.Conclusions = append(out.Conclusions, telemetry.CapabilityText(caps.DevicesErrorCode, nil))
			}
			objectNames := map[string]string{
				telemetry.ObjectHost: "主机", telemetry.ObjectContainer: "容器",
				telemetry.ObjectPod: "Pod", telemetry.ObjectProcess: "进程",
			}
			for _, obj := range caps.Objects {
				labels := obj.Labels
				if labels == nil {
					labels = map[string]string{}
				}
				series := []string{}
				for _, s := range obj.Series {
					if s.Present {
						series = append(series, s.Name)
					}
				}
				item := map[string]any{
					"object": obj.Object, "status": obj.Status, "schema": obj.Schema, "labels": labels,
					"series": series, "unavailable_count": len(obj.Series) - len(series),
				}
				for _, schemaLabels := range obj.LabelsBySchema {
					if !maps.Equal(schemaLabels, labels) {
						item["labels_by_schema"] = obj.LabelsBySchema
						break
					}
				}
				if obj.ReasonCode != "" {
					item["reason"] = telemetry.CapabilityText(obj.ReasonCode, obj.ReasonParams)
				}
				out.Objects = append(out.Objects, item)
				if obj.Status == "absent" {
					out.Conclusions = append(out.Conclusions, "在最近 15 分钟、按 Picus 的通行指标清单，该环境的指标数据源里没有"+objectNames[obj.Object]+"类指标")
				}
			}

			if device := strings.TrimSpace(args.Device); device != "" && caps.DevicesErrorCode == "" {
				id, idErr := strconv.ParseInt(device, 10, 64)
				var byName *telemetry.HostBinding
				nameMatches := 0
				for i := range caps.Hosts {
					h := &caps.Hosts[i]
					if idErr == nil && h.DeviceID == id {
						out.Binding = h
						break
					}
					if strings.EqualFold(h.Device, device) {
						byName = h
						nameMatches++
					}
				}
				if out.Binding == nil {
					switch nameMatches {
					case 0:
						out.Conclusions = append(out.Conclusions, "设备绑定列表里没有这台设备："+device)
					case 1:
						out.Binding = byName
					default:
						out.Conclusions = append(out.Conclusions, "有多台设备叫 "+device+"，请用设备 ID")
					}
				}
				if out.Binding != nil {
					switch out.Binding.State {
					case "bound":
						out.Selector = "{" + out.Binding.Label + "=" + strconv.Quote(out.Binding.Value) + "}"
						pattern := telemetry.HostSeriesPattern(out.Binding.Schema)
						if pattern == "" {
							pattern = strings.Join(telemetry.HostSeriesPatterns(), " 或 ")
						}
						out.Conclusions = append(out.Conclusions, "这个选择器适用于主机类序列（"+pattern+"）；容器、进程等其他导出器的 instance 端口不同，不要直接套用")
					case "unmatched":
						out.Conclusions = append(out.Conclusions, "数据源里有主机指标，但对不上这台设备（主机名和 IP 都没匹配到）")
					case "ambiguous":
						out.Conclusions = append(out.Conclusions, "数据源里有多台主机与这台设备的名字相近，无法确定是哪一台")
					case "unknown":
						out.Conclusions = append(out.Conclusions, "主机对应关系这次没有查全，无法判断这台设备有没有指标")
					}
				}
			}

			summary := "已读取指标能力探测结果"
			if len(out.Conclusions) > 0 {
				summary = strings.Join(out.Conclusions, "。")
			}
			return result(out, summary)
		})
}
