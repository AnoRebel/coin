// Package telemetry configures the node's OpenTelemetry tracer provider.
//
// A provider always records spans and reads W3C Trace Context, so request
// correlation works with no configuration. Spans leave the process only when
// an OTLP/HTTP endpoint is set.
package telemetry

import (
	"context"
	"fmt"
	"net/url"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	oteltrace "go.opentelemetry.io/otel/trace"
)

// Config describes one tracer provider.
type Config struct {
	ServiceName string
	Version     string
	// Endpoint is an OTLP/HTTP base URL such as http://127.0.0.1:4318.
	// Empty records spans in-process only.
	Endpoint string
}

// Provider is a tracer provider with its W3C propagator.
type Provider struct {
	tp *sdktrace.TracerProvider
}

// Setup builds a provider. Call Shutdown to flush buffered spans.
func Setup(ctx context.Context, cfg Config) (*Provider, error) {
	attrs := []attribute.KeyValue{attribute.String("service.name", cfg.ServiceName)}
	if cfg.Version != "" {
		attrs = append(attrs, attribute.String("service.version", cfg.Version))
	}
	opts := []sdktrace.TracerProviderOption{
		sdktrace.WithResource(resource.NewSchemaless(attrs...)),
		// A parent's sampling decision wins, so an unsampled caller stays
		// unsampled; roots are always sampled until sampling policy lands.
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.AlwaysSample())),
	}
	if cfg.Endpoint != "" {
		u, err := url.Parse(cfg.Endpoint)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return nil, fmt.Errorf("otlp endpoint %q must be an http(s) URL with a host", cfg.Endpoint)
		}
		exporter, err := otlptracehttp.New(ctx, otlptracehttp.WithEndpointURL(cfg.Endpoint))
		if err != nil {
			return nil, fmt.Errorf("otlp exporter: %w", err)
		}
		opts = append(opts, sdktrace.WithBatcher(exporter))
	}
	return &Provider{tp: sdktrace.NewTracerProvider(opts...)}, nil
}

// Tracer returns a named tracer.
func (p *Provider) Tracer(name string) oteltrace.Tracer { return p.tp.Tracer(name) }

// Propagator is the W3C Trace Context propagator. Only traceparent is read and
// returned, so an inbound tracestate is not forwarded.
func (p *Provider) Propagator() propagation.TextMapPropagator {
	return propagation.TraceContext{}
}

// Shutdown flushes buffered spans and stops the exporter.
func (p *Provider) Shutdown(ctx context.Context) error { return p.tp.Shutdown(ctx) }

var (
	defaultOnce     sync.Once
	defaultProvider *Provider
)

// Default is the provider used when a caller configures none. It records spans
// in-process, so IDs and traceparent propagation still work.
func Default() *Provider {
	defaultOnce.Do(func() {
		p, err := Setup(context.Background(), Config{ServiceName: "arne"})
		if err != nil {
			// Setup cannot fail without an endpoint.
			panic(err)
		}
		defaultProvider = p
	})
	return defaultProvider
}
