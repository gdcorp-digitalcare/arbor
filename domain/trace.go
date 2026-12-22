package domain

import "context"

type traceKey struct{}

// WithTraceContext attaches the caller's W3C traceparent to the context so
// use cases can stamp it on the messages they produce. The edge sets it from
// the inbound request; domain code only reads it.
func WithTraceContext(ctx context.Context, traceparent string) context.Context {
	return context.WithValue(ctx, traceKey{}, traceparent)
}

// TraceContextFrom returns the traceparent carried by ctx, or "" when the
// caller was not traced.
func TraceContextFrom(ctx context.Context) string {
	tc, _ := ctx.Value(traceKey{}).(string)
	return tc
}
