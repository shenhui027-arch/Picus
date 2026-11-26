package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"picus/internal/agent"
	"picus/internal/auth"
	"picus/internal/redact"
)

// The code tools read a repository source at a version through the knowledge module's GET routes.
// The file, search and compare routes read the Git server at that moment (no code is stored); the
// graph routes read the code graph built at the source's code version. Every result names the
// source, the full commit and paths with lines, with a ref (codeRef) and a link to the code page
// (codeLink) per hit, so a finding cites exactly what was read.
//
// A Git server that cannot be reached answers knowledge.repo_unreachable (repo_auth_failed,
// history_ref_not_found for the other failures): t.get turns it into a failure the model reads as
// "the source could not answer", never as "nothing found". Graph questions read the database and
// still answer; their lines are then missing (source_error), which the result says in its note.
//
// rev, in every tool: a tag, a branch or a full commit; empty is the version in use. The graph only
// answers for the commit it was built at: another rev comes back as the route's
// knowledge.graph_not_built, passed on as is (it names the commit that has a graph).
//
// Source excerpts are masked before numbering and encoding. The engine also masks tool results.

// codeLink is the code page's link: /knowledge/repos/<id>/code?rev=<commit>&path=<path>&lines=<a>-<b>
// (lines left out when start is 0, "<a>" alone when end <= start).
func codeLink(repoID int64, commit, path string, start, end int) string {
	link := fmt.Sprintf("/knowledge/repos/%d/code?rev=%s&path=%s", repoID, url.QueryEscape(commit), url.QueryEscape(path))
	if start > 0 {
		link += "&lines=" + strconv.Itoa(start)
		if end > start {
			link += "-" + strconv.Itoa(end)
		}
	}
	return link
}

// codeRef is the citation of code a result carries per hit: "<source>@<commit 12>:<path>#L<a>-L<b>"
// ("#L<a>" for one line, no "#…" without lines).
func codeRef(repo, commit, path string, start, end int) string {
	ref := repo + "@" + commit[:min(12, len(commit))] + ":" + path
	if start > 0 {
		ref += fmt.Sprintf("#L%d", start)
		if end > start {
			ref += fmt.Sprintf("-L%d", end)
		}
	}
	return ref
}

// readCode: GET /repos/{id}/file. Args: repo (required), path (required), rev, line (default 1),
// lines (default 200, max 500), offset (default 0). Result: repo, commit, path, start_line, end_line,
// numbered text, next_line and next_offset when continuing a line, link, ref. Too large or
// binary: says so with the size, no text. Summary: "<path> L<a>-L<b>（<commit 12>）".
//
// Description: when — a stack frame, search_code hit or definition names a file and line: read
// around it (a frame's line minus about 30), follow next_line only while it still matters.
func (t *toolset) readCode() agent.Tool {
	return knowledgeTool("read_code", "代码版本", []string{"源文件", "源码", "source", "Git"},
		brief("已知仓库、文件和位置时，读取指定版本的带行号源码。"),
		"从 Git 服务实时读取指定版本的文件。日志堆栈、search_code 或 find_definition 已给出文件和行号时，先读命中处前后的代码，例如从堆栈行向上约 30 行开始读。"+
			"repo 填仓库来源名，path 填仓库相对文件路径；rev 可填标签、分支或完整提交号，省略时使用在用版本。line 默认 1，lines 默认 200、上限 500。"+
			"结果带完整提交号、行号和原文链接。需要继续时，用同一提交号，将 next_line 填为 line，有 next_offset 时填为 offset。二进制或过大的文件只返回大小和原因。",
		`{"type":"object","additionalProperties":false,"properties":{
			"repo":{"type":"string","description":"仓库来源名。"},
			"path":{"type":"string","description":"仓库相对文件路径。"},
			"rev":{"type":"string","description":"标签、分支或完整提交号，默认在用版本。"},
			"line":{"type":"integer","minimum":1,"description":"起始行，默认 1。"},
			"offset":{"type":"integer","minimum":0,"description":"起始行内的字节偏移，默认 0。"},
			"lines":{"type":"integer","minimum":1,"maximum":500,"description":"最多读取的行数，默认 200。"}
		},"required":["repo","path"]}`, t.runReadCode)
}

func (t *toolset) runReadCode(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Repo   string `json:"repo"`
		Path   string `json:"path"`
		Rev    string `json:"rev"`
		Line   *int   `json:"line"`
		Lines  *int   `json:"lines"`
		Offset int    `json:"offset"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	id, err := t.repoID(ctx, user, a.Repo)
	if err != nil {
		return agent.ToolResult{}, err
	}
	q := url.Values{"path": {a.Path}, "rev": {a.Rev}, "bytes": {strconv.Itoa(maxReadBytes)}, "offset": {strconv.Itoa(a.Offset)}}
	if a.Line != nil {
		q.Set("line", strconv.Itoa(*a.Line))
	}
	if a.Lines != nil {
		q.Set("lines", strconv.Itoa(*a.Lines))
	}
	var page struct {
		Commit     string `json:"commit"`
		Path       string `json:"path"`
		StartLine  int    `json:"start_line"`
		EndLine    int    `json:"end_line"`
		Offset     *int   `json:"offset"`
		NextLine   int    `json:"next_line"`
		NextOffset int    `json:"next_offset"`
		Size       int64  `json:"size"`
		TooLarge   bool   `json:"too_large"`
		Binary     bool   `json:"binary"`
		Text       string `json:"text"`
	}
	ctx = redact.WithSource(ctx)
	if err := t.get(ctx, user, fmt.Sprintf("/api/v1/knowledge/repos/%d/file", id), q, &page); err != nil {
		return agent.ToolResult{}, err
	}
	out := struct {
		Repo       string `json:"repo"`
		Commit     string `json:"commit"`
		Path       string `json:"path"`
		Link       string `json:"link"`
		Ref        string `json:"ref"`
		StartLine  int    `json:"start_line"`
		EndLine    int    `json:"end_line"`
		NextLine   int    `json:"next_line,omitempty"`
		NextOffset int    `json:"next_offset,omitempty"`
		Size       int64  `json:"size"`
		TooLarge   bool   `json:"too_large,omitempty"`
		Binary     bool   `json:"binary,omitempty"`
		Note       string `json:"note,omitempty"`
		Text       string `json:"text,omitempty"`
	}{Repo: a.Repo, Commit: page.Commit, Path: page.Path, Size: page.Size, TooLarge: page.TooLarge,
		Binary: page.Binary, NextLine: page.NextLine, NextOffset: page.NextOffset}
	summary := ""
	switch {
	case page.Binary:
		summary = fmt.Sprintf("%s 是二进制文件（%d 字节）", page.Path, page.Size)
	case page.TooLarge:
		summary = fmt.Sprintf("%s 超过文件读取上限（%d 字节）", page.Path, page.Size)
	case page.Text == "":
		summary = page.Path + " 在指定位置没有可读文本"
	default:
		out.StartLine, out.EndLine = page.StartLine, page.EndLine
		if page.NextOffset != 0 {
			out.Note = "当前行已截断，带 next_line 和 next_offset 续读。"
		}
		out.Link = codeLink(id, out.Commit, out.Path, out.StartLine, out.EndLine)
		out.Ref = codeRef(out.Repo, out.Commit, out.Path, out.StartLine, out.EndLine)
		head, err := marshal(out)
		if err != nil {
			return agent.ToolResult{}, err
		}
		remaining := knowledgeResultBytes - len(head) - 256
		var numbered strings.Builder
		line := page.StartLine
		for text := redact.Source(ctx, page.Text); text != ""; line++ {
			part, rest, _ := strings.Cut(text, "\n")
			part = strings.TrimSuffix(part, "\r")
			prefix := fmt.Sprintf("%4d| ", line)
			entry := prefix + part + "\n"
			encoded, _ := marshal(entry)
			if len(encoded) > remaining {
				if numbered.Len() == 0 {
					end, runes := len(part), 0
					for i := range part {
						if runes == maxSnippetRunes {
							end = i
							break
						}
						runes++
					}
					for {
						entry = prefix + part[:end] + "\n"
						encoded, _ = marshal(entry)
						if end == 0 || len(encoded) <= remaining {
							break
						}
						_, size := utf8.DecodeLastRuneInString(part[:end])
						end -= size
					}
					if end == 0 {
						return agent.ToolResult{}, userError("结果预算不足以返回当前行，请缩短仓库来源名或文件路径。")
					}
					offset := a.Offset
					if page.Offset != nil {
						offset = *page.Offset
					} else if page.NextOffset != 0 {
						offset = page.NextOffset - len(page.Text)
					}
					numbered.WriteString(entry)
					out.EndLine = line
					out.NextLine, out.NextOffset = line, offset+end
					out.Note = "当前行已截断，带 next_line 和 next_offset 续读。"
				} else {
					out.EndLine, out.NextLine, out.NextOffset = line-1, line, 0
					out.Note = "已达到结果预算，带 next_line 续读。"
				}
				break
			}
			numbered.WriteString(entry)
			remaining -= len(encoded) - 2
			text = rest
		}
		out.Text = numbered.String()
		summary = fmt.Sprintf("%s L%d-L%d（%s）", out.Path, out.StartLine, out.EndLine, out.Commit[:min(12, len(out.Commit))])
	}
	out.Link = codeLink(id, out.Commit, out.Path, out.StartLine, out.EndLine)
	out.Ref = codeRef(out.Repo, out.Commit, out.Path, out.StartLine, out.EndLine)
	return result(out, summary)
}

// codeSearchDigest is what the Digest of search_code reads of its result.
type codeSearchDigest struct {
	Repo         string            `json:"repo"`
	Commit       string            `json:"commit"`
	Matches      []json.RawMessage `json:"matches"`
	Complete     bool              `json:"complete"`
	TruncatedBy  string            `json:"truncated_by"`
	NextFrom     string            `json:"next_from"`
	NextFromLine int               `json:"next_from_line"`
	Large        int               `json:"large"`
	Binary       int               `json:"binary"`
	PerFileCut   int               `json:"per_file_cut"`
}

// searchCode: GET /repos/{id}/search. Args: repo (required), query (required), regex (bool),
// case_sensitive (bool), path (prefix or glob), lang, rev, limit (default 30, max 100), from and
// from_line (to go on from a previous result). Result: commit, matches (path, line, symbol, text,
// link, ref), and how far the scan went: complete, or truncated_by with next_from/next_from_line.
// Only a complete scan without skipped files can return the NoData summary "该版本没有匹配".

// Description: the way to find code by text — an error message as logged (its constant part, not
// ids, numbers or timestamps), a function or file name from a stack trace, a span's code.function
// or code.filepath attribute. No semantic search: natural-language questions find nothing; search
// for words the code itself contains.
func (t *toolset) searchCode() agent.Tool {
	out := knowledgeTool("search_code", "代码版本", []string{"全文检索", "grep", "source", "Git"},
		brief("按代码原文或正则搜索，定位指定版本里的报错文字或函数名。"),
		"在指定仓库版本里按文本搜索。用日志报错中不变的文字（去掉编号、数值和时间），或用堆栈、span 的 code.function、code.filepath 提供的函数名和文件名定位。已知路径时用 path 缩小到对应目录或文件。"+
			"query 填代码里实际出现的文字，支持 RE2 正则和区分大小写。自然语言问题请先提取关键词。repo 填仓库来源名，rev 默认在用版本，lang 可限定语言，limit 默认 30、上限 100。"+
			"用 read_code 看命中处的上下文。complete 为 false 时可用返回的 commit、next_from、next_from_line 续查，未扫完且没有命中不能说明代码里没有。",
		`{"type":"object","additionalProperties":false,"properties":{
			"repo":{"type":"string","description":"仓库来源名。"},
			"query":{"type":"string","description":"代码里的文字或 RE2 正则。"},
			"regex":{"type":"boolean","description":"把 query 当作正则，默认关闭。"},
			"case_sensitive":{"type":"boolean","description":"区分大小写，默认关闭。"},
			"path":{"type":"string","description":"目录前缀（如 pool/），或不含 / 的通配（如 *.go）。"},
			"lang":{"type":"string","description":"语言，如 go、python、typescript。"},
			"rev":{"type":"string","description":"标签、分支或完整提交号，默认在用版本。"},
			"limit":{"type":"integer","minimum":1,"maximum":100,"description":"最多返回多少条，默认 30。"},
			"from":{"type":"string","description":"续查起始路径，填上次的 next_from。"},
			"from_line":{"type":"integer","minimum":0,"description":"起始路径已扫到的行，填上次的 next_from_line。"}
		},"required":["repo","query"]}`, t.runSearchCode)
	out.Digest = digestOf(t.verdicts, func(v *codeSearchDigest) (any, string) {
		if v.Repo == "" || v.Commit == "" || !v.Complete || len(v.Matches) != 0 || v.TruncatedBy != "" || v.NextFrom != "" || v.NextFromLine != 0 ||
			v.Large != 0 || v.Binary != 0 || v.PerFileCut != 0 {
			return nil, ""
		}
		source := fmt.Sprintf("仓库「%s」，提交 %s", v.Repo, v.Commit)
		return nil, noDataConclusion("search_code", "代码文本", "本次搜索中", source,
			"扫描范围内没有匹配查询式的代码", "搜索只覆盖本次扫描的可读文件和行。")
	})
	return out
}

func (t *toolset) runSearchCode(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Repo          string `json:"repo"`
		Query         string `json:"query"`
		Regex         bool   `json:"regex"`
		CaseSensitive bool   `json:"case_sensitive"`
		Path          string `json:"path"`
		Lang          string `json:"lang"`
		Rev           string `json:"rev"`
		Limit         *int   `json:"limit"`
		From          string `json:"from"`
		FromLine      int    `json:"from_line"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	if strings.Contains(a.Path, "/") && strings.ContainsAny(a.Path, "*?[") {
		return agent.ToolResult{}, userError("path 参数有误：目录前缀不能含通配符。")
	}
	id, err := t.repoID(ctx, user, a.Repo)
	if err != nil {
		return agent.ToolResult{}, err
	}
	limit := 30
	if a.Limit != nil {
		limit = min(*a.Limit, 100)
	}
	q := url.Values{"q": {a.Query}, "path": {a.Path}, "lang": {a.Lang}, "rev": {a.Rev},
		"limit": {strconv.Itoa(limit)}, "from": {a.From}, "from_line": {strconv.Itoa(a.FromLine)}}
	if a.Regex {
		q.Set("regex", "1")
	}
	if a.CaseSensitive {
		q.Set("case", "1")
	}
	type searchResult = struct {
		Repo    string `json:"repo"`
		Commit  string `json:"commit"`
		Matches []struct {
			Path   string `json:"path"`
			Line   int    `json:"line"`
			Symbol string `json:"symbol,omitempty"`
			Text   string `json:"text"`
			Cut    bool   `json:"cut,omitempty"`
			Link   string `json:"link"`
			Ref    string `json:"ref"`
		} `json:"matches"`
		Complete     bool   `json:"complete"`
		TruncatedBy  string `json:"truncated_by,omitempty"`
		NextFrom     string `json:"next_from,omitempty"`
		NextFromLine int    `json:"next_from_line,omitempty"`
		Large        int    `json:"large,omitempty"`
		Binary       int    `json:"binary,omitempty"`
		PerFileCut   int    `json:"per_file_cut,omitempty"`
		Note         string `json:"note,omitempty"`
	}
	var out searchResult
	resp := struct {
		Repo         int64 `json:"repo"`
		ScanComplete bool  `json:"scan_complete"`
		*searchResult
	}{searchResult: &out}
	ctx = redact.WithSource(ctx)
	if err := t.get(ctx, user, fmt.Sprintf("/api/v1/knowledge/repos/%d/search", id), q, &resp); err != nil {
		return agent.ToolResult{}, err
	}
	out.Repo, out.Complete = a.Repo, resp.ScanComplete
	for i := range out.Matches {
		hit := &out.Matches[i]
		hit.Link = codeLink(id, out.Commit, hit.Path, hit.Line, hit.Line)
		hit.Ref = codeRef(out.Repo, out.Commit, hit.Path, hit.Line, hit.Line)
		masked := redact.Source(ctx, hit.Text)
		text := clip(masked, maxSnippetRunes)
		hit.Text, hit.Cut = text, hit.Cut || text != masked
	}
	if len(out.Matches) == 0 && !out.Complete {
		out.Note = "未扫完，不能说明代码里没有。"
	}
	if out.Large > 0 {
		out.Note += fmt.Sprintf("%d 个过大文件未检查。", out.Large)
	}
	if out.Binary > 0 {
		out.Note += fmt.Sprintf("%d 个二进制文件未检查。", out.Binary)
	}
	if out.PerFileCut > 0 {
		out.Note += "达到单文件命中上限后跳到下一个文件。"
	}
	for len(out.Matches) > 1 {
		body, err := marshal(out)
		if err != nil {
			return agent.ToolResult{}, err
		}
		if len(body) <= knowledgeResultBytes {
			break
		}
		out.Matches = out.Matches[:len(out.Matches)-1]
		last := out.Matches[len(out.Matches)-1]
		out.Complete, out.TruncatedBy = false, "answer"
		out.NextFrom, out.NextFromLine = last.Path, last.Line
	}
	if len(out.Matches) == 0 {
		if !out.Complete {
			return result(out, "未扫完，不能说明代码里没有")
		}
		if out.Large > 0 || out.Binary > 0 || out.PerFileCut > 0 {
			return result(out, "已搜索范围内无匹配，"+strings.TrimSuffix(out.Note, "。"))
		}
		return result(out, "该版本没有匹配")
	}
	return result(out, fmt.Sprintf("%s 返回 %d 处代码匹配", out.Repo, len(out.Matches)))
}

// compareVersions: GET /repos/{id}/compare. Args: repo (required), from (required), to (default the
// version in use), path. Result: from/to commits, files (path, from, action, added, deleted,
// omitted, patch), truncated; patches cut to what fits the result budget (later files listed
// without patch, marked). For "what changed in this file or module between the version that worked
// and the one that fails"; for when one change came in, trace_versions.
func (t *toolset) compareVersions() agent.Tool {
	return knowledgeTool("compare_versions", "代码版本", []string{"差异", "版本对比", "diff", "Git"},
		brief("已知正常版本和出错版本时，查看文件或模块在这两个版本之间的改动。"),
		"比较两个版本的完整提交，返回变更文件、增删行数和可读取的 diff。已定位到可疑文件或模块时，用 path 缩小范围，查看正常版本到出错版本改了什么。"+
			"repo 为仓库来源名，from 为起始版本，to 省略时使用在用版本。版本可以是标签、分支或完整提交号。结果超出单次预算时会标明截断，未显示的改动可缩小路径再查。要找某项改动最早在哪个版本出现，用 trace_versions。",
		`{"type":"object","additionalProperties":false,"properties":{
			"repo":{"type":"string","description":"仓库来源名。"},
			"from":{"type":"string","description":"起始标签、分支或完整提交号。"},
			"to":{"type":"string","description":"目标标签、分支或完整提交号，默认在用版本。"},
			"path":{"type":"string","description":"目录前缀（如 pool/），或不含 / 的通配（如 *.go）。"}
		},"required":["repo","from"]}`, t.runCompareVersions)
}

func (t *toolset) runCompareVersions(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Repo string `json:"repo"`
		From string `json:"from"`
		To   string `json:"to"`
		Path string `json:"path"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	if strings.Contains(a.Path, "/") && strings.ContainsAny(a.Path, "*?[") {
		return agent.ToolResult{}, userError("path 参数有误：目录前缀不能含通配符。")
	}
	id, err := t.repoID(ctx, user, a.Repo)
	if err != nil {
		return agent.ToolResult{}, err
	}
	type comparison = struct {
		From  string `json:"from"`
		To    string `json:"to"`
		Files []struct {
			Path           string `json:"path"`
			From           string `json:"from,omitempty"`
			Action         string `json:"action"`
			Added          *int   `json:"added"`
			Deleted        *int   `json:"deleted"`
			Uncounted      string `json:"uncounted,omitempty"`
			Omitted        bool   `json:"omitted"`
			Binary         bool   `json:"binary,omitempty"`
			Large          bool   `json:"large,omitempty"`
			Diff           string `json:"diff,omitempty"`
			Patch          string `json:"patch,omitempty"`
			PatchTruncated bool   `json:"patch_truncated,omitempty"`
		} `json:"files"`
		Truncated bool   `json:"truncated"`
		Repo      string `json:"repo"`
		MoreFiles int    `json:"more_files,omitempty"`
		Note      string `json:"note,omitempty"`
	}
	var out comparison
	q := url.Values{"from": {a.From}, "to": {a.To}, "path": {a.Path}}
	resp := struct {
		Repo int64 `json:"repo"`
		*comparison
	}{comparison: &out}
	if err := t.get(ctx, user, fmt.Sprintf("/api/v1/knowledge/repos/%d/compare", id), q, &resp); err != nil {
		return agent.ToolResult{}, err
	}
	out.Repo = a.Repo
	total := len(out.Files)
	out.Files = out.Files[:min(total, commitFilesMax)]
	patches := make([]string, len(out.Files))
	for i := range out.Files {
		f := &out.Files[i]
		patches[i], f.Diff = f.Diff, ""
		f.PatchTruncated = patches[i] != ""
	}
	var remaining int
	for {
		body, err := marshal(out)
		if err != nil {
			return agent.ToolResult{}, err
		}
		remaining = knowledgeResultBytes - len(body) - 256
		if remaining >= 0 || len(out.Files) == 0 {
			break
		}
		out.Files = out.Files[:len(out.Files)-1]
	}
	for i := range out.Files {
		f, patch := &out.Files[i], patches[i]
		if patch == "" {
			continue
		}
		encoded, _ := marshal(patch)
		if len(encoded)+len(`,"patch":`) <= remaining {
			f.Patch, f.PatchTruncated = patch, false
			remaining -= len(encoded) + len(`,"patch":`)
			continue
		}
		end := min(len(patch), max(0, remaining-len(`,"patch":`)-2))
		for end > 0 && end < len(patch) && !utf8.RuneStart(patch[end]) {
			end--
		}
		for end > 0 {
			encoded, _ = marshal(patch[:end])
			if len(encoded)+len(`,"patch":`) <= remaining {
				f.Patch = patch[:end]
				break
			}
			end = strings.LastIndexByte(patch[:end], '\n')
		}
		out.Truncated, remaining = true, 0
	}
	out.MoreFiles = total - len(out.Files)
	out.Truncated = out.Truncated || out.MoreFiles > 0
	if out.Truncated {
		out.Note = "变更结果已截断。patch_truncated 标记受结果预算限制的文件，可缩小 path 后重查。"
	}
	return result(out, fmt.Sprintf("%s 从 %s 到 %s，变更 %d 个文件", a.Repo, out.From, out.To, total))
}

// codeCalls: GET /repos/{id}/graph/calls with lines=1. Args: repo (required), name (required),
// path, line (to pick one of several declarations of the name), direction (callers|callees,
// required), depth (1 default, or 2), rev. Result: the symbol, the calls with caller/target (path,
// lines, signature, link, ref) and resolution (resolved, or ambiguous/unresolved with candidates),
// callers' possible callers apart, truncated, and a note when source_error says lines are missing.
// The description says resolution is static and partial: interfaces, dynamic dispatch and function
// values come as candidates, never as facts.
func (t *toolset) codeCalls() agent.Tool {
	return knowledgeTool("code_calls", "代码版本", []string{"调用关系", "调用者", "callee", "caller"},
		brief("沿调用关系排查时，查看指定符号的调用方或被调方。"),
		"查指定版本的代码图谱。callers 看谁调用这个符号，callees 看这个符号调用了谁；先查一层，需要时再用 depth=2。"+
			"repo、name、direction 必填。name 只填符号名，同名时用 path 和 line 选定声明；rev 省略时查在用版本的图谱。"+
			"图谱只做部分静态解析。接口调用、动态分派和通过函数值的调用可能只有候选，不能据此断定实际调用关系。要确认运行时经过了哪些节点，用调用链证据核对。",
		`{"type":"object","additionalProperties":false,"properties":{
			"repo":{"type":"string","description":"仓库来源名。"},
			"name":{"type":"string","description":"符号名，区分大小写。"},
			"path":{"type":"string","description":"声明所在的仓库相对文件路径。"},
			"line":{"type":"integer","minimum":1,"description":"声明范围内的行号，用于区分同名符号。"},
			"direction":{"type":"string","enum":["callers","callees"],"description":"向上查调用方，或向下查被调方。"},
			"depth":{"type":"integer","enum":[1,2],"description":"查询层数，默认 1。"},
			"rev":{"type":"string","description":"图谱版本的标签、分支或完整提交号。"}
		},"required":["repo","name","direction"]}`, t.runCodeCalls)
}

func (t *toolset) runCodeCalls(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Repo      string `json:"repo"`
		Name      string `json:"name"`
		Path      string `json:"path"`
		Line      *int   `json:"line"`
		Direction string `json:"direction"`
		Depth     *int   `json:"depth"`
		Rev       string `json:"rev"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	id, err := t.repoID(ctx, user, a.Repo)
	if err != nil {
		return agent.ToolResult{}, err
	}
	q := url.Values{"name": {a.Name}, "path": {a.Path}, "direction": {a.Direction}, "rev": {a.Rev}, "lines": {"1"}}
	if a.Line != nil {
		q.Set("line", strconv.Itoa(*a.Line))
	}
	if a.Depth != nil {
		q.Set("depth", strconv.Itoa(*a.Depth))
	}
	type location = struct {
		Path      string `json:"path"`
		Name      string `json:"name"`
		Container string `json:"container,omitempty"`
		Kind      string `json:"kind,omitempty"`
		StartLine int    `json:"start_line"`
		EndLine   int    `json:"end_line"`
		Signature string `json:"signature,omitempty"`
		Link      string `json:"link"`
		Ref       string `json:"ref"`
	}
	type edge = struct {
		Path       string     `json:"path"`
		Line       int        `json:"line"`
		Name       string     `json:"name"`
		Qualifier  string     `json:"qualifier,omitempty"`
		Text       string     `json:"text,omitempty"`
		Depth      int        `json:"depth"`
		Resolution string     `json:"resolution"`
		Tier       string     `json:"tier,omitempty"`
		Reason     string     `json:"reason,omitempty"`
		Caller     *location  `json:"caller,omitempty"`
		Target     *location  `json:"target,omitempty"`
		Candidates []location `json:"candidates,omitempty"`
		Link       string     `json:"link"`
		Ref        string     `json:"ref"`
	}
	type callResult = struct {
		Repo        string   `json:"repo"`
		Commit      string   `json:"commit"`
		Symbol      location `json:"symbol"`
		Direction   string   `json:"direction"`
		Calls       []edge   `json:"calls"`
		Candidates  []edge   `json:"candidates,omitempty"`
		Truncated   bool     `json:"truncated"`
		SourceError string   `json:"source_error,omitempty"`
		Note        string   `json:"note,omitempty"`
	}
	var out callResult
	resp := struct {
		Repo int64 `json:"repo"`
		*callResult
	}{callResult: &out}
	ctx = redact.WithSource(ctx)
	if err := t.get(ctx, user, fmt.Sprintf("/api/v1/knowledge/repos/%d/graph/calls", id), q, &resp); err != nil {
		return agent.ToolResult{}, err
	}
	out.Repo = a.Repo
	annotate := func(d *location) {
		if d != nil {
			d.Link = codeLink(id, out.Commit, d.Path, d.StartLine, d.EndLine)
			d.Ref = codeRef(out.Repo, out.Commit, d.Path, d.StartLine, d.EndLine)
			d.Signature = clip(redact.Source(ctx, d.Signature), maxSnippetRunes)
		}
	}
	annotate(&out.Symbol)
	for _, edges := range [][]edge{out.Calls, out.Candidates} {
		for i := range edges {
			e := &edges[i]
			e.Link = codeLink(id, out.Commit, e.Path, e.Line, e.Line)
			e.Ref = codeRef(out.Repo, out.Commit, e.Path, e.Line, e.Line)
			e.Text = clip(redact.Source(ctx, e.Text), maxSnippetRunes)
			e.Resolution = e.Reason
			if e.Target != nil {
				e.Resolution = "resolved"
			}
			annotate(e.Caller)
			annotate(e.Target)
			for j := range e.Candidates {
				annotate(&e.Candidates[j])
			}
		}
	}
	if out.SourceError != "" {
		out.Note = "部分源码行未能从 Git 服务读取，图谱里的位置和关系仍可用。"
	}
	for len(out.Calls)+len(out.Candidates) > 0 {
		body, err := marshal(out)
		if err != nil {
			return agent.ToolResult{}, err
		}
		if len(body) <= knowledgeResultBytes {
			break
		}
		out.Truncated = true
		if len(out.Candidates) > 0 {
			out.Candidates = out.Candidates[:len(out.Candidates)-1]
		} else {
			out.Calls = out.Calls[:len(out.Calls)-1]
		}
	}
	return result(out, fmt.Sprintf("%s %s，返回 %d 处调用、%d 处候选调用", out.Symbol.Path, out.Symbol.Name, len(out.Calls), len(out.Candidates)))
}

// codeImports: GET /repos/{id}/graph/imports. Args: repo (required), path (required), direction
// (imports|imported_by, default imports), rev. Result: the imports with what each resolves to
// (paths or "未解析到仓库内路径"), or the files importing path; truncated.
func (t *toolset) codeImports() agent.Tool {
	return knowledgeTool("code_imports", "代码版本", []string{"依赖", "导入", "imports", "dependency"},
		brief("排查文件依赖或影响范围时，查看它导入什么，或哪些文件导入它。"),
		"查指定版本的代码图谱。imports 看一个文件的导入声明及解析出的路径，imported_by 看哪些文件导入给定路径。"+
			"repo 和 path 必填，direction 默认 imports，rev 省略时查在用版本的图谱。导入解析不到目标时显示“未解析到仓库内路径”。要查函数之间的调用关系，用 code_calls。",
		`{"type":"object","additionalProperties":false,"properties":{
			"repo":{"type":"string","description":"仓库来源名。"},
			"path":{"type":"string","description":"仓库相对路径。"},
			"direction":{"type":"string","enum":["imports","imported_by"],"description":"查导入项或查导入方，默认 imports。"},
			"rev":{"type":"string","description":"图谱版本的标签、分支或完整提交号。"}
		},"required":["repo","path"]}`, t.runCodeImports)
}

func (t *toolset) runCodeImports(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
	var a struct {
		Repo      string `json:"repo"`
		Path      string `json:"path"`
		Direction string `json:"direction"`
		Rev       string `json:"rev"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return agent.ToolResult{}, err
	}
	id, err := t.repoID(ctx, user, a.Repo)
	if err != nil {
		return agent.ToolResult{}, err
	}
	type importResult = struct {
		Repo      string `json:"repo"`
		Commit    string `json:"commit"`
		Path      string `json:"path"`
		Direction string `json:"direction"`
		Imports   []struct {
			Path    string   `json:"path"`
			Spec    string   `json:"spec"`
			Alias   string   `json:"alias,omitempty"`
			Names   []string `json:"names,omitempty"`
			Line    int      `json:"line"`
			Targets []string `json:"targets,omitempty"`
			Reason  string   `json:"reason,omitempty"`
			Link    string   `json:"link"`
			Ref     string   `json:"ref"`
		} `json:"imports"`
		Truncated bool `json:"truncated"`
	}
	var out importResult
	resp := struct {
		Repo int64 `json:"repo"`
		*importResult
	}{importResult: &out}
	q := url.Values{"path": {a.Path}, "direction": {a.Direction}, "rev": {a.Rev}}
	if err := t.get(ctx, user, fmt.Sprintf("/api/v1/knowledge/repos/%d/graph/imports", id), q, &resp); err != nil {
		return agent.ToolResult{}, err
	}
	out.Repo = a.Repo
	items := out.Imports
	out.Imports = items[:0]
	head, err := marshal(out)
	if err != nil {
		return agent.ToolResult{}, err
	}
	remaining := knowledgeResultBytes - len(head)
	for _, imp := range items {
		if imp.Reason == "external" {
			imp.Reason = "未解析到仓库内路径"
		}
		imp.Link = codeLink(id, out.Commit, imp.Path, imp.Line, imp.Line)
		imp.Ref = codeRef(out.Repo, out.Commit, imp.Path, imp.Line, imp.Line)
		body, err := marshal(imp)
		if err != nil {
			return agent.ToolResult{}, err
		}
		if len(body)+1 > remaining {
			out.Truncated = true
			break
		}
		out.Imports = append(out.Imports, imp)
		remaining -= len(body) + 1
	}
	return result(out, fmt.Sprintf("%s %s，返回 %d 条导入记录", out.Repo, out.Path, len(out.Imports)))
}

// CodeSource is what a code tool's result says about the code a finding cites, for the report's
// evidence (investigate/report.go): title "<source> · <path>", heading "L<a>-L<b>" plus " · <symbol>"
// when known, link codeLink. A unique explicit ref takes priority, then a unique full path with
// a compatible line when given. tool is the step's tool name
// (read_code, search_code, code_calls, find_definition, find_references).
func CodeSource(tool, result, finding string) (title, heading, link string, ok bool) {
	type location = struct {
		Repo      string `json:"repo"`
		Path      string `json:"path"`
		Link      string `json:"link"`
		Ref       string `json:"ref"`
		Symbol    string `json:"symbol"`
		Name      string `json:"name"`
		Container string `json:"container"`
		Line      int    `json:"line"`
		StartLine int    `json:"start_line"`
		EndLine   int    `json:"end_line"`
	}
	var hits []location
	if tool == "read_code" {
		var h location
		if readResultHead(result, map[string]any{"repo": &h.Repo, "path": &h.Path, "link": &h.Link, "ref": &h.Ref,
			"start_line": &h.StartLine, "end_line": &h.EndLine}, "text") && h.StartLine > 0 {
			hits = append(hits, h)
		}
	} else {
		at := strings.IndexByte(result, '{')
		if at < 0 {
			return "", "", "", false
		}
		if tool == "code_calls" {
			type edge = struct {
				location
				Caller     *location  `json:"caller"`
				Target     *location  `json:"target"`
				Candidates []location `json:"candidates"`
			}
			var out struct {
				Repo       string   `json:"repo"`
				Symbol     location `json:"symbol"`
				Calls      []edge   `json:"calls"`
				Candidates []edge   `json:"candidates"`
			}
			if json.Unmarshal([]byte(result[at:]), &out) != nil {
				return "", "", "", false
			}
			hits = append(hits, out.Symbol)
			for _, e := range append(out.Calls, out.Candidates...) {
				hits = append(hits, e.location)
				for _, d := range []*location{e.Caller, e.Target} {
					if d != nil {
						hits = append(hits, *d)
					}
				}
				hits = append(hits, e.Candidates...)
			}
			for i := range hits {
				hits[i].Repo = out.Repo
			}
		} else {
			var out struct {
				Repo    string     `json:"repo"`
				Hits    []location `json:"hits"`
				Matches []location `json:"matches"`
			}
			if json.Unmarshal([]byte(result[at:]), &out) != nil {
				return "", "", "", false
			}
			switch tool {
			case "search_code":
				hits = out.Matches
				for i := range hits {
					hits[i].Repo = out.Repo
				}
			case "find_definition", "find_references":
				hits = out.Hits
			}
		}
	}
	// One declaration can appear as the root, a caller and a target in the same result.
	seen := make(map[string]bool)
	unique := hits[:0]
	for _, h := range hits {
		if h.Repo == "" || h.Path == "" || h.Link == "" || seen[h.Link] {
			continue
		}
		seen[h.Link] = true
		if h.Line != 0 {
			h.StartLine, h.EndLine = h.Line, h.Line
		}
		unique = append(unique, h)
	}
	tokenRune := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) || strings.ContainsRune("/\\._-%", r)
	}
	mentions := func(h location, exact bool) bool {
		term := h.Path
		if exact {
			term = h.Ref
		}
		if term == "" {
			return false
		}
		pathOnly, withLine := false, false
		for from := 0; from < len(finding); {
			i := strings.Index(finding[from:], term)
			if i < 0 {
				break
			}
			start := from + i
			from = start + len(term)
			before, _ := utf8.DecodeLastRuneInString(finding[:start])
			after := finding[from:]
			next, _ := utf8.DecodeRuneInString(strings.TrimLeft(after, "."))
			if tokenRune(before) || tokenRune(next) && !(next == '第' && !exact) {
				continue
			}
			if exact {
				return true
			}
			// A code citation can use path:42, path#L42, path L42 or path 第 42 行.
			match := codeFindingLine.FindStringSubmatch(strings.TrimLeft(after, "`"))
			if len(match) == 0 {
				pathOnly = true
				continue
			}
			withLine = true
			line, err := strconv.Atoi(match[1])
			if err == nil && line >= h.StartLine && line <= max(h.StartLine, h.EndLine) {
				return true
			}
		}
		return pathOnly && !withLine
	}
	at := -1
	for _, exact := range []bool{true, false} {
		for i, h := range unique {
			if !mentions(h, exact) {
				continue
			}
			if at >= 0 {
				return "", "", "", false
			}
			at = i
		}
		if at >= 0 {
			break
		}
	}
	if at < 0 {
		return "", "", "", false
	}
	h := unique[at]
	if h.StartLine > 0 {
		heading = fmt.Sprintf("L%d", h.StartLine)
		if h.EndLine > h.StartLine {
			heading += fmt.Sprintf("-L%d", h.EndLine)
		}
	}
	symbol := h.Symbol
	if symbol == "" {
		symbol = h.Name
		if h.Container != "" {
			symbol = h.Container + " › " + symbol
		}
	}
	if symbol != "" {
		if heading != "" {
			heading += " · "
		}
		heading += symbol
	}
	return h.Repo + " · " + h.Path, heading, h.Link, true
}

var codeFindingLine = regexp.MustCompile(`(?i)^(?:[:：#][ \t]*L?|[ \t]*L|[ \t]*第[ \t]*|[ \t]+)([0-9]+)`)
