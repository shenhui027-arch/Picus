package knowledge

import (
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

// measure runs f and reports how long it took and how many bytes it allocated.
func measure(f func()) (time.Duration, uint64) {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	started := time.Now()
	f()
	elapsed := time.Since(started)
	runtime.ReadMemStats(&after)
	return elapsed, after.TotalAlloc - before.TotalAlloc
}

const (
	boundedTime  = time.Second
	boundedAlloc = 64 << 20 // quadratic work on the inputs below allocates gigabytes
)

// longIdentifier is an identifier of 200 KB with a separator every other byte.
func longIdentifier() string { return strings.Repeat("a_", 100_000) }

func TestParseQueryIgnoredLongKeywordIsLinear(t *testing.T) {
	input := "one two three four five six seven eight " + longIdentifier()
	var q searchQuery
	var ok bool
	elapsed, alloc := measure(func() { q, ok = parseQuery(input) })
	if elapsed > boundedTime || alloc > boundedAlloc {
		t.Errorf("parseQuery took %v and allocated %d bytes", elapsed, alloc)
	}
	if !ok || q.ignored != 1 {
		t.Fatalf("ok=%v ignored=%d", ok, q.ignored)
	}
	if want := []string{"one", "two", "three", "four", "five", "six", "seven", "eight"}; !reflect.DeepEqual(q.terms, want) {
		t.Errorf("terms = %v", q.terms)
	}
}

// A document may hold the same kind of identifier: indexing it stays bounded, and the suffixes
// short enough to be indexed are still there.
func TestLongIdentifierIsIndexedInLinearTime(t *testing.T) {
	v := tsvector{}
	elapsed, alloc := measure(func() { v.add(longIdentifier()+"innodb_buffer_pool_size", 1, 0) })
	if elapsed > boundedTime || alloc > boundedAlloc {
		t.Errorf("indexing took %v and allocated %d bytes", elapsed, alloc)
	}
	for _, want := range []string{"innodb_buffer_pool_size", "buffer_pool_size", "pool_size", "size"} {
		if _, ok := v[want]; !ok {
			t.Errorf("lexeme %q missing", want)
		}
	}
}
