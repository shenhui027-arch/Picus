package assistant

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"picus/internal/auth"
	"picus/internal/pages"
)

func TestReportSelectionRechecksFixedVersionOnRetry(t *testing.T) {
	loc := pages.BlockLocator{ID: 7, Version: 2, Key: "p99"}
	ref := uiSelection{Kind: "report", Report: &loc}
	body := sendRequest{Selections: []uiSelection{ref, ref}}
	stored, err := body.attachment(nil, nil)
	if err != nil || len(stored.References) != 1 {
		t.Fatalf("attachment: %+v %v", stored, err)
	}
	raw, _ := json.Marshal(stored)
	if strings.Contains(string(raw), "380") {
		t.Fatal("stored an authorized snapshot")
	}
	user := auth.User{ID: 42, Role: "admin"}
	current := turn{conversation: Conversation{RoleCap: "viewer"}, user: Message{references: stored.References}}
	load := func(reader auth.User, id, version int64) (pages.BlockLookup, error) {
		if id != 7 || version != 2 || reader.ID != user.ID || reader.Role != "viewer" {
			t.Fatal("wrong coordinates or conversation permissions")
		}
		return func(key string, _ pages.BlockSlice) (any, bool) {
			return map[string]any{"latency_ms": 380}, key == "p99"
		}, nil
	}
	if err := current.resolveReportSelections(user, load); err != nil || !strings.Contains(string(stored.References[0].Data), "380") {
		t.Fatalf("resolve: %s, %v", stored.References[0].Data, err)
	}
	var retry storedContext
	if err := json.Unmarshal(raw, &retry); err != nil {
		t.Fatal(err)
	}
	current.user.references = retry.References
	current.conversation.RoleCap = ""
	user.Role = "viewer"
	if err := current.resolveReportSelections(user, func(reader auth.User, _, _ int64) (pages.BlockLookup, error) {
		if reader.ID != user.ID || reader.Role != "viewer" {
			t.Fatal("retry ignored a role change")
		}
		return nil, nil
	}); !errors.Is(err, errSelectionInvalid) {
		t.Fatal("revoked report accepted", err)
	}
	for _, bad := range []uiSelection{{Kind: "report", Report: &pages.BlockLocator{ID: 7, Key: "p99"}}, {Kind: "report", Report: &loc, Page: &pageSnapshot{}}, {Kind: "page", Report: &loc}, {Kind: "report", Report: &loc, Rows: rowIndices{0}}} {
		if bad.valid() {
			t.Errorf("accepted %+v", bad)
		}
	}
}
