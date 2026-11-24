//go:build linux

package skillclient

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"picus/internal/skillops"
	"picus/internal/skilltool"
)

func TestITS3(t *testing.T) {
	component := itEnv(t, "PICUS_IT_S3_COMPONENT")
	address := itEnv(t, "PICUS_IT_S3_ENDPOINT")
	series := itEnv(t, "PICUS_IT_S3_SERIES")
	t.Run(component+"_"+series, func(t *testing.T) {
		driver, info, ok := DriverFor(component)
		if !ok {
			t.Fatalf("未注册组件 %s", component)
		}
		target := func() *Target {
			return &Target{Component: component, Info: info, Endpoints: []string{address},
				Username: os.Getenv("PICUS_IT_S3_USER"), Password: os.Getenv("PICUS_IT_S3_SECRET"),
				Database: os.Getenv("PICUS_IT_S3_DATABASE"), TLS: os.Getenv("PICUS_IT_S3_TLS"),
				Dialer: NewDialer([]string{address}, 5*time.Second, 0)}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		detected, err := driver.Version(ctx, target())
		version, parsed := skilltool.DetectedVersion(component, detected.Raw, detected.Traits)
		if err != nil || !parsed || !strings.HasPrefix(skilltool.VersionLabel(component, version.Raw, nil), series) {
			t.Fatalf("探测版本 %s，期望 %s：%v", detected.Raw, series, err)
		}
		cases := map[string]map[string]string{
			"sqlserver": {"version": "product_version", "connection_count": "current_connections", "wait_stats": "wait_time_ms"},
			"oracle":    {"instance_info": "VERSION_FULL", "parameters": "processes", "pdb_status": "OPEN_MODE"},
			"mongodb":   {"build_info": "\"version\"", "replica_status": "\"members\"", "connections": "\"connections\"", "current_ops": "["},
			"etcd":      {"health": "\"health\"", "members": "\"members\"", "status": "\"raftIndex\"", "elections": "etcd_server_has_leader"},
			"rocketmq":  {"cluster_info": "\"brokerAddrTable\"", "broker_runtime": "\"brokerVersionDesc\""},
		}[component]
		if component == "rocketmq" {
			if os.Getenv("PICUS_IT_S3_NODE") == "namesrv" {
				delete(cases, "broker_runtime")
			} else {
				delete(cases, "cluster_info")
			}
		}
		for _, op := range skillops.Ops(component) {
			field, exists := cases[op.Name]
			if !exists {
				continue
			}
			t.Run(op.Name, func(t *testing.T) {
				out, variant, attempts, err := itOperation(t, target(), op, detected, nil)
				if err != nil || variant == "" || attempts != 1 || !strings.Contains(strings.ToLower(out), strings.ToLower(field)) {
					t.Fatalf("%s 未返回 %q（变体 %q，尝试 %d 次）：%v", op.ID, field, variant, attempts, err)
				}
				if secret := target().Password; secret != "" && strings.Contains(out, secret) {
					t.Fatal("输出包含夹具凭据")
				}
			})
		}
	})
}
