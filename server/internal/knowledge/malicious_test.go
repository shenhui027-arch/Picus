package knowledge

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Crafted uploads that once took the server down: a stack overflow, two endless loops, unbounded
// memory and a parse time that grows with the square of the input.

func maliciousPDF(objects []string) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	var offsets []int
	for i, o := range objects {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, o := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return b.Bytes()
}

func maliciousSamples(t *testing.T) []testFile {
	t.Helper()
	const depth = 3_000_000
	var docx bytes.Buffer
	zw := zip.NewWriter(&docx)
	w, _ := zw.Create("word/document.xml")
	_, _ = w.Write([]byte(`<w:document xmlns:w="w"><w:body>` + strings.Repeat("<w:sdt>", depth) + strings.Repeat("</w:sdt>", depth) + `</w:body></w:document>`))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	var operands bytes.Buffer
	zl, _ := zlib.NewWriterLevel(&operands, zlib.BestCompression)
	block := []byte(strings.Repeat("0 ", 1<<20))
	for range 400 { // 800 MiB of operands
		_, _ = zl.Write(block)
	}
	_, _ = zl.Write([]byte("BT ET\n"))
	_ = zl.Close()
	stream := fmt.Sprintf("<< /Length %d /Filter /FlateDecode >>\nstream\n", operands.Len()) + operands.String() + "\nendstream"

	return []testFile{
		{"deep.docx", docx.String()},
		{"kids-cycle.pdf", string(maliciousPDF([]string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [2 0 R] /Count 5 >>"}))},
		{"count-2e9.pdf", string(maliciousPDF([]string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 2000000000 >>", "<< /Type /Page /Parent 2 0 R >>"}))},
		{"operands-800mb.pdf", string(maliciousPDF([]string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
			"<< /Type /Page /Parent 2 0 R /Contents 4 0 R /Resources << >> >>", stream}))},
		{"deep-quote.md", strings.Repeat(">", 160_000) + " x\n"},
	}
}

// TestWriteMaliciousSamples saves the samples for trying them on a running server; it runs only
// when PICUS_KNOWLEDGE_WRITE_MALICIOUS names a directory.
func TestWriteMaliciousSamples(t *testing.T) {
	dir := os.Getenv("PICUS_KNOWLEDGE_WRITE_MALICIOUS")
	if dir == "" {
		t.Skip("PICUS_KNOWLEDGE_WRITE_MALICIOUS is not set")
	}
	for _, f := range maliciousSamples(t) {
		if err := os.WriteFile(filepath.Join(dir, f.path), []byte(f.data), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: %d bytes", f.path, len(f.data))
	}
}

func TestMaliciousUploadsFailCleanly(t *testing.T) {
	env := newTestEnv(t)
	// Short enough for a test, long enough for a worker to start on a loaded machine.
	env.module.parser.timeout = 5 * time.Second
	files := append(maliciousSamples(t), testFile{"good.md", "# 正常文档\n\n恶意文件旁边的正常文件照常导入。"})
	started := time.Now()
	response := env.upload("operator", files, nil)
	elapsed := time.Since(started)
	t.Logf("batch of %d files took %v", len(files), elapsed.Round(time.Millisecond))
	if elapsed > time.Duration(len(files))*env.module.parser.timeout+10*time.Second {
		t.Errorf("batch took %v", elapsed)
	}
	for _, item := range response.Items {
		t.Logf("%-20s ok=%v %s", item.File, item.OK, item.Error)
		if item.File == "good.md" {
			if !item.OK {
				t.Errorf("good file failed: %s", item.Error)
			}
		} else if item.OK || item.Error == "" {
			t.Errorf("%s: %+v", item.File, item)
		}
	}
	// The server goes on answering.
	if found, _ := env.search(q("恶意文件")); found.Total != 1 {
		t.Errorf("search after the batch: %+v", found)
	}
	if recorder := env.do("viewer", http.MethodGet, "/api/v1/knowledge/stats", nil, ""); recorder.Code != http.StatusOK {
		t.Errorf("stats after the batch: %d", recorder.Code)
	}
}

func TestOperandBombIsContainedByTheWorker(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the memory limit is set with setrlimit, on Linux only")
	}
	var logs bytes.Buffer
	p := testParser(t, "parse", slog.New(slog.NewTextHandler(&logs, nil)))
	p.timeout = time.Minute
	var bomb testFile
	for _, f := range maliciousSamples(t) {
		if f.path == "operands-800mb.pdf" {
			bomb = f
		}
	}
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	started := time.Now()
	_, err := p.parse(context.Background(), bomb.path, "pdf", []byte(bomb.data))
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	msg := userMessage(t, err)
	t.Logf("%v: %q; server heap %d -> %d MiB; worker log: %s", time.Since(started).Round(time.Millisecond), msg,
		before.HeapAlloc>>20, after.HeapAlloc>>20, strings.TrimSpace(logs.String()))
	// When the PDF parser rejects the file itself, no worker dies; otherwise the limit must have.
	if m := regexp.MustCompile(`peak_rss_bytes=(\d+)`).FindStringSubmatch(logs.String()); m != nil {
		peak, _ := strconv.ParseInt(m[1], 10, 64)
		if peak > workerMemoryLimit*5/4 {
			t.Errorf("worker peaked at %d MiB", peak>>20)
		}
	}
	if after.HeapAlloc > before.HeapAlloc+64<<20 {
		t.Errorf("the server's own heap grew from %d to %d MiB", before.HeapAlloc>>20, after.HeapAlloc>>20)
	}
}
