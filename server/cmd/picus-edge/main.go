// Command picus-edge is the agent on a managed machine. It dials out to the platform; it listens on nothing.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"picus/internal/actioncatalog"
	"picus/internal/edge"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const (
	exitFailure = 1
	exitUsage   = 2
	exitRevoked = 3 // the systemd unit sets RestartPreventExitStatus=3
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func run(args []string) int {
	cmd := "run"
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		cmd, args = args[0], args[1:]
	}
	if cmd == "version" {
		fmt.Println(version)
		return 0
	}
	if cmd != "run" && cmd != "enroll" {
		fmt.Fprintf(os.Stderr, "未知命令：%s（可用：run、enroll、version）\n", cmd)
		return exitUsage
	}

	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	server := fs.String("server", os.Getenv("PICUS_EDGE_SERVER"), "平台地址，如 https://picus.example.com（环境变量 PICUS_EDGE_SERVER）")
	token := fs.String("token", os.Getenv("PICUS_EDGE_TOKEN"), "一次性注册令牌（环境变量 PICUS_EDGE_TOKEN）")
	stateDir := fs.String("state-dir", envOr("PICUS_EDGE_STATE_DIR", "/var/lib/picus-edge"), "保存凭据的目录（环境变量 PICUS_EDGE_STATE_DIR）")
	insecure := fs.Bool("insecure", os.Getenv("PICUS_EDGE_INSECURE") == "true", "允许明文 http:// 平台地址，凭据会明文传输，仅限可信内网（环境变量 PICUS_EDGE_INSECURE=true）")
	allowActions := fs.Bool("allow-actions", os.Getenv("PICUS_EDGE_ALLOW_ACTIONS") == "true", "允许执行平台上经人审批的动作（只限内置目录里的动作，不接受任意命令）；默认不允许，只做只读采集（环境变量 PICUS_EDGE_ALLOW_ACTIONS=true）")
	units := fs.String("action-units", os.Getenv("PICUS_EDGE_ACTION_UNITS"), "允许重启的服务单元，逗号分隔，可在结尾用 * 通配；默认空（环境变量 PICUS_EDGE_ACTION_UNITS）")
	dirs := fs.String("action-clean-dirs", os.Getenv("PICUS_EDGE_ACTION_CLEAN_DIRS"), "允许清理的目录，逗号分隔；默认空（环境变量 PICUS_EDGE_ACTION_CLEAN_DIRS）")
	certs := fs.String("inspect-cert-targets", os.Getenv("PICUS_EDGE_INSPECT_CERT_TARGETS"), "允许检查证书的 host:port，逗号分隔；默认空（环境变量 PICUS_EDGE_INSPECT_CERT_TARGETS）")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	var scope actioncatalog.Scope
	if cmd == "run" {
		var err error
		scope, err = actioncatalog.ParseScope(*allowActions, *units, *dirs, *certs)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return exitUsage
		}
	}

	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(log)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cred, err := edge.LoadCredential(*stateDir)
	enrolled := err == nil
	if err != nil && !errors.Is(err, edge.ErrNoCredential) {
		log.Error("读取凭据失败", "error", err)
		return exitFailure
	}

	if cmd == "enroll" {
		if enrolled {
			log.Error("这台机器已经接入平台，无需再次注册；要重新接入，先删除凭据文件", "state_dir", *stateDir)
			return exitFailure
		}
		if *server == "" || *token == "" {
			fmt.Fprintln(os.Stderr, "用法：picus-edge enroll --server <平台地址> --token <一次性令牌> [--state-dir <目录>] [--insecure]")
			return exitUsage
		}
		if _, err := edge.NormalizeServer(*server, *insecure); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return exitUsage
		}
		if _, err := enroll(ctx, log, *server, *token, *stateDir, *insecure); err != nil {
			log.Error("注册失败", "error", err)
			return exitFailure
		}
		return 0
	}

	if enrolled {
		if *server != "" {
			cred.Server = *server
		}
		if *insecure {
			cred.Insecure = true
		}
	} else {
		if *server == "" || *token == "" {
			fmt.Fprintln(os.Stderr, "这台机器还没有接入平台：请用 --server 和 --token 提供平台地址与一次性令牌（或先运行 picus-edge enroll）。")
			return exitUsage
		}
		if _, err := edge.NormalizeServer(*server, *insecure); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return exitUsage
		}
		if cred, err = enroll(ctx, log, *server, *token, *stateDir, *insecure); err != nil {
			log.Error("注册失败", "error", err)
			return exitFailure
		}
	}

	if _, err := edge.NormalizeServer(cred.Server, cred.Insecure); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return exitUsage
	}

	agent := &edge.Agent{Server: cred.Server, Insecure: cred.Insecure, Credential: cred.Credential, Version: version, Log: log, Scope: scope}
	log.Info("picus-edge starting", "version", version, "server", cred.Server, "device_id", cred.DeviceID, "scope", scope)
	switch err := agent.Run(ctx); {
	case errors.Is(err, edge.ErrRevoked):
		log.Error(err.Error())
		return exitRevoked
	case err != nil:
		log.Error("picus-edge stopped", "error", err)
		return exitFailure
	}
	log.Info("picus-edge stopped")
	return 0
}

// enroll collects facts, spends the token and stores the credential.
func enroll(ctx context.Context, log *slog.Logger, server, token, stateDir string, insecure bool) (edge.Credential, error) {
	facts, err := edge.CollectFacts(ctx)
	if err != nil {
		return edge.Credential{}, err
	}
	cred, err := edge.Enroll(ctx, server, token, facts, insecure)
	if err != nil {
		return edge.Credential{}, err
	}
	if err := edge.SaveCredential(stateDir, cred); err != nil {
		return edge.Credential{}, err
	}
	log.Info("已注册到平台", "server", cred.Server, "device_id", cred.DeviceID)
	return cred, nil
}
