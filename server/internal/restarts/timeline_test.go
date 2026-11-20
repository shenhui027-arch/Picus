package restarts

import (
	"encoding/json"
	"testing"
	"time"

	"picus/internal/edgeproto"
	"picus/internal/incidents"
)

// The lines a restart writes on an incident's timeline reach the model word for word as before they
// had codes, also when read back from the database (numbers as float64).
func TestTimelineLinesAreTheOldWording(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	down := time.Date(2026, 11, 20, 10, 0, 0, 0, loc)
	code := 137
	line := func(in incidents.NewIncident) string {
		raw, _ := json.Marshal(in.TimelineParams)
		var params map[string]any
		_ = json.Unmarshal(raw, &params)
		return incidents.TimelineEntry{Code: in.TimelineCode, Params: params}.Line()
	}
	got := line(incidentFor(Record{Name: "api", DownAt: &down, Reason: edgeproto.ReasonOOMKill, ExitCode: &code, Signal: "SIGKILL"}, false, 0, 0, loc))
	if want := "2026-11-20 10:00:00 → 未拉起，内存不足被杀（OOM），退出码 137，信号 SIGKILL"; got != want {
		t.Errorf("recorded: %q, want %q", got, want)
	}
	if got := line(incidentFor(Record{Name: "api", Reason: "from_a_newer_edge"}, false, 0, 0, loc)); got != "未知 → 未拉起，未知" {
		t.Errorf("unknown: %q", got)
	}
	for minutes, want := range map[float64]string{12: "对象已连续稳定运行 12 分，事件自动恢复", 125: "对象已连续稳定运行 2 小时 5 分，事件自动恢复"} {
		if got := (incidents.TimelineEntry{Code: TimelineRestartStable, Params: map[string]any{"minutes": minutes}}).Line(); got != want {
			t.Errorf("stable %v: %q, want %q", minutes, got, want)
		}
	}
}
