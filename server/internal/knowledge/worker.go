package knowledge

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path"
	"runtime"
	"strconv"
	"strings"
	"time"

	"picus/internal/textutil"
)

// Uploaded files are parsed in a child process: a crafted file can drive a parser into a stack
// overflow, an endless loop or unbounded memory, and none of that may reach the server. The child
// is this same binary run with ParseWorkerCommand; it gets one file on stdin and writes the parsed
// document to stdout as JSON. It runs with a wall clock timeout, a memory limit (on Linux) and a
// cap on its output.

// ParseWorkerCommand is the first argument that makes the picus binary run as a parse worker.
const ParseWorkerCommand = "parse-doc"

const (
	parseTimeout       = 30 * time.Second
	workerMemoryLimit  = 1 << 30 // worker memory in bytes, on Linux
	workerRSSInterval  = 10 * time.Millisecond
	maxWorkerOutput    = 64 << 20 // bytes of JSON read from a worker
	maxWorkerDiagnosis = 1 << 10  // bytes of a worker's stderr kept for the log
)

// workerRequest is the first line a worker reads; the file's bytes follow until end of input.
type workerRequest struct {
	Path   string `json:"path"`
	Format string `json:"format"`
}

// workerResponse is what a worker writes: the parsed file, or why it could not be parsed.
type workerResponse struct {
	File    *parsedFile `json:"file,omitempty"`
	Facts   *codeFacts  `json:"facts,omitempty"`
	Error   string      `json:"error,omitempty"`   // a userError's message, shown as is
	Failure string      `json:"failure,omitempty"` // an unexpected error, logged
}

// parsedFile is everything taken from a file's content. Front matter values come as written;
// the server checks them, since they need the site's settings.
type parsedFile struct {
	Title       string        `json:"title"` // front matter title, else the first level-1 heading, else empty
	Body        string        `json:"body"`
	Chunks      []parsedChunk `json:"chunks"`
	Type        string        `json:"type,omitempty"`
	Owner       string        `json:"owner,omitempty"`
	Updated     string        `json:"updated,omitempty"`
	Service     string        `json:"service,omitempty"`
	Environment string        `json:"environment,omitempty"`
	Verified    string        `json:"verified,omitempty"`
	Cuts        cutCounts     `json:"cuts"` // what the chunker could not cut at a seam (Markdown and Word)
	// Links are taken from Markdown only: the Word converter does not keep hyperlink targets.
	Links []parsedLink `json:"links,omitempty"`
}

type parsedChunk struct {
	Heading   string `json:"heading"`
	Level     int    `json:"level"`
	Section   int    `json:"section"`
	Content   string `json:"content"`
	Continues bool   `json:"continues,omitempty"`
	Glue      string `json:"glue,omitempty"`
	StartLine int    `json:"start_line,omitempty"`
	EndLine   int    `json:"end_line,omitempty"`
}

// RunParseWorker is the parse worker's main: it reads a workerRequest line and the file from
// stdin, parses the file and writes a workerResponse to stdout. It returns the exit code.
func RunParseWorker(stdin io.Reader, stdout io.Writer) int {
	limitWorker()
	in := bufio.NewReader(stdin)
	line, err := in.ReadBytes('\n')
	var req workerRequest
	if err == nil {
		err = json.Unmarshal(line, &req)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "parse worker: read request:", err)
		return 1
	}
	data, err := io.ReadAll(io.LimitReader(in, maxFileBytes+1))
	if err != nil {
		fmt.Fprintln(os.Stderr, "parse worker: read file:", err)
		return 1
	}
	if len(data) > maxFileBytes {
		fmt.Fprintln(os.Stderr, "parse worker: file exceeds size limit")
		return 1
	}
	var resp workerResponse
	if req.Format == graphFormat {
		facts, err := readFacts(req.Path, string(data))
		switch {
		case err == nil:
			resp.Facts = &facts
		case errors.Is(err, errNoParser), errors.Is(err, errLongLines):
			resp.Error = err.Error()
		case errors.Is(err, errGraphSyntax):
			resp.Error = errGraphSyntax.Error()
		default:
			resp.Failure = err.Error()
		}
	} else {
		file, err := parseFile(req.Path, req.Format, data)
		var ue *userError
		switch {
		case err == nil:
			resp.File = &file
		case errors.As(err, &ue):
			resp.Error = ue.message
		default:
			resp.Failure = err.Error()
		}
	}
	if err := json.NewEncoder(stdout).Encode(resp); err != nil {
		fmt.Fprintln(os.Stderr, "parse worker: write result:", err)
		return 1
	}
	return 0
}

// parseFile decodes and cuts one file. It runs in the worker only.
func parseFile(filePath, format string, data []byte) (parsedFile, error) {
	var file parsedFile
	var chunks []chunk
	switch format {
	case "markdown", "text":
		text, err := decodeText(data)
		if err != nil {
			return parsedFile{}, err
		}
		if format == "text" {
			file.Body, chunks = text, textChunks(text)
			break
		}
		var meta frontMatter
		meta, file.Body = splitFrontMatter(text)
		file.Type, file.Owner, file.Updated = meta.docType, meta.owner, meta.updated
		file.Service, file.Environment, file.Verified = meta.service, meta.environment, meta.verified
		if err := checkNesting(file.Body); err != nil {
			return parsedFile{}, err
		}
		chunks, file.Title, file.Cuts = markdownChunks(file.Body, textutil.CutRunes(meta.title, maxTitleRunes))
		file.Title = cmp.Or(meta.title, file.Title)
		file.Links = markdownLinks(file.Body)
	case "docx":
		body, err := docxToMarkdown(data)
		if err != nil {
			return parsedFile{}, err
		}
		if err := checkNesting(body); err != nil {
			return parsedFile{}, err
		}
		file.Body = body
		chunks, file.Title, file.Cuts = markdownChunks(body, "")
	case "pdf":
		pages, err := pdfPages(data)
		if err != nil {
			return parsedFile{}, err
		}
		trimmed := make([]string, 0, len(pages))
		for _, page := range pages {
			if page = strings.TrimSpace(page); page != "" {
				trimmed = append(trimmed, page)
			}
		}
		file.Body, chunks = strings.Join(trimmed, "\n\n"), pageChunks(pages)
	default:
		return parsedFile{}, fmt.Errorf("unknown format %q", format)
	}
	if (format == "markdown" || format == "docx") && file.Title == "" {
		// A heading-free file still embeds its file name, so that fallback must be budgeted too.
		file.Title = textutil.CutRunes(strings.TrimSuffix(path.Base(filePath), path.Ext(filePath)), maxTitleRunes)
		chunks, _, file.Cuts = markdownChunks(file.Body, file.Title)
	}
	if !searchable(chunks) {
		if format == "pdf" {
			return parsedFile{}, userErrorCode("knowledge.no_text_pdf", "这份 PDF 里没有可提取的文字，可能是扫描件；请导入带文字层的 PDF")
		}
		return parsedFile{}, userErrorCode("knowledge.no_text", "文件里没有可检索的文字")
	}
	file.Chunks = make([]parsedChunk, len(chunks))
	for i, c := range chunks {
		file.Chunks[i] = parsedChunk{Heading: c.heading, Level: c.level, Section: c.section, Content: c.content, Continues: c.continues, Glue: c.glue, StartLine: c.startLine, EndLine: c.endLine}
	}
	return file, nil
}

func searchable(chunks []chunk) bool {
	for _, c := range chunks {
		if len(splitUnits(c.heading)) > 0 || len(splitUnits(c.content)) > 0 {
			return true
		}
	}
	return false
}

// parser runs parse workers.
type parser struct {
	command     []string // program and arguments of a worker
	env         []string // a worker's whole environment
	timeout     time.Duration
	repoTimeout time.Duration // for parsing a repository file's code facts
	log         *slog.Logger
	readRSS     func(pid int) (int64, error) // overrides the platform default in tests
}

func newParser(log *slog.Logger) *parser {
	exe, err := os.Executable()
	if err != nil {
		log.Error("find own executable for parse workers", "error", err)
	}
	// The worker gets no environment: it needs none, and the server's holds secrets.
	return &parser{command: []string{exe, ParseWorkerCommand}, env: []string{}, timeout: parseTimeout, repoTimeout: repoParseTimeout, log: log}
}

// parse runs one worker on a file. A failure the user can act on is a *userError; when ctx ends
// first, the error is ctx's.
func (p *parser) parse(ctx context.Context, filePath, format string, data []byte) (parsedFile, error) {
	resp, err := p.runWorker(ctx, filePath, format, data, p.timeout)
	if err != nil {
		return parsedFile{}, err
	}
	return *resp.File, nil
}

// runWorker runs one worker on a file within timeout. A failure the user can act on is a
// *userError; when ctx ends first, the error is ctx's.
func (p *parser) runWorker(ctx context.Context, filePath, format string, data []byte, timeout time.Duration) (workerResponse, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	header, err := json.Marshal(workerRequest{Path: filePath, Format: format})
	if err != nil {
		return workerResponse{}, err
	}
	cmd := exec.CommandContext(runCtx, p.command[0], p.command[1:]...)
	cmd.Env = p.env
	cmd.Stdin = io.MultiReader(bytes.NewReader(header), strings.NewReader("\n"), bytes.NewReader(data))
	stdout := &cappedBuffer{limit: maxWorkerOutput, overflow: cancel}
	stderr := &cappedBuffer{limit: maxWorkerDiagnosis}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = time.Second // do not wait on pipes once the worker is gone
	readRSS := p.readRSS
	if readRSS == nil && runtime.GOOS == "linux" {
		readRSS = readWorkerRSS
	}
	started := time.Now()
	memoryExceeded, runErr := runWorkerCommand(cmd, readRSS)

	logFailure := func(reason string) {
		attrs := []any{"path", filePath, "format", format, "reason", reason, "elapsed", time.Since(started).Round(time.Millisecond),
			"error", runErr, "stderr", stderr.String()}
		if cmd.ProcessState != nil {
			attrs = append(attrs, "exit_code", cmd.ProcessState.ExitCode(), "peak_rss_bytes", peakMemory(cmd.ProcessState))
		}
		p.log.Warn("parse worker failed", attrs...)
	}
	switch {
	case ctx.Err() != nil:
		return workerResponse{}, ctx.Err()
	case stdout.exceeded && !memoryExceeded:
		logFailure("output over limit")
		return workerResponse{}, userErrorf("解析结果超过 %d MiB，文件内容过多，请拆分后再导入", maxWorkerOutput>>20)
	case errors.Is(runCtx.Err(), context.DeadlineExceeded) && !memoryExceeded:
		logFailure("timeout")
		return workerResponse{}, userErrorf("解析超过 %d 秒，文件可能过大或结构异常", int(timeout.Seconds()))
	case runErr != nil && cmd.ProcessState == nil:
		p.log.Error("start parse worker", "command", p.command[0], "error", runErr)
		return workerResponse{}, userErrorf("服务器无法启动文件解析进程，请联系管理员")
	case memoryExceeded || runErr != nil:
		// A runtime that hits the allocation limit does not always report it: Go 1.27's collector can crash
		// with SIGSEGV instead of "out of memory". A peak near the limit is the reliable sign.
		nearLimit := peakMemory(cmd.ProcessState) >= workerMemoryLimit*7/8
		if diagnosis := stderr.String(); memoryExceeded || nearLimit || strings.Contains(diagnosis, "out of memory") || strings.Contains(diagnosis, "cannot allocate memory") {
			logFailure("memory limit")
			return workerResponse{}, userErrorf("解析时内存超过上限（%d GiB），文件可能过大或结构异常", workerMemoryLimit>>30)
		}
		logFailure("crashed")
		return workerResponse{}, userErrorf("文件解析失败，文件可能已损坏或结构异常")
	}
	var resp workerResponse
	if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil || (resp.File == nil && resp.Facts == nil && resp.Error == "" && resp.Failure == "") {
		logFailure("invalid output")
		return workerResponse{}, userErrorf("文件解析失败，文件可能已损坏或结构异常")
	}
	switch {
	case resp.Error != "":
		return workerResponse{}, userErrorf("%s", resp.Error)
	case resp.Failure != "":
		p.log.Warn("parse knowledge file", "path", filePath, "error", resp.Failure)
		return workerResponse{}, userErrorf("文件解析失败，请确认文件没有损坏")
	}
	return resp, nil
}

// runWorkerCommand monitors RSS while waiting for the worker and its pipes to finish.
func runWorkerCommand(cmd *exec.Cmd, readRSS func(int) (int64, error)) (bool, error) {
	if readRSS == nil {
		return false, cmd.Run()
	}
	if err := cmd.Start(); err != nil {
		return false, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	ticker := time.NewTicker(workerRSSInterval)
	defer ticker.Stop()
	for {
		select {
		case err := <-done:
			return false, err
		case <-ticker.C:
			// A worker can exit while we sample it. Only a successful kill counts as an RSS failure.
			rss, err := readRSS(cmd.Process.Pid)
			if err == nil && rss > workerMemoryLimit && cmd.Process.Kill() == nil {
				return true, <-done
			}
		}
	}
}

func readWorkerRSS(pid int) (int64, error) {
	statm, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/statm")
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(string(statm))
	if len(fields) < 2 {
		return 0, errors.New("missing resident pages in statm")
	}
	pages, err := strconv.ParseInt(fields[1], 10, 64)
	return pages * int64(os.Getpagesize()), err
}

func (p *parser) parseFacts(ctx context.Context, filePath, text string) (codeFacts, error) {
	resp, err := p.runWorker(ctx, filePath, graphFormat, []byte(text), p.repoTimeout)
	var ue *userError
	if errors.As(err, &ue) {
		switch ue.message {
		case errNoParser.Error():
			err = errNoParser
		case errLongLines.Error():
			err = errLongLines
		case errGraphSyntax.Error():
			err = errGraphSyntax
		}
	}
	if err != nil {
		return codeFacts{}, err
	}
	if resp.Facts == nil {
		return codeFacts{}, errors.New("parse worker answered without code facts")
	}
	return *resp.Facts, nil
}

// cappedBuffer keeps at most limit bytes. Past that it drops the rest, and when overflow is set
// it calls it (to stop the writer) and fails the write.
type cappedBuffer struct {
	buf      bytes.Buffer // not embedded: its ReadFrom would let io.Copy bypass Write
	limit    int
	overflow func()
	exceeded bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.buf.Len(); len(p) > room {
		b.buf.Write(p[:max(room, 0)])
		if b.overflow != nil {
			b.exceeded = true
			b.overflow()
			return 0, errors.New("output over limit")
		}
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *cappedBuffer) Bytes() []byte  { return b.buf.Bytes() }
func (b *cappedBuffer) String() string { return b.buf.String() }
