package genui

import (
	"fmt"
	"io"
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

var (
	canvasForbiddenTags = map[string]bool{
		"script": true,
		"iframe": true,
		"object": true,
		"embed":  true,
		"link":   true,
		"meta":   true,
		"base":   true,
	}
	canvasURLAttrs = map[string]bool{
		"src":        true,
		"href":       true,
		"xlink:href": true,
		"action":     true,
		"formaction": true,
		"poster":     true,
		"data":       true,
		"srcset":     true,
		"background": true,
	}
	canvasSafeNamespaces = map[string]bool{
		"http://www.w3.org/2000/svg":         true,
		"http://www.w3.org/1999/xlink":       true,
		"http://www.w3.org/1998/math/mathml": true,
	}
	canvasSafeNamespaceRE    = regexp.MustCompile(`http://www\.w3\.org/(?:2000/svg|1999/xlink|1998/math/mathml)($|["'\s;>])`)
	canvasSafeDataImageRE    = regexp.MustCompile(`(?i)^data:image/(?:png|jpeg|gif|webp);base64,[a-z0-9+/=\s]+$`)
	canvasSafeCSSURLRE       = regexp.MustCompile(`(?i)^\s*(?:"#[A-Za-z_][A-Za-z0-9_:-]*"|'#[A-Za-z_][A-Za-z0-9_:-]*'|#[A-Za-z_][A-Za-z0-9_:-]*)\s*\)`)
	canvasCSSCommentRE       = regexp.MustCompile(`/\*[\s\S]*?\*/`)
	canvasProtocolRelativeRE = regexp.MustCompile(`(?:^|[\s"'` + "`" + `(=,])//(?:[a-z0-9-]+\.)+[a-z]{2,}|["'` + "`" + `]\s*//[^\s"'` + "`" + `]+`)
	canvasJSForbiddenCI      = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(?:^|[^a-z0-9_$])fetch\s*\(`),
		regexp.MustCompile(`(?i)(?:^|[^a-z0-9_$])import\s*\(`),
		regexp.MustCompile(`(?i)(?:^|[^a-z0-9_$])eval\s*\(`),
		regexp.MustCompile(`(?i)(?:^|[^a-z0-9_$])(?:xmlhttprequest|websocket|eventsource|localstorage|sessionstorage|indexeddb)\b`),
		regexp.MustCompile(`(?i)(?:^|[^a-z0-9_$])navigator\s*\.\s*sendbeacon\b`),
		regexp.MustCompile(`(?i)(?:^|[^a-z0-9_$])document\s*\.\s*cookie\b`),
		regexp.MustCompile(`(?i)(?:^|[^a-z0-9_$])window\s*\.\s*(?:parent|top)\b`),
		regexp.MustCompile(`(?i)(?:^|[^a-z0-9_$])(?:parent|top)\s*(?:\.|\[)`),
	}
	canvasJSFunctionCtorRE = regexp.MustCompile(`(?:^|[^a-zA-Z0-9_$])Function\s*\(`)
)

func checkCanvasHTML(path, raw string) error {
	z := html.NewTokenizer(strings.NewReader(raw))
	inStyle := false
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			if z.Err() == io.EOF {
				return nil
			}
			return fmt.Errorf("%s.html 解析失败", path)
		case html.StartTagToken, html.SelfClosingTagToken:
			nameBytes, hasAttr := z.TagName()
			tag := strings.ToLower(string(nameBytes))
			if canvasForbiddenTags[tag] {
				if tag == "script" {
					return fmt.Errorf("%s.html 不能包含 <script> 标签，请将交互脚本放到同级 script 字段", path)
				}
				return fmt.Errorf("%s.html 包含不允许的标签 <%s>", path, tag)
			}
			if tag == "style" && tt == html.StartTagToken {
				inStyle = true
			}
			for hasAttr {
				keyBytes, valBytes, more := z.TagAttr()
				hasAttr = more
				key := strings.ToLower(strings.TrimSpace(string(keyBytes)))
				val := strings.TrimSpace(string(valBytes))
				if err := checkCanvasHTMLAttr(path, key, val); err != nil {
					return err
				}
			}
		case html.EndTagToken:
			nameBytes, _ := z.TagName()
			if strings.ToLower(string(nameBytes)) == "style" {
				inStyle = false
			}
		case html.TextToken:
			if inStyle {
				if err := checkCanvasCSS(path+".html", string(z.Text())); err != nil {
					return err
				}
			}
		}
	}
}

func checkCanvasHTMLAttr(path, key, val string) error {
	if key == "xmlns" || strings.HasPrefix(key, "xmlns:") {
		if !canvasSafeNamespaces[strings.ToLower(val)] {
			return fmt.Errorf("%s.html 属性 %s 仅允许标准 W3C 命名空间", path, key)
		}
		return nil
	}
	if canvasURLAttrs[key] {
		if val == "" || strings.HasPrefix(val, "#") || canvasSafeDataImageRE.MatchString(val) {
			return nil
		}
		return fmt.Errorf("%s.html 属性 %s 不允许外部或非内嵌资源引用", path, key)
	}
	if key == "style" {
		return checkCanvasCSS(path+".html", val)
	}
	if strings.HasPrefix(key, "on") && len(key) > 2 {
		return checkCanvasScript(path+".html", val)
	}
	return nil
}

func checkCanvasCSS(fieldPath, raw string) error {
	cleaned := canvasCSSCommentRE.ReplaceAllString(raw, " ")
	lower := strings.ToLower(cleaned)
	if strings.Contains(lower, "@import") {
		return fmt.Errorf("%s 包含不允许的 CSS @import 规则", fieldPath)
	}
	if strings.Contains(lower, "expression(") {
		return fmt.Errorf("%s 包含不允许的 CSS expression()", fieldPath)
	}
	if hasForbiddenCanvasURL(lower) {
		return fmt.Errorf("%s 包含不允许的外部资源 url() 引用（SVG 锚点仅允许 url(#id)）", fieldPath)
	}
	if strings.Contains(lower, "http://") || strings.Contains(lower, "https://") || canvasProtocolRelativeRE.MatchString(lower) {
		return fmt.Errorf("%s 包含不允许的外部 URL", fieldPath)
	}
	return nil
}

func hasForbiddenCanvasURL(lower string) bool {
	for offset := 0; offset < len(lower); {
		idx := strings.Index(lower[offset:], "url(")
		if idx < 0 {
			return false
		}
		after := offset + idx + len("url(")
		loc := canvasSafeCSSURLRE.FindStringIndex(lower[after:])
		if loc == nil {
			return true
		}
		offset = after + loc[1]
	}
	return false
}

// stripJSComments removes // and /* */ comments while preserving string and template literals.
func stripJSComments(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	var quote byte
	for i := 0; i < len(src); i++ {
		ch := src[i]
		if quote != 0 {
			b.WriteByte(ch)
			if ch == '\\' && i+1 < len(src) {
				i++
				b.WriteByte(src[i])
			} else if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' || ch == '`' {
			quote = ch
			b.WriteByte(ch)
			continue
		}
		if ch == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				for i += 2; i < len(src) && src[i] != '\n'; i++ {
				}
				if i < len(src) {
					b.WriteByte('\n')
				}
				continue
			}
			if src[i+1] == '*' {
				for i += 2; i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/'); i++ {
				}
				i++
				b.WriteByte(' ')
				continue
			}
		}
		b.WriteByte(ch)
	}
	return b.String()
}

func checkCanvasScript(fieldPath, raw string) error {
	cleaned := stripJSComments(raw)
	if canvasJSFunctionCtorRE.MatchString(cleaned) {
		return fmt.Errorf("%s 包含不允许的脚本构造器 Function(", fieldPath)
	}
	for _, re := range canvasJSForbiddenCI {
		if re.MatchString(cleaned) {
			return fmt.Errorf("%s 包含不允许的网络、存储或跨上下文脚本调用", fieldPath)
		}
	}
	lower := canvasSafeNamespaceRE.ReplaceAllString(strings.ToLower(cleaned), "$1")
	if strings.Contains(lower, "http://") || strings.Contains(lower, "https://") || canvasProtocolRelativeRE.MatchString(lower) {
		return fmt.Errorf("%s 包含不允许的外部 URL", fieldPath)
	}
	return nil
}
