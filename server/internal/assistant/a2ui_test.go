package assistant

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

const a2uiCard = `[{"updateComponents":{"surfaceId":"s1","components":[
{"id":"root","component":"Card","child":"col"},
{"id":"col","component":"Column","children":["title","rate","form","go"]},
{"id":"title","component":"Text","text":"**api-gateway**"},
{"id":"rate","component":"Stat","label":"错误率","value":"2.3","unit":"%","tone":"warn"},
{"id":"form","component":"TextField","label":"主机","value":{"@path":"/f/host"}},
{"id":"go","component":"Button","child":"go_t","variant":"primary","action":{"event":{"name":"inspect","context":{"host":{"@path":"/f/host"}}}}},
{"id":"go_t","component":"Text","text":"查看"}]}},
{"updateDataModel":{"surfaceId":"s1","value":{"f":{"host":"web-1"}}}}]`

func TestParseA2UICompletesMessages(t *testing.T) {
	msgs, err := parseA2UI(a2uiCard)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 3 {
		t.Fatalf("messages = %d, want createSurface, updateComponents, updateDataModel", len(msgs))
	}
	for _, m := range msgs {
		if m.Version != "1.0" {
			t.Fatalf("version = %q", m.Version)
		}
	}
	if c := msgs[0].CreateSurface; c == nil || c.SurfaceID != "s1" || c.CatalogID != A2UICatalogID {
		t.Fatalf("first message = %+v, want createSurface of s1 with the console's catalog", msgs[0])
	}
	if msgs[1].UpdateComponents == nil || msgs[2].UpdateDataModel == nil {
		t.Fatalf("order lost: %+v", msgs)
	}
}

func TestParseA2UIAcceptsOneMessagePerLineAndDefaultSurface(t *testing.T) {
	body := `{"version":"1.0","createSurface":{"surfaceId":"x","catalogId":"https://a2ui.org/specification/v1_0/catalogs/basic/catalog.json"}}
{"version":"1.0","updateComponents":{"surfaceId":"x","components":[{"id":"root","component":"Text","text":"hi"}]}}
{"updateComponents":{"components":[{"id":"root","component":"Badge","text":"ok","tone":"good"}]}}`
	msgs, err := parseA2UI(body)
	if err != nil {
		t.Fatal(err)
	}
	var surfaces []string
	for _, m := range msgs {
		if m.CreateSurface != nil {
			surfaces = append(surfaces, m.CreateSurface.SurfaceID)
			if m.CreateSurface.CatalogID != A2UICatalogID {
				t.Fatalf("catalog = %q, want the console's", m.CreateSurface.CatalogID)
			}
		}
	}
	if !slices.Equal(surfaces, []string{"x", "main"}) {
		t.Fatalf("surfaces = %v", surfaces)
	}
}

func TestParseA2UIRejects(t *testing.T) {
	comps := func(list string) string {
		return `[{"updateComponents":{"surfaceId":"s","components":[` + list + `]}}]`
	}
	cases := map[string]string{
		"not json":           `{"updateComponents":`,
		"empty":              ``,
		"no root":            comps(`{"id":"a","component":"Text","text":"x"}`),
		"unknown component":  comps(`{"id":"root","component":"Image","url":"https://evil.example/x.png"}`),
		"missing child":      comps(`{"id":"root","component":"Column","children":["a","b"]},{"id":"a","component":"Text","text":"x"}`),
		"cycle":              comps(`{"id":"root","component":"Card","child":"a"},{"id":"a","component":"Card","child":"root"}`),
		"required prop":      comps(`{"id":"root","component":"Stat","label":"x"}`),
		"function action":    comps(`{"id":"root","component":"Button","child":"t","action":{"functionCall":{"call":"openUrl","args":{"url":"https://x"}}}},{"id":"t","component":"Text","text":"go"}`),
		"two kinds":          `[{"updateComponents":{"components":[{"id":"root","component":"Text","text":"x"}]},"deleteSurface":{"surfaceId":"s"}}]`,
		"delete only":        `[{"deleteSurface":{"surfaceId":"s"}}]`,
		"data only":          `[{"updateDataModel":{"surfaceId":"s","value":{"a":1}}}]`,
		"bad path":           `[{"updateComponents":{"components":[{"id":"root","component":"Text","text":"x"}]}},{"updateDataModel":{"path":"a","value":1}}]`,
		"outside image":      comps(`{"id":"root","component":"Image","url":"https://evil.example/x.png"}`),
		"protocol relative":  comps(`{"id":"root","component":"Video","url":"//evil.example/x.mp4"}`),
		"bound media url":    comps(`{"id":"root","component":"AudioPlayer","url":{"@path":"/u"}}`),
		"data video":         comps(`{"id":"root","component":"Video","url":"data:image/png;base64,AA=="}`),
		"chart kind":         comps(`{"id":"root","component":"Chart","kind":"radar","query":"up"}`),
		"line without query": comps(`{"id":"root","component":"Chart","kind":"line","items":[{"label":"a","value":1}]}`),
		"pie without data":   comps(`{"id":"root","component":"Chart","kind":"pie"}`),
		"gauge without data": comps(`{"id":"root","component":"Chart","kind":"gauge"}`),
		"chart range":        comps(`{"id":"root","component":"Chart","kind":"line","query":"up","range":"3h"}`),
		"chart item value":   comps(`{"id":"root","component":"Chart","kind":"bar","items":[{"label":"a","value":"x"}]}`),
		"modal child":        comps(`{"id":"root","component":"Modal","trigger":"t","content":"gone"},{"id":"t","component":"Text","text":"x"}`),
		"too big":            comps(`{"id":"root","component":"Text","text":"` + strings.Repeat("x", a2uiMaxBytes) + `"}`),
	}
	for name, body := range cases {
		if _, err := parseA2UI(body); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestParseA2UIAcceptsChartsMediaAndModal(t *testing.T) {
	body := `[{"updateComponents":{"components":[
{"id":"root","component":"Column","children":["trend","rank","use","pie","logo","clip","more"]},
{"id":"trend","component":"Chart","kind":"line","title":"CPU","unit":"percent","query":"rate(x[5m])","range":"6h","legend":"{{instance}}"},
{"id":"rank","component":"Chart","kind":"bar","query":"topk(5, up)"},
{"id":"use","component":"Chart","kind":"gauge","value":73.5},
{"id":"pie","component":"Chart","kind":"donut","items":[{"label":"ok","value":7},{"label":"bad","value":1}]},
{"id":"logo","component":"Image","url":"data:image/png;base64,iVBORw0KGgo="},
{"id":"clip","component":"Video","url":"/api/v1/knowledge/files/1"},
{"id":"more","component":"Modal","trigger":"open","content":"detail"},
{"id":"open","component":"Icon","name":"info"},
{"id":"detail","component":"Text","text":"细节"}]}}]`
	if _, err := parseA2UI(body); err != nil {
		t.Fatal(err)
	}
}

func TestA2UIFallbackKeepsTheReadableText(t *testing.T) {
	body := `[{"updateComponents":{"components":[
{"id":"root","component":"Column","children":["t","s","kv","tb","missing"]},
{"id":"t","component":"Text","text":"磁盘告警"},
{"id":"s","component":"Stat","label":"使用率","value":93,"unit":"%"},
{"id":"kv","component":"KeyValue","items":[{"label":"主机","value":"db-1"}]},
{"id":"tb","component":"Table","columns":["挂载点","使用率"],"rows":[["/data","93%"],["/a|b",1]]}]}}]`
	if _, ok := renderA2UI(body); ok {
		t.Fatal("a block with a missing child was accepted")
	}
	got := a2uiFallback(body)
	for _, want := range []string{"磁盘告警", "使用率：93%", "- 主机：db-1", "| 挂载点 | 使用率 |", "| /data | 93% |", `| /a\|b | 1 |`} {
		if !strings.Contains(got, want) {
			t.Errorf("fallback lacks %q:\n%s", want, got)
		}
	}
	if a2uiFallback(`not json`) != "" {
		t.Fatal("text that is not JSON has no fallback")
	}
}

func TestNormalizeA2UI(t *testing.T) {
	text := "先看结论：\n\n```a2ui\n" + a2uiCard + "\n```\n\n然后说明。"
	got := normalizeA2UI(text)
	if !strings.HasPrefix(got, "先看结论：\n\n```a2ui\n[{\"version\":\"1.0\",\"createSurface\"") || !strings.HasSuffix(got, "\n```\n\n然后说明。") {
		t.Fatalf("normalized =\n%s", got)
	}
	if again := normalizeA2UI(got); again != got {
		t.Fatalf("not idempotent:\n%s\n---\n%s", got, again)
	}

	bad := "结论。\n```a2ui\n[{\"updateComponents\":{\"components\":[{\"id\":\"root\",\"component\":\"Video\"}]}}]\n```\n后文"
	if got := normalizeA2UI(bad); got != "结论。\n\n后文" {
		t.Fatalf("unusable block = %q", got)
	}
	textBad := "```a2ui\n[{\"updateComponents\":{\"components\":[{\"id\":\"x\",\"component\":\"Text\",\"text\":\"仍可读\"}]}}]\n```"
	if got := normalizeA2UI(textBad); got != "仍可读" {
		t.Fatalf("fallback = %q", got)
	}
	unclosed := "结论。\n```a2ui\n[{\"updateComponents\""
	if got := normalizeA2UI(unclosed); got != "结论。\n" {
		t.Fatalf("unclosed = %q", got)
	}
	plain := "代码：\n```go\nfmt.Println(1)\n```\n"
	if normalizeA2UI(plain) != plain {
		t.Fatal("other code blocks changed")
	}
}

// streamA2UI feeds text to a scanner in pieces of n bytes (whole runes) and returns what it let
// out, piece by piece.
func streamA2UI(text string, n int) []string {
	var s a2uiScanner
	var out []string
	for text != "" {
		cut := min(n, len(text))
		for cut < len(text) && !utf8.RuneStart(text[cut]) {
			cut++
		}
		out = append(out, s.push(text[:cut]))
		text = text[cut:]
	}
	return append(out, s.flush())
}

func TestA2UIScannerStreams(t *testing.T) {
	text := "先看结论：\n\n```a2ui\n" + a2uiCard + "\n```\n\n然后说明。"
	want := normalizeA2UI(text)
	for _, n := range []int{1, 2, 3, 7, 64, len(text)} {
		pieces := streamA2UI(text, n)
		if got := strings.Join(pieces, ""); got != want {
			t.Fatalf("pieces of %d:\n%s\n---want---\n%s", n, got, want)
		}
		// The placeholder: the opening fence goes out before the block is complete, and no piece
		// carries part of the block's JSON.
		opened := -1
		for i, p := range pieces {
			if strings.Contains(p, "```a2ui") && opened < 0 {
				opened = i
			}
			if strings.Contains(p, `"component"`) && !strings.Contains(p, `"createSurface"`) {
				t.Fatalf("pieces of %d: piece %d lets out part of the block: %q", n, i, p)
			}
		}
		if n < 64 {
			closed := slices.IndexFunc(pieces, func(p string) bool { return strings.Contains(p, "createSurface") })
			if opened < 0 || closed <= opened {
				t.Fatalf("pieces of %d: fence at %d, block at %d", n, opened, closed)
			}
		}
	}
	// Text outside blocks is let out as it comes; only what may still open a block waits.
	if got := streamA2UI("你好，", 3); !slices.Equal(got, []string{"你", "好", "，", ""}) {
		t.Fatalf("plain text held: %q", got)
	}
	if got := streamA2UI("``x\n", 1); !slices.Equal(got, []string{"", "", "``x", "\n", ""}) {
		t.Fatalf("backticks = %q", got)
	}
}

func TestA2UIScannerFallsBackWhileStreaming(t *testing.T) {
	text := "结论\n```a2ui\n[{\"updateComponents\":{\"components\":[{\"id\":\"root\",\"component\":\"Text\",\"text\":\"仍可读\"},{\"id\":\"v\",\"component\":\"Video\"}]}}]\n```\n后文"
	got := strings.Join(streamA2UI(text, 5), "")
	// The opening fence went out already: the block closes empty and the text follows.
	if got != "结论\n```a2ui\n```\n\n仍可读\n后文" {
		t.Fatalf("streamed = %q", got)
	}
	var s a2uiScanner
	out := s.push("结论\n```a2ui\n[{\"updateComponents\"")
	if out != "结论\n```a2ui\n" {
		t.Fatalf("before the cut = %q", out)
	}
	if rest := s.flush(); rest != "```\n" {
		t.Fatalf("unclosed at the end = %q", rest)
	}
	s.push("```a2ui\n[1,")
	s.reset()
	if out := s.push("新的回答\n"); out != "新的回答\n" {
		t.Fatalf("after reset = %q", out)
	}
}

func TestPromptA2UIIsShortAndValid(t *testing.T) {
	if n := utf8.RuneCountInString(promptA2UI); n > 2000 {
		t.Fatalf("prompt is %d runes; it goes with every turn", n)
	}
	// The example in the prompt is a block the console accepts.
	start := strings.Index(promptA2UI, "```a2ui\n") + len("```a2ui\n")
	end := strings.Index(promptA2UI[start:], "\n```")
	if _, err := parseA2UI(promptA2UI[start : start+end]); err != nil {
		t.Fatalf("prompt example: %v", err)
	}
	for _, name := range a2uiComponentNames() {
		if !strings.Contains(promptA2UI, name) {
			t.Errorf("prompt does not name %s", name)
		}
	}
}

// The console renders the same components the server accepts.
func TestA2UICatalogMatchesConsole(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "web", "src", "pages", "assistant", "a2ui", "components.json"))
	if err != nil {
		t.Fatal(err)
	}
	var console struct {
		CatalogID  string   `json:"catalogId"`
		Components []string `json:"components"`
	}
	if err := json.Unmarshal(data, &console); err != nil {
		t.Fatal(err)
	}
	slices.Sort(console.Components)
	if !slices.Equal(console.Components, a2uiComponentNames()) {
		t.Fatalf("console %v, server %v", console.Components, a2uiComponentNames())
	}
	if console.CatalogID != A2UICatalogID {
		t.Fatalf("catalog id: console %q, server %q", console.CatalogID, A2UICatalogID)
	}
}
