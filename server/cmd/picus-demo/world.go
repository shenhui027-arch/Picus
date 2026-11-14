package main

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	otlog "go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// inst is one running instance of a service. Each has its own providers so the instance shows up on the Resource.
type inst struct {
	tracer trace.Tracer // nil when the service sends no traces
	logger otlog.Logger
	tp     *sdktrace.TracerProvider
	lp     *sdklog.LoggerProvider
}

type service struct {
	name, namespace string
	insts           []*inst
}

func (s *service) pick() *inst { return s.insts[rand.IntN(len(s.insts))] }

type world struct {
	checkout, order, cart, inventory, payment, report, legacy *service
	all                                                       []*service
	fault                                                     string
}

func newWorld(ctx context.Context, endpoint string) (*world, error) {
	texp, err := otlptracegrpc.New(ctx, otlptracegrpc.WithEndpoint(endpoint), otlptracegrpc.WithInsecure())
	if err != nil {
		return nil, err
	}
	lexp, err := otlploggrpc.New(ctx, otlploggrpc.WithEndpoint(endpoint), otlploggrpc.WithInsecure())
	if err != nil {
		return nil, err
	}
	w := &world{}
	mk := func(name, ns string, n int, traced bool) *service {
		s := &service{name: name, namespace: ns}
		order := len(w.all) // how many services were made before this one
		h := fnv.New32a()
		h.Write([]byte(name))
		suffix := fmt.Sprintf("%04x", h.Sum32()&0xffff)
		for i := 1; i <= n; i++ {
			res := resource.NewWithAttributes("",
				attribute.String("service.name", name),
				attribute.String("service.namespace", ns),
				// Marks everything this generator sends as demo data; Loki promotes deployment.environment to a stream label.
				attribute.String("deployment.environment", "demo"),
				attribute.String("deployment.environment.name", "demo"),
				attribute.String("service.instance.id", fmt.Sprintf("%s-%s-%d", name, suffix, i)),
				// The machine the instance runs on; the topology page draws service -> host from it.
				attribute.String("host.name", demoHost(order, i)),
			)
			in := &inst{}
			in.lp = sdklog.NewLoggerProvider(sdklog.WithResource(res), sdklog.WithProcessor(sdklog.NewBatchProcessor(lexp)))
			in.logger = in.lp.Logger("picus-demo")
			if traced {
				in.tp = sdktrace.NewTracerProvider(sdktrace.WithResource(res), sdktrace.WithBatcher(texp))
				in.tracer = in.tp.Tracer("picus-demo")
			}
			s.insts = append(s.insts, in)
		}
		w.all = append(w.all, s)
		return s
	}
	w.checkout = mk("checkout-web", "电商交易", 3, true)
	w.order = mk("order-api", "电商交易", 3, true)
	w.cart = mk("cart-api", "电商交易", 2, true)
	w.inventory = mk("inventory-api", "电商交易", 2, true)
	w.payment = mk("payment-api", "支付", 2, true)
	w.report = mk("report-job", "数据报表", 1, true)
	w.legacy = mk("legacy-erp-sync", "数据报表", 1, false)
	return w, nil
}

// demoHosts are the machines the simulated instances are spread over. The first is the hostname of the
// demo Edge (see edge-demo in deploy/compose.yaml), so the topology page can join those services to a
// machine that has an Edge installed; the other two are machines without one.
var demoHosts = []string{"edge-demo-01", "demo-node-02", "demo-node-03"}

// demoHost spreads instances over demoHosts in turn, starting one host later for each service so the
// services do not all begin on the same machine.
func demoHost(serviceOrder, instance int) string {
	return demoHosts[(serviceOrder+instance-1)%len(demoHosts)]
}

// shutdown flushes everything first and only then closes the providers, because they share two exporters.
func (w *world) shutdown(ctx context.Context) {
	for _, s := range w.all {
		for _, in := range s.insts {
			if in.tp != nil {
				_ = in.tp.ForceFlush(ctx)
			}
			_ = in.lp.ForceFlush(ctx)
		}
	}
	for _, s := range w.all {
		for _, in := range s.insts {
			if in.tp != nil {
				_ = in.tp.Shutdown(ctx)
			}
			_ = in.lp.Shutdown(ctx)
		}
	}
}

// result is what a simulated call returns: when it finished and how.
type result struct {
	end    time.Time
	status int
	err    string
}

type handler func(ctx context.Context, in *inst, start time.Time) result

// lat draws a log-normal latency around median.
func lat(median time.Duration, sigma float64) time.Duration {
	return time.Duration(float64(median) * math.Exp(sigma*rand.NormFloat64()))
}

func rtt() time.Duration { return time.Duration(1+rand.IntN(3)) * time.Millisecond }

func httpAttrs(method, route, path string) []attribute.KeyValue {
	return []attribute.KeyValue{
		attribute.String("http.request.method", method),
		attribute.String("http.route", route),
		attribute.String("url.path", path),
	}
}

// serve runs h inside a SERVER span of svc and writes the access log.
func (w *world) serve(ctx context.Context, svc *service, method, route, path string, start time.Time, h handler) result {
	in := svc.pick()
	ctx, span := in.tracer.Start(ctx, method+" "+route,
		trace.WithTimestamp(start), trace.WithSpanKind(trace.SpanKindServer), trace.WithAttributes(httpAttrs(method, route, path)...))
	r := h(ctx, in, start)
	dur := r.end.Sub(start)
	span.SetAttributes(attribute.Int("http.response.status_code", r.status))
	sev := otlog.SeverityInfo
	if r.status >= 500 {
		if r.err == "" {
			r.err = fmt.Sprintf("HTTP %d", r.status)
		}
		span.SetStatus(codes.Error, r.err)
		span.RecordError(errors.New(r.err), trace.WithTimestamp(r.end))
		sev = otlog.SeverityError
	} else if dur > time.Second {
		sev = otlog.SeverityWarn
	}
	in.log(ctx, r.end, sev, fmt.Sprintf("%s %s %d %dms", method, path, r.status, dur.Milliseconds()),
		otlog.String("http.request.method", method), otlog.String("http.route", route),
		otlog.Int("http.response.status_code", r.status), otlog.Int64("duration_ms", dur.Milliseconds()))
	span.End(trace.WithTimestamp(r.end))
	return r
}

// call makes a CLIENT span on from and runs the callee's SERVER span as its child.
func (w *world) call(ctx context.Context, from *inst, to *service, method, route, path string, start time.Time, h handler) result {
	ctx, span := from.tracer.Start(ctx, method+" "+route,
		trace.WithTimestamp(start), trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(append(httpAttrs(method, route, path),
			attribute.String("peer.service", to.name), attribute.String("server.address", to.name))...))
	r := w.serve(ctx, to, method, route, path, start.Add(rtt()), h)
	r.end = r.end.Add(rtt())
	span.SetAttributes(attribute.Int("http.response.status_code", r.status))
	if r.status >= 500 {
		span.SetStatus(codes.Error, r.err)
		span.RecordError(errors.New(r.err), trace.WithTimestamp(r.end))
	}
	span.End(trace.WithTimestamp(r.end))
	return r
}

// query makes a database CLIENT span and returns its end time. A non-empty fail marks it as failed.
func (w *world) query(ctx context.Context, from *inst, system, peer, dbName, name, stmt string, start time.Time, dur time.Duration, fail string) time.Time {
	op, _, _ := strings.Cut(name, " ")
	attrs := []attribute.KeyValue{
		attribute.String("db.system", system), attribute.String("peer.service", peer),
		attribute.String("db.statement", stmt), attribute.String("db.operation", op),
	}
	if dbName != "" {
		attrs = append(attrs, attribute.String("db.name", dbName))
	}
	_, span := from.tracer.Start(ctx, name, trace.WithTimestamp(start), trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attrs...))
	end := start.Add(dur)
	if fail != "" {
		span.SetStatus(codes.Error, fail)
		span.RecordError(errors.New(fail), trace.WithTimestamp(end))
	}
	span.End(trace.WithTimestamp(end))
	return end
}

// inner makes an INTERNAL span; fn returns when the step ended and, if it failed, why.
func (w *world) inner(ctx context.Context, in *inst, name string, start time.Time, fn func(ctx context.Context) (time.Time, string)) time.Time {
	ctx, span := in.tracer.Start(ctx, name, trace.WithTimestamp(start), trace.WithSpanKind(trace.SpanKindInternal))
	end, fail := fn(ctx)
	if fail != "" {
		span.SetStatus(codes.Error, fail)
		span.RecordError(errors.New(fail), trace.WithTimestamp(end))
	}
	span.End(trace.WithTimestamp(end))
	return end
}

// log emits one log record at the simulated time t, tied to the span carried by ctx (if any).
func (in *inst) log(ctx context.Context, t time.Time, sev otlog.Severity, body string, attrs ...otlog.KeyValue) {
	var r otlog.Record
	r.SetTimestamp(t)
	r.SetObservedTimestamp(time.Now())
	r.SetSeverity(sev)
	switch {
	case sev >= otlog.SeverityError:
		r.SetSeverityText("error")
	case sev >= otlog.SeverityWarn:
		r.SetSeverityText("warn")
	default:
		r.SetSeverityText("info")
	}
	r.SetBody(otlog.StringValue(body))
	r.AddAttributes(attrs...)
	in.logger.Emit(ctx, r)
}
