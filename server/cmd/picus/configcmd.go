package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"picus/internal/config"
)

// configCommand serves install.sh, which reads application.yaml only through this binary:
//
//	picus config check [--config FILE]                       check the file
//	picus config summary [--config FILE]                     non-secret operational settings
//	picus config compose-env --version V [--config FILE]     print the env file the compose files read
//	picus config get KEY [--config FILE]                      print one value, defaults applied
func configCommand(args []string, stdout, stderr io.Writer) int {
	usage := func() int {
		fmt.Fprintln(stderr, "用法：picus config check|summary|compose-env|get [--config 文件] [--version 版本] [配置项]")
		return 2
	}
	if len(args) == 0 {
		return usage()
	}
	sub := args[0]
	flags := flag.NewFlagSet("picus config "+sub, flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("config", config.DefaultPath, "配置文件 application.yaml 的路径")
	version := flags.String("version", "", "平台版本，compose-env 用")
	if flags.Parse(args[1:]) != nil {
		return 2
	}
	cfg, err := config.Load(*path)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	for _, key := range cfg.Retired {
		fmt.Fprintf(stderr, "提示：配置项 %s 已不再使用，已忽略，可从 %s 删除\n", key, *path)
	}
	switch {
	case sub == "check" && flags.NArg() == 0:
		fmt.Fprintln(stdout, "配置有效")
	case sub == "summary" && flags.NArg() == 0:
		// Only include operational fields. Never serialize the full configuration
		// and try to guess which user-defined values need redaction.
		fmt.Fprintf(stdout, "deploy.ports.http=%q\ndeploy.observability.bundled=%t\n", cfg.Deploy.Ports.HTTP, cfg.Deploy.Observability.Bundled)
		fmt.Fprintf(stdout, "database.port=%d\ndatabase.max_conns=%d\nserver.cookie_secure=%t\n", cfg.Database.Port, cfg.Database.MaxConns, cfg.Server.CookieSecure)
		fmt.Fprintf(stdout, "logging.level=%q\nlogging.file.enabled=%t\nlogging.file.max_size_mb=%d\nlogging.file.max_backups=%d\nlogging.file.max_age_days=%d\nlogging.file.compress=%t\n",
			cfg.Logging.Level, cfg.Logging.File.Enabled, cfg.Logging.File.MaxSizeMB, cfg.Logging.File.MaxBackups, cfg.Logging.File.MaxAgeDays, cfg.Logging.File.Compress)
	case sub == "compose-env" && flags.NArg() == 0:
		env, err := cfg.ComposeEnv(*version)
		if err != nil {
			fmt.Fprintf(stderr, "配置文件 %s：%v\n", *path, err)
			return 1
		}
		fmt.Fprint(stdout, env)
	case sub == "get" && flags.NArg() == 1:
		value, err := cfg.Lookup(flags.Arg(0))
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintln(stdout, value)
	default:
		return usage()
	}
	return 0
}

// edgeImage is the configured DaemonSet image, or the Edge release shipped with the platform.
func edgeImage(cfg config.Config) string {
	if cfg.Edge.Image != "" {
		return cfg.Edge.Image
	}
	data, err := os.ReadFile(filepath.Join(cfg.EdgeDir, "EDGE_VERSION"))
	if err != nil {
		return ""
	}
	edgeVersion := strings.TrimSpace(string(data))
	if edgeVersion == "" {
		return ""
	}
	return cfg.Deploy.Registry + "picus/picus-edge:" + edgeVersion
}
