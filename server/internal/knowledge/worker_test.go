package knowledge

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The test binary doubles as the parse worker: run with testWorkerEnv set, TestMain acts as the
// worker named by the variable instead of running tests.
const (
	testWorkerEnv  = "PICUS_KNOWLEDGE_TEST_WORKER"
	testMarkersEnv = "PICUS_KNOWLEDGE_TEST_MARKERS"
)

func TestMain(m *testing.M) {
	switch os.Getenv(testWorkerEnv) {
	case "":
		os.Exit(testDatabase.Run(m))
	case "parse":
		os.Exit(RunParseWorker(os.Stdin, os.Stdout))
	case "slow":
		// Marks itself running in the markers directory for a second, then parses.
		dir := os.Getenv(testMarkersEnv)
		marker := filepath.Join(dir, fmt.Sprintf("%d.run", os.Getpid()))
		_ = os.WriteFile(marker, nil, 0o600)
		if log, err := os.OpenFile(filepath.Join(dir, "started.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintln(log, os.Getpid())
			log.Close()
		}
		time.Sleep(time.Second)
		code := RunParseWorker(os.Stdin, os.Stdout)
		_ = os.Remove(marker)
		os.Exit(code)
	case "wait":
		time.Sleep(time.Minute)
	case "hog":
		// Under the worker's limits, allocates and touches far more than they allow.
		limitWorker()
		var keep [][]byte
		for range 64 {
			block := make([]byte, 64<<20)
			for i := range block {
				block[i] = 1
			}
			keep = append(keep, block)
		}
		fmt.Println(len(keep))
		os.Exit(0)
	case "flood":
		_, _ = io.Copy(os.Stdout, io.LimitReader(zeros{}, maxWorkerOutput+(1<<20)))
		os.Exit(0)
	case "garbage":
		fmt.Println("this is not JSON")
		os.Exit(0)
	}
	os.Exit(2)
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = '0'
	}
	return len(p), nil
}

// testParser runs this test binary as the given kind of worker.
func testParser(t *testing.T, kind string, log *slog.Logger, extraEnv ...string) *parser {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return &parser{command: []string{exe}, env: append([]string{testWorkerEnv + "=" + kind}, extraEnv...), timeout: parseTimeout, repoTimeout: repoParseTimeout, log: log}
}

func discardLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestWorkerRoundTrip(t *testing.T) {
	p := testParser(t, "parse", discardLog())
	file, err := p.parse(context.Background(), "ops/重启.md", "markdown", []byte("---\ntitle: 重启手册\ntype: runbook\nowner: 平台组\nupdated: 2026-10-20\n---\n# 一级\n\n## 步骤\n\n先重启。\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := parsedFile{Title: "重启手册", Body: "# 一级\n\n## 步骤\n\n先重启。\n", Type: "runbook", Owner: "平台组", Updated: "2026-10-20",
		Chunks: []parsedChunk{{Heading: "一级", Level: 1, Section: 0, StartLine: 1, EndLine: 1}, {Heading: "步骤", Level: 2, Section: 1, Content: "先重启。", StartLine: 3, EndLine: 5}}}
	if fmt.Sprintf("%+v", file) != fmt.Sprintf("%+v", want) {
		t.Fatalf("got  %+v\nwant %+v", file, want)
	}
	// A user error from the parser comes back as one.
	if _, err := p.parse(context.Background(), "x.txt", "text", []byte{0xFF, 0xFE, 'a', 0}); !strings.Contains(userMessage(t, err), "编码无法识别") {
		t.Fatal(err)
	}
}

func TestSampleDocumentsUseImportTime(t *testing.T) {
	root := filepath.Join("..", "..", "..", "docs", "样例文档")
	files, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	importedAt := time.Date(2027, 1, 12, 15, 30, 0, 0, time.UTC)
	m := Module{parser: testParser(t, "parse", discardLog()), now: func() time.Time { return importedAt }, loc: time.UTC}
	var tested int
	for _, file := range files {
		if file.IsDir() || filepath.Ext(file.Name()) != ".md" {
			continue
		}
		tested++
		t.Run(file.Name(), func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(root, file.Name()))
			if err != nil {
				t.Fatal(err)
			}
			doc, err := m.prepare(t.Context(), file.Name(), data, importDefaults{}, "admin")
			if err != nil || !doc.updatedAt.Equal(importedAt) {
				t.Fatalf("updated_at = %v, error = %v; want %v", doc.updatedAt, err, importedAt)
			}
		})
	}
	if tested == 0 {
		t.Fatal("no Markdown sample documents")
	}
}

func TestWorkerFailuresAreReportedCleanly(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	cases := []struct {
		name string
		p    *parser
		want string
	}{
		{"output over limit", testParser(t, "flood", log), "超过 64 MiB"},
		{"not JSON", testParser(t, "garbage", log), "文件解析失败，文件可能已损坏或结构异常"},
		{"no such program", &parser{command: []string{filepath.Join(t.TempDir(), "missing")}, timeout: time.Second, log: log}, "无法启动文件解析进程"},
	}
	for _, c := range cases {
		_, err := c.p.parse(context.Background(), "a.md", "markdown", []byte("# a"))
		if msg := userMessage(t, err); !strings.Contains(msg, c.want) {
			t.Errorf("%s: %q", c.name, msg)
		}
	}
	slow := testParser(t, "slow", log, testMarkersEnv+"="+t.TempDir())
	slow.timeout = 300 * time.Millisecond
	started := time.Now()
	_, err := slow.parse(context.Background(), "a.md", "markdown", []byte("# a"))
	if msg := userMessage(t, err); !strings.Contains(msg, "解析超过") || time.Since(started) > 5*time.Second {
		t.Errorf("timeout: %q after %v", msg, time.Since(started))
	}
	// A cancelled request stops the worker and reports the cancellation, not a parse failure.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	slow.timeout = parseTimeout
	if _, err := slow.parse(ctx, "a.md", "markdown", []byte("# a")); err != context.DeadlineExceeded {
		t.Errorf("cancelled: %v", err)
	}
	if !strings.Contains(logs.String(), "exit_code") || !strings.Contains(logs.String(), "stderr") {
		t.Errorf("log lacks details: %s", logs.String())
	}
}

func TestWorkerRejectsOversizedInput(t *testing.T) {
	var logs bytes.Buffer
	p := testParser(t, "parse", slog.New(slog.NewTextHandler(&logs, nil)))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	// Extra unread data exercises the parent's stdin pipe cleanup when the worker exits.
	_, err := p.parse(ctx, "large.txt", "text", bytes.Repeat([]byte("a"), maxFileBytes+(1<<20)))
	if ctx.Err() != nil || !strings.Contains(userMessage(t, err), "文件解析失败") || !strings.Contains(logs.String(), "file exceeds size limit") {
		t.Fatalf("oversized worker did not fail cleanly: %v; log %s", err, logs.String())
	}
	if _, err := p.parse(ctx, "next.txt", "text", []byte("下一篇文档正常解析。")); err != nil {
		t.Fatalf("next document could not be parsed: %v", err)
	}
}

func TestWorkerMemoryIsLimited(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("real worker memory limits are Linux-only")
	}
	var logs bytes.Buffer
	p := testParser(t, "hog", slog.New(slog.NewTextHandler(&logs, nil)))
	_, err := p.parse(context.Background(), "a.md", "markdown", []byte("# a"))
	if msg := userMessage(t, err); !strings.Contains(msg, "内存超过上限") {
		t.Fatalf("got %q; log %s", msg, logs.String())
	}
	t.Logf("worker log: %s", strings.TrimSpace(logs.String()))
}

func TestWorkerRSSLimitKillsWorker(t *testing.T) {
	var logs bytes.Buffer
	p := testParser(t, "wait", slog.New(slog.NewTextHandler(&logs, nil)))
	p.timeout = 5 * time.Second
	samples := 0
	p.readRSS = func(int) (int64, error) {
		samples++
		switch samples {
		case 1:
			return workerMemoryLimit, nil
		case 2:
			return 0, os.ErrNotExist
		default:
			return workerMemoryLimit + 1, nil
		}
	}
	_, err := p.parse(t.Context(), "a.md", "markdown", []byte("# a"))
	const want = "解析时内存超过上限（1 GiB），文件可能过大或结构异常"
	if msg := userMessage(t, err); msg != want || samples != 3 {
		t.Fatalf("got %q after %d RSS samples; log %s", msg, samples, logs.String())
	}
}
