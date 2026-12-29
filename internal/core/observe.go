package core

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdk "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int)        { w.status = code; w.ResponseWriter.WriteHeader(code) }
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

var bounds = []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30, 60, 120}

type histogram struct {
	count, failed uint64
	seconds       float64
	buckets       []uint64
}
type observations struct {
	mu     sync.Mutex
	byOp   map[string]*histogram
	tracer trace.Tracer
}

func (o *observations) init() (func(), error) {
	endpoint := os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT")
	if endpoint == "" {
		return func() {}, nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
		return nil, fmt.Errorf("invalid trace endpoint")
	}
	exporter, err := otlptracehttp.New(context.Background(), otlptracehttp.WithEndpointURL(endpoint), otlptracehttp.WithTimeout(3*time.Second))
	if err != nil {
		return nil, err
	}
	provider := sdk.NewTracerProvider(sdk.WithBatcher(exporter, sdk.WithMaxQueueSize(2048)), sdk.WithResource(resource.NewSchemaless(attribute.String("service.name", "gitserver"))))
	o.tracer = provider.Tracer("gitserver/host")
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := provider.Shutdown(ctx); err != nil {
			log.Printf("trace shutdown: %v", err)
		}
	}, nil
}

// Labels are bounded by the protocol and the operation, never by user input.
func (o *observations) start(ctx context.Context, transport, op, repo string, header http.Header) (context.Context, func(int)) {
	start := time.Now()
	var span trace.Span
	if o.tracer != nil {
		if header != nil {
			ctx = propagation.TraceContext{}.Extract(ctx, propagation.HeaderCarrier(header))
		}
		ctx, span = o.tracer.Start(ctx, "git."+op, trace.WithSpanKind(trace.SpanKindServer), trace.WithAttributes(attribute.String("git.transport", transport), attribute.String("git.repository", repo)))
	}
	return ctx, func(status int) {
		elapsed := time.Since(start).Seconds()
		if span != nil {
			span.SetAttributes(attribute.Int("gitserver.status", status))
			if status >= 400 {
				span.SetStatus(codes.Error, "request failed")
			}
			span.End()
		}
		label := fmt.Sprintf("transport=%q,operation=%q", transport, op)
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.byOp == nil {
			o.byOp = map[string]*histogram{}
		}
		v := o.byOp[label]
		if v == nil {
			v = &histogram{buckets: make([]uint64, len(bounds))}
			o.byOp[label] = v
		}
		v.count++
		v.seconds += elapsed
		if status >= 400 {
			v.failed++
		}
		for i, b := range bounds {
			if elapsed <= b {
				v.buckets[i]++
			}
		}
	}
}

func (o *observations) metrics(w http.ResponseWriter, active, capacity int) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	o.mu.Lock()
	snapshot := make(map[string]histogram, len(o.byOp))
	for key, v := range o.byOp {
		copy := *v
		copy.buckets = append([]uint64(nil), v.buckets...)
		snapshot[key] = copy
	}
	o.mu.Unlock()
	fmt.Fprintf(w, "# TYPE gitserver_active_requests gauge\ngitserver_active_requests %d\n# TYPE gitserver_workers gauge\ngitserver_workers %d\n", active, capacity)
	fmt.Fprintln(w, "# TYPE gitserver_errors_total counter")
	for labels, v := range snapshot {
		fmt.Fprintf(w, "gitserver_errors_total{%s} %d\n", labels, v.failed)
	}
	const name = "gitserver_request_duration_seconds"
	fmt.Fprintln(w, "# TYPE "+name+" histogram")
	for labels, v := range snapshot {
		for i, b := range bounds {
			fmt.Fprintf(w, "%s_bucket{%s,le=\"%g\"} %d\n", name, labels, b, v.buckets[i])
		}
		fmt.Fprintf(w, "%s_bucket{%s,le=\"+Inf\"} %d\n%s_sum{%s} %g\n%s_count{%s} %d\n", name, labels, v.count, name, labels, v.seconds, name, labels, v.count)
	}
}
