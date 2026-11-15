package knowledge

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestMarkdownChunks(t *testing.T) {
	body := `开头的说明，链接到 [监控面板](http://grafana) 和 ![拓扑图](a.png)。

# MySQL 连接数打满

<div>这段 HTML 不进正文</div>

## 1. 现象

应用报 Too many
connections，数据库
连接数打满。

> ### 引用里的标题
> 引用正文

## 2. 处置

| 参数 | 建议值 |
|---|---|
| ` + "`max_connections`" + ` | 2000 |

` + "```sql\nSHOW PROCESSLIST;\nKILL 42;\n```" + `

- 第一步
- 第二步
`
	chunks, firstH1, _ := markdownChunks(body, "")
	if firstH1 != "MySQL 连接数打满" {
		t.Fatalf("first h1 %q", firstH1)
	}
	want := []struct {
		heading string
		section int
	}{{"", -1}, {"MySQL 连接数打满", 0}, {"1. 现象", 1}, {"2. 处置", 3}}
	if len(chunks) != len(want) {
		t.Fatalf("got %d chunks: %+v", len(chunks), chunks)
	}
	for i, w := range want {
		if chunks[i].heading != w.heading || chunks[i].section != w.section {
			t.Errorf("chunk %d: %q/%d, want %q/%d", i, chunks[i].heading, chunks[i].section, w.heading, w.section)
		}
	}
	if c := chunks[0].content; !strings.Contains(c, "监控面板") || !strings.Contains(c, "拓扑图") || strings.Contains(c, "http://grafana") {
		t.Errorf("link text and alt text kept, URLs dropped: %q", c)
	}
	if strings.Contains(chunks[1].content, "HTML") {
		t.Errorf("HTML block should be skipped: %q", chunks[1].content)
	}
	// The soft break stays in the content; the index and the snippet read through it.
	if c := chunks[2].content; !strings.Contains(c, "数据库\n连接数打满") || !strings.Contains(c, "引用里的标题") || !strings.Contains(c, "引用正文") {
		t.Errorf("section 1: %q", c)
	}
	c := chunks[3].content
	for _, part := range []string{"参数 | 建议值", "max_connections | 2000", "SHOW PROCESSLIST;\nKILL 42;", "第一步\n\n第二步"} {
		if !strings.Contains(c, part) {
			t.Errorf("section 2 missing %q: %q", part, c)
		}
	}
}

// The packer (切片.md 2): whole units first, cut only what does not fit, and then only
// at the units' own seams; every chunk with its title and heading path within the cap (a unit kept
// whole stays within chunkWholeTokens too).
func TestPackerKeepsUnitsWhole(t *testing.T) {
	const title = "运维手册"
	cut := func(t *testing.T, body string) []chunk {
		t.Helper()
		chunks, _, _ := markdownChunks(body, title)
		chunks = finishChunks(title, chunks)
		for _, c := range chunks {
			if n := chunkTokens(embedInput(title, c.headingPath, c.content)); n > chunkWholeTokens {
				t.Errorf("a chunk of %d tokens: %.40q", n, c.content)
			}
		}
		return chunks
	}
	holding := func(chunks []chunk, part string) int {
		n := 0
		for _, c := range chunks {
			if strings.Contains(c.content, part) {
				n++
			}
		}
		return n
	}

	t.Run("a section that fits is one chunk", func(t *testing.T) {
		chunks := cut(t, "# 扩容\n\n先确认容量。\n\n- 检查节点\n- 检查磁盘\n\n```bash\nkubectl get nodes\n```\n")
		if len(chunks) != 1 {
			t.Fatalf("%d chunks", len(chunks))
		}
	})
	t.Run("a long table repeats its header", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("# 参数\n\n| 参数名 | 建议值 |\n|---|---|\n")
		for i := range 120 {
			fmt.Fprintf(&b, "| innodb_param_%d | 每个实例按内存的百分之%d设置 |\n", i, i)
		}
		chunks := cut(t, b.String())
		if len(chunks) < 2 {
			t.Fatalf("%d chunks", len(chunks))
		}
		for _, c := range chunks {
			if !strings.HasPrefix(c.content, "参数名 | 建议值") {
				t.Errorf("a piece without the header: %.40q", c.content)
			}
		}
	})
	t.Run("a lead-in stays with its list, and a long list is cut between items", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("# 步骤\n\n按下面的顺序处理：\n\n")
		for i := range 80 {
			fmt.Fprintf(&b, "- 第%d步：登录节点 node-%d 检查 kubelet 日志并确认网络正常\n", i, i)
		}
		chunks := cut(t, b.String())
		if len(chunks) < 2 {
			t.Fatalf("%d chunks", len(chunks))
		}
		if !strings.Contains(chunks[0].content, "按下面的顺序处理：") || !strings.Contains(chunks[0].content, "第0步") {
			t.Errorf("the lead-in was parted from its list: %.80q", chunks[0].content)
		}
		for i := range 80 {
			if n := holding(chunks, fmt.Sprintf("第%d步：登录节点 node-%d 检查 kubelet 日志并确认网络正常", i, i)); n != 1 {
				t.Errorf("item %d is whole in %d chunks", i, n)
			}
		}
	})
	t.Run("a long paragraph is cut at sentence ends", func(t *testing.T) {
		chunks := cut(t, "# 说明\n\n"+strings.Repeat("磁盘空间不足时先清理日志目录，再检查大文件。", 80)+"\n")
		if len(chunks) < 2 {
			t.Fatalf("%d chunks", len(chunks))
		}
		for _, c := range chunks {
			if !strings.HasSuffix(strings.TrimSpace(c.content), "。") {
				t.Errorf("a piece ends mid-sentence: …%q", string([]rune(c.content)[max(0, utf8.RuneCountInString(c.content)-10):]))
			}
		}
	})
	t.Run("a long code block is cut at blank lines", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("# 脚本\n\n```bash\n")
		for i := range 40 {
			fmt.Fprintf(&b, "echo step %d\nsystemctl restart service-%d\ncurl -s http://127.0.0.1:%d/health\n\n", i, i, 8000+i)
		}
		b.WriteString("```\n")
		chunks := cut(t, b.String())
		if len(chunks) < 2 {
			t.Fatalf("%d chunks", len(chunks))
		}
		for i := range 40 {
			if n := holding(chunks, fmt.Sprintf("echo step %d\nsystemctl restart service-%d\ncurl -s http://127.0.0.1:%d/health", i, i, 8000+i)); n != 1 {
				t.Errorf("group %d is whole in %d chunks", i, n)
			}
		}
	})
	t.Run("a heading with only sub-headings under it is in their path, not a chunk", func(t *testing.T) {
		chunks := cut(t, "# 运维手册\n\n## 数据库\n\n### 连接数\n\n连接数打满时先查来源。\n")
		if len(chunks) != 1 || chunks[0].heading != "连接数" || !strings.Contains(chunks[0].headingPath, "数据库") {
			t.Fatalf("%+v", chunks)
		}
		// A heading alone at the end is kept: it is all there is to find under it.
		if chunks := cut(t, "# 甲\n\n正文。\n\n# 乙\n"); len(chunks) != 2 || chunks[1].heading != "乙" {
			t.Fatalf("%+v", chunks)
		}
	})
}

// Sentences end at sentence punctuation, never inside an address, a version, a path, a URL, a
// decimal or an abbreviation.
func TestSentencesKeepProtectedSpans(t *testing.T) {
	text := "服务 10.0.3.7 的版本是 v1.2.3，日志在 /var/log/app.log。详见 https://example.com/a.b?x=1.5 的说明。比例 3.14 不变，e.g. this one stays. Next sentence."
	got := sentencesProtected(text, nil)
	if strings.Join(got, "") != text {
		t.Fatalf("text changed: %q", got)
	}
	want := []string{"服务 10.0.3.7 的版本是 v1.2.3，日志在 /var/log/app.log。", "详见 https://example.com/a.b?x=1.5 的说明。", "比例 3.14 不变，e.g. this one stays. ", "Next sentence."}
	if len(got) != len(want) {
		t.Fatalf("%d sentences: %q", len(got), got)
	}
	for i := range want {
		if strings.TrimSpace(got[i]) != strings.TrimSpace(want[i]) {
			t.Errorf("sentence %d: %q, want %q", i, got[i], want[i])
		}
	}
}

func TestTextAndPageChunks(t *testing.T) {
	paragraph := strings.Repeat("日志轮转配置。", 50) // 350 runes
	chunks := textChunks(paragraph + "\n\n" + paragraph + "\n \n" + paragraph)
	if len(chunks) != 2 || chunks[0].section != -1 || chunks[0].heading != "" {
		t.Fatalf("%+v", chunks)
	}
	pages := pageChunks([]string{"第一页内容", "   ", strings.Repeat("页", 2000)})
	if len(pages) != 3 || pages[0].heading != "第 1 页" || pages[1].heading != "第 3 页" || pages[2].heading != "第 3 页" {
		t.Fatalf("%+v", pages)
	}
}

func TestDeepMarkdownNestingIsRefused(t *testing.T) {
	ok := []string{
		strings.Repeat(">", 100) + " 引用",
		strings.Repeat("- ", 50) + strings.Repeat("> ", 50) + "x",
		"1. 第一\n   2) 第二\n      - 第三",
		"```\n" + strings.Repeat(" ", 150) + "代码\n```",
	}
	for _, body := range ok {
		if err := checkNesting(body); err != nil {
			t.Errorf("%.40q: %v", body, err)
		}
	}
	bad := []string{
		strings.Repeat(">", 101) + " 引用",
		strings.Repeat("- ", 101) + "x",
		strings.Repeat("1. ", 101) + "x",
		strings.Repeat(" ", 202) + "- 缩进形成的深层列表",
		"正常的第一行\n" + strings.Repeat("> ", 160_000) + "x",
	}
	for _, body := range bad {
		if msg := userMessage(t, checkNesting(body)); !strings.Contains(msg, "嵌套超过 100 层") {
			t.Errorf("%.40q: %q", body, msg)
		}
	}
}

// The estimate against counts taken from the real tokenizer (bge, llama.cpp /tokenize): what it
// used to miss by a factor (unbroken hashes and base64, the space piece before every table cell)
// stays within a fifth, and never low by more than that.
func TestChunkTokensFollowTheTokenizer(t *testing.T) {
	for text, real := range map[string]int{
		"变更完成后必须连续观察十五分钟，每分钟采样。":                                                             15,
		"序号 | 检查项 | 通过标准":                                                                    13,
		"30443 | TCP | NodePort":                                                             11,
		"innodb_buffer_pool_size":                                                            10,
		"kubectl -n prod get pods -o wide":                                                   13,
		`{"a": 1, "b": [2, 3]}`:                                                              17,
		"https://api.example.com/v1/health?verbose=true":                                     19,
		"sha256:3f9a1c7e5b2d84a06e1f9c3b7d5a2e48c0b6f1a9d3e7c5b28f4a6d0e1c9b7a35":            62,
		"After the change is applied, watch the three database metrics for fifteen minutes.": 18,
	} {
		if got := chunkTokens(text); got*5 < real*4 || got*4 > real*6 {
			t.Errorf("%q: estimated %d, the tokenizer counts %d", text, got, real)
		}
	}
}

// Code inside a list item or a quote is cut between its lines like a code block of its own, never
// at a comma or a space inside a line.
func TestNestedCodeIsCutBetweenLines(t *testing.T) {
	var body strings.Builder
	body.WriteString("# 上线\n\n## 步骤\n\n1. 灰度发布到一个可用区。脚本如下：\n\n   ```bash\n")
	var lines []string
	for i := range 60 {
		line := fmt.Sprintf("kubectl -n prod rollout status deployment/svc-%d --timeout=%ds, then check; echo step %d ok", i, 60+i, i)
		lines = append(lines, line)
		body.WriteString("   " + line + "\n")
	}
	body.WriteString("   ```\n\n2. 清理旧版本。\n\n> 值班记录：\n>\n> ```sql\n")
	for i := range 50 {
		line := fmt.Sprintf("SELECT host_%d, count(*) AS conns, max(time) AS longest FROM processlist WHERE db = 'orders_%d' GROUP BY host_%d;", i, i, i)
		lines = append(lines, line)
		body.WriteString("> " + line + "\n")
	}
	body.WriteString("> ```\n")
	chunks, _, _ := markdownChunks(body.String(), "上线")
	if len(chunks) < 4 {
		t.Fatalf("%d chunks: the long blocks were not cut", len(chunks))
	}
	for _, line := range lines {
		whole := false
		for _, c := range chunks {
			whole = whole || strings.Contains(c.content, line)
		}
		if !whole {
			t.Errorf("a line of nested code was cut: %q", line)
		}
	}
}

// Review of #187: what a re-cut and odd documents used to get wrong.
func TestPackerReviewCases(t *testing.T) {
	cut := func(body, title string) []chunk {
		chunks, _, _ := markdownChunks(body, title)
		return finishChunks(title, chunks)
	}
	// A list item far over the target is cut between its sub-items, not inside one.
	var steps strings.Builder
	steps.WriteString("# 巡检\n\n## 磁盘\n\n1. 逐台检查磁盘\n")
	var items []string
	for i := range 80 {
		item := fmt.Sprintf("登录 node-%d，执行 df -h，确认 /data 使用率低于 80%%", i)
		items = append(items, item)
		steps.WriteString("   - " + item + "\n")
	}
	chunks := cut(steps.String(), "巡检")
	if len(chunks) < 3 {
		t.Fatalf("%d chunks: the long item was not cut", len(chunks))
	}
	for _, item := range items {
		whole := false
		for _, c := range chunks {
			whole = whole || strings.Contains(c.content, item)
		}
		if !whole {
			t.Errorf("a sub-item was cut: %q", item)
		}
	}

	// An unclosed bracket does not turn the rest of the paragraph into one protected span.
	body := "# 说明\n\n## 注意\n\n注意（重要：" + strings.Repeat("变更前必须确认备份可用。变更后观察十五分钟再离开。", 60) + "\n"
	_, _, cuts := markdownChunks(body, "说明")
	for _, c := range cut(body, "说明") {
		if !strings.HasSuffix(strings.TrimSpace(c.content), "。") {
			t.Errorf("cut inside a sentence after an unclosed bracket: %.30q", c.content[max(0, len(c.content)-60):])
		}
	}
	if cuts.Forced != 0 {
		t.Errorf("%d forced cuts in a paragraph with sentence ends", cuts.Forced)
	}

	// A long question as the heading leaves room for the answer, and the path stays bounded.
	question := strings.Repeat("为什么升级之后消费组的位点会回退到很久以前并且重复消费？", 6)
	body = "# 常见问题\n\n## " + question + "\n\n" + strings.Repeat("先确认位点保留时间，再核对消费组是否被重置。", 40) + "\n"
	for _, c := range cut(body, "常见问题") {
		if n := chunkTokens(title187(c)); n > headingPathTokens+2 {
			t.Errorf("heading path of %d tokens", n)
		}
		if n := chunkTokens(c.content); n < 100 && !strings.HasSuffix(strings.TrimSpace(c.content), "。") {
			t.Errorf("a long heading left only crumbs: %q", c.content)
		}
	}

	// A heading with neither text nor content is no chunk.
	for _, c := range cut("# 文档\n\n正文一段。\n\n#\n", "文档") {
		if c.heading == "" && c.content == "" {
			t.Error("an empty chunk for an empty heading")
		}
	}

	// A table that fits is not cut to stay beside its lead-in.
	var table strings.Builder
	table.WriteString("# 参数\n\n## 列表\n\n" + strings.Repeat("下面的参数在调优时最常用到，改动之前先记录当前值，改动之后观察一个业务高峰。", 6) + "参数如下：\n\n| 参数 | 含义 | 建议 |\n|---|---|---|\n")
	for i := range 14 {
		table.WriteString(fmt.Sprintf("| param_%d | 第 %d 个参数的含义说明 | 建议值 %d |\n", i, i, i*10))
	}
	rows := 0
	for _, c := range cut(table.String(), "参数") {
		if strings.Contains(c.content, "param_0 |") {
			rows = strings.Count(c.content, "param_")
		}
	}
	if rows != 14 {
		t.Errorf("the table was cut: %d of 14 rows with its first", rows)
	}
}

func title187(c chunk) string { return "常见问题" + headingSeparator + c.headingPath }

// A long inline code span whose text is repeated in the prose after it (every position of the
// prose is an overlapping occurrence) is cut in time linear in the file, not in their product.
func TestRepeatedInlineCodeIsCutInLinearTime(t *testing.T) {
	text := "# 标题\n\n`" + strings.Repeat("a", 100_000) + "` " + strings.Repeat("a", 300_000) + "\n"
	start := time.Now()
	chunks, _, _ := markdownChunks(text, "t")
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("took %v", elapsed)
	}
	if len(chunks) == 0 {
		t.Fatal("no chunks")
	}
	// Overlapping occurrences are all found, and each once.
	var at []int
	eachOccurrence("ababa-aba", "aba", func(start int) { at = append(at, start) })
	if fmt.Sprint(at) != "[0 2 6]" {
		t.Fatalf("occurrences %v", at)
	}
}
