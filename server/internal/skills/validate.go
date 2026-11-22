package skills

import (
	"cmp"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Checker checks skills against the rules a Picus skill must follow.
type Checker struct {
	// Tools are the names of the platform's tools. An empty list skips tool checks.
	Tools []string
}

var (
	skillNamePattern       = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	skillToolPattern       = regexp.MustCompile(`^(query|get|search|list)_[a-z0-9_]+$`)
	skillDatasourcePattern = regexp.MustCompile(`(?i)\b(zabbix|datadog|splunk|new relic|jaeger|skywalking|graylog|kibana|influxdb)\b`)
	skillLinkPattern       = regexp.MustCompile(`\[[^\[\]]*\]\([ \t]*(?:<([^<>]+)>|((?:[^\s()<>]|\([^()\s]*\))+))(?:[ \t]+(?:"[^"]*"|'[^']*'|\([^)]*\)))?[ \t]*\)`)
	skillBacktickPattern   = regexp.MustCompile("`+")
	skillFencePattern      = regexp.MustCompile("^ {0,3}(`{3,})([^`]*)$")
	skillDrivePathPattern  = regexp.MustCompile(`^[a-zA-Z]:/`)
	descriptionTriggers    = []string{
		"时", "当", "如果", "用于", "出现", "遇到", "发生", "之后", "之前",
		"時", "當", "用於", "出現", "發生", "之後",
		"when", "if", "use ", "after", "before",
	}
)

// Check reads SKILL.md and checks references and tool declarations against the skill's other files.
func (c Checker) Check(dir string, data []byte, files []string, read func(file string) ([]byte, error)) (Package, []Finding) {
	if data == nil {
		return Package{}, []Finding{finding("skill-md-missing", skillFile, "", 0)}
	}
	meta, body, bodyLine, problem := parseSkillDocument(data)
	if problem != "" {
		return Package{}, []Finding{finding("frontmatter-invalid", skillFile, "", 0, problem)}
	}

	files = slices.Clone(files)
	slices.Sort(files)
	pkg := Package{Meta: meta, Body: body, Files: files}
	var findings []Finding
	add := func(rule, field string, args ...any) {
		findings = append(findings, finding(rule, skillFile, field, 0, args...))
	}

	if strings.TrimSpace(meta.Name) == "" {
		add("name-missing", "name")
	} else {
		if len(meta.Name) > maxName || !skillNamePattern.MatchString(meta.Name) {
			add("name-format", "name", maxName)
		}
		// The console keeps these two words for its own pages and for the upload address.
		if meta.Name == "new" || meta.Name == "upload" {
			add("name-reserved", "name", meta.Name)
		}
		if dir != "" && dir != meta.Name {
			add("name-dir-mismatch", "name", meta.Name, dir)
		}
	}
	if strings.TrimSpace(meta.Description) == "" {
		add("description-missing", "description")
	} else {
		if utf8.RuneCountInString(meta.Description) > maxDescription {
			add("description-too-long", "description", maxDescription)
		}
		if descriptionIsVague(meta) {
			add("description-vague", "description")
		}
		description := strings.ToLower(meta.Description)
		if !slices.ContainsFunc(descriptionTriggers, func(trigger string) bool {
			return strings.Contains(description, trigger)
		}) {
			add("description-no-trigger", "description")
		}
	}
	if utf8.RuneCountInString(meta.Compatibility) > maxCompatibility {
		add("compatibility-too-long", "compatibility", maxCompatibility)
	} else if strings.TrimSpace(meta.Compatibility) != "" {
		if _, ok := ParseCompatibility(meta.Compatibility); !ok {
			add("compatibility-format", "compatibility")
		}
	}
	if len(c.Tools) != 0 {
		for _, tool := range meta.Tools() {
			if !slices.Contains(c.Tools, tool) {
				add("unknown-tool", "metadata."+metaTools, tool)
			}
		}
	}
	for field := range meta.Extra {
		add("unknown-field", field, field)
	}
	tools, toolFindings := toolsOf(files, read)
	pkg.Tools = tools
	findings = append(findings, toolFindings...)

	if body == "" {
		add("body-empty", "")
	} else {
		if utf8.RuneCountInString(body) > maxBodyRunes {
			add("body-too-large", "", maxBodyRunes)
		}
		if strings.Count(body, "\n")+1 > adviseBodyLines {
			add("body-long", "", adviseBodyLines)
		}
		findings = c.checkSkillBody(findings, body, bodyLine, files)
	}

	slices.SortStableFunc(findings, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(a.Level, b.Level), cmp.Compare(a.File, b.File),
			cmp.Compare(a.Line, b.Line), cmp.Compare(a.Rule, b.Rule), cmp.Compare(a.Field, b.Field))
	})
	return pkg, findings
}

func descriptionIsVague(meta Meta) bool {
	removeSpace := func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}
	description := strings.Map(removeSpace, meta.Description)
	minimum := 20
	if strings.ContainsFunc(description, func(r rune) bool {
		return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Bopomofo)
	}) {
		minimum = 10
	}
	return utf8.RuneCountInString(description) < minimum ||
		description == meta.Name || description == strings.Map(removeSpace, meta.Title(""))
}

func (c Checker) checkSkillBody(findings []Finding, body string, firstLine int, files []string) []Finding {
	fenceSize := 0
	lineNumber := firstLine - 1
	for line := range strings.SplitSeq(body, "\n") {
		lineNumber++
		fence := skillFencePattern.FindStringSubmatch(line)
		if fenceSize != 0 {
			if fence != nil && len(fence[1]) >= fenceSize && strings.TrimSpace(fence[2]) == "" {
				fenceSize = 0
			}
			continue
		}
		if fence != nil {
			fenceSize = len(fence[1])
			continue
		}

		codeSpans := skillCodeSpans(line)
		for _, span := range codeSpans {
			code := line[span[1]:span[2]]
			if (strings.HasPrefix(code, "scripts/") || strings.HasPrefix(code, "references/") ||
				strings.HasPrefix(code, "assets/")) && !strings.ContainsFunc(code, unicode.IsSpace) {
				findings = checkSkillReference(findings, files, code, lineNumber)
			}
			if len(c.Tools) != 0 && skillToolPattern.MatchString(code) && !slices.Contains(c.Tools, code) {
				findings = append(findings, finding("unknown-tool", skillFile, "", lineNumber, code))
			}
		}
		for _, link := range skillLinkPattern.FindAllStringSubmatchIndex(line, -1) {
			start := link[0]
			for len(codeSpans) != 0 && codeSpans[0][3] <= start {
				codeSpans = codeSpans[1:]
			}
			if len(codeSpans) != 0 && codeSpans[0][0] <= start {
				continue
			}
			if skillMarkdownEscaped(line, start) ||
				(start > 0 && line[start-1] == '!' && !skillMarkdownEscaped(line, start-1)) {
				continue
			}
			// The first capture is an angle-bracket destination, the second a bare one.
			target := ""
			if link[2] >= 0 {
				target = line[link[2]:link[3]]
			} else {
				target = line[link[4]:link[5]]
			}
			if strings.Contains(target, "://") || strings.HasPrefix(target, "#") ||
				strings.HasPrefix(strings.ToLower(target), "mailto:") {
				continue
			}
			target, _, _ = strings.Cut(target, "#")
			findings = checkSkillReference(findings, files, target, lineNumber)
		}
		for _, backend := range skillDatasourcePattern.FindAllString(line, -1) {
			findings = append(findings, finding("unknown-datasource", skillFile, "", lineNumber, backend))
		}
	}
	return findings
}

// skillCodeSpans records the start and end of each delimiter in a single line.
func skillCodeSpans(line string) [][4]int {
	runs := skillBacktickPattern.FindAllStringIndex(line, -1)
	if len(runs) < 2 {
		return nil
	}
	// A span closes at the next run of the same length. Index zero means there is no later run.
	next := make([]int, len(runs))
	byLength := make(map[int]int)
	for i := len(runs) - 1; i >= 0; i-- {
		length := runs[i][1] - runs[i][0]
		next[i] = byLength[length]
		byLength[length] = i
	}
	var spans [][4]int
	for i := 0; i < len(runs); i++ {
		start, end := runs[i], next[i]
		if end == 0 || skillMarkdownEscaped(line, start[0]) {
			continue
		}
		spans = append(spans, [4]int{start[0], start[1], runs[end][0], runs[end][1]})
		i = end
	}
	return spans
}

func skillMarkdownEscaped(line string, index int) bool {
	slashes := 0
	for index > 0 && line[index-1] == '\\' {
		index--
		slashes++
	}
	return slashes%2 != 0
}

func checkSkillReference(findings []Finding, files []string, target string, line int) []Finding {
	slashed := strings.ReplaceAll(target, "\\", "/")
	// A link that starts at the root is a page of some site, not a file of the skill; SKILL.md is the skill itself.
	if path.IsAbs(slashed) || path.Clean(slashed) == skillFile {
		return findings
	}
	if skillDrivePathPattern.MatchString(slashed) || slices.Contains(strings.Split(slashed, "/"), "..") {
		return append(findings, finding("reference-outside", skillFile, "", line, target))
	}
	if _, exists := slices.BinarySearch(files, path.Clean(target)); !exists {
		return append(findings, finding("reference-missing", skillFile, "", line, target))
	}
	return findings
}

func hasErrors(findings []Finding) bool {
	return slices.ContainsFunc(findings, func(f Finding) bool { return f.Level == LevelError })
}

type rule struct {
	level string
	zhCN  string
	zhTW  string
	en    string
}

var skillRules = map[string]rule{
	"skill-md-missing": {
		LevelError,
		"技能目录里缺少 SKILL.md。请在目录根部创建该文件，写入技能信息和使用步骤。",
		"技能目錄缺少 SKILL.md。請在目錄根層建立此檔案，填入技能資訊和使用步驟。",
		"SKILL.md is missing. Create it at the skill root with the skill metadata and instructions.",
	},
	"frontmatter-invalid": {
		LevelError,
		"SKILL.md 开头的 YAML 区块有误（%s）。请用两行独立的 --- 围住 YAML 字段，并修正有误的格式或字段值。",
		"SKILL.md 開頭的 YAML 區塊有誤（%s）。請用兩行獨立的 --- 圍住 YAML 欄位，並修正有誤的格式或欄位值。",
		"The YAML front matter is invalid (%s). Enclose the fields between two lines containing only --- and correct the YAML syntax or field value.",
	},
	"name-missing": {
		LevelError,
		"name 为空。请填入技能目录名。",
		"name 欄位空白。請填入技能目錄名稱。",
		"name is empty. Set it to the skill directory name.",
	},
	"name-format": {
		LevelError,
		"name 的写法不符合要求。请用 1 至 %d 个小写英文字母、数字或连字符，连字符只能单个出现在中间。",
		"name 的格式有誤。請使用 1 到 %d 個小寫英文字母、數字或連字號，連字號只能單獨出現在中間。",
		"name has an invalid format. Use 1 to %d lowercase ASCII letters, digits or single hyphens between them.",
	},
	"name-reserved": {
		LevelError,
		"name 不能是 %q：这个词留给控制台自己用。请换一个名称，并把目录名改成一样的。",
		"name 不能是 %q：這個詞保留給控制台使用。請換一個名稱，並將目錄名稱改成一致。",
		"name cannot be %q: the console keeps this word for itself. Choose another name and rename the directory to match.",
	},
	"name-dir-mismatch": {
		LevelError,
		"name 填的是 %q，目录名是 %q。请把两处名称改成一致。",
		"name 填的是 %q，目錄名稱是 %q。請將兩處名稱改成一致。",
		"name is %q and the directory is %q. Rename one so they match.",
	},
	"description-missing": {
		LevelError,
		"description 为空。请写明技能能做什么，以及何时使用。",
		"description 欄位空白。請說明技能可以做什麼，以及何時使用。",
		"description is empty. Explain what the skill does and when to use it.",
	},
	"description-too-long": {
		LevelError,
		"description 超过 %d 个字符。请缩短说明，保留技能的用途和触发场景。",
		"description 超過 %d 個字元。請縮短說明，保留技能的用途和使用時機。",
		"description exceeds %d characters. Shorten it to the action and the conditions for using it.",
	},
	"description-vague": {
		LevelError,
		"description 太短，或只重复了技能名或标题。请写清技能处理的具体问题和要做的事。",
		"description 太短，或只重複技能名稱或標題。請寫清楚技能處理的具體問題和能採取的動作。",
		"description is too short or repeats the name or title. Describe the specific problem the skill handles and what it does.",
	},
	"compatibility-too-long": {
		LevelError,
		"compatibility 超过 %d 个字符。请缩短为运行所需的环境条件。",
		"compatibility 超過 %d 個字元。請縮短為執行所需的環境條件。",
		"compatibility exceeds %d characters. Keep only the environment requirements needed to use the skill.",
	},
	"compatibility-format": {
		LevelWarning,
		"compatibility 会按自由文本保留。要启用目录操作，请写成组件名加可选版本区间，例如 mysql >=5.7; tidb >=6.5。",
		"compatibility 會保留為自由文字。若要啟用目錄操作，請填寫元件名稱及選填的版本區間，例如 mysql >=5.7; tidb >=6.5。",
		"Compatibility is kept as free text. To expose catalog operations, use component names with optional version ranges, for example mysql >=5.7; tidb >=6.5.",
	},
	"body-empty": {
		LevelError,
		"SKILL.md 没有正文。请在结束的 --- 后写入使用步骤。",
		"SKILL.md 沒有內文。請在結尾的 --- 後寫入使用步驟。",
		"The body is empty. Add usage instructions after the closing --- line.",
	},
	"body-too-large": {
		LevelError,
		"正文超过 %d 个字符。请把细节移到 references/ 里的文件，正文只保留主要步骤和链接。",
		"內文超過 %d 個字元。請將細節移到 references/ 裡的檔案，內文只保留主要步驟和連結。",
		"The body exceeds %d characters. Move details into linked files under references/ and keep the main steps in SKILL.md.",
	},
	"reference-missing": {
		LevelError,
		"技能包里找不到引用的文件 %q。请补上该文件或改成已有文件的相对路径。",
		"技能套件中找不到引用的檔案 %q。請加入此檔案，或改用現有檔案的相對路徑。",
		"The package is missing the referenced file %q. Include the file or change the reference to an existing relative path.",
	},
	"reference-outside": {
		LevelError,
		"引用 %q 使用了绝对路径或上级目录。请从技能根目录写相对路径，去掉 .. 路径段。",
		"引用 %q 使用了絕對路徑或上層目錄。請改用相對於技能根目錄的路徑，移除 .. 路徑區段。",
		"Reference %q uses an absolute path or a parent segment. Use a path relative to the skill root with no .. segments.",
	},
	"zip-invalid": {
		LevelError,
		"上传内容无法作为 ZIP 打开。请用 ZIP 格式重新打包后上传。",
		"上傳內容無法以 ZIP 開啟。請以 ZIP 格式重新打包後再上傳。",
		"The upload could not be opened as a ZIP archive. Repack the skill as a ZIP and upload it again.",
	},
	"zip-too-many-files": {
		LevelError,
		"ZIP 中文件数超过 %v 个。请删掉用不到的文件再打包。",
		"ZIP 內的檔案數超過 %v 個。請移除用不到的檔案後重新打包。",
		"The archive contains more than %v files. Remove files the skill does not use and repack it.",
	},
	"zip-too-large": {
		LevelError,
		"ZIP 解压后总大小超过 %v MB。请移除或缩小附带文件再打包。",
		"ZIP 解壓縮後的總大小超過 %v MB。請移除或縮小隨附檔案，再重新打包。",
		"The unpacked archive exceeds %v MB. Remove or shrink bundled files before repacking.",
	},
	"zip-file-too-large": {
		LevelError,
		"ZIP 中的文件 %q 解压后超过 %v MB。请缩小该文件或从包里移除。",
		"ZIP 中的檔案 %q 解壓縮後超過 %v MB。請縮小此檔案或將它移出套件。",
		"File %q exceeds %v MB when unpacked. Shrink it or remove it from the archive.",
	},
	"zip-unsafe-path": {
		LevelError,
		"ZIP 条目 %q 的路径不安全。请改用相对路径，以 / 分隔，并移除 .. 路径段和控制字符。",
		"ZIP 項目 %q 的路徑不安全。請改用以 / 分隔的相對路徑，並移除 .. 路徑區段和控制字元。",
		"ZIP entry %q has an unsafe path. Use a relative path with forward slashes and remove .. segments and control characters.",
	},
	"zip-symlink": {
		LevelError,
		"ZIP 条目 %q 是符号链接或特殊文件。请移除此条目，或把实际文件作为普通文件打包。",
		"ZIP 項目 %q 是符號連結或特殊檔案。請移除此項目，或將實際檔案以一般檔案打包。",
		"ZIP entry %q is a symbolic link or another special file. Remove the entry or bundle the actual content as a regular file.",
	},
	"zip-duplicate": {
		LevelError,
		"ZIP 条目 %q 与另一条目重名（忽略大小写）。请重命名或移除其中一项。",
		"ZIP 項目 %q 與另一個項目同名（忽略大小寫）。請重新命名或移除其中一項。",
		"ZIP entry %q duplicates another path ignoring case. Rename or remove one of the entries.",
	},
	"zip-layout": {
		LevelError,
		"ZIP 中 SKILL.md 的位置或数量不合要求。请只保留一个 SKILL.md，放在包的根目录或唯一的顶层目录中。",
		"ZIP 中 SKILL.md 的位置或數量有誤。請只保留一個 SKILL.md，放在套件根目錄或唯一的頂層目錄中。",
		"The archive has an invalid SKILL.md layout. Put exactly one SKILL.md at the archive root or inside its sole top-level directory.",
	},
	"zip-binary": {
		LevelError,
		"文件 %q 不是 UTF-8 文本，也不属于 assets/ 允许的文件类型。请转换成 UTF-8 文本，或改成允许的类型并放到 assets/。",
		"檔案 %q 並非 UTF-8 文字，也不屬於 assets/ 允許的檔案類型。請轉成 UTF-8 文字，或改成允許的類型並放進 assets/。",
		"File %q is neither UTF-8 text nor an allowed file type under assets/. Convert it to UTF-8 or use an allowed format and place it under assets/.",
	},
	"body-long": {
		LevelWarning,
		"正文超过 %d 行。可以把背景资料和详细示例移到 references/，正文用链接指向它们。",
		"內文超過 %d 行。可以將背景資料和詳細範例移到 references/，再從內文連結至這些檔案。",
		"The body exceeds %d lines. Move background material and detailed examples into linked files under references/.",
	},
	"description-no-trigger": {
		LevelWarning,
		"description 没有写明何时使用该技能。请补一个具体的症状、事件或用户请求。",
		"description 沒有說明何時使用這項技能。請補上一個具體的症狀、事件或使用者請求。",
		"description does not say when to use this skill. Add a specific symptom, event or user request that should trigger it.",
	},
	"unknown-tool": {
		LevelWarning,
		"平台工具列表中没有 %q。请核对名称，换成已接入的工具或移除这处引用。",
		"平台工具清單沒有 %q。請確認名稱，改用已接入的工具或移除這處引用。",
		"The platform tool list does not contain %q. Check the spelling and use an available tool or remove this reference.",
	},
	"unknown-datasource": {
		LevelWarning,
		"Picus 未接入 %q。请把依赖该后端的步骤改用 Prometheus、Loki、Tempo 或 Alertmanager。",
		"Picus 未接入 %q。請將依賴該後端的步驟改用 Prometheus、Loki、Tempo 或 Alertmanager。",
		"Picus has no integration for %q. Adapt any steps that depend on it to Prometheus, Loki, Tempo or Alertmanager.",
	},
	"unknown-field": {
		LevelWarning,
		"Picus 会保留顶层字段 %q，但不会读取它。若要让 Picus 使用该信息，请改填对应的规范字段或受支持的 metadata 键。",
		"Picus 會保留頂層欄位 %q，但不會讀取它。若要讓 Picus 使用這項資訊，請填入對應的規範欄位或支援的 metadata 鍵。",
		"Picus preserves the unrecognized top-level field %q without using it. Use a standard field or a supported metadata key if Picus needs the information.",
	},
	"tools-invalid": {
		LevelError,
		"tools.yaml 有误（%s）。请对照文档里的工具声明格式修正。",
		"tools.yaml 有誤（%s）。請對照文件中的工具宣告格式修正。",
		"tools.yaml is invalid (%s). Correct it using the tool declaration format in the documentation.",
	},
	"tool-param": {
		LevelError,
		"工具参数的声明有误（%s）。请对照文档里的工具声明格式修正。",
		"工具參數的宣告有誤（%s）。請對照文件中的工具宣告格式修正。",
		"The tool parameter declaration is invalid (%s). Correct it using the tool declaration format in the documentation.",
	},
	"tool-not-readonly": {
		LevelError,
		"工具没有通过只读检查（%s）。命令模板只能用所属组件允许的只读命令和选项；需要别的命令时改写成 scripts/ 里的脚本工具，由管理员审查后启用。",
		"工具未通過唯讀檢查（%s）。命令範本只能使用所屬元件允許的唯讀命令和選項；需要其他命令時，請改寫成 scripts/ 內的指令稿工具，由管理員審查後啟用。",
		"The tool failed the read-only check (%s). Command templates may use only the read-only commands and options allowed for their component. For other commands, rewrite the tool as a script in scripts/ for an administrator to review and enable.",
	},
	"tool-script-missing": {
		LevelError,
		"工具引用的脚本 %q 不在技能包里，或不是 64 KB 以内的 UTF-8 文本。请补上该文件或改正路径。",
		"工具引用的指令稿 %q 不在技能套件中，或不是 64 KB 以內的 UTF-8 文字。請加入此檔案或修正路徑。",
		"The tool's script %q is missing from the package or is not UTF-8 text within 64 KB. Include the file or correct its path.",
	},
	"tool-script-unsafe": {
		LevelWarning,
		"工具 %s 的脚本里有只读工具不该出现的写法（%s）。这个工具不能启用，请去掉这些写法。",
		"工具 %s 的指令稿含有唯讀工具不應使用的寫法（%s）。這個工具無法啟用，請移除這些寫法。",
		"The script for tool %s uses syntax disallowed in read-only tools (%s). Remove it before enabling the tool.",
	},
	"scripts-unreferenced": {
		LevelWarning,
		"scripts/ 下的 %q 没有被 tools.yaml 里的工具引用，不会被执行，只能当参考读取。",
		"scripts/ 下的 %q 未被 tools.yaml 中的工具引用，因此不會執行，只能當作參考讀取。",
		"No tool in tools.yaml references %q under scripts/. It is available to read as a reference.",
	},
	"overrides-builtin": {
		LevelWarning,
		"这个技能与内置技能同名，加载时会覆盖内置版本。需要同时保留两份时，请给用户技能换一个名字。",
		"此技能與內建技能同名，載入時會覆蓋內建版本。若要同時保留兩份，請重新命名使用者技能。",
		"This skill has the same name as a built-in skill and will take its place when loaded. Rename the user skill to keep both available.",
	},
}

// finding builds a finding with the registered rule's messages.
func finding(rule, file, field string, line int, args ...any) Finding {
	template := skillRules[rule]
	return Finding{
		Rule:  rule,
		Level: template.level,
		File:  file,
		Field: field,
		Line:  line,
		Message: map[string]string{
			"zh-CN": fmt.Sprintf(template.zhCN, args...),
			"zh-TW": fmt.Sprintf(template.zhTW, args...),
			"en":    fmt.Sprintf(template.en, args...),
		},
	}
}
