package main

import (
	"fmt"
	"strings"
)

// lang is the language a report body is written in: the one the description of submit_report asks
// for. Only the fixed wording of the fake model follows it; what it quotes from tool results stays
// as the tools wrote it.
type lang int

const (
	langZhCN lang = iota
	langZhTW
	langEn
)

// reportLang reads the language from the description of submit_report.
func reportLang(t *turn) lang {
	for _, tool := range t.req.Tools {
		if tool.Function.Name != toolSubmit {
			continue
		}
		switch {
		case strings.Contains(tool.Function.Description, "English"):
			return langEn
		case strings.Contains(tool.Function.Description, "繁體中文"):
			return langZhTW
		}
	}
	return langZhCN
}

// phrases holds each fixed wording of a report as Simplified Chinese, Traditional Chinese, English.
var phrases = map[string][3]string{
	"toolFailed":   {"%s 没有取到：%s", "%s 沒有取到：%s", "%s returned nothing: %s"},
	"toolData":     {"%s 取得了 %s 的数据。", "%s 取得了 %s 的資料。", "%s returned data for %s."},
	"badRef":       {"（验收用：这条引用并不存在）", "（驗收用：這條引用並不存在）", "(for acceptance: this reference does not exist)"},
	"noAnomaly":    {"系统没有发现显著异常，暂时无法确定根因。", "系統沒有發現顯著異常，暫時無法確定根因。", "The platform found no significant anomaly; the root cause cannot be determined yet."},
	"shortHistory": {"基线历史不足，系统给出的只是线索，分不清是这次新出现的还是平时就有，不能据此认定根因。", "基線歷史不足，系統給出的只是線索，分不清是這次新出現的還是平時就有，不能據此認定根因。", "The baseline history is too short: the platform's leads cannot tell what is new from what is usual, so no root cause is drawn from them."},
	"noEvidence":   {"没有任何一次工具调用成功，无法给出依据。", "沒有任何一次工具呼叫成功，無法給出依據。", "No tool call succeeded, so there is no evidence to give."},
	"noLogs":       {"没有取到日志，缺少报错依据。", "沒有取到日誌，缺少報錯依據。", "No logs were retrieved, so there is no error evidence."},
	"noClearError": {"错误率升高，但日志里没有找到明确的报错", "錯誤率升高，但日誌裡沒有找到明確的報錯", "The error rate rose, but the logs show no clear error"},
	"poolExhaust":  {"数据库连接耗尽：%s 的报错日志集中在连接池/连接相关错误", "資料庫連線耗盡：%s 的報錯日誌集中在連線池／連線相關錯誤", "Database connections exhausted: the errors of %s are mostly connection pool errors"},
	"topError":     {"日志中出现最多的报错：%s", "日誌中出現最多的報錯：%s", "Most frequent error in the logs: %s"},
	"kbDisagrees":  {"知识库《%s》的说法与本次证据不一致，以本次证据为准", "知識庫《%s》的說法與本次證據不一致，以本次證據為準", "The knowledge base article \"%s\" disagrees with this evidence; the evidence prevails"},
	"actLogs":      {"查看 %s 的报错日志与相关调用链", "查看 %s 的報錯日誌與相關呼叫鏈", "Check the error logs and related traces of %s"},
	"actConsider":  {"经审批后评估重启 %s 或回滚最近一次变更", "經審批後評估重啟 %s 或回滾最近一次變更", "After approval, consider restarting %s or rolling back the latest change"},
	"actPoolFix":   {"提交工单：核对连接池上限、慢查询与连接泄漏，做根治", "提交工單：核對連線池上限、慢查詢與連線洩漏，做根治", "File a ticket: check the pool size, slow queries and connection leaks for a lasting fix"},
	"actRestart":   {"经审批后重启 %s 或回滚最近一次变更", "經審批後重啟 %s 或回滾最近一次變更", "After approval, restart %s or roll back the latest change"},
	"actMoreData":  {"提交工单：补齐日志与指标后继续排查", "提交工單：補齊日誌與指標後繼續排查", "File a ticket: collect the missing logs and metrics, then continue"},
	"actCase":      {"参考历史案例《%s》的处置", "參考歷史案例《%s》的處置", "Follow the handling of the past case \"%s\""},
	"rankedLower":  {"名次靠后，证据弱于所选候选", "名次靠後，證據弱於所選候選", "Ranked lower, with weaker evidence than the chosen candidate"},
	"change":       {"变化：", "變化：", "change: "},
	"firstFailure": {"首个失败调用：", "首個失敗呼叫：", "first failing call: "},
	"viewed":       {"已查看", "已查看", "viewed"},
	"callFailed":   {"调用失败", "呼叫失敗", "failed"},
	"check":        {"%s（%s，%s）", "%s（%s，%s）", "%s (%s, %s)"},
	"noRefutation": {"未取得可引用的补查结果，尚未推翻排第一的候选。", "未取得可引用的補查結果，尚未推翻排第一的候選。", "No further result could be cited; the top candidate has not been refuted."},
	"refuted":      {"为尝试推翻排第一的候选，检查了%s；现有结果没有推翻该候选。", "為嘗試推翻排第一的候選，檢查了%s；現有結果沒有推翻該候選。", "To try to refute the top candidate, checked %s; the results do not refute it."},
	"recoveryFact": {"已取得这次查询的结果，仍需核对根因。", "已取得這次查詢的結果，仍需核對根因。", "This query returned data; the root cause still needs confirmation."},
	"recoveryGap":  {"仍缺少确认根因所需的独立依据。", "仍缺少確認根因所需的獨立依據。", "Independent evidence is still needed to confirm the root cause."},
	"recoveryAct":  {"补查缺失数据并人工确认根因", "補查缺失資料並人工確認根因", "Collect missing data and review the cause"},
}

// f is a phrase in l, filled in like fmt.Sprintf.
func (l lang) f(key string, a ...any) string {
	p, ok := phrases[key]
	if !ok {
		panic("fakellm: no phrase " + key)
	}
	if len(a) == 0 {
		return p[l]
	}
	return fmt.Sprintf(p[l], a...)
}

// list joins items the way l writes a list: 、 in Chinese, a comma in English.
func (l lang) list(items []string) string {
	if l == langEn {
		return strings.Join(items, ", ")
	}
	return strings.Join(items, "、")
}

// sep joins the parts of a sentence: ；in Chinese, ; in English.
func (l lang) sep() string {
	if l == langEn {
		return "; "
	}
	return "；"
}

// stop ends a sentence.
func (l lang) stop() string {
	if l == langEn {
		return "."
	}
	return "。"
}

// comma separates the items of a clause.
func (l lang) comma() string {
	if l == langEn {
		return ", "
	}
	return "，"
}
