// A session's diagnostics view (view/diagnostics) and a turn's spans, both
// sources side by side, for useView. The API source reads the node's
// view/diagnostics and, when a turn is opened, its spans
// (view/diagnostics/turns/{trace_id}; api/diagnostics.ts); the mock's turns
// carry their spans, so its spans read is the view's own.
import { sessionDiagnostics as apiDiagnostics, turnSpans as apiTurnSpans } from './api/diagnostics';
import { ViewError } from './errors';
import { sessionDiagnostics } from './mock/diagnostics';
import type { Loaders } from './useView';
import type { SessionDiagnosticsRead, TurnSpansView } from './diagnosticsViews';

export const diagnosticsLoaders = (app: string, id: string): Loaders<SessionDiagnosticsRead> => ({
  mock: () => sessionDiagnostics(id),
  api: () => apiDiagnostics(app, id),
});

export const turnSpansLoaders = (app: string, id: string, traceId: string): Loaders<TurnSpansView> => ({
  mock: async () => {
    const turn = (await sessionDiagnostics(id)).traces.find((t) => t.traceId === traceId);
    if (!turn) throw new ViewError({ code: 'not_found.trace', reason: `the session has no turn ${traceId}` });
    return { traceId, spans: turn.spans };
  },
  api: () => apiTurnSpans(app, id, traceId),
});
