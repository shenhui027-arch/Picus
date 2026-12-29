package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"picus/internal/httpapi"
	"picus/internal/jobs"
)

func TestAlertSettlementBeforeServingAndRetryAfterTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var attempts int
		startAlertSettlement(ctx, slog.New(slog.DiscardHandler), func(pass context.Context) error {
			attempts++
			if attempts == 1 {
				// Simulate an unavailable database while restoring a site.
				<-pass.Done()
			}
			return pass.Err()
		})
		if attempts != 1 {
			t.Fatalf("settlement attempts before serving = %d, want 1", attempts)
		}
		time.Sleep(16 * time.Second)
		synctest.Wait()
		if attempts != 2 {
			t.Fatalf("settlement attempts after the first tick = %d, want 2", attempts)
		}
		cancel()
		synctest.Wait()
		time.Sleep(16 * time.Second)
		synctest.Wait()
		if attempts != 2 {
			t.Fatalf("settlement continued after shutdown, attempts = %d", attempts)
		}
	})
}

func TestJobQueueWaitsForWorkflowRecovery(t *testing.T) {
	for _, recoveryErr := range []error{nil, errors.New("withdrawal failed")} {
		recovered, started := false, false
		err := startJobQueue(t.Context(), func(ctx context.Context) error {
			if ctx != t.Context() {
				t.Fatal("workflow recovery lost the startup context")
			}
			recovered = recoveryErr == nil
			return recoveryErr
		}, func(ctx context.Context) error {
			if !recovered {
				t.Fatal("dispatch could claim an orphaned workflow delivery")
			}
			if ctx.Done() != nil {
				t.Fatal("queue attempts must outlive the server stop signal")
			}
			started = true
			return nil
		})
		if !errors.Is(err, recoveryErr) || started != (recoveryErr == nil) {
			t.Fatalf("recovery %v: started=%v, err=%v", recoveryErr, started, err)
		}
	}
}

type shutdownModule struct {
	httpapi.Module
	stop func(context.Context)
}

func (m shutdownModule) Stop(ctx context.Context) { m.stop(ctx) }

func TestShutdownStopsQueueWhileHTTPDrains(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	serveCtx, cancelServe := context.WithCancel(ctx)
	defer cancelServe()
	httpStarted, finishHTTP := make(chan struct{}), make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(httpStarted)
		select {
		case <-finishHTTP:
			w.WriteHeader(http.StatusNoContent)
		case <-ctx.Done():
		}
	}))
	defer s.Close()

	requestDone := make(chan error, 1)
	go func() {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.URL, nil)
		if err == nil {
			resp, requestErr := s.Client().Do(req)
			err = requestErr
			if err == nil {
				err = resp.Body.Close()
			}
		}
		requestDone <- err
	}()
	select {
	case <-httpStarted:
	case <-ctx.Done():
		t.Fatal("HTTP handler did not start")
	}

	queueStarted, finishQueue := make(chan context.Context, 1), make(chan struct{})
	moduleStopped := make(chan context.Context, 1)
	poolClosed := make(chan struct{})
	stopped := make(chan error, 1)
	go func() {
		stopped <- shutdownServer(ctx, httpDrainTimeout, s.Config, cancelServe, func(ctx context.Context) error {
			queueStarted <- ctx
			select {
			case <-finishQueue:
				return serveCtx.Err()
			case <-ctx.Done():
				return ctx.Err()
			}
		}, []httpapi.Module{shutdownModule{stop: func(ctx context.Context) { moduleStopped <- ctx }}},
			func() { close(poolClosed) })
	}()
	select {
	case queueCtx := <-queueStarted:
		if queueCtx != ctx {
			t.Fatal("queue did not receive the shared shutdown context")
		}
	case <-ctx.Done():
		t.Fatal("queue was still admitting work while HTTP drained")
	}
	close(finishHTTP)
	if err := <-requestDone; err != nil {
		t.Fatal(err)
	}
	close(finishQueue)
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if moduleCtx := <-moduleStopped; moduleCtx != ctx || serveCtx.Err() != context.Canceled {
		t.Fatal("module shutdown did not share the deadline or cancel the serving context")
	}
	select {
	case <-poolClosed:
	default:
		t.Fatal("database pool cleanup did not finish")
	}
}

func TestShutdownLeavesModulesTimeAfterStreamingDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	serveCtx, cancelServe := context.WithCancel(ctx)
	defer cancelServe()
	handlerStopped := make(chan struct{})
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(handlerStopped)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: ready\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	s.Config.BaseContext = func(net.Listener) context.Context { return serveCtx }
	s.Start()
	defer s.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := s.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	moduleStopped := make(chan error, 1)
	queueRelease := make(chan struct{})
	err = shutdownServer(ctx, 50*time.Millisecond, s.Config, cancelServe, func(ctx context.Context) error {
		select {
		case <-queueRelease:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}, []httpapi.Module{shutdownModule{stop: func(ctx context.Context) {
		moduleStopped <- ctx.Err()
		close(queueRelease)
	}}}, func() {})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("shutdown error = %v, want HTTP drain deadline exceeded", err)
	}
	select {
	case err := <-moduleStopped:
		if err != nil {
			t.Fatalf("module received expired shutdown context: %v", err)
		}
	default:
		t.Fatal("module did not stop before the shared deadline")
	}
	select {
	case <-handlerStopped:
	case <-ctx.Done():
		t.Fatal("streaming handler did not receive cancellation")
	}
}

func TestShutdownWaitsForQueueCancelGraceAndClosesPool(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		serveCtx, cancelServe := context.WithCancel(context.Background())
		defer cancelServe()
		s := httptest.NewUnstartedServer(http.NotFoundHandler())
		s.Config.BaseContext = func(net.Listener) context.Context { return serveCtx }
		s.Start()
		defer s.Close()

		writebackDone := false
		poolClosed := 0
		bgDone := false

		err := shutdownServerWithWait(ctx, time.Second, s.Config, cancelServe, func(qctx context.Context) error {
			<-qctx.Done()
			// Simulate jobs.Queue.Stop taking CancelGrace to flush cancelled outcomes after ctx.Done().
			time.Sleep(jobs.CancelGrace)
			writebackDone = true
			return nil
		}, nil, func() {
			poolClosed++
		}, func() {
			<-serveCtx.Done()
			bgDone = true
		})
		if err != nil {
			t.Fatalf("shutdown error = %v, want nil after CancelGrace writeback", err)
		}
		if !writebackDone {
			t.Fatal("shutdown returned before queue CancelGrace writeback completed")
		}
		if !bgDone {
			t.Fatal("shutdown returned before background waiter completed")
		}
		if poolClosed != 1 {
			t.Fatalf("poolClosed = %d, want 1", poolClosed)
		}
	})
}

func TestShutdownClosesPoolEvenWhenGraceExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		serveCtx, cancelServe := context.WithCancel(context.Background())
		defer cancelServe()
		s := httptest.NewUnstartedServer(http.NotFoundHandler())
		s.Config.BaseContext = func(net.Listener) context.Context { return serveCtx }
		s.Start()
		defer s.Close()

		release := make(chan struct{})
		defer close(release)
		poolClosed := 0

		err := shutdownServerWithWait(ctx, 500*time.Millisecond, s.Config, cancelServe, func(qctx context.Context) error {
			<-qctx.Done()
			<-release
			return nil
		}, nil, func() {
			poolClosed++
		}, nil)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("shutdown error = %v, want context.DeadlineExceeded", err)
		}
		synctest.Wait()
		if poolClosed != 1 {
			t.Fatalf("poolClosed = %d, want 1 even when grace window expires", poolClosed)
		}
	})
}

func TestShutdownReturnsWhilePoolWaitsForConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		release := make(chan struct{})
		calls := 0
		start := time.Now()
		err := shutdownServer(ctx, time.Second, &http.Server{}, func() {}, func(context.Context) error { return nil }, nil, func() {
			calls++
			<-release
		})
		close(release)
		synctest.Wait()
		if !errors.Is(err, context.DeadlineExceeded) || calls != 1 || time.Since(start) > time.Second+jobs.CancelGrace+2*time.Second {
			t.Fatalf("shutdown: err=%v closes=%d elapsed=%v", err, calls, time.Since(start))
		}
	})
}
