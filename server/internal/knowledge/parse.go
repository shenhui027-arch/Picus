package knowledge

import (
	"bytes"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"gopkg.in/yaml.v3"
)

// Document types and the names the console shows for them.
var docTypes = []struct{ code, name string }{
	{"sop", "SOP"},
	{"runbook", "Runbook"},
	{"case", "历史案例"},
	{"manual", "产品手册"},
	{"code", "代码仓库"},
}

const docTypeChoices = "sop（SOP）、runbook（Runbook）、case（历史案例）、manual（产品手册）"

// parseDocType accepts a type code or its display name, ignoring case.
func parseDocType(value string) (string, error) {
	value = strings.TrimSpace(value)
	for _, t := range docTypes {
		if t.code != "code" && (strings.EqualFold(value, t.code) || strings.EqualFold(value, t.name)) {
			return t.code, nil
		}
	}
	return "", userErrorCode("knowledge.invalid_type", "文档类型「%s」无法识别，可选：%s", value, docTypeChoices)
}

func isDocType(code string) bool {
	for _, t := range docTypes {
		if t.code == code {
			return true
		}
	}
	return false
}

// guessDocType infers the type from words in the file's path.
func guessDocType(filePath string) string {
	p := strings.ToLower(filePath)
	rules := []struct {
		code  string
		words []string
	}{
		{"runbook", []string{"runbook"}},
		{"case", []string{"case", "案例", "复盘"}},
		{"manual", []string{"manual", "handbook", "手册"}},
		{"sop", []string{"sop", "checklist", "检查单", "规范", "流程"}},
	}
	for _, rule := range rules {
		for _, word := range rule.words {
			if strings.Contains(p, word) {
				return rule.code
			}
		}
	}
	return "sop"
}

// formatOf maps a file name to the document format by its extension.
func formatOf(name string) (string, error) {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".md", ".markdown":
		return "markdown", nil
	case ".txt", ".text", ".log":
		return "text", nil
	case ".docx":
		return "docx", nil
	case ".pdf":
		return "pdf", nil
	case ".doc":
		return "", userErrorCode("knowledge.legacy_doc", "不支持旧版 Word 格式 .doc，请在 Word 里另存为 .docx 后再导入")
	case "":
		return "", userErrorCode("knowledge.no_extension", "文件没有扩展名，无法判断类型；目前支持 Markdown、纯文本、Word（.docx）和 PDF")
	}
	return "", userErrorCode("knowledge.unsupported_type", "不支持的文件类型 %s，目前支持 Markdown、纯文本、Word（.docx）和 PDF", ext)
}

var errUnknownEncoding = userErrorCode("knowledge.unknown_encoding", "文件编码无法识别，请转成 UTF-8 后再导入")

// toUTF8 returns s as is when it is UTF-8 and reads it as GB18030 otherwise; ok is false when
// it is neither.
func toUTF8(s string) (string, bool) {
	if utf8.ValidString(s) {
		return s, true
	}
	decoded, err := simplifiedchinese.GB18030.NewDecoder().String(s)
	return decoded, err == nil && !strings.ContainsRune(decoded, utf8.RuneError)
}

// decodeText turns an uploaded text file into UTF-8 with \n line endings. Files that are not
// UTF-8 are read as GB18030, the superset of GBK that Chinese Windows tools write.
func decodeText(data []byte) (string, error) {
	text, ok := toUTF8(string(bytes.TrimPrefix(data, []byte("\xEF\xBB\xBF"))))
	if !ok {
		return "", errUnknownEncoding
	}
	// A NUL never appears in text; it marks a binary file or UTF-16.
	if strings.ContainsRune(text, 0) {
		return "", errUnknownEncoding
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.ReplaceAll(text, "\r", "\n"), nil
}

// frontMatter holds the keys read from a Markdown file's YAML header.
type frontMatter struct {
	title, docType, owner, updated string
	service, environment, verified string
}

// splitFrontMatter separates a leading "---" YAML block from the body. Invalid YAML means the
// file has no front matter and all of it is body.
func splitFrontMatter(text string) (frontMatter, string) {
	if !strings.HasPrefix(text, "---\n") {
		return frontMatter{}, text
	}
	rest := text[len("---\n"):]
	var header, body string
	if strings.HasPrefix(rest, "---\n") || rest == "---" {
		header, body = "", strings.TrimPrefix(strings.TrimPrefix(rest, "---"), "\n")
	} else if i := strings.Index(rest, "\n---\n"); i >= 0 {
		header, body = rest[:i], rest[i+len("\n---\n"):]
	} else if strings.HasSuffix(rest, "\n---") {
		header, body = strings.TrimSuffix(rest, "\n---"), ""
	} else {
		return frontMatter{}, text
	}
	// Nodes keep scalars as written, so a date stays "2026-10-20" instead of becoming a UTC time.
	var values map[string]yaml.Node
	if err := yaml.Unmarshal([]byte(header), &values); err != nil {
		return frontMatter{}, text
	}
	str := func(key string) string {
		if node := values[key]; node.Kind == yaml.ScalarNode && node.ShortTag() != "!!null" {
			return strings.TrimSpace(node.Value)
		}
		return ""
	}
	return frontMatter{title: str("title"), docType: str("type"), owner: str("owner"), updated: str("updated"),
		service: str("service"), environment: str("environment"), verified: str("verified")}, body
}

// parseUpdated reads a date (YYYY-MM-DD, taken in the site's time zone) or an RFC 3339 time.
func parseUpdated(value string, loc *time.Location) (time.Time, error) {
	if t, err := time.ParseInLocation(time.DateOnly, value, loc); err == nil {
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t, nil
	}
	return time.Time{}, userErrorCode("knowledge.invalid_updated", "front matter 里的 updated「%s」不是有效日期，请写成 YYYY-MM-DD", value)
}

// parseVerified reads the date a document was last checked (YYYY-MM-DD) and returns it in that
// form, which is how the database takes it and the API shows it.
func parseVerified(value string) (string, error) {
	t, err := time.Parse(time.DateOnly, value)
	if err != nil {
		return "", userErrorCode("knowledge.invalid_verified", "front matter 里的 verified「%s」不是有效日期，请写成 YYYY-MM-DD", value)
	}
	return t.Format(time.DateOnly), nil
}

// maxTitleRunes caps titles and headings: the title goes into the index of every chunk, and an
// unbounded one could push a chunk past PostgreSQL's tsvector size limit.
const maxTitleRunes = 200

func truncateRunes(s string, n int) string {
	if rs := []rune(s); len(rs) > n {
		return string(rs[:n])
	}
	return s
}
