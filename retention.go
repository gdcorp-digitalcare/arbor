package arbor

import (
	"context"
	"log/slog"

	"github.com/loaapp/arbor/runtime"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// retentionSweep is the node's sweep of the apps' retention
// (runtime.Retention): usecase.ApplyRetention on every sweep, what it
// archived and purged logged, a failure logged and left to the next sweep.
type retentionSweep struct {
	u   usecase.ApplyRetention
	log *slog.Logger
}

var _ runtime.Retention = retentionSweep{}

func (r retentionSweep) Apply(ctx context.Context) {
	res, err := r.u.Do(ctx)
	for app, n := range res.Archived {
		r.log.InfoContext(ctx, "retention archived closed sessions", slog.String(string(telemetry.KeyBundleApp), app), slog.Int("sessions", n))
	}
	for app, n := range res.Purged {
		r.log.InfoContext(ctx, "retention purged archived sessions", slog.String(string(telemetry.KeyBundleApp), app), slog.Int("sessions", n))
	}
	for app, ids := range res.KeysKept {
		r.log.WarnContext(ctx, "retention purged sessions whose per-actor keys stay; nothing a second purge does removes them", slog.String(string(telemetry.KeyBundleApp), app), slog.Any("sessions", ids))
	}
	for app, ids := range res.TracesKept {
		r.log.WarnContext(ctx, "retention purged sessions whose spans and records the trace store did not erase; purge each again to erase them", slog.String(string(telemetry.KeyBundleApp), app), slog.Any("sessions", ids))
	}
	if err != nil {
		r.log.WarnContext(ctx, "retention: some sessions were not archived or purged; the next sweep tries again", slog.Any("error", err))
	}
}
