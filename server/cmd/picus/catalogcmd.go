package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"picus/internal/catalog"
	"picus/internal/config"
)

// catalogCommand checks the site catalog directory before a restart:
//
//	picus catalog check [--dir DIR] [--config FILE]
//
// Without --dir it checks catalog.dir from application.yaml, or the default when the file is absent.
func catalogCommand(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "check" {
		fmt.Fprintln(stderr, "用法：picus catalog check [--dir 目录] [--config 文件]")
		return 2
	}
	flags := flag.NewFlagSet("picus catalog check", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dir := flags.String("dir", "", "现场补充目录（默认取 application.yaml 的 catalog.dir）")
	path := flags.String("config", config.DefaultPath, "配置文件 application.yaml 的路径")
	if flags.Parse(args[1:]) != nil || flags.NArg() != 0 {
		return 2
	}
	root := *dir
	if root == "" {
		root = catalog.DefaultDir
		if _, err := os.Stat(*path); err == nil {
			cfg, err := config.Load(*path)
			if err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
			root = cfg.Catalog.Dir
		}
	}
	warnings, err := catalog.CheckWithWarnings(root)
	code := 0
	if err != nil {
		var list catalog.Errors
		if !errors.As(err, &list) {
			list = catalog.Errors{err}
		}
		fmt.Fprintf(stderr, "现场补充目录 %s 有 %d 处错误：\n", root, len(list))
		for _, e := range list {
			fmt.Fprintln(stderr, "  "+e.Error())
		}
		code = 1
	} else {
		var dirs []string
		for _, d := range catalog.Domains() {
			dirs = append(dirs, d.Dir+"/（"+d.Name+"）")
		}
		fmt.Fprintf(stdout, "现场补充目录 %s 有效。已校验：%s\n", root, strings.Join(dirs, "、"))
	}
	if len(warnings) != 0 {
		if err != nil {
			fmt.Fprintf(stderr, "另有 %d 处警告：\n", len(warnings))
		} else {
			fmt.Fprintf(stderr, "现场补充目录 %s 有 %d 处警告（不影响生效）：\n", root, len(warnings))
		}
		for _, w := range warnings {
			fmt.Fprintln(stderr, "  "+w.Error())
		}
	}
	return code
}
