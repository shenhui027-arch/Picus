package knowledge

// Resuming a held-out run (RAGEVAL_RESUME, a directory outside the repository, one per run): the
// machine restarted in the middle of several runs, and a sealed run is to be done once per step,
// so a run that stops is continued, not started again. Two things are kept there:
//
//   - vectors.bin: the document embeddings the run asked for, by the SHA-256 of the embedding label
//     (model and host) and the input. A resumed run imports the corpus again into a new database and
//     gets the vectors it already has without asking the service: same model, same input. Queries
//     are never cached (caching is switched off before searching).
//   - progress.json: per search run, how many queries are done and their totals so far, saved every
//     evalSaveEvery queries. No query and no per-query rank is ever written.
//
// progress.json names the run (RAGEVAL_RUN: the commit, plus the set's snapshot, split and
// embedding label); resuming with anything else is refused, so two different runs never mix.

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"picus/internal/llm"
)

const evalSaveEvery = 100

type evalProgress struct {
	Run      string                           `json:"run"`
	Attempts int                              `json:"attempts"`
	Indexed  float64                          `json:"index_seconds"` // of the attempt that finished indexing first
	Done     map[string]int                   `json:"done"`          // search run -> queries done, in file order
	Totals   map[string]map[string]*setTotals `json:"totals"`        // raw sums: finish() is applied only to the output
}

type evalResume struct {
	dir      string
	progress evalProgress
}

// openEvalResume returns nil without RAGEVAL_RESUME. A progress file of another run fails the test.
func openEvalResume(t *testing.T, run string) *evalResume {
	dir := os.Getenv("RAGEVAL_RESUME")
	if dir == "" {
		return nil
	}
	r := &evalResume{dir: dir, progress: evalProgress{Run: run, Done: map[string]int{}, Totals: map[string]map[string]*setTotals{}}}
	raw, err := os.ReadFile(filepath.Join(dir, "progress.json"))
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		t.Fatal(err)
	default:
		if err := json.Unmarshal(raw, &r.progress); err != nil {
			t.Fatalf("progress.json: %v", err)
		}
		if r.progress.Run != run {
			t.Fatalf("RAGEVAL_RESUME holds another run (%s, this is %s): use a new directory", r.progress.Run, run)
		}
	}
	r.progress.Attempts++
	r.save(t)
	return r
}

func (r *evalResume) save(t *testing.T) {
	raw, _ := json.Marshal(r.progress)
	tmp := filepath.Join(r.dir, "progress.json.tmp")
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(r.dir, "progress.json")); err != nil {
		t.Fatal(err)
	}
}

// cachedEmbedder answers from vectors.bin what it has and asks the service for the rest, appending
// each answer (32-byte key, uint32 length, little-endian float32s) and syncing it before returning.
// A record cut short by a crash is dropped when the file is read.
type cachedEmbedder struct {
	inner   llm.Embedder
	label   string
	mu      sync.Mutex
	caching bool // off for the search phase: queries pass through, never read or written
	vecs    map[[32]byte][]float32
	f       *os.File
	hits    int
}

func newCachedEmbedder(t *testing.T, dir, label string, inner llm.Embedder) *cachedEmbedder {
	c := &cachedEmbedder{inner: inner, label: label, caching: true, vecs: map[[32]byte][]float32{}}
	path := filepath.Join(dir, "vectors.bin")
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	good := int64(0)
	br := bufio.NewReader(f)
	for {
		var key [32]byte
		var n uint32
		if _, err := io.ReadFull(br, key[:]); err != nil {
			break
		}
		if err := binary.Read(br, binary.LittleEndian, &n); err != nil || n > 1<<16 {
			break
		}
		buf := make([]byte, 4*int(n))
		if _, err := io.ReadFull(br, buf); err != nil {
			break
		}
		v := make([]float32, n)
		for i := range v {
			v[i] = math.Float32frombits(binary.LittleEndian.Uint32(buf[4*i:]))
		}
		c.vecs[key] = v
		good += 36 + int64(len(buf))
	}
	if err := f.Truncate(good); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(good, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	c.f = f
	return c
}

func (c *cachedEmbedder) key(text string) [32]byte {
	return sha256.Sum256([]byte(c.label + "\x00" + text))
}

func (c *cachedEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, int, error) {
	c.mu.Lock()
	caching := c.caching
	c.mu.Unlock()
	if !caching {
		return c.inner.Embed(ctx, texts)
	}
	out := make([][]float32, len(texts))
	var missing []string
	var at []int
	c.mu.Lock()
	for i, s := range texts {
		if v, ok := c.vecs[c.key(s)]; ok {
			out[i] = append([]float32(nil), v...)
			c.hits++
		} else {
			missing, at = append(missing, s), append(at, i)
		}
	}
	c.mu.Unlock()
	if len(missing) == 0 {
		return out, 0, nil
	}
	vecs, tokens, err := c.inner.Embed(ctx, missing)
	if err != nil {
		return nil, tokens, err
	}
	if len(vecs) != len(missing) {
		return nil, tokens, errors.New("embedding service answered a different number of vectors")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var rec []byte
	for j, v := range vecs {
		out[at[j]] = v
		key := c.key(missing[j])
		c.vecs[key] = append([]float32(nil), v...)
		rec = append(rec, key[:]...)
		rec = binary.LittleEndian.AppendUint32(rec, uint32(len(v)))
		for _, x := range v {
			rec = binary.LittleEndian.AppendUint32(rec, math.Float32bits(x))
		}
	}
	if _, err := c.f.Write(rec); err != nil {
		return nil, tokens, err
	}
	if err := c.f.Sync(); err != nil {
		return nil, tokens, err
	}
	return out, tokens, nil
}

func (c *cachedEmbedder) stopCaching() (hits int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.caching = false
	return c.hits
}

type countingEmbedder struct{ calls, texts int }

func (c *countingEmbedder) Embed(_ context.Context, texts []string) ([][]float32, int, error) {
	c.calls++
	c.texts += len(texts)
	out := make([][]float32, len(texts))
	for i, s := range texts {
		out[i] = []float32{float32(len(s)), 1}
	}
	return out, len(texts), nil
}

// A resumed run gets the vectors it already has from vectors.bin, a record cut short by a crash is
// dropped, and nothing is read or written once caching is off.
func TestCachedEmbedderResumes(t *testing.T) {
	dir := t.TempDir()
	inner := &countingEmbedder{}
	c := newCachedEmbedder(t, dir, "m @ h", inner)
	if _, _, err := c.Embed(t.Context(), []string{"a", "bb"}); err != nil {
		t.Fatal(err)
	}
	c.f.Close()
	f, _ := os.OpenFile(filepath.Join(dir, "vectors.bin"), os.O_WRONLY|os.O_APPEND, 0)
	f.Write([]byte{1, 2, 3}) // a crash in the middle of the next record
	f.Close()

	c = newCachedEmbedder(t, dir, "m @ h", inner)
	vecs, _, err := c.Embed(t.Context(), []string{"bb", "ccc", "a"})
	if err != nil {
		t.Fatal(err)
	}
	if inner.texts != 3 || vecs[0][0] != 2 || vecs[1][0] != 3 || vecs[2][0] != 1 {
		t.Fatalf("asked the service for %d texts, vectors %v", inner.texts, vecs)
	}
	if hits := c.stopCaching(); hits != 2 {
		t.Fatalf("hits %d", hits)
	}
	if _, _, err := c.Embed(t.Context(), []string{"a"}); err != nil || inner.texts != 4 {
		t.Fatalf("a query must go to the service: %v, %d", err, inner.texts)
	}
	c.f.Close()
	if other := newCachedEmbedder(t, dir, "m @ other", inner); len(other.vecs) != 3 {
		t.Fatalf("records %d", len(other.vecs))
	} else if _, _, _ = other.Embed(t.Context(), []string{"a"}); inner.texts != 5 {
		t.Fatal("another label must not reuse vectors")
	}
}
