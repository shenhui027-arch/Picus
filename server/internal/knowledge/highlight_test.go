package knowledge

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// cut returns the text of each span, slicing by code points like the console does.
func cut(text string, spans []span) []string {
	rs := []rune(text)
	out := []string{}
	for _, s := range spans {
		out = append(out, string(rs[s[0]:s[1]]))
	}
	return out
}

func TestHighlightUsesCodePointsAndFolding(t *testing.T) {
	text := "MySQL 连接数打满：检查 ＭＡＸ_CONNECTIONS"
	spans := highlight(text, []string{"连接数", "max_conn", "mysql"})
	if got := cut(text, spans); !reflect.DeepEqual(got, []string{"MySQL", "连接数", "ＭＡＸ_CONN"}) {
		t.Fatalf("got %v (%v)", got, spans)
	}
	if spans[1] != (span{6, 9}) {
		t.Fatalf("offset %v, want code points [6,9)", spans[1])
	}
}

func TestHighlightMergesOverlaps(t *testing.T) {
	spans := highlight("连接数打满", []string{"连接", "接数", "打满"})
	if !reflect.DeepEqual(spans, []span{{0, 5}}) {
		t.Fatalf("got %v", spans)
	}
	if got := highlight("没有命中", []string{"磁盘"}); got == nil || len(got) != 0 {
		t.Fatalf("no hit should be an empty, non-nil list: %#v", got)
	}
}

func TestSnippetWindow(t *testing.T) {
	content := strings.Repeat("前文铺垫。", 60) + "\n这里说的是磁盘\n满了的处理。" + strings.Repeat("后文补充。", 60)
	text, spans := snippet(content, []string{"磁盘"})
	if !strings.HasPrefix(text, ellipsis) || !strings.HasSuffix(text, ellipsis) {
		t.Fatalf("both ends cut, want ellipses: %q", text)
	}
	if strings.Contains(text, "\n") {
		t.Fatalf("line breaks should become spaces: %q", text)
	}
	if n := utf8.RuneCountInString(text) - 2*utf8.RuneCountInString(ellipsis); n != snippetRunes {
		t.Fatalf("window %d runes, want %d", n, snippetRunes)
	}
	if got := cut(text, spans); !reflect.DeepEqual(got, []string{"磁盘"}) {
		t.Fatalf("highlights %v", got)
	}
	// About 30 runes of context come before the hit.
	if before := strings.Index(text, "磁盘"); utf8.RuneCountInString(text[:before]) < 25 || utf8.RuneCountInString(text[:before]) > 40 {
		t.Fatalf("hit at rune %d of %q", utf8.RuneCountInString(text[:before]), text)
	}
}

func TestSnippetPrefersWindowWithMoreTerms(t *testing.T) {
	content := "磁盘" + strings.Repeat("。", 300) + "磁盘 inode 都满了" + strings.Repeat("。", 300)
	text, spans := snippet(content, []string{"磁盘", "inode"})
	if got := cut(text, spans); !reflect.DeepEqual(got, []string{"磁盘", "inode"}) {
		t.Fatalf("got %v in %q", got, text)
	}
}

func TestSnippetWithoutHitStartsAtBeginning(t *testing.T) {
	content := strings.Repeat("正文", 100)
	text, spans := snippet(content, []string{"标题词"})
	if strings.HasPrefix(text, ellipsis) || !strings.HasSuffix(text, ellipsis) || len(spans) != 0 {
		t.Fatalf("got %q %v", text, spans)
	}
	short, _ := snippet("短文本", []string{"文"})
	if short != "短文本" {
		t.Fatalf("short content should be whole: %q", short)
	}
}

func TestSnippetJoinsOnlyWrappedCJKLines(t *testing.T) {
	// A long line ending mid-text was wrapped: the break goes. A short line is a heading or a
	// list entry: the break becomes a space. A blank line always separates.
	content := "数据库变更前先做全量备份并核对校验和，变更后需要重\n启数据库\n一、演练目的\n验证全量备份\n\n再看 logs\nnext"
	text, spans := snippet(content, []string{"重启"})
	if text != "数据库变更前先做全量备份并核对校验和，变更后需要重启数据库 一、演练目的 验证全量备份 再看 logs next" {
		t.Fatalf("got %q", text)
	}
	if got := cut(text, spans); !reflect.DeepEqual(got, []string{"重启"}) {
		t.Fatalf("highlights %v", got)
	}
}

func TestLatinHighlightsStartWhereTheIndexCuts(t *testing.T) {
	cases := []struct {
		text, term string
		want       []string
	}{
		{"max_connections", "on", []string{}},
		{"max_connections", "connections", []string{"connections"}},
		{"NotReady", "ready", []string{"Ready"}},
		{"HTTPServer", "server", []string{"Server"}},
		{"ＭＡＸ_ＣＯＮＮ", "conn", []string{"ＣＯＮＮ"}},
		{"重启nginx后", "nginx", []string{"nginx"}},
		{"cert-manager 和 manager", "manager", []string{"manager", "manager"}},
		{"10.0.0.1", "0.1", []string{"0.1"}},
		{"数据库重启", "库重", []string{"库重"}}, // CJK matches anywhere
	}
	for _, c := range cases {
		if got := cut(c.text, highlight(c.text, []string{c.term})); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q in %q: %v, want %v", c.term, c.text, got, c.want)
		}
	}
}
