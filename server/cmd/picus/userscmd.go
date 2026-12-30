package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"picus/internal/actions"
	"picus/internal/auth"
	"picus/internal/changerun"
	"picus/internal/config"
	"picus/internal/managed"
	"picus/internal/mcp"
	"picus/internal/notify"
	"picus/internal/terminal"
	"picus/internal/workflows"
)

// cliActor names the command line in the audit log.
const cliActor = "install.sh"

// Register the same transactional revocations for console and offline password resets.
func registerDelegationHooks(s *auth.Service) {
	s.OnDelegationRevoked(mcp.RevokeTokensOf, workflows.DisableEnabledBy,
		actions.WithdrawRequestsOf(changerun.EndRevokedApproval), terminal.VoidWindowsOf,
		managed.WithdrawDeliveriesOf, notify.StopWorkflowDeliveriesOf)
}

// usersCommand runs "picus users reset-password <用户名>": for an administrator who can no longer
// sign in. It sets a random temporary password the user must change at next login and prints it.
func usersCommand(args []string, stdout, stderr io.Writer) int {
	const usage = "用法：picus users reset-password [--config 文件] <用户名>"
	if len(args) == 0 || args[0] != "reset-password" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	flags := flag.NewFlagSet("picus users reset-password", flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("config", config.DefaultPath, "配置文件 application.yaml 的路径")
	if flags.Parse(args[1:]) != nil {
		return 2
	}
	if flags.NArg() != 1 || flags.Arg(0) == "" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	username := flags.Arg(0)
	cfg, err := config.Load(*path)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, cfg.Database.URL())
	if err != nil {
		fmt.Fprintf(stderr, "连接数据库失败：%v\n", err)
		return 1
	}
	defer pool.Close()
	password, err := temporaryPassword()
	if err != nil {
		fmt.Fprintf(stderr, "生成临时口令失败：%v\n", err)
		return 1
	}
	service := auth.NewService(pool)
	registerDelegationHooks(service)
	disabled, err := service.ResetPasswordByName(ctx, cliActor, username, password)
	switch {
	case errors.Is(err, auth.ErrUserNotFound):
		fmt.Fprintf(stderr, "没有用户 %s\n", username)
		return 1
	case err != nil:
		fmt.Fprintf(stderr, "重置口令失败：%v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "已重置 %s 的口令，原有登录会话已全部结束。\n临时口令：%s\n用它登录后必须先改成新口令。\n", username, password)
	if disabled {
		fmt.Fprintf(stdout, "注意：%s 已被停用，要由其他管理员启用后才能登录。\n", username)
	}
	return 0
}

// temporaryPassword is 16 characters from an alphabet without look-alikes (0/O, 1/l/I).
func temporaryPassword() (string, error) {
	const alphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	buf := make([]byte, 16)
	for i := range buf {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			return "", err
		}
		buf[i] = alphabet[n.Int64()]
	}
	return string(buf), nil
}
