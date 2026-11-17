package assistant

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"picus/internal/llm/llmtest"
)

// The user may add to a reply while it is written; what the run never took comes back as a notice,
// and once the reply is over there is nothing to add to.
func TestSteerAReplyInProgress(t *testing.T) {
	setup(t)
	testModels.set(llmtest.NewScripted(func() llmtest.Step {
		step := llmtest.Hang()
		step.Chunks = []string{"写到一半"}
		return step
	}()))
	conv := newConversation(t, "alice")
	defer waitIdle(t)
	response, reader := open(context.Background(), t, "alice", conv.ID, map[string]any{"content": "hi"})
	defer response.Body.Close()
	for e, ok := reader.next(); e.Name != "text"; e, ok = reader.next() {
		if !ok {
			t.Fatal("stream ended before any text")
		}
	}
	base := fmt.Sprintf("/api/v1/assistant/conversations/%d", conv.ID)
	if status, _ := api(t, "bob", "POST", base+"/steer", map[string]string{"content": "看 ledger"}); status != http.StatusNotFound {
		t.Fatalf("bob steers alice's reply: %d", status)
	}
	if status, _ := api(t, "alice", "POST", base+"/steer", map[string]string{"content": "  "}); status != http.StatusBadRequest {
		t.Fatalf("empty note: %d", status)
	}
	if status, raw := api(t, "alice", "POST", base+"/steer", map[string]string{"content": "看 ledger"}); status != http.StatusAccepted {
		t.Fatalf("steer: %d %s", status, raw)
	}
	if status, _ := api(t, "alice", "POST", base+"/stop", nil); status != http.StatusNoContent {
		t.Fatal("stop")
	}
	var unused bool
	for _, e := range reader.all() {
		if e.Name == "notice" && strings.Contains(string(e.Data), "assistant.steer_unused") && strings.Contains(string(e.Data), "看 ledger") {
			unused = true
		}
	}
	if !unused {
		t.Fatal("the note the run never took was not handed back")
	}
	waitIdle(t)
	if status, _ := api(t, "alice", "POST", base+"/steer", map[string]string{"content": "晚了"}); status != http.StatusConflict {
		t.Fatalf("steer with nothing going on: %d", status)
	}
}
