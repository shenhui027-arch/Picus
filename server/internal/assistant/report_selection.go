package assistant

import (
	"encoding/json"
	"unicode/utf8"

	"picus/internal/auth"
	"picus/internal/pages"
)

// Resolve only the user's current turn. Historical context and compaction
// retain coordinates, never a stale copy of permission-dependent report data.
func (t turn) resolveReportSelections(user auth.User, load func(auth.User, int64, int64) (pages.BlockLookup, error)) error {
	reader := capped(user, t.conversation)
	items := t.user.references
	cache := make(map[[2]int64]pages.BlockLookup)
	total := 0
	for i, item := range items {
		if r := item.Ref.Report; r != nil {
			if !item.Ref.valid() {
				return errSelectionInvalid
			}
			id := [2]int64{r.ID, r.Version}
			lookup := cache[id]
			if lookup == nil {
				var err error
				lookup, err = load(reader, r.ID, r.Version)
				if err != nil {
					return err
				}
				if lookup == nil {
					return errSelectionInvalid
				}
				cache[id] = lookup
			}
			block, ok := lookup(r.Key, pages.BlockSlice{Field: item.Ref.Field, Rows: item.Ref.Rows, From: item.Ref.FromMS, To: item.Ref.ToMS})
			if !ok {
				return errSelectionInvalid
			}
			raw, err := selectionJSON(block)
			if err != nil {
				return err
			}
			masked := json.RawMessage(redactString(string(raw)))
			if !json.Valid(masked) {
				return errSelectionInvalid
			}
			items[i].Data = masked
		}
		total += utf8.RuneCount(items[i].Data)
		if total > maxAttachedChars {
			return errSelectionTooLarge
		}
	}
	return nil
}

// Keep edit grammar away from unrelated turns and untrusted selection text.
const reportEditGuide = "【局部修订】仅在用户明确要求修改所选区块时，先简述依据，再在回答末尾输出唯一的 ```picus-edit 代码块（下一行是一个 JSON 对象，另起一行以 ``` 结束）。只提议，不写入，不调用发布工具。一般分析无需代码块。\n" +
	`格式 {"id":42,"version":3,"edits":[{"key":"latency","kind":"area","width":"full"},{"key":"slow","title":"慢请求","takeaway":"短说明"}]}。id、version、key 必须来自本次同一固定报告的引用，每块仅一次，只填要求改变的字段。禁止编造数据、指令或引用。title 纯文本≤16字，takeaway 纯文本≤240字，无引用标记。width 可为 full/half/one-third/two-thirds，before 指定另一已选区块的 key。图表 kind 仅 line/area、pie/donut、progress/gauge 各组内互换。单轴趋势 series 为保留的原序号数组（从0开始），window 为 {"from_ms":整数,"to_ms":整数}，只能缩小已有的时间窗。普通表格 sort 为 {"field":"现有列key","desc":true}。无法满足时明确说明，不输出无效提议。` + "\n"
