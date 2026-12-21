package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"picus/internal/auth"
	"picus/internal/httpapi"
)

// UsePageReads receives a separate in-process ReadOnly router. No page chooses
// an HTTP method, path, expression or arbitrary set of query parameters.
func (m *Module) UsePageReads(api http.Handler) { m.pageReads = api }

const maxPageReads = 8

type pageChecks struct {
	ctx     context.Context
	api     http.Handler
	left    int
	denied  bool
	calls   map[[2]string]*selectedCall
	mapTime *time.Time
	traces  map[string]*selectedTrace
	trends  map[string]*selectedTrend
}

// Only recheck the current request after committing the conversation lock.
// A retry rebuilds this projection under the caller's current permissions.
// History, compaction and the exported message keep the original masked hint.
func (m *Module) pageSelectionPrefix(ctx context.Context, user auth.User, msg Message, fallback *pageContext) string {
	if m.pageReads == nil || !slices.ContainsFunc(msg.references, func(item selectionEvidence) bool { return item.Ref.Page != nil }) {
		return msg.contextPrefix(fallback)
	}
	ctx, cancel := context.WithTimeout(httpapi.WithUser(ctx, user), 4*time.Second)
	defer cancel()
	checks := pageChecks{ctx: ctx, api: m.pageReads, left: maxPageReads,
		traces: make(map[string]*selectedTrace), trends: make(map[string]*selectedTrend)}
	msg.references = slices.Clone(msg.references)
	total := 0
	for _, item := range msg.references {
		total += utf8.RuneCount(item.Data)
	}
	for i, item := range msg.references {
		if item.Ref.Page == nil {
			continue
		}
		if user.ID <= 0 || !user.Can("viewer") || user.MustChangePassword || checks.denied {
			msg.references[i].Data = nil
			continue
		}
		var p pageSnapshot
		if json.Unmarshal(item.Data, &p) != nil || p.Source != item.Ref.Page.Source || p.Scope != item.Ref.Page.Scope {
			continue
		}
		source, result := checks.read(p)
		if checks.denied {
			msg.references[i].Data = nil
			continue
		}
		if result == nil {
			continue
		}
		// The typed browser snapshot cannot carry a checked_at field. On success
		// replace the entire hint, including client labels, values and filters.
		raw, err := selectionJSON(map[string]any{"checked_at": time.Now().UTC(), "source": source, "result": result})
		if err != nil {
			continue
		}
		data := json.RawMessage(redactString(string(raw)))
		next := total - utf8.RuneCount(item.Data) + utf8.RuneCount(data)
		if json.Valid(data) && next <= maxAttachedChars && utf8.RuneCount(data) <= maxSelectionChars {
			msg.references[i].Data, total = data, next
		}
	}
	return msg.contextPrefix(fallback)
}

func (c *pageChecks) read(p pageSnapshot) (string, any) {
	tracePage := p.Scope == "/explore" || p.Scope == "/traces"
	switch {
	case p.Source == "topology:call" && p.Scope == "/topology":
		return "topology.map", c.call(p)
	case p.Source == "traces:request" && tracePage:
		return "telemetry.traces", c.requests(p, false)
	case tracePage && (p.Source == "trace-scatter" || strings.HasPrefix(p.Source, "trace-scatter:")):
		// Older range picks appended a React instance ID. Only sample IDs are read.
		return "telemetry.traces", c.requests(p, true)
	case strings.HasPrefix(p.Source, "service-errors:") && (p.Scope == "/services" || p.Scope == "/observe" || p.Scope == "/"):
		return "telemetry.services.error_rate", c.trend(p)
	}
	return "", nil
}

func (c *pageChecks) get(path string, into any) bool {
	if c.left == 0 || c.ctx.Err() != nil || c.denied {
		return false
	}
	c.left--
	req, err := http.NewRequestWithContext(c.ctx, http.MethodGet, path, nil)
	if err != nil {
		return false
	}
	rec := httptest.NewRecorder()
	c.api.ServeHTTP(rec, req)
	c.denied = rec.Code == http.StatusUnauthorized || rec.Code == http.StatusForbidden
	return rec.Code == http.StatusOK && c.ctx.Err() == nil && rec.Body.Len() <= 8<<20 && json.Unmarshal(rec.Body.Bytes(), into) == nil
}
