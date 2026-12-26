package telemetry

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

const (
	esRecordChanged   = "record_changed"
	esRevisionMissing = "record_revision_missing"
)

type esIndexIDs map[string]string

// Resolve one bounded set for the PIT, never one metadata request per hit.
// Settings can require a separate permission. Without it, searches still work
// but a name alone cannot attest to an index that may have been recreated.
func (m *Module) esIndexIdentities(ctx context.Context, store esStoreResolved, indices []string) esIndexIDs {
	// Do not let an optional metadata lookup consume the search deadline.
	budget := time.Second
	if deadline, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(deadline)/5)
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	var result map[string]struct {
		Settings struct {
			Index struct {
				UUID string `json:"uuid"`
			} `json:"index"`
		} `json:"settings"`
	}
	path := "/" + escapeIndicesPath(indices) + "/_settings/index.uuid"
	if _, _, err := m.esRequestJSON(ctx, store.component, http.MethodGet, path, nil, &result); err != nil {
		return nil
	}
	ids := make(esIndexIDs, len(result))
	for index, data := range result {
		if uuid := data.Settings.Index.UUID; uuid != "" && uuid != "_na_" && indexMatchesAllowlist(index, store.cfg.Indices) {
			ids[index] = uuid
		}
	}
	return ids
}

func esRevisionDigest(value any) string {
	sum := sha256.New()
	if err := json.NewEncoder(sum).Encode(value); err != nil {
		return ""
	}
	return "v1." + base64.RawURLEncoding.EncodeToString(sum.Sum(nil))
}

func (ids esIndexIDs) fingerprint() string {
	if len(ids) == 0 {
		return ""
	}
	return esRevisionDigest(ids)
}

// The original must be identifiable after a restart and after the PIT expires.
// Sort values and mapped fields vary between search and GET. Hash the complete
// source with exact JSON numbers, including fields not shown in the log line.
func (ids esIndexIDs) revision(store esStoreResolved, hit esSearchHit, env string) string {
	uuid := ids[hit.Index]
	if uuid == "" || hit.ID == "" || hit.SeqNo == nil || *hit.SeqNo < 0 || hit.PrimaryTerm <= 0 || hit.Source == nil {
		return ""
	}
	return esRevisionDigest([]any{
		store.kind, store.cfg.Engine, strings.TrimRight(store.component.URL, "/"), env,
		hit.Index, uuid, hit.ID, *hit.SeqNo, hit.PrimaryTerm, hit.Source,
	})
}

func esRevisionProblem(expected, actual string) string {
	if expected == "" || actual == "" {
		return esRevisionMissing
	}
	if expected != actual {
		return esRecordChanged
	}
	return ""
}
