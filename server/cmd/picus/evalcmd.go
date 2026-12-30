package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/catalog"
	"picus/internal/config"
	"picus/internal/httpapi"
	"picus/internal/incidents"
	"picus/internal/investeval"
	"picus/internal/investigate"
	"picus/internal/llm"
	"picus/internal/rcaeval"
	"picus/internal/sitenotes"
	"picus/internal/skills"
	"picus/internal/topology"
)

// evalCommand evaluates investigations end to end (package investeval). It is part of this binary,
// not a separate one, so that an investigation can be exported where the platform runs, with its
// configuration, and a site that installs offline gets it with the platform:
//
//	picus eval run <场景目录|builtin[:c01/1,c03/2]|drills> --model <rules|模型> [--effort E] [--out 目录] [--concurrency N] [--skills 目录]
//	picus eval export <调查报告ID> --out <目录> [--config 文件]
//	picus eval compare <结果A> <结果B>
//	picus eval rescore <结果目录> [--out 目录]
func evalCommand(args []string, stdout, stderr io.Writer) int {
	usage := func() int {
		fmt.Fprintln(stderr, `用法：
  picus eval run <场景目录|builtin[:c01/1,c03/2]|drills> --model <rules|模型名> [--library 种子|--history] [--library-legacy] [--provider 服务] [--effort 强度] [--out 目录] [--concurrency N] [--repeat N] [--only 题目,…] [--merge 结果目录] [--baseline 结果目录] [--regression-threshold 百分点] [--judge 模型名] [--skills 目录]
  picus eval retrieval [--library 种子] [--holdout]
  picus eval export <调查报告ID> --out <目录> [--config 文件]
  picus eval compare <结果A> <结果B>
  picus eval rescore <结果目录> [--out 目录]`)
		return 2
	}
	if len(args) == 0 {
		return usage()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	switch args[0] {
	case "run":
		return evalRun(ctx, args[1:], stdout, stderr)
	case "retrieval":
		return evalRetrieval(args[1:], stdout, stderr)
	case "export":
		return evalExport(ctx, args[1:], stdout, stderr)
	case "rescore":
		return evalRescore(args[1:], stdout, stderr)
	case "compare":
		if len(args) != 3 {
			return usage()
		}
		a, err := investeval.ReadOutcome(args[1])
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		b, err := investeval.ReadOutcome(args[2])
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprint(stdout, investeval.Compare(a, b))
		return 0
	}
	return usage()
}

// parseInterleaved parses flags that may come before or after the positional arguments.
func parseInterleaved(flags *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		if flags.NArg() == 0 {
			return positional, nil
		}
		positional = append(positional, flags.Arg(0))
		args = flags.Args()[1:]
	}
}

func evalRun(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("picus eval run", flag.ContinueOnError)
	flags.SetOutput(stderr)
	modelName := flags.String("model", investeval.RulesModel, "模型：rules（规则基线，不调用模型）或模型 ID，如 deepseek-flash")
	provider := flags.String("provider", "", "模型服务的预设（deepseek、openai、anthropic、zhipu、kimi、ollama、custom）；不写时按模型名推断")
	baseURL := flags.String("base-url", "", "模型服务地址；不写时用预设的地址")
	keyEnv := flags.String("key-env", "", "读取密钥的环境变量名；不写时为 <服务>_API_KEY，如 DEEPSEEK_API_KEY")
	effort := flags.String("effort", "", "思考强度 low|medium|high|xhigh|max；不写时用模型默认")
	out := flags.String("out", "", "结果目录；不写时为 eval-results/<时间>-<模型>")
	concurrency := flags.Int("concurrency", 2, "同时进行的评测次数")
	repeat := flags.Int("repeat", investeval.DefaultRepeat, "每题运行次数")
	only := flags.String("only", "", "只跑这些题（逗号分隔的题目名）")
	merge := flags.String("merge", "", "把这次的结果并入这个已有结果（只替换这次跑过的题），用于单独重跑失败的题")
	baseline := flags.String("baseline", "", "与这个已有结果对比，写进汇总")
	regressionThreshold := flags.Float64("regression-threshold", investeval.DefaultRegressionThresholdPP, "通过率下降超过多少个百分点时标红")
	judgeName := flags.String("judge", "", "可选：用这个模型给报告文字打分（默认不评）")
	history := flags.Bool("history", false, "给仿真题加一条相似的历史：有根因的题加一份确认过的同类案例，无故障的题加一份被驳回的误判；用于对比历史案例的作用")
	library := flags.String("library", "", "固定案例库种子；演练和录制使用同目录中的 library.json")
	legacy := flags.Bool("library-legacy", false, "在同一个案例库中使用修正前的评分")
	skillsDir := flags.String("skills", "", "技能目录；不写时用当前目录下的 skills（在仓库的 server/ 里运行时），没有就用内置目录")
	path := flags.String("config", config.DefaultPath, "配置文件 application.yaml 的路径；存在时取其中 agent.verdicts 的结论化阈值和 agent.tool_concurrency")
	positional, err := parseInterleaved(flags, args)
	if err != nil {
		return 2
	}
	if len(positional) != 1 {
		fmt.Fprintln(stderr, "eval run 需要一个场景目录、builtin 或 drills")
		return 2
	}
	if *repeat < 1 || math.IsNaN(*regressionThreshold) || *regressionThreshold < 0 || *regressionThreshold > 100 {
		fmt.Fprintln(stderr, "--repeat 至少为 1，--regression-threshold 须在 0 到 100 个百分点之间")
		return 2
	}
	if (*history && *library != "") || (*legacy && *library == "") {
		fmt.Fprintln(stderr, "--history 与 --library 互斥，--library-legacy 需要 --library")
		return 2
	}
	log := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))

	scenarios, err := evalScenarios(positional[0])
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if *history {
		for i := range scenarios {
			if scenarios[i].Source == investeval.SourceSim {
				scenarios[i], err = investeval.WithHistory(scenarios[i])
				if err != nil {
					fmt.Fprintln(stderr, err)
					return 1
				}
			}
		}
	}
	if *only != "" {
		want := strings.Split(*only, ",")
		scenarios = slices.DeleteFunc(scenarios, func(s investeval.Scenario) bool { return !slices.Contains(want, s.Name) })
		if len(scenarios) == 0 {
			fmt.Fprintln(stderr, "--only 没有选中任何题")
			return 1
		}
	}
	if *library != "" {
		seed, seedErr := strconv.ParseInt(*library, 10, 64)
		if seedErr != nil {
			fmt.Fprintln(stderr, "--library 需要整数种子")
			return 2
		}
		*library = strconv.FormatInt(seed, 10)
		if positional[0] == "drills" && *only == "" {
			scenarios = slices.DeleteFunc(scenarios, func(s investeval.Scenario) bool { return s.Library == nil })
		}
		for i := range scenarios {
			if scenarios[i].PendingRecording != "" {
				continue
			}
			scenarios[i], err = investeval.WithLibrary(scenarios[i], seed)
			if err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
		}
	}

	o := investeval.Options{ModelName: *modelName, Effort: *effort, Concurrency: max(*concurrency, 1), Repeat: *repeat, Log: log,
		ToolConcurrency: agent.DefaultToolConcurrency, LibraryLegacy: *legacy}
	o.Limits.MaxInputTokens = config.Defaults().Investigation.TokenBudget
	if cfg, err := config.Load(*path); err == nil {
		v := cfg.Agent.Verdicts
		o.Verdicts = agenttools.Verdicts{Off: !v.Enabled, MetricDeviation: float64(v.MetricDeviationPercent) / 100,
			LogWarnLines: int64(v.LogWarnLines), TraceErrors: v.TraceErrors}
		o.ToolConcurrency = cfg.Agent.ToolConcurrency
		o.Limits.MaxInputTokens = cfg.Investigation.TokenBudget
	} else if !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(stderr, "读配置文件 %s 失败，结论化阈值和工具并发用默认值：%v\n", *path, err)
	}
	if slices.ContainsFunc(scenarios, func(s investeval.Scenario) bool { return s.PendingRecording == "" }) {
		if *skillsDir == "" {
			if info, err := os.Stat("skills"); err == nil && info.IsDir() {
				*skillsDir = "skills"
			} else {
				*skillsDir = config.Defaults().Skills.BuiltinDir
			}
		}
		if o.Skills, err = skills.Static(skills.Dir{Path: *skillsDir, Source: skills.SourceBuiltin}); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if o.Model, o.ContextWindow, err = evalModel(*modelName, *provider, *baseURL, *keyEnv, log); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if *judgeName != "" {
			if o.Judge, _, err = evalModel(*judgeName, "", "", "", log); err != nil {
				fmt.Fprintln(stderr, "评审模型：", err)
				return 1
			}
			o.JudgeName = *judgeName
		}
	}
	if *out == "" {
		*out = filepath.Join("eval-results", time.Now().Format("20060102-150405")+"-"+strings.ReplaceAll(*modelName, "/", "_"))
	}

	// A run merged into another must be asked the same way: with history or without.
	var previous investeval.Outcome
	if *merge != "" {
		previous, err = investeval.ReadOutcome(*merge)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if previous.History != *history {
			fmt.Fprintln(stderr, "--merge 的结果与这次运行一个带 --history、一个不带，不能合并")
			return 2
		}
		if previous.Library != *library || previous.LibraryLegacy != *legacy {
			fmt.Fprintln(stderr, "--merge 的结果与这次运行的案例库设置不同")
			return 2
		}
		if previous.Model != *modelName || previous.Effort != *effort {
			fmt.Fprintln(stderr, "--merge 的结果与这次运行的模型或思考强度不同，不能合并")
			return 2
		}
	}
	outcome := investeval.Outcome{Model: *modelName, Effort: *effort, Judge: *judgeName, History: *history,
		Library: *library, LibraryLegacy: *legacy, Started: time.Now(), RegressionThresholdPP: regressionThreshold}
	fmt.Fprintf(stdout, "共 %d 题，每题 %d 次，模型 %s，并发 %d\n", len(scenarios), *repeat, *modelName, o.Concurrency)
	results := investeval.Run(ctx, scenarios, o, func(r investeval.Result) {
		line := r.Score.Verdict
		switch {
		case r.SkipReason != "":
			fmt.Fprintf(stdout, "  %s 第 %d 次 待录制（已跳过）：%s\n", r.Name, r.Attempt, r.SkipReason)
			return
		case r.Cancelled:
			line = "已取消"
		case r.Error != "":
			line = "无法出题：" + r.Error
		}
		fmt.Fprintf(stdout, "  %-14s 第 %d 次 %-14s 调用 %3d  输入 %7d token  %5.0fs\n", r.Name, r.Attempt, line, r.Usage.ToolCalls, r.Usage.InputTokens, float64(r.Usage.DurationMS)/1000)
	})
	outcome.Finished = time.Now()
	outcome.Results = results
	if *merge != "" {
		previous.Results = investeval.MergeResults(previous.Results, results)
		previous.Finished = outcome.Finished
		previous.RegressionThresholdPP = regressionThreshold
		outcome = previous
	}
	var base *investeval.Outcome
	if *baseline != "" {
		// A baseline that cannot be read leaves the comparison out; the results of this run are kept.
		if b, err := investeval.ReadOutcome(*baseline); err != nil {
			fmt.Fprintf(stderr, "读不到基线结果，汇总里不做对比（之后可用 eval compare）：%v\n", err)
		} else {
			base = &b
		}
	}
	if err := investeval.Write(*out, outcome, base); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	s := investeval.Summarize(outcome.Results)
	if s.Skipped > 0 && s.Skipped == s.Questions {
		fmt.Fprintf(stdout, "所选试次均待录制，结果在 %s\n", *out)
		return 0
	}
	if s.Pass.Trials > 0 {
		fmt.Fprintf(stdout, "通过率 %.1f%%，方差 %.4f，", s.Pass.Rate*100, s.Pass.Variance)
	}
	fmt.Fprintf(stdout, "综合得分率 %.1f%%，根因命中率 %.1f%%，与算法一致率 %.1f%%", s.ScoreRate*100, s.HitRate*100, s.AgreementRate*100)
	fmt.Fprintf(stdout, "，证据支持率 %s", s.EvidenceRateText())
	if s.NoneQs > 0 {
		fmt.Fprintf(stdout, "，误报率 %.1f%%", s.FalsePosRate*100)
	}
	fmt.Fprintf(stdout, "；结果在 %s\n", *out)
	return 0
}

func evalRetrieval(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("picus eval retrieval", flag.ContinueOnError)
	flags.SetOutput(stderr)
	seed := flags.Int64("library", 1, "固定案例库种子")
	holdout := flags.Bool("holdout", false, "只汇总留出集（仿真种子 4～6、演练 h08～h14）")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return 2
	}
	simulated := []investeval.Scenario{}
	simSeeds := rcaeval.Seeds
	drillFirst, drillEnd := "h01", "h08"
	if *holdout {
		simSeeds = []int64{4, 5, 6}
		drillFirst, drillEnd = "h08", "h15"
	}
	for _, class := range rcaeval.Names() {
		for _, simSeed := range simSeeds {
			s := investeval.Scenario{Name: fmt.Sprintf("%s-%d", class, simSeed), Source: investeval.SourceSim,
				Sim: &investeval.SimSpec{Class: class, Seed: simSeed, End: investeval.SimEnd}}
			simulated = append(simulated, s)
		}
	}
	drills, err := investeval.Drills()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	drills = slices.DeleteFunc(drills, func(s investeval.Scenario) bool { return s.Name < drillFirst || s.Name >= drillEnd })
	type comparison struct {
		Before investeval.RetrievalScore `json:"before"`
		After  investeval.RetrievalScore `json:"after"`
	}
	out := map[string]any{}
	var unavailable []string
	for _, data := range []struct {
		name      string
		scenarios []investeval.Scenario
	}{{"simulation", simulated}, {"drills", drills}} {
		var available []investeval.Scenario
		for _, s := range data.scenarios {
			built, err := investeval.WithLibrary(s, *seed)
			if errors.Is(err, investeval.ErrLibrarySimulation) {
				fmt.Fprintln(stderr, err)
				unavailable = append(unavailable, s.Name)
				continue
			}
			if err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
			available = append(available, built)
		}
		scores, err := investeval.MeasureHistory(available)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		summary := map[string]comparison{}
		for key, score := range scores {
			summary[key] = comparison{Before: score[0], After: score[1]}
		}
		out[data.name] = summary
	}
	if len(unavailable) > 0 {
		out["unavailable"] = unavailable
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

// evalRescore scores a stored run again by the current rules, from the reports and truths its
// results.json keeps, and writes it with the comparison to the run as it was scored.
func evalRescore(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("picus eval rescore", flag.ContinueOnError)
	flags.SetOutput(stderr)
	out := flags.String("out", "", "重算结果的目录；不写时为 <结果目录>/rescored")
	positional, err := parseInterleaved(flags, args)
	if err != nil {
		return 2
	}
	if len(positional) != 1 {
		fmt.Fprintln(stderr, "用法：picus eval rescore <结果目录> [--out 目录]")
		return 2
	}
	old, err := investeval.ReadOutcome(positional[0])
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if *out == "" {
		dir := positional[0]
		if filepath.Base(dir) == investeval.ResultsFile {
			dir = filepath.Dir(dir)
		}
		*out = filepath.Join(dir, "rescored")
	}
	fresh := investeval.Rescore(old)
	if err := investeval.Write(*out, fresh, &old); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	a, b := old.Summary, fresh.Summary
	fmt.Fprintf(stdout, "综合得分率 %.1f%% → %.1f%%，根因命中率 %.1f%% → %.1f%%，与算法一致率 %.1f%% → %.1f%%",
		a.ScoreRate*100, b.ScoreRate*100, a.HitRate*100, b.HitRate*100, a.AgreementRate*100, b.AgreementRate*100)
	fmt.Fprintf(stdout, "，证据支持率 %s → %s", a.EvidenceRateText(), b.EvidenceRateText())
	if a.NoneQs > 0 && b.NoneQs > 0 {
		fmt.Fprintf(stdout, "，误报率 %.1f%% → %.1f%%", a.FalsePosRate*100, b.FalsePosRate*100)
	}
	fmt.Fprintf(stdout, "；重算沿用已记录的证据校验结果。结果在 %s\n", *out)
	return 0
}

// evalScenarios reads the questions: "builtin" (the built-in set), "builtin:c01/1,c03/2" (those
// simulated classes and seeds), "drills" (the drill recordings), or a directory of scenarios.
func evalScenarios(source string) ([]investeval.Scenario, error) {
	if source == "drills" {
		return investeval.Drills()
	}
	if rest, ok := strings.CutPrefix(source, "builtin"); ok && (rest == "" || strings.HasPrefix(rest, ":")) {
		var refs [][2]any
		if rest == "" {
			for _, item := range investeval.Builtin {
				refs = append(refs, [2]any{item.Class, item.Seed})
			}
		} else {
			for _, ref := range strings.Split(strings.TrimPrefix(rest, ":"), ",") {
				class, seed, err := investeval.ParseSimRef(ref)
				if err != nil {
					return nil, err
				}
				refs = append(refs, [2]any{class, seed})
			}
		}
		var out []investeval.Scenario
		for _, ref := range refs {
			s, _, err := investeval.Simulate(ref[0].(string), ref[1].(int64), investeval.SimEnd)
			if err != nil {
				return nil, err
			}
			out = append(out, s)
		}
		return out, nil
	}
	return investeval.LoadAll(source)
}

// evalModel is the model an evaluation asks: the rule baseline, or a model of a preset service whose
// key is read from the environment. The key is never written anywhere.
func evalModel(name, provider, baseURL, keyEnv string, log *slog.Logger) (llm.Client, int, error) {
	if name == investeval.RulesModel {
		return investeval.NewRules(), 0, nil
	}
	if provider == "" {
		provider = guessProvider(name)
		if provider == "" {
			return nil, 0, fmt.Errorf("不知道模型 %q 属于哪个服务，请用 --provider 指定", name)
		}
	}
	if keyEnv == "" {
		keyEnv = strings.ToUpper(provider) + "_API_KEY"
	}
	key := os.Getenv(keyEnv)
	if key == "" && provider != "ollama" && provider != "custom" {
		return nil, 0, fmt.Errorf("环境变量 %s 没有设置：模型 %s 需要它作为密钥", keyEnv, name)
	}
	client, profile, err := llm.NewDirect(provider, baseURL, name, key, log)
	if err != nil {
		return nil, 0, err
	}
	return client, profile.ContextWindow, nil
}

func guessProvider(model string) string {
	m := strings.ToLower(model)
	for _, p := range []struct{ prefix, preset string }{
		{"deepseek", "deepseek"}, {"claude", "anthropic"}, {"gpt", "openai"}, {"o1", "openai"}, {"o3", "openai"}, {"o4", "openai"},
		{"glm", "zhipu"}, {"kimi", "kimi"}, {"moonshot", "kimi"},
	} {
		if strings.HasPrefix(m, p.prefix) {
			return p.preset
		}
	}
	return ""
}

func evalExport(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("picus eval export", flag.ContinueOnError)
	flags.SetOutput(stderr)
	out := flags.String("out", "", "场景目录")
	path := flags.String("config", config.DefaultPath, "配置文件 application.yaml 的路径")
	positional, err := parseInterleaved(flags, args)
	if err != nil {
		return 2
	}
	if len(positional) != 1 || *out == "" {
		fmt.Fprintln(stderr, "用法：picus eval export <调查报告ID> --out <目录>")
		return 2
	}
	id, err := strconv.ParseInt(positional[0], 10, 64)
	if err != nil || id <= 0 {
		fmt.Fprintln(stderr, "调查报告 ID 不是正整数")
		return 2
	}
	cfg, err := config.Load(*path)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	// The export masks with the site's redaction, as the platform does (catalog.d/redaction/).
	if err := catalog.Activate(cfg.Catalog.Dir); err != nil {
		fmt.Fprintf(stderr, "现场补充目录 %s 有误：%v\n", cfg.Catalog.Dir, err)
		return 1
	}
	log := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	// Read only: no migration, nothing written.
	pool, err := pgxpool.New(ctx, cfg.Database.URL())
	if err != nil {
		fmt.Fprintln(stderr, "连接数据库：", err)
		return 1
	}
	defer pool.Close()
	incidentService := incidents.New(pool, auth.NewService(pool), cfg, log)
	rec, err := investigate.ReadRecord(ctx, pool, httpapi.ReadOnly(incidentService), agent.New(pool, log), id)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	notes, err := sitenotes.New(pool, log).Load(ctx)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	rec.SiteNotes = notes.Content
	cfg.Topology.Interval = 0
	topologyModule := topology.New(pool, nil, nil, nil, nil, nil, cfg, log)
	defer topologyModule.Stop(ctx)
	members := append([]incidents.Incident{rec.Incident}, rec.Group...)
	graph, err := topologyModule.HistorySnapshot(ctx, auth.User{Role: "admin"}, members, 2)
	if err != nil {
		fmt.Fprintln(stderr, "读取拓扑快照：", err)
		return 1
	}
	rec.Topology = &graph
	s := investeval.Export(rec, nil)
	if err := investeval.Save(*out, s); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintf(stdout, "已导出调查报告 %d：%d 次工具调用，真值来源 %s，写入 %s\n", id, len(s.Calls), s.Truth.From, *out)
	if s.Truth.Expect == investeval.ExpectUnknown {
		fmt.Fprintln(stdout, "真值不完整：报告没有被确认。需要时在 scenario.json 的 truth.objects 里写上真正的根因对象，并把 truth.expect 改为 root_cause。")
	}
	fmt.Fprintln(stdout, "导出内容来自真实环境，只在本地用于回归，不要提交到代码仓库。")
	return 0
}
