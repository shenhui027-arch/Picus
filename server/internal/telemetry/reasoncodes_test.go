package telemetry

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// The agent's tools give the model the reasons word for word as the API used to send them, from
// params as they come over the in-process HTTP call (numbers as float64, lists as []any).
func TestReasonTextIsTheOldWording(t *testing.T) {
	overHTTP := func(c cause) (string, map[string]any) {
		raw, _ := json.Marshal(c)
		var back struct {
			Code   string         `json:"code"`
			Params map[string]any `json:"params"`
		}
		_ = json.Unmarshal(raw, &back)
		return back.Code, back.Params
	}
	_, slow := ownStatus(1, nil, ptr(4.2), ptr(1))
	_, idle := ownStatus(0, nil, nil, nil)
	for _, c := range []struct {
		cause cause
		want  string
	}{
		{errorRateCause(0.125), "错误率 12.5%"},
		{slow, "P99 延迟 4.2 秒"},
		{idle, "最近 5 分钟没有请求"},
		{cause{Code: "downstream_down", Params: map[string]any{"names": []string{"order-api", "pay"}}}, "下游 order-api、pay 故障"},
		{traceStaleness(nil, time.Time{}), "调用链指标已经超过 5 分钟没有更新" + "（Tempo 的 metrics-generator 可能已停止、它到 Prometheus 的写入中断，或所有服务都已长时间没有上报调用链）；请求量、错误率和延迟暂时未知"},
		{stale, "调用链指标缺失或已停止更新"},
	} {
		code, params := overHTTP(c.cause)
		if got := ReasonText(code, params); got != c.want {
			t.Errorf("%s: %q, want %q", code, got, c.want)
		}
	}
	services, components, warnings := ReasonCodes()
	for _, list := range [][]string{services, components, warnings} {
		for _, code := range list {
			if ReasonText(code, nil) == "" {
				t.Errorf("reason code %q has no Chinese text", code)
			}
		}
	}
	for _, code := range CapabilityCodes() {
		if got := CapabilityText(code, nil); got == "" || strings.HasPrefix(got, CapabilityText("", nil)) {
			t.Errorf("capability code %q has no Chinese text of its own", code)
		}
	}
}

func TestCapabilityTextFallback(t *testing.T) {
	const prefix = "无法完成指标能力探测（"
	for _, tc := range []struct {
		code   string
		params map[string]any
		want   string
	}{
		{
			code:   "telemetry.invalid_step",
			params: map[string]any{"source": "Prometheus", "detail": []string{"x", "y"}},
			want:   "无法完成指标能力探测（telemetry.invalid_step：detail=[x y], source=Prometheus）",
		},
		{code: "telemetry.invalid_step", want: "无法完成指标能力探测（telemetry.invalid_step）"},
		{want: "无法完成指标能力探测"},
		{code: strings.Repeat("长", 300), want: prefix + strings.Repeat("长", 299-len([]rune(prefix))) + "…"},
	} {
		if got := CapabilityText(tc.code, tc.params); got != tc.want {
			t.Errorf("CapabilityText(%q, %v) = %q, want %q", tc.code, tc.params, got, tc.want)
		}
	}
}
