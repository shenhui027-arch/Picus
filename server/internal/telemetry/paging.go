package telemetry

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"time"
)

type pageCursor[T any] struct {
	Position T      `json:"p"`
	Scope    string `json:"q"`
	StartNs  int64  `json:"a"`
}

func invalidCursor() error {
	return badRequest("telemetry.invalid_cursor", "翻页标记无效，请从第一页重新查询")
}

func readPageCursor[T any](r *http.Request, tr *timeRange, store source, query, status string) (pageCursor[T], error) {
	q := r.URL.Query()
	var start, end string
	if q.Get("start") != "" {
		start = nanos(tr.start)
	}
	if q.Get("end") != "" {
		end = nanos(tr.end)
	}
	scope, _ := json.Marshal([]string{store.name, query, status, start, end})
	hash := sha256.Sum256(scope)
	key := base64.RawURLEncoding.EncodeToString(hash[:])
	if q.Get("cursor") == "" {
		return pageCursor[T]{Scope: key, StartNs: tr.start.UnixNano()}, nil
	}
	var cursor pageCursor[T]
	if err := decodeCursor(q.Get("cursor"), &cursor); err != nil {
		return cursor, err
	}
	if cursor.Scope != key {
		return cursor, invalidCursor()
	}
	if start == "" {
		// Keep the lower bound of the first page when start defaults to a relative time.
		tr.start = time.Unix(0, cursor.StartNs)
		if !tr.start.Before(tr.end) || tr.end.Sub(tr.start) > maxRangeSpan {
			return cursor, invalidCursor()
		}
	}
	return cursor, nil
}
