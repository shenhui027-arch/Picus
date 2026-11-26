package rca

import "testing"

// MinValue (the anomaly pack's absolute_min) keeps an upward deviation that stays below the floor
// from counting; zero changes nothing.
func TestDetectOnsetMinValue(t *testing.T) {
	t.Skip("TODO(codex)")
	// TODO(codex): 构造 30 分钟逐分钟的延迟序列，前 20 分钟 0.05s，后 10 分钟 0.15s：
	//   MinValue=0 时 Status==StatusAnomalous；MinValue=0.2 时 StatusNormal；down 方向的序列不受 MinValue 影响。
	//   错误率用 DetectErrorRateOnset 同样各测一例。
}
