package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"golang.org/x/sync/errgroup"

	"picus/internal/snmpsim"
)

// runSNMP is `picus-demo snmp`: it plays the demo network, one UDP port per simulated device
// (PICUS_DEMO_SNMP_PORT, then +1 for each further device). Everything served is invented data; the
// community is the published demo value "public", not a secret.
func runSNMP(log *slog.Logger) error {
	first, err := strconv.Atoi(env("PICUS_DEMO_SNMP_PORT", "1161"))
	if err != nil || first < 1 || first > 65535 {
		return fmt.Errorf("PICUS_DEMO_SNMP_PORT 必须是 1 到 65535 之间的端口号")
	}
	devices := snmpsim.Demo()
	if first+len(devices)-1 > 65535 {
		return fmt.Errorf("PICUS_DEMO_SNMP_PORT 太大：%d 台设备需要连续的端口", len(devices))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	group, ctx := errgroup.WithContext(ctx)
	for i, d := range devices {
		port := first + i
		conn, err := net.ListenPacket("udp", fmt.Sprintf(":%d", port))
		if err != nil {
			stop()
			_ = group.Wait()
			return fmt.Errorf("监听 UDP 端口 %d 失败：%w", port, err)
		}
		log.Info("simulated SNMP device listening", "device", d.Name, "port", port, "community", d.Community, "simulated", true)
		group.Go(func() error { return snmpsim.Serve(ctx, conn, d) })
	}
	log.Info("picus-demo snmp started", "devices", len(devices))
	err = group.Wait()
	log.Info("picus-demo snmp stopped")
	return err
}
