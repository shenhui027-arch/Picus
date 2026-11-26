package agent

import (
	"cmp"
	"encoding/json"
	"math"
	"slices"
	"strings"
	"unicode"

	"picus/internal/llm"
)

// Tool search (docs/设计/技能路由与工具搜索.md §2): the model finds tools it has not been given in
// full by describing what it needs. Matches are loaded the same way load_tools loads them (in full
// from the next turn, callable at once). Only tools of the run that are neither resident nor loaded
// are searched, so search changes what the model sees, never what the run may do.

// SearchToolsName is the tool the model searches other tools with.
const SearchToolsName = "search_tools"

const (
	searchDefaultLimit = 5
	searchMaxLimit     = 10
	// declareAll bounds the loadable tools listed one per line; above it the system prompt lists
	// categories with counts and points to search_tools.
	declareAll = 30
)

// toolIndex is a BM25 index over a run's loadable tools: name, Brief, Description, Category and
// Tags. Chinese text is indexed by character bigrams as well as words. Built once per run; the
// order of results is stable (score, then name).
type toolIndex struct {
	docs      []toolDocument
	idf       map[string]float64
	avgLength float64
}

type toolDocument struct {
	tool   Tool
	freq   map[string]int
	length int
}

func newToolIndex(tools []Tool) *toolIndex {
	ix := &toolIndex{docs: make([]toolDocument, 0, len(tools)), idf: map[string]float64{}}
	df := map[string]int{}
	total := 0
	for _, tool := range tools {
		fields := []string{tool.Name, tool.Brief, tool.Description, tool.category()}
		terms := toolSearchTerms(strings.Join(append(fields, tool.Tags...), " "))
		doc := toolDocument{tool: tool, freq: map[string]int{}, length: len(terms)}
		for _, term := range terms {
			doc.freq[term]++
		}
		for term := range doc.freq {
			df[term]++
		}
		ix.docs = append(ix.docs, doc)
		total += doc.length
	}
	if len(tools) > 0 {
		ix.avgLength = float64(total) / float64(len(tools))
	}
	for term, count := range df {
		ix.idf[term] = math.Log1p((float64(len(tools)-count) + 0.5) / (float64(count) + 0.5))
	}
	return ix
}

// search returns up to limit tools matching query, restricted to category when it is not "".
func (ix *toolIndex) search(query, category string, limit int) []Tool {
	if limit <= 0 || ix.avgLength == 0 {
		return nil
	}
	terms := toolSearchTerms(query)
	slices.Sort(terms)
	terms = slices.Compact(terms)
	type match struct {
		tool  Tool
		score float64
	}
	var matches []match
	const k1, b = 1.2, 0.75
	for _, doc := range ix.docs {
		if category != "" && doc.tool.category() != category {
			continue
		}
		norm := k1 * (1 - b + b*float64(doc.length)/ix.avgLength)
		var score float64
		for _, term := range terms {
			if freq := float64(doc.freq[term]); freq > 0 {
				score += ix.idf[term] * freq * (k1 + 1) / (freq + norm)
			}
		}
		if score > 0 {
			matches = append(matches, match{doc.tool, score})
		}
	}
	slices.SortFunc(matches, func(a, b match) int {
		if order := cmp.Compare(b.score, a.score); order != 0 {
			return order
		}
		return cmp.Compare(a.tool.Name, b.tool.Name)
	})
	var found []Tool
	for _, m := range matches[:min(len(matches), limit)] {
		found = append(found, m.tool)
	}
	return found
}

// toolSearchTerms keeps contiguous Han words and their overlapping bigrams. A script change,
// punctuation, or whitespace ends a word, so PromQL查询 and query_promql both split as expected.
func toolSearchTerms(text string) []string {
	var terms []string
	start := 0
	inWord, han := false, false
	add := func(end int) {
		word := text[start:end]
		terms = append(terms, strings.ToLower(word))
		if han {
			chars := []rune(word)
			if len(chars) > 2 {
				for i := 1; i < len(chars); i++ {
					terms = append(terms, string(chars[i-1:i+1]))
				}
			}
		}
	}
	for i, r := range text {
		wordRune := unicode.IsLetter(r) || unicode.IsDigit(r)
		hanRune := unicode.Is(unicode.Han, r)
		if inWord && (!wordRune || hanRune != han) {
			add(i)
			inWord = false
		}
		if wordRune && !inWord {
			start, inWord, han = i, true, hanRune
		}
	}
	if inWord {
		add(len(text))
	}
	return terms
}

const searchToolsSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["query"],
  "properties": {
    "query": {"type": "string", "description": "用关键词或一句话描述需要的工具。"},
    "category": {"type": "string", "description": "可选，按分类清单中的名称筛选。"},
    "limit": {"type": "integer", "minimum": 1, "maximum": 10, "default": 5, "description": "命中数量上限，默认 5，最多 10。"}
  }
}`

func searchToolsSpec() llm.ToolSpec {
	return llm.ToolSpec{
		Name:        SearchToolsName,
		Description: "按需要描述查找本次运行尚未加载的工具。命中的工具会立即加载，可以直接调用。没有命中时会列出剩余工具的分类与数量。",
		Schema:      json.RawMessage(searchToolsSchema),
	}
}
