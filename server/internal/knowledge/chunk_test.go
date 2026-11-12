package knowledge

import (
	"strings"
	"testing"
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
	chunks, firstH1 := markdownChunks(body)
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

func TestLongSectionIsSplitAtBlocks(t *testing.T) {
	paragraph := strings.Repeat("磁盘空间不足时先清理日志。", 40) // 520 runes
	body := "# 标题\n\n" + paragraph + "\n\n" + paragraph + "\n\n" + paragraph + "\n\n" + paragraph + "\n"
	chunks, _ := markdownChunks(body)
	if len(chunks) != 2 {
		t.Fatalf("got %d chunks", len(chunks))
	}
	for _, c := range chunks {
		if c.heading != "标题" || c.section != 0 {
			t.Errorf("split pieces keep the heading: %q %d", c.heading, c.section)
		}
		if n := utf8.RuneCountInString(c.content); n > maxChunkRunes {
			t.Errorf("piece of %d runes", n)
		}
	}
	// One block longer than the limit is cut on its own.
	huge, _ := markdownChunks("# 大段\n\n" + strings.Repeat("字", 4000))
	if len(huge) != 3 {
		t.Fatalf("huge block: %d chunks", len(huge))
	}
}

func TestHeadingOnlySectionsAndEmptyPreamble(t *testing.T) {
	chunks, _ := markdownChunks("\n\n# 一\n# 二\n正文\n")
	if len(chunks) != 2 || chunks[0].heading != "一" || chunks[0].content != "" || chunks[1].content != "正文" {
		t.Fatalf("%+v", chunks)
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
