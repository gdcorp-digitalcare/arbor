package arbor

import (
	"context"
	"errors"
	"io/fs"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/telemetry"
)

// StoreTracer is the node's tracer of a Postgres pool's statements
// (pgx.QueryTracer, set on the pool's ConnConfig.Tracer when the root opens
// it): each statement a span, telemetry.SpanStoreQuery, a child of its
// caller's, with the caller's facets (telemetry.WithFacets: the session,
// the actor, the turn), named by the store's procedure it calls (store.statement, a
// closed list: the procedures of the store's SQL, begin, commit, rollback,
// else "statement"), its failure its status with the SQLSTATE's class. A span
// is made only under a span that records, so the node's idle loops (the
// poll, the pump, the sweeper) make none; it carries no argument, and nothing
// is sent to the server: a statement's text keys its plan (K-23), which a
// trace comment in it would make every call's own. Exported for the
// measurements beside it (tests/load); nil tr makes no spans.
func StoreTracer(tr trace.Tracer) pgx.QueryTracer {
	if tr == nil {
		return nil
	}
	return &pgTracer{tr: tr, procs: storeProcedures()}
}

type pgTracer struct {
	tr    trace.Tracer
	procs map[string]bool
}

// pgSpanKey marks a context whose statement this tracer opened a span for,
// so TraceQueryEnd ends that span and never its caller's.
type pgSpanKey struct{}

func (p *pgTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if !trace.SpanFromContext(ctx).IsRecording() {
		return ctx
	}
	ctx, span := p.tr.Start(ctx, telemetry.SpanStoreQuery, trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(append(telemetry.FacetsFrom(ctx).Attributes(),
		telemetry.KeyDBSystem.String(telemetry.DBSystemPostgres),
		telemetry.KeyStoreStatement.String(p.statement(d.SQL)),
	)...))
	return context.WithValue(ctx, pgSpanKey{}, span)
}

func (p *pgTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryEndData) {
	span, ok := ctx.Value(pgSpanKey{}).(trace.Span)
	if !ok {
		return
	}
	if d.Err != nil {
		var pgErr *pgconn.PgError
		if errors.As(d.Err, &pgErr) && len(pgErr.Code) >= 2 {
			span.SetAttributes(telemetry.KeyErrorType.String(pgErr.Code[:2]))
		}
		span.SetStatus(codes.Error, "the statement failed")
	}
	span.End()
}

// sqlCall finds the identifiers a statement calls, `name(`.
var sqlCall = regexp.MustCompile(`\b([a-z_][a-z0-9_]*)\s*\(`)

// statement is sql's name on its span: the first of the store's procedures
// it calls, a transaction's begin, commit or rollback, else "statement".
func (p *pgTracer) statement(sql string) string {
	for _, m := range sqlCall.FindAllStringSubmatch(sql, -1) {
		if p.procs[m[1]] {
			return m[1]
		}
	}
	switch w := strings.ToLower(strings.TrimSpace(strings.TrimRight(strings.TrimSpace(sql), ";"))); {
	case w == "begin" || strings.HasPrefix(w, "begin "):
		return "begin"
	case w == "commit":
		return "commit"
	case w == "rollback":
		return "rollback"
	}
	return telemetry.StoreStatementOther
}

var sqlFunction = regexp.MustCompile(`(?i)CREATE\s+OR\s+REPLACE\s+FUNCTION\s+([a-z_][a-z0-9_]*)\s*\(`)

// storeProcedures is the set of the kernel store's procedures, read from its
// embedded SQL (postgres.SQL): the closed list store.statement names.
func storeProcedures() map[string]bool {
	out := map[string]bool{}
	_ = fs.WalkDir(postgres.SQL(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".sql") {
			return nil
		}
		b, err := fs.ReadFile(postgres.SQL(), path)
		if err != nil {
			return nil
		}
		for _, m := range sqlFunction.FindAllStringSubmatch(string(b), -1) {
			out[strings.ToLower(m[1])] = true
		}
		return nil
	})
	return out
}
