package hostrules

import (
	"bytes"
	"cmp"
	"embed"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"picus/internal/catalog"
	"picus/internal/edgeproto"
)

// Check is a built-in check document or a site override.
type Check struct {
	ID        string           `yaml:"id"`
	Category  string           `yaml:"category"`
	Kind      string           `yaml:"kind"`
	Source    string           `yaml:"source"`
	Requires  []string         `yaml:"requires"`
	CostMS    int              `yaml:"cost_ms"`
	Enabled   *bool            `yaml:"enabled"`
	Level     string           `yaml:"level"`
	CoveredBy string           `yaml:"covered_by"`
	Params    map[string]Param `yaml:"params"`
	Levels    *Levels          `yaml:"levels"`
	Samples   []Sample         `yaml:"samples"`

	rawYAML           string
	fields            map[string]yaml.Node
	levelAttrSet      bool
	levelOtherwiseSet bool
}

type Param struct {
	Value float64   `yaml:"value"`
	Range []float64 `yaml:"range"`
	Attr  string    `yaml:"attr"`

	rangeSet bool
	attrSet  bool
}

type Levels struct {
	Attr      string `yaml:"attr" json:"attr"`
	Steps     []Step `yaml:"steps" json:"steps"`
	Otherwise string `yaml:"otherwise" json:"otherwise"`
}

type Step struct {
	Min   *float64 `yaml:"min" json:"min,omitempty"`
	Max   *float64 `yaml:"max" json:"max,omitempty"`
	Level string   `yaml:"level" json:"level"`
}

type Sample struct {
	Change string            `yaml:"change"`
	Attrs  map[string]string `yaml:"attrs"`
	Expect string            `yaml:"expect"`
}

// UnmarshalYAML remembers explicit fields, including zero values in site overrides.
func (c *Check) UnmarshalYAML(node *yaml.Node) error {
	type plain Check
	var decoded plain
	data, err := yaml.Marshal(node)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&decoded); err != nil {
		return err
	}
	var fields map[string]yaml.Node
	if err := node.Decode(&fields); err != nil {
		return err
	}
	*c = Check(decoded)
	c.rawYAML = string(data)
	c.fields = fields
	if c.Levels != nil {
		var levelFields map[string]yaml.Node
		levels := fields["levels"]
		if err := levels.Decode(&levelFields); err != nil {
			return err
		}
		_, c.levelAttrSet = levelFields["attr"]
		_, c.levelOtherwiseSet = levelFields["otherwise"]
	}
	return nil
}

// UnmarshalYAML accepts a bare value or a parameter definition.
func (p *Param) UnmarshalYAML(node *yaml.Node) error {
	var decoded Param
	if node.Kind == yaml.ScalarNode {
		if node.Tag != "!!int" && node.Tag != "!!float" {
			return fmt.Errorf("第 %d 行：参数值必须是数字，实际为 %q", node.Line, node.Value)
		}
		if err := node.Decode(&decoded.Value); err != nil {
			return err
		}
		*p = decoded
		return nil
	}

	var fields map[string]yaml.Node
	if err := node.Decode(&fields); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		switch name {
		case "value", "range", "attr":
		default:
			return fmt.Errorf("第 %d 行：未知参数字段 %q", node.Line, name)
		}
	}
	if value, ok := fields["value"]; !ok || value.Tag == "!!null" {
		return fmt.Errorf("第 %d 行：参数缺少数字 value", node.Line)
	}
	type plain Param
	if err := node.Decode((*plain)(&decoded)); err != nil {
		return err
	}
	_, decoded.rangeSet = fields["range"]
	_, decoded.attrSet = fields["attr"]
	*p = decoded
	return nil
}

type wording struct {
	Title string `yaml:"title"`
	Fix   string `yaml:"fix"`
}

const checksPattern = "checks/*/*.yaml"

//go:embed checks/*/*.yaml os_eol.yaml text_zh.yaml
var embedFS embed.FS

var judges = map[string]func(string, edgeproto.SecurityItem) (string, bool){
	SSHRootLogin:      judgeSSHRootLogin,
	SSHAuthorizedKeys: judgeSSHAuthorizedKeys,
	SUIDFilesNew:      judgeSUIDFilesNew,
	ListenPortsNew:    judgeListenPortsNew,
	CronEntriesNew:    judgeCronEntriesNew,
	SystemdUnitsNew:   judgeSystemdUnitsNew,
	MinerProcess:      judgeMinerProcess,
	RootkitTraces:     judgeRootkitTraces,
}

var factChecks = map[string]func(edgeproto.HostFacts, time.Time) ([]edgeproto.SecurityItem, string){
	OSEndOfLife: osEndOfLife,
}

var loadBuiltinOnce func() (*Catalog, error)

func init() {
	// The wording updater must be able to run when a new check has no generated text yet.
	loadBuiltinOnce = sync.OnceValues(loadBuiltin)
}

func builtinCatalog() *Catalog {
	c, err := loadBuiltinOnce()
	if err != nil {
		panic(err)
	}
	return c
}

// diagnostics collects the problems of one entry: a built-in file, or one item of a site file.
type diagnostics struct {
	file   string
	at     func(path, message string) catalog.FieldError
	issues catalog.Errors
}

func fileDiagnostics(name string) diagnostics {
	return diagnostics{file: name, at: func(path, message string) catalog.FieldError {
		return catalog.FieldError{File: name, Path: path, Message: message}
	}}
}

func itemDiagnostics[T any](item catalog.Item[T]) diagnostics {
	return diagnostics{file: item.Where(), at: func(path, message string) catalog.FieldError {
		return item.Error(path, "%s", message)
	}}
}

func (d *diagnostics) add(path, format string, args ...any) {
	d.issues.Add(d.at(path, fmt.Sprintf(format, args...)))
}

func loadBuiltin() (*Catalog, error) {
	checks, err := catalog.Load[Check](embedFS, checksPattern)
	if err != nil {
		return nil, err
	}
	texts, err := catalog.Load[map[string]wording](embedFS, "text_zh.yaml")
	if err != nil {
		return nil, err
	}
	if len(texts) != 1 || len(checks) == 0 {
		return nil, fmt.Errorf("内置主机检查目录或中文文案为空")
	}
	eol, err := loadBuiltinEOL()
	if err != nil {
		return nil, err
	}
	dates, err := mergeEOL(nil, eol, true)
	if err != nil {
		return nil, err
	}

	var issues catalog.Errors
	byID := make(map[string]Rule, len(checks))
	rules := make([]Rule, 0, len(checks))
	for _, file := range checks {
		c := file.Value
		d := fileDiagnostics(file.Name)
		if _, exists := byID[c.ID]; exists {
			d.add("id", "检查 ID 重复：%q", c.ID)
		}
		text := texts[0].Value[c.ID]
		r := builtinRule(&d, c, text)
		for i, sample := range c.Samples {
			if err := checkSample(r, sample); err != nil {
				d.add(fmt.Sprintf("samples[%d]", i), "%v", err)
			}
		}
		byID[c.ID] = r
		rules = append(rules, r)
		issues.Add(d.issues.Err())
	}
	for _, id := range slices.Sorted(maps.Keys(judges)) {
		if _, exists := byID[id]; !exists {
			issues.Add(catalog.FieldError{File: checksPattern, Path: id, Message: "缺少与 Go Judge 对应的检查文件"})
		}
	}
	for _, id := range slices.Sorted(maps.Keys(factChecks)) {
		if _, exists := byID[id]; !exists {
			issues.Add(catalog.FieldError{File: checksPattern, Path: id, Message: "缺少与 Facts 对应的检查文件"})
		}
	}
	if err := issues.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(rules, func(a, b Rule) int {
		if order := cmp.Compare(slices.Index(Categories, a.Category), slices.Index(Categories, b.Category)); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	return &Catalog{rules: rules, byID: byID, eol: dates}, nil
}

var ruleID = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)

func builtinRule(d *diagnostics, c Check, text wording) Rule {
	r := Rule{
		ID: c.ID, Category: c.Category, Kind: c.Kind, Level: c.Level, Source: c.Source,
		CostMS: c.CostMS, Requires: c.Requires, Enabled: c.Enabled == nil || *c.Enabled,
		CatalogSource: "builtin", CoveredBy: c.CoveredBy, Levels: c.Levels, Title: text.Title, Fix: text.Fix,
		Judge: judges[c.ID], Facts: factChecks[c.ID],
	}
	if !ruleID.MatchString(c.ID) {
		d.add("id", "检查 ID 必须由小写单词组成，实际为 %q", c.ID)
	}
	if !slices.Contains(Categories, c.Category) {
		d.add("category", "未知检查类别 %q", c.Category)
	}
	if want := "checks/" + c.Category + "/" + c.ID + ".yaml"; d.file != want {
		d.add("id", "检查应位于 %s，实际位于 %s", want, d.file)
	}
	if c.Kind != Detect && c.Kind != Inventory {
		d.add("kind", "检查类型必须是 detect 或 inventory，实际为 %q", c.Kind)
	}
	if !validLevel(c.Level) {
		d.add("level", "未知级别 %q，应为 %v", c.Level, LevelOrder)
	}
	if len(c.Requires) == 0 {
		d.add("requires", "至少需要一项适用条件")
	}
	for i, need := range c.Requires {
		switch need {
		case NeedsLinux, NeedsSystemd, NeedsSSHD, NeedsAuthLog, NeedsMetrics, NeedsDocker, NeedsSmart, NeedsTimeSync:
		default:
			d.add(fmt.Sprintf("requires[%d]", i), "未知适用条件 %q", need)
		}
	}
	switch c.Source {
	case SourceAlert:
		if c.CoveredBy == "" || r.Facts != nil || r.Judge != nil || r.Levels != nil || len(c.Params) != 0 {
			d.add("covered_by", "由告警覆盖的检查须填写告警名，且不能定义自身的判断或门槛")
		}
	case SourceFacts:
		if r.Facts == nil || c.CoveredBy != "" || len(c.Params) != 0 {
			d.add("source", "facts 检查须对应 Facts 函数，且不能填写告警覆盖或 Edge 门槛")
		}
	case SourceFile, SourceProc, SourceLog, SourceCommand, SourceNetwork:
		if c.CoveredBy != "" || r.Facts != nil {
			d.add("source", "Edge 检查不能填写告警覆盖或绑定 Facts 函数")
		}
	default:
		d.add("source", "未知检查来源 %q", c.Source)
	}
	if c.CoveredBy != "" && c.CostMS != 0 || c.CoveredBy == "" && c.CostMS <= 0 {
		d.add("cost_ms", "告警覆盖的检查耗时必须为 0，其余检查须大于 0，实际为 %d", c.CostMS)
	}
	if len(c.Samples) == 0 {
		d.add("samples", "至少需要一条样例")
	}
	if c.Levels != nil {
		if r.Judge != nil {
			d.add("levels", "定级阶梯与 Go Judge 不能同时使用")
		}
		validateLevels(d, c.Levels)
	} else {
		// A code-judged check has an example whose verdict differs from its display level.
		needsJudge := slices.ContainsFunc(c.Samples, func(s Sample) bool { return s.Expect != c.Level })
		if needsJudge != (r.Judge != nil) {
			d.add("samples", "Go Judge 与目录样例不一致：代码定级须有不同于默认级别的样例")
		}
	}
	if strings.TrimSpace(text.Title) == "" || strings.TrimSpace(text.Fix) == "" {
		d.add("id", "text_zh.yaml 缺少检查 %q 的标题或修复文案", c.ID)
	}
	for _, name := range slices.Sorted(maps.Keys(c.Params)) {
		param := c.Params[name]
		field := "params." + name
		if !ruleID.MatchString(name) {
			d.add(field, "参数名必须由小写单词组成，实际为 %q", name)
		}
		if param.attrSet || param.Attr != "" {
			switch {
			case c.Levels == nil:
				d.add(field+".attr", "没有定级阶梯的检查不能填写 attr")
			case param.Attr != c.Levels.Attr:
				d.add(field+".attr", "参数对应的属性须是定级阶梯的属性 %q，实际为 %q", c.Levels.Attr, param.Attr)
			case len(c.Levels.Steps) > 0:
				bound := "max"
				if c.Levels.Steps[0].Min != nil {
					bound = "min"
				}
				if !strings.HasSuffix(name, "_"+bound) {
					d.add(field+".attr", "定级阶梯使用 %s 时，参数名须以 _%s 结尾", bound, bound)
				}
			}
		}
		if len(param.Range) != 2 || !finite(param.Range[0]) || !finite(param.Range[1]) || param.Range[0] >= param.Range[1] {
			d.add(field+".range", "范围必须是两个递增的有限数字，实际为 %v", param.Range)
			continue
		}
		if !inRange(param.Value, [2]float64(param.Range)) {
			d.add(field, "参数值须在 %v 内，实际为 %g", param.Range, param.Value)
		}
		r.Params = append(r.Params, RuleParam{
			Name: name, Value: param.Value, Default: param.Value, Range: [2]float64(param.Range), Attr: param.Attr,
		})
	}
	return r
}

func validLevel(level string) bool { return slices.Contains(LevelOrder, level) }

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

func inRange(value float64, bounds [2]float64) bool {
	return value >= bounds[0] && value <= bounds[1]
}

func validateLevels(d *diagnostics, levels *Levels) {
	if strings.TrimSpace(levels.Attr) == "" {
		d.add("levels.attr", "请输入要定级的数值属性")
	}
	if levels.Otherwise != "" && !validLevel(levels.Otherwise) {
		d.add("levels.otherwise", "未知级别 %q，应为空或 %v", levels.Otherwise, LevelOrder)
	}
	if len(levels.Steps) == 0 {
		d.add("levels.steps", "至少需要一档定级阈值")
		return
	}
	minimum := levels.Steps[0].Min != nil
	var previous *float64
	for i, step := range levels.Steps {
		field := fmt.Sprintf("levels.steps[%d]", i)
		if !validLevel(step.Level) {
			d.add(field+".level", "未知级别 %q，应为 %v", step.Level, LevelOrder)
		}
		if (step.Min == nil) == (step.Max == nil) {
			d.add(field, "每档必须且只能填写 min 或 max")
			continue
		}
		if (step.Min != nil) != minimum {
			d.add(field, "各档须统一使用 min 或统一使用 max")
			continue
		}
		name, threshold, order := "max", step.Max, "递增"
		if minimum {
			name, threshold, order = "min", step.Min, "递减"
		}
		if !finite(*threshold) {
			d.add(field+"."+name, "阈值必须是有限数字，实际为 %g", *threshold)
			continue
		}
		if previous != nil && (minimum && *threshold >= *previous || !minimum && *threshold <= *previous) {
			d.add(field+"."+name, "阈值须严格%s，上一档 %g，本档 %g", order, *previous, *threshold)
		}
		previous = threshold
	}
}

func checkSample(r Rule, sample Sample) error {
	change := sample.Change
	switch change {
	case "":
		change = ChangeFound
	case ChangeFound, ChangeNew, ChangeChanged:
	default:
		return fmt.Errorf("change 应为 found、new 或 changed，实际为 %q", change)
	}
	if sample.Expect != "none" && !validLevel(sample.Expect) {
		return fmt.Errorf("expect 应为 none 或 %v，实际为 %q", LevelOrder, sample.Expect)
	}
	got, ok := r.Judged(change, edgeproto.SecurityItem{Attrs: sample.Attrs})
	if !ok {
		got = "none"
	}
	if got != sample.Expect {
		return fmt.Errorf("定级样例期望 %s，实际为 %s", sample.Expect, got)
	}
	return nil
}
