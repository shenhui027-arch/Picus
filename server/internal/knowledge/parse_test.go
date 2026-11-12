package knowledge

import (
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func userMessage(t *testing.T, err error) string {
	t.Helper()
	var ue *userError
	if !errors.As(err, &ue) {
		t.Fatalf("want a user error, got %v", err)
	}
	return ue.message
}

func TestDecodeText(t *testing.T) {
	gbk, err := simplifiedchinese.GBK.NewEncoder().String("磁盘满了\r\n先看 df -h\r\n")
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"\xEF\xBB\xBF带 BOM 的文本": "带 BOM 的文本",
		gbk:                     "磁盘满了\n先看 df -h\n",
		"老式\r换行":                "老式\n换行",
	}
	for input, want := range cases {
		got, err := decodeText([]byte(input))
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v", input, got, err)
		}
	}
	// UTF-16 with a BOM, and bytes that are not text in any encoding.
	for _, input := range [][]byte{{0xFF, 0xFE, 'a', 0, 'b', 0}, {0x81, 0x20, 0xFF, 0xFE}} {
		_, err := decodeText(input)
		if msg := userMessage(t, err); !strings.Contains(msg, "编码无法识别") {
			t.Errorf("%x: %q", input, msg)
		}
	}
}

func TestSplitFrontMatter(t *testing.T) {
	meta, body := splitFrontMatter("---\ntitle: 磁盘告警处置\ntype: Runbook\nowner: 平台组\nupdated: 2026-10-20\n---\n# 正文标题\n")
	if meta != (frontMatter{title: "磁盘告警处置", docType: "Runbook", owner: "平台组", updated: "2026-10-20"}) || body != "# 正文标题\n" {
		t.Fatalf("got %+v %q", meta, body)
	}
	// Invalid YAML: no front matter, the whole file is body.
	text := "---\ntitle: [unclosed\n---\n正文"
	if meta, body := splitFrontMatter(text); meta != (frontMatter{}) || body != text {
		t.Fatalf("invalid yaml: %+v %q", meta, body)
	}
	// An opening line without a closing one is not front matter.
	if _, body := splitFrontMatter("---\n只是一条分隔线"); body != "---\n只是一条分隔线" {
		t.Fatalf("unclosed: %q", body)
	}
	if meta, body := splitFrontMatter("---\nowner: 123\n---"); meta.owner != "123" || body != "" {
		t.Fatalf("closing at end of file: %+v %q", meta, body)
	}
}

func TestMetadataParsing(t *testing.T) {
	for input, want := range map[string]string{"sop": "sop", "RUNBOOK": "runbook", "历史案例": "case", "产品手册": "manual", " Sop ": "sop"} {
		if got, err := parseDocType(input); err != nil || got != want {
			t.Errorf("%q: got %q, %v", input, got, err)
		}
	}
	if msg := userMessage(t, func() error { _, err := parseDocType("wiki"); return err }()); !strings.Contains(msg, "runbook（Runbook）") {
		t.Errorf("type error should list the choices: %q", msg)
	}
	for p, want := range map[string]string{
		"ops/runbooks/redis.md": "runbook", "复盘/2026-08.md": "case", "mysql-parameter-handbook.md": "manual",
		"db-change-checklist.md": "sop", "notes.md": "sop",
	} {
		if got := guessDocType(p); got != want {
			t.Errorf("%s: got %s, want %s", p, got, want)
		}
	}
	shanghai, _ := time.LoadLocation("Asia/Shanghai")
	if got, err := parseUpdated("2026-10-20", shanghai); err != nil || got.Format(time.RFC3339) != "2026-10-20T00:00:00+08:00" {
		t.Errorf("date: %v %v", got, err)
	}
	if got, err := parseUpdated("2026-10-20T08:30:00Z", shanghai); err != nil || !got.Equal(time.Date(2026, 10, 20, 8, 30, 0, 0, time.UTC)) {
		t.Errorf("rfc3339: %v %v", got, err)
	}
	if _, err := parseUpdated("昨天", shanghai); err == nil {
		t.Error("an unreadable date should fail")
	}
}

func TestFormatOf(t *testing.T) {
	for name, want := range map[string]string{"a.md": "markdown", "B.MARKDOWN": "markdown", "x.txt": "text", "app.log": "text", "w.docx": "docx", "p.pdf": "pdf"} {
		if got, err := formatOf(name); err != nil || got != want {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
	if msg := userMessage(t, func() error { _, err := formatOf("表.xls"); return err }()); msg != "不支持的文件类型 .xls，目前支持 Markdown、纯文本、Word（.docx）和 PDF" {
		t.Errorf("xls: %q", msg)
	}
	if msg := userMessage(t, func() error { _, err := formatOf("old.doc"); return err }()); !strings.Contains(msg, "另存为 .docx") {
		t.Errorf("doc: %q", msg)
	}
}
