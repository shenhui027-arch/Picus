package agent

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestCheckArguments(t *testing.T) {
	schema := json.RawMessage(`{"type":"object","required":["name"],"properties":{
		"name":{"type":"string","maxLength":2},
		"limit":{"type":"integer","minimum":1,"maximum":5},
		"ratio":{"type":"number"},
		"on":{"type":"boolean"},
		"tags":{"type":"array","maxItems":1,"items":{"type":"string"}},
		"mode":{"type":"string","enum":["a","b"]},
		"either":{"type":["integer","null"]},
		"nested":{"type":"object","required":["id"],"properties":{"id":{"type":"integer"},"kind":{"type":"string","enum":["x"]}}},
		"items":{"type":"array","items":{"type":"object","required":["ref"],"properties":{"ref":{"type":"string"}}}}}}`)
	cases := []struct {
		name, args string
		want       string   // the converted arguments; "" when they are not a JSON object
		problems   []string // in order
	}{
		{"as written", `{"name":"abc","limit":3}`, `{"name":"abc","limit":3}`, nil},
		{"nothing at all", ``, `{}`, []string{"name：缺少这个必填字段"}},
		{"null", `null`, `{}`, []string{"name：缺少这个必填字段"}},
		{"numbers, booleans and lists written loosely", `{"name":"n","limit":" 4 ","ratio":"0.5","on":"false","tags":"x"}`,
			`{"limit":4,"name":"n","on":false,"ratio":0.5,"tags":["x"]}`, nil},
		{"a number or boolean where a string is expected", `{"name":7,"tags":[true]}`, `{"name":"7","tags":["true"]}`, nil},
		{"nested values converted", `{"name":"n","nested":{"id":"9"},"items":{"ref":5}}`, `{"items":[{"ref":"5"}],"name":"n","nested":{"id":9}}`, nil},
		{"no length, count or range is checked, nor unknown fields", `{"name":"long name","limit":50,"tags":["a","b"],"zzz":1}`, `{"name":"long name","limit":50,"tags":["a","b"],"zzz":1}`, nil},
		{"null is a field left out", `{"name":"n","limit":null,"mode":null}`, `{"name":"n","limit":null,"mode":null}`, nil},
		{"an empty optional enum is a field left out", `{"name":"n","mode":""}`, `{"name":"n","mode":""}`, nil},
		{"type lists", `{"name":"n","either":null}`, `{"name":"n","either":null}`, nil},
		{"what cannot be converted", `{"name":["n"],"limit":"2.5","on":"yes","mode":"c","nested":{"kind":"y"},"items":[{}]}`,
			`{"name":["n"],"limit":"2.5","on":"yes","mode":"c","nested":{"kind":"y"},"items":[{}]}`, []string{
				"items[0].ref：缺少这个必填字段",
				"limit：应为整数，收到的是字符串 \"2.5\"",
				"mode：只能取 a、b，收到的是 \"c\"",
				"name：应为字符串，收到的是数组",
				"nested.id：缺少这个必填字段",
				"nested.kind：只能取 x，收到的是 \"y\"",
				"on：应为布尔值（true 或 false），收到的是字符串 \"yes\"",
			}},
		{"a required field null", `{"name":null}`, `{"name":null}`, []string{"name：缺少这个必填字段"}},
		{"not JSON", `{"name":`, ``, []string{"（参数整体）：不是合法的 JSON"}},
		{"trailing data", `{"name":"n"} {}`, ``, []string{"（参数整体）：不是合法的 JSON"}},
		{"not an object", `"name"`, ``, []string{"（参数整体）：应为 JSON 对象，收到的是字符串 \"name\""}},
	}
	for _, c := range cases {
		args, problems := CheckArguments(schema, json.RawMessage(c.args))
		if string(args) != c.want || !slices.Equal(problems, c.problems) {
			t.Errorf("%s:\n got %s %q\nwant %s %q", c.name, args, problems, c.want, c.problems)
		}
	}
}

// Arguments that need no conversion are passed on byte for byte, spacing and key order included.
func TestCheckArgumentsKeepsArgumentsAsWritten(t *testing.T) {
	raw := `{ "z": 1, "a": "<b>&" }`
	if args, problems := CheckArguments(json.RawMessage(`{"type":"object","properties":{"a":{"type":"string"}}}`), json.RawMessage(raw)); string(args) != raw || problems != nil {
		t.Fatalf("%s %q", args, problems)
	}
	// Converted ones are written out again without escaping what HTML would.
	if args, _ := CheckArguments(json.RawMessage(`{"type":"object","properties":{"n":{"type":"integer"}}}`), json.RawMessage(`{"n":"1","a":"<b>&"}`)); string(args) != `{"a":"<b>&","n":1}` {
		t.Fatalf("%s", args)
	}
}

// A schema the checker cannot read refuses nothing but a call that is not a JSON object.
func TestCheckArgumentsWithoutAReadableSchema(t *testing.T) {
	for _, schema := range []string{``, `not json`, `[]`, `{"type":"object","properties":{"a":"string"}}`, `{"type":"strange"}`} {
		if args, problems := CheckArguments(json.RawMessage(schema), json.RawMessage(`{"a":1}`)); string(args) != `{"a":1}` || problems != nil {
			t.Errorf("schema %q: %s %q", schema, args, problems)
		}
	}
}

func TestSameCall(t *testing.T) {
	a := sameCall("q", json.RawMessage(`{"b":1,"a":[1, 2]}`))
	if a != sameCall("q", json.RawMessage(` { "a": [1,2], "b": 1 } `)) || a == sameCall("q", json.RawMessage(`{"a":[1,2],"b":2}`)) || a == sameCall("r", json.RawMessage(`{"b":1,"a":[1,2]}`)) {
		t.Fatal("canonical form")
	}
	if sameCall("q", json.RawMessage(`{"a":`)) != sameCall("q", json.RawMessage(` {"a": `)) || !strings.HasPrefix(sameCall("q", nil), "q") {
		t.Fatal("text that is not JSON")
	}
}
