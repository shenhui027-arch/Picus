package agent

// The languages a model can be asked to write in, by the console's language codes. The prompts
// themselves stay in Chinese; one line added to the instructions names the language of the answer.
var answerLanguages = map[string]string{
	"zh-CN": "回答语言：请使用简体中文回答。",
	"zh-TW": "回答語言：請使用繁體中文回答，包括標題與表格。",
	"en":    "Answer language: reply in English, headings and tables included; keep tool names, queries and evidence refs such as [E1] as they are.",
}

// DefaultLanguage is the language when nothing else says.
const DefaultLanguage = "zh-CN"

// KnownLanguage reports whether language is one a model can be asked to write in.
func KnownLanguage(language string) bool {
	_, ok := answerLanguages[language]
	return ok
}

// AnswerLanguage is the instruction line for language; DefaultLanguage's for one that is not known.
func AnswerLanguage(language string) string {
	if line, ok := answerLanguages[language]; ok {
		return line
	}
	return answerLanguages[DefaultLanguage]
}
