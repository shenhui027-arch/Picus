// Command picus-demo simulates a handful of services calling each other and sends their traces and logs over
// OTLP gRPC, so the monitoring pages have something to show. No real work or sleeping happens: span timestamps are
// computed, which lets a single goroutine produce a lot of data.
//
// `picus-demo snmp` instead plays a small simulated network (two switches) over SNMP, for the topology page.
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"go.opentelemetry.io/otel"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	run, args := run, os.Args[1:]
	if len(args) > 0 && args[0] == "snmp" {
		run, args = runSNMP, args[1:]
	}
	if err := run(log, args); err != nil {
		log.Error("picus-demo stopped", "error", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger, args []string) error {
	flags := flag.NewFlagSet("picus-demo", flag.ExitOnError)
	endpoint := flags.String("otlp-endpoint", "otel-collector:4317", "OTLP gRPC address the telemetry goes to")
	rate := flags.Float64("rate", 8, "requests per second entering the simulated services")
	fault := flags.String("fault", "pool", "fault to inject: pool, mysql-slow, payment-down or none")
	every := flags.Int64("fault-every", 10, "minutes between the starts of two faults; each lasts 3 minutes, and 3 makes it never stop")
	_ = flags.Parse(args)
	if *rate <= 0 {
		*rate = 8
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Export failures are reported through the global handler; keep them to one line every ten seconds.
	var mu sync.Mutex
	var last time.Time
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		mu.Lock()
		defer mu.Unlock()
		if time.Since(last) > 10*time.Second {
			last = time.Now()
			log.Warn("otlp export failed", "endpoint", *endpoint, "error", err)
		}
	}))

	w, err := newWorld(ctx, *endpoint)
	if err != nil {
		return err
	}
	w.fault = *fault
	if *every >= faultMinutes {
		faultEvery = *every
	}
	log.Info("picus-demo started", "endpoint", *endpoint, "rate", *rate, "fault", w.fault, "fault_every_minutes", faultEvery)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); w.reportJob(ctx) }()
	go func() { defer wg.Done(); w.legacySync(ctx) }()
	w.ingress(ctx, *rate)
	wg.Wait()

	flushCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// Some exporters ignore the context while the collector is unreachable, so do not wait on them forever.
	done := make(chan struct{})
	go func() { w.shutdown(flushCtx); close(done) }()
	select {
	case <-done:
	case <-flushCtx.Done():
		log.Warn("flush timed out, some telemetry was dropped")
	}
	log.Info("picus-demo stopped")
	return nil
}
