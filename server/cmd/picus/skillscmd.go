package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"picus/internal/config"
	"picus/internal/skills"
)

// skillsCommand checks the configured skill directories without starting the server.
func skillsCommand(args []string, stdout, stderr io.Writer) int {
	const usage = "用法：picus skills check [--config 文件]"
	if len(args) == 0 || args[0] != "check" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	flags := flag.NewFlagSet("picus skills check", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("config", config.DefaultPath, "配置文件 application.yaml 的路径")
	if flags.Parse(args[1:]) != nil || flags.NArg() != 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}

	cfg, err := config.Load(*path)
	if errors.Is(err, os.ErrNotExist) {
		cfg = config.Defaults()
	} else if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	report, err := skills.Check(skillDirs(cfg))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	for _, dir := range report.Dirs {
		source := "用户"
		if dir.Source == skills.SourceBuiltin {
			source = "内置"
		}
		fmt.Fprintf(stdout, "%s（%s）：可用 %d 个\n", dir.Path, source, dir.Loaded)
	}
	if len(report.Problems) != 0 {
		fmt.Fprintf(stderr, "有 %d 个技能不合规，平台会跳过它们：\n", len(report.Problems))
		for _, problem := range report.Problems {
			fmt.Fprintln(stderr, "  "+problem)
		}
		return 1
	}
	return 0
}
