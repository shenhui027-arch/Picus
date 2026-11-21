package rcaeval

import (
	"net/http"
	"sync/atomic"

	"picus/internal/logeval"
)

// Loki wraps logeval's stand-in so a scenario can model an unavailable store.
type Loki struct {
	inner   *logeval.Loki
	down    bool
	refused atomic.Int64
}

func newLoki(lines []logeval.Line, down bool) *Loki {
	return &Loki{inner: logeval.NewLoki(lines, nil), down: down}
}

// Queries is the number of requests served or refused.
func (l *Loki) Queries() int {
	return l.inner.Queries() + int(l.refused.Load())
}

func (l *Loki) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if l.down {
		l.refused.Add(1)
		http.Error(w, "upstream connect error or disconnect/reset before headers. reset reason: connection refused", http.StatusServiceUnavailable)
		return
	}
	l.inner.ServeHTTP(w, r)
}
