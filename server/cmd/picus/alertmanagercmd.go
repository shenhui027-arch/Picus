package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"picus/internal/amconfig"
	"picus/internal/config"
	"picus/internal/httpapi"
)

func alertmanagerCommand(args []string, stdout, stderr io.Writer) int {
	const usage = "用法：picus alertmanager verify [--config 文件] [--wait 秒] [--url 地址]"
	if len(args) == 0 || args[0] != "verify" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	flags := flag.NewFlagSet("picus alertmanager verify", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("config", config.DefaultPath, "配置文件 application.yaml 的路径")
	wait := flags.Int64("wait", 0, "等待配置生效的秒数")
	baseURL := flags.String("url", "", "Picus 访问地址")
	if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *wait < 0 || *wait > int64((1<<63-1)/time.Second) {
		fmt.Fprintln(stderr, usage)
		return 2
	}

	cfg, err := config.Load(*path)
	if errors.Is(err, os.ErrNotExist) {
		cfg = config.Defaults()
	} else if err != nil {
		fmt.Fprintln(stderr, "无法读取 Picus 配置文件")
		return 1
	}
	token := cfg.Security.AlertWebhookToken
	if token == "" {
		fmt.Fprintln(stderr, "未配置 security.alert_webhook_token，无法核对 Alertmanager 运行状态")
		return 1
	}
	if *baseURL == "" {
		_, port, err := net.SplitHostPort(cfg.Listen)
		if err != nil || port == "" {
			fmt.Fprintln(stderr, "无法确定 Picus 监听端口")
			return 1
		}
		*baseURL = "http://127.0.0.1:" + port
	}
	endpoint := strings.TrimRight(*baseURL, "/") + "/api/v1/alertmanager-config/runtime"
	client := &http.Client{Timeout: 25 * time.Second, CheckRedirect: httpapi.NoRedirect}
	ctx := context.Background()
	if *wait > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(*wait)*time.Second)
		defer cancel()
	}
	lastMessage, lastCode := "", 1
	for {
		check, status := fetchAlertmanagerRuntime(ctx, client, endpoint, token)
		message, code := alertmanagerConclusion(check)
		if code != 1 {
			lastMessage, lastCode = message, code
		}
		if *wait > 0 && (code == 1 || code == 5 || code == 6) {
			timer := time.NewTimer(3 * time.Second)
			select {
			case <-timer.C:
				if ctx.Err() == nil {
					continue
				}
			case <-ctx.Done():
				timer.Stop()
			}
		}
		if lastCode == 1 {
			fmt.Fprintf(stderr, "无法读取 Picus 的 Alertmanager 运行状态（HTTP %d）\n", status)
		} else {
			fmt.Fprintln(stdout, lastMessage)
		}
		return lastCode
	}
}

// A zero RuntimeCheck represents a failed call. The status is zero if Picus did not answer.
func fetchAlertmanagerRuntime(ctx context.Context, client *http.Client, endpoint, token string) (amconfig.RuntimeCheck, int) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return amconfig.RuntimeCheck{}, 0
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return amconfig.RuntimeCheck{}, 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return amconfig.RuntimeCheck{}, resp.StatusCode
	}
	var reply struct {
		Runtime amconfig.RuntimeCheck `json:"runtime"`
	}
	const maxReply = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
	if err != nil || len(raw) > maxReply || json.Unmarshal(raw, &reply) != nil {
		return amconfig.RuntimeCheck{}, resp.StatusCode
	}
	return reply.Runtime, resp.StatusCode
}

func alertmanagerConclusion(check amconfig.RuntimeCheck) (string, int) {
	reasons := map[string]string{
		"unmanaged":       "alertmanager.yml 有未导入的自定义内容",
		"secrets_differ":  "密钥或其它内容与生成的不同",
		"unreachable":     "读不到 Alertmanager 运行配置",
		"unreadable":      "运行配置无法解析",
		"generate_failed": "无法生成配置",
		"hash_unreadable": "读不到 Alertmanager 的配置哈希，无法确认密钥",
	}
	suffix := ""
	if reason := reasons[check.Reason]; reason != "" {
		suffix = "（" + reason + "）"
	}
	switch check.State {
	case amconfig.RuntimeInSync:
		return "内置 Alertmanager 运行中的路由与通知策略一致", 0
	case amconfig.RuntimeDrifted:
		return "通知路由未生效：内置 Alertmanager 运行中的路由与通知策略不一致" + suffix, 5
	case amconfig.RuntimeUnconfirmed:
		switch {
		case check.Reason == "external":
			return "接的是外接 Alertmanager，Picus 无法替它确认，请在外接 Alertmanager 上核对路由已更新", 3
		case check.Mode == "none" || check.Reason == "not_configured":
			return "未接入 Alertmanager", 4
		default:
			return "通知路由未验证：无法确认内置 Alertmanager 运行中的路由" + suffix, 6
		}
	default:
		return "", 1
	}
}
