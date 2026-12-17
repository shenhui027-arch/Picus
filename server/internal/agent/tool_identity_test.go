package agent

import (
	"picus/internal/llm"
	"testing"
)

func TestToolIDsPreserveReservedIDsAndDisambiguateDuplicates(t *testing.T) {
	in := []llm.ToolCall{{ID: "x"}, {ID: "x"}, {ID: "call_3_2"}, {}, {ID: "call_3_4"}}
	out := withIDs(in, 3)
	used := map[string]bool{}
	for i, call := range out {
		if call.ID == "" || used[call.ID] {
			t.Fatalf("ambiguous id at %d", i)
		}
		used[call.ID] = true
	}
	if out[0].ID != "x" || out[2].ID != "call_3_2" || out[4].ID != "call_3_4" || in[1].ID != "x" || in[3].ID != "" {
		t.Fatal("rewrote a reserved ID or input")
	}
}
