package knowledge

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"picus/internal/auth"
	"picus/internal/gitfetch"
	"picus/internal/httpapi"
	"picus/internal/redact"
)

// Reading a source's code at a version while analysis runs: one file's lines, one directory, a
// text or regular expression search over a version, and the diff between two versions. Everything
// is fetched from the source's Git server on demand (gitfetch, through the history cache); when the
// server cannot be reached the answer says so (knowledge.repo_unreachable, repo_auth_failed,
// history_ref_not_found), there is no other copy of the code.
//
// rev is a tag, a branch, a full ref name or a 40-character commit; empty means the version in use
// (Repo.Version), or the branch when none is set. Every answer carries the full commit it read, so
// a citation (source, commit, path, lines) stays the same however the refs move later.
//
// Paths the source leaves out (its rules) and secret files (historySecrets) are never read or
// searched: readable is the one check, used by all four.

// Reading budgets. A read returns up to readLines lines or readBytes bytes, whichever comes first;
// searchTime, searchResults and searchPerFile bound a search; searchFetch bounds what one search
// may fetch from the server.
const (
	readLinesDefault  = 200
	readLinesMax      = 500
	readBytesDefault  = 24 << 10
	readBytesMax      = 50 << 10
	readFileMax       = 4 << 20 // a file larger than this is not read: its size is returned
	searchTimeDefault = 3       // seconds
	searchTimeMax     = 10      // seconds
	searchResultsDef  = 50
	searchResultsMax  = 200
	searchPerFileDef  = 8
	searchPerFileMax  = 20
	searchLineBytes   = 1 << 10  // a matching line's preview is cut here (at a UTF-8 boundary)
	searchAnswerBytes = 24 << 10 // all previews together
	searchFetchBytes  = 64 << 20
	searchFileBytes   = 1 << 20 // larger files are not searched (counted)
	treeEntriesMax    = 1000
)

func (m *Module) readRoutes(r *httpapi.Router) {
	r.Handle("GET /api/v1/knowledge/repos/{id}/file", "viewer", m.repoFile)
	r.Handle("GET /api/v1/knowledge/repos/{id}/tree", "viewer", m.repoTree)
	r.Handle("GET /api/v1/knowledge/repos/{id}/search", "viewer", m.repoSearch)
	r.Handle("GET /api/v1/knowledge/repos/{id}/compare", "viewer", m.repoCompare)
}

// readable reports whether path of the source may be read, searched or shown in a diff.
func readable(rules repoRules, path string) bool {
	return (rules.match(path) || rules.notes(path)) && !matchesAny(historySecrets, path)
}

// codeSource loads the source for reading and resolves rev (see the top of the file). It runs the
// history capability check like the history handlers (ensureHistory) before the first read.
func (m *Module) codeSource(r *http.Request, rev string) (row repoRow, src gitfetch.Source, commit string, err error) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64) // checked by repoID
	ctx := r.Context()
	row, src, err = m.historySource(ctx, id)
	if err != nil {
		return
	}
	if err = m.ensureHistory(ctx, row, src, false); err != nil {
		return
	}
	if rev == "" {
		if row.Version != "" {
			rev = "refs/tags/" + row.Version
		} else {
			rev = "refs/heads/" + row.Branch
		}
	}
	commit, err = m.history.Resolve(ctx, src, rev)
	return
}

// fileAnswer is GET .../file?rev=&path=&line=&offset=&lines=&bytes=&full=
//
// line (from 1, default 1) is the first line; offset (bytes, default 0) is where to start inside
// that line, for a line longer than one answer. The answer ends at a line end unless one line alone
// is over the byte budget: then it is cut at a UTF-8 boundary and next_offset says where the rest
// starts. eof: the file ends inside this answer. full=1 returns all the readable text.
type fileAnswer struct {
	Repo       int64  `json:"repo"`
	Commit     string `json:"commit"`
	Path       string `json:"path"`
	Blob       string `json:"blob"`
	Size       int64  `json:"size"`
	StartLine  int    `json:"start_line"`
	EndLine    int    `json:"end_line"`
	Offset     int    `json:"offset,omitempty"` // actual byte offset after aligning to a UTF-8 boundary
	Text       string `json:"text"`
	NextLine   int    `json:"next_line,omitempty"`   // 0 at eof
	NextOffset int    `json:"next_offset,omitempty"` // >0: next_line continues the line cut here
	EOF        bool   `json:"eof"`
	// TooLarge: the file is over readFileMax (or not text): no text, only its size.
	TooLarge bool `json:"too_large,omitempty"`
	Binary   bool `json:"binary,omitempty"`
}

// sliceLines cuts the answer out of a file's text. It is the whole of the line logic: the handler
// only fetches and fills in the rest.
func sliceLines(data []byte, line, offset, maxLines, maxBytes int, actualOffset ...*int) (text string, start, end, nextLine, nextOffset int, eof bool) {
	for n := 1; n < line; n++ {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			return "", line, line, 0, 0, true
		}
		data = data[i+1:]
	}
	start, end = line, line
	pos, begin := 0, 0
	for n := line; pos < len(data) && n-line < maxLines; n++ {
		stop := len(data)
		if i := bytes.IndexByte(data[pos:], '\n'); i >= 0 {
			stop = pos + i + 1
		}
		if n == line {
			lineEnd := stop
			if data[stop-1] == '\n' {
				lineEnd--
			}
			begin = min(offset, lineEnd)
			for begin < stop && !utf8.RuneStart(data[begin]) {
				begin++
			}
			if len(actualOffset) > 0 {
				*actualOffset[0] = begin
			}
		}
		if stop-begin > maxBytes {
			if n != line {
				break
			}
			stop = begin + maxBytes
			for stop > begin && !utf8.RuneStart(data[stop]) {
				stop--
			}
			return string(data[begin:stop]), start, end, line, stop, false
		}
		pos, end = stop, n
	}
	if pos == len(data) {
		return string(data[begin:pos]), start, end, 0, 0, true
	}
	return string(data[begin:pos]), start, end, end + 1, 0, false
}

func (m *Module) repoFile(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := repoID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	p := q.Get("path")
	if p == "" || p == "." || p == ".." || strings.HasPrefix(p, "../") || path.IsAbs(p) || hasControl(p) || path.Clean(p) != p {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.repo_path_invalid", "path 必须是规范的仓库相对文件路径，不能含控制字符")
		return
	}
	line, offset, lines, size := 1, 0, readLinesDefault, readBytesDefault
	full := q.Get("full") == "1"
	if !full {
		for _, param := range []struct {
			name string
			dst  *int
			min  int
		}{{"line", &line, 1}, {"offset", &offset, 0}, {"lines", &lines, 1}, {"bytes", &size, 1}} {
			if raw := q.Get(param.name); raw != "" {
				v, err := strconv.Atoi(raw)
				if err != nil || v < param.min {
					httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.repo_read_invalid", fmt.Sprintf("%s 必须是大于等于 %d 的整数", param.name, param.min))
					return
				}
				*param.dst = v
			}
		}
	}
	row, src, commit, err := m.codeSource(r, q.Get("rev"))
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	if !readable(newRepoRules(row.Repo), p) {
		httpapi.WriteErrorCode(w, http.StatusNotFound, "knowledge.repo_path_excluded", "这个路径不在来源的收录范围内")
		return
	}
	blob, err := m.history.ReadBlob(r.Context(), src, commit, p, readFileMax)
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	answer := fileAnswer{Repo: id, Commit: blob.Commit, Path: blob.Path, Blob: blob.Hash, Size: blob.Size, StartLine: line, EndLine: line}
	if blob.Size > readFileMax {
		answer.TooLarge = true
	} else if text, ok := repoText(blob.Data); !ok {
		answer.TooLarge, answer.Binary = true, true
	} else {
		text = redact.Source(r.Context(), text)
		if full {
			answer.Text, answer.EOF = text, true
			answer.EndLine = strings.Count(strings.TrimSuffix(text, "\n"), "\n") + 1
		} else {
			answer.Text, answer.StartLine, answer.EndLine, answer.NextLine, answer.NextOffset, answer.EOF =
				sliceLines([]byte(text), line, offset, min(lines, readLinesMax), min(size, readBytesMax), &answer.Offset)
			if answer.Text == "" && answer.NextLine == line {
				httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.repo_read_invalid", "bytes 不足以容纳当前位置的一个 UTF-8 字符")
				return
			}
		}
	}
	httpapi.WriteJSON(w, http.StatusOK, answer)
}

// treeAnswer is GET .../tree?rev=&path=: one directory, readable files only (directories are
// always listed); cut at treeEntriesMax with truncated.
type treeAnswer struct {
	Repo      int64       `json:"repo"`
	Commit    string      `json:"commit"`
	Path      string      `json:"path"`
	Entries   []treeEntry `json:"entries"`
	Truncated bool        `json:"truncated"`
}

type treeEntry struct {
	Name string `json:"name"`
	Dir  bool   `json:"dir"`
}

func (m *Module) repoTree(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := repoID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	p := q.Get("path")
	if p != "" && (p == "." || p == ".." || strings.HasPrefix(p, "../") || path.IsAbs(p) || hasControl(p) || path.Clean(p) != p) {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.repo_path_invalid", "path 必须为空或规范的仓库相对目录路径，不能含控制字符")
		return
	}
	row, src, commit, err := m.codeSource(r, q.Get("rev"))
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	entries, err := m.history.Tree(r.Context(), src, commit, p)
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	rules := newRepoRules(row.Repo)
	answer := treeAnswer{Repo: id, Commit: commit, Path: p, Entries: make([]treeEntry, 0, min(len(entries), treeEntriesMax))}
	prefix := p
	if prefix != "" {
		prefix += "/"
	}
	for _, entry := range entries {
		if !entry.Dir && !readable(rules, prefix+entry.Name) {
			continue
		}
		if len(answer.Entries) == treeEntriesMax {
			answer.Truncated = true
			break
		}
		answer.Entries = append(answer.Entries, treeEntry{Name: entry.Name, Dir: entry.Dir})
	}
	httpapi.WriteJSON(w, http.StatusOK, answer)
}

// searchAnswer is GET .../search?rev=&q=&regex=&case=&path=&lang=&limit=&per_file=&seconds=&from=&from_line=
//
// q is a literal (regex=1: an RE2 expression); case=1 is case-sensitive (default not). path is a
// prefix or a glob (matchesAny's syntax), lang a language name (languageOf below), both optional.
// Results come in tree order, a file's matches in line order. scan_complete is true at the end
// of the scan. Otherwise truncated_by says why: "results" (limit reached), "time", "fetch"
// (searchFetchBytes), or "answer" (searchAnswerBytes). Pass next_from as from (inclusive) and
// next_from_line as from_line (skip through this line in from only), with rev set to commit.
// per_file_cut counts files that had more matches than per_file. large counts files over
// searchFileBytes, binary the ones that are not text.
type searchAnswer struct {
	Repo         int64         `json:"repo"`
	Commit       string        `json:"commit"`
	Matches      []searchMatch `json:"matches"`
	ScanComplete bool          `json:"scan_complete"`
	TruncatedBy  string        `json:"truncated_by,omitempty"`
	NextFrom     *string       `json:"next_from,omitempty"`
	NextFromLine int           `json:"next_from_line,omitempty"`
	Files        int           `json:"files"`    // matching the filters
	Searched     int           `json:"searched"` // read and searched
	Large        int           `json:"large"`
	Binary       int           `json:"binary"`
	PerFileCut   int           `json:"per_file_cut"`
}

type searchMatch struct {
	Path   string `json:"path"`
	Line   int    `json:"line"`
	Text   string `json:"text"`
	Cut    bool   `json:"cut,omitempty"` // the preview was cut at searchLineBytes
	Symbol string `json:"symbol,omitempty"`
}

func (m *Module) repoSearch(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := repoID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	pattern := q.Get("q")
	if pattern == "" || len(pattern) > 500 {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.repo_search_invalid", "q 必须为 1–500 字节")
		return
	}
	if q.Get("regex") != "1" {
		pattern = regexp.QuoteMeta(pattern)
	}
	if q.Get("case") != "1" {
		pattern = "(?i)" + pattern
	}
	expr, err := regexp.Compile(pattern)
	if err != nil {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.repo_search_invalid", "q 不是有效的正则表达式")
		return
	}
	limit, perFile, seconds := searchResultsDef, searchPerFileDef, searchTimeDefault
	for _, param := range []struct {
		name string
		dst  *int
		max  int
	}{{"limit", &limit, searchResultsMax}, {"per_file", &perFile, searchPerFileMax}, {"seconds", &seconds, searchTimeMax}} {
		if raw := q.Get(param.name); raw != "" {
			v, err := strconv.Atoi(raw)
			if err != nil || v < 1 {
				httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.repo_search_invalid", param.name+" 必须是正整数")
				return
			}
			*param.dst = min(v, param.max)
		}
	}
	from, fromLine := q.Get("from"), 0
	if raw := q.Get("from_line"); raw != "" {
		fromLine, err = strconv.Atoi(raw)
		if err != nil || fromLine < 0 {
			httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.repo_search_invalid", "from_line 必须是非负整数")
			return
		}
	}
	row, src, commit, err := m.codeSource(r, q.Get("rev"))
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(seconds)*time.Second)
	defer cancel()
	rules := newRepoRules(row.Repo)
	var filter []string
	if p := q.Get("path"); p != "" {
		filter = []string{p}
	}
	lang := strings.ToLower(q.Get("lang"))
	answer := searchAnswer{Repo: id, Commit: commit, Matches: make([]searchMatch, 0, limit)}
	graphCommit := commit == row.GraphCommit
	byteCount := 0
	budget := gitfetch.ScanBudget{FetchBytes: searchFetchBytes, FileBytes: searchFileBytes}
	scan, err := m.history.Scan(ctx, src, commit, from, func(p string) bool {
		return utf8.ValidString(p) && readable(rules, p) && (len(filter) == 0 || matchesAny(filter, p)) && (lang == "" || languageOf(p) == lang)
	}, budget, func(p, _ string, data []byte) error {
		text, ok := repoText(data)
		if !ok {
			answer.Binary++
			return nil
		}
		source, masked := text, ""
		start, lastLine := len(answer.Matches), 0
		if p == from {
			lastLine = fromLine
		}
		for n := 1; text != ""; n++ {
			if err := ctx.Err(); err != nil {
				answer.Matches = answer.Matches[:start]
				return err
			}
			offset := len(source) - len(text)
			var line string
			line, text, _ = strings.Cut(text, "\n")
			if n <= lastLine {
				continue
			}
			line = strings.TrimSuffix(line, "\r")
			if !expr.MatchString(line) {
				continue
			}
			if len(answer.Matches)-start == perFile {
				answer.PerFileCut++
				break
			}
			if masked == "" {
				masked = redact.Source(ctx, source)
			}
			line = masked[offset : offset+len(line)]
			cut := len(line) > searchLineBytes
			if cut {
				end := searchLineBytes
				for !utf8.RuneStart(line[end]) {
					end--
				}
				line = line[:end]
			}
			switch {
			case len(answer.Matches) == limit:
				answer.TruncatedBy = "results"
			case byteCount+len(line) > searchAnswerBytes:
				answer.TruncatedBy = "answer"
			default:
				answer.Matches = append(answer.Matches, searchMatch{Path: p, Line: n, Text: line, Cut: cut})
				byteCount += len(line)
				lastLine = n
				continue
			}
			answer.NextFromLine = lastLine
			return gitfetch.ErrStopHere
		}
		answer.Searched++
		switch {
		case len(answer.Matches) == limit:
			answer.TruncatedBy = "results"
		case byteCount == searchAnswerBytes:
			answer.TruncatedBy = "answer"
		default:
			return nil
		}
		return gitfetch.ErrStopScan
	})
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	answer.Files, answer.Large = scan.Files, scan.Large
	answer.ScanComplete = scan.Next == ""
	if answer.ScanComplete {
		answer.TruncatedBy = ""
	} else {
		if scan.Stopped != "visit" {
			answer.TruncatedBy = scan.Stopped
			if scan.Next == from {
				answer.NextFromLine = fromLine
			}
		}
		answer.NextFrom = &scan.Next
	}
	if graphCommit && len(answer.Matches) > 0 {
		at := make([]pathLine, 0, len(answer.Matches))
		for _, hit := range answer.Matches {
			at = append(at, pathLine{hit.Path, hit.Line})
		}
		symbols, err := m.store.symbolsAt(r.Context(), id, answer.Commit, at)
		if err != nil {
			m.log.Warn("annotate code search matches", "id", id, "error", err)
		} else {
			for i := range answer.Matches {
				hit := &answer.Matches[i]
				hit.Symbol = symbols[pathLine{hit.Path, hit.Line}]
			}
		}
	}
	httpapi.WriteJSON(w, http.StatusOK, answer)
}

// languageOf names a path's language for the lang filter and the graph ("go", "python",
// "javascript", "typescript", "java", …; "" when unknown), from its extension.
func languageOf(p string) string {
	ext := strings.TrimPrefix(strings.ToLower(path.Ext(p)), ".")
	switch syntaxLangs[ext] {
	case pythonLang:
		return "python"
	case javascriptLang:
		return "javascript"
	case typescriptLang, tsxLang:
		return "typescript"
	case javaLang:
		return "java"
	}
	switch ext {
	case "go", "c", "cpp", "sql", "yaml", "json", "toml", "html", "css", "php", "swift", "scala", "lua", "xml":
		return ext
	case "h", "cc", "cxx", "hpp", "hh", "hxx":
		return "cpp"
	case "cs":
		return "csharp"
	case "rb":
		return "ruby"
	case "kt", "kts":
		return "kotlin"
	case "rs":
		return "rust"
	case "sh", "bash", "zsh":
		return "shell"
	case "yml":
		return "yaml"
	case "md", "markdown":
		return "markdown"
	default:
		return ""
	}
}

// compareAnswer is GET .../compare?from=&to=&path=: the diff from one version to another, with
// both full commits. Files are those that differ (path: prefix or glob filter), as commitDetail
// returns them; secret and left-out files are listed with omitted and no patch.
func (m *Module) repoCompare(w http.ResponseWriter, r *http.Request, _ auth.User) {
	id, ok := repoID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	from := q.Get("from")
	if from == "" {
		httpapi.WriteErrorCode(w, http.StatusBadRequest, "knowledge.repo_compare_invalid", "from 必须指定起始版本")
		return
	}
	row, src, to, err := m.codeSource(r, q.Get("to"))
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	ctx := r.Context()
	from, err = m.history.Resolve(ctx, src, from)
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	rules := newRepoRules(row.Repo)
	var filter []string
	if p := q.Get("path"); p != "" {
		filter = []string{p}
	}
	inFilter := func(p string) bool { return len(filter) == 0 || matchesAny(filter, p) }
	// Files outside the filter are not read either: they would spend the patch budget.
	diff, err := m.history.Compare(ctx, src, from, to, func(p string) bool { return readable(rules, p) && inFilter(p) })
	if err != nil {
		m.writeHistoryError(w, r, err)
		return
	}
	diff.Files = slices.DeleteFunc(diff.Files, func(f gitfetch.FileDiff) bool {
		return !inFilter(f.Path) && (f.From == "" || !inFilter(f.From))
	})
	httpapi.WriteJSON(w, http.StatusOK, struct {
		Repo      int64      `json:"repo"`
		From      string     `json:"from"`
		To        string     `json:"to"`
		Files     []diffFile `json:"files"`
		Truncated bool       `json:"truncated"`
		Bytes     int64      `json:"bytes"`
	}{id, from, to, diffFiles(diff.Files), diff.Truncated, diff.Bytes})
}
