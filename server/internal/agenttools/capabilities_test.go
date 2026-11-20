package agenttools

import "testing"

func TestMetricCapabilitiesDescription(t *testing.T) {
	const want = "查看当前指标数据源的探测结果。主机看 node_exporter 和 OTel hostmetrics，容器看 cAdvisor 或 kubelet，" +
		"Pod 与工作负载看 kube-state-metrics，进程看 process-exporter 和 systemd 单元指标。" +
		"写 PromQL 前先调用本工具获取实际可用的指标名和标签名。给出 device（设备名或设备 ID 字符串）时，也会返回设备绑定和示例选择器。"
	if got := (&toolset{}).getMetricCapabilities().Description; got != want {
		t.Errorf("description = %q\nwant %q", got, want)
	}
}

func TestMetricCapabilitiesReportsUnavailableDevices(t *testing.T) {
	f := newFake(map[string]reply{
		"GET /api/v1/telemetry/capabilities": ok(`{"source":"prom","devices_error_code":"telemetry.capabilities_devices_unavailable","objects":[],"hosts":[]}`),
	})
	_, out := mustRun(t, f, "get_metric_capabilities", `{"device":"web-1"}`)
	if got := asList(t, out["conclusions"]); len(got) != 1 || got[0] != "读取设备列表失败" {
		t.Errorf("conclusions = %v, want [读取设备列表失败]", got)
	}
}
