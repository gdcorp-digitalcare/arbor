package arbor

import (
	"context"
	"errors"
	"strconv"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// SessionLogs reads session logs through the node's trace read (this
// node's in-memory window, or the fleet's shared store): the
// domain.LogReader behind usecase.ReadLogs. With no reader (the node keeps
// no telemetry to read) it returns nil, and the use case answers
// unavailable.
func SessionLogs(traces telemetry.TraceReader) domain.LogReader {
	if traces == nil {
		return nil
	}
	return sessionLogs{traces}
}

type sessionLogs struct{ traces telemetry.TraceReader }

// lineFacets are the attributes a LogLine carries as fields of its own.
var lineFacets = map[string]bool{
	string(telemetry.KeySessionID): true, string(telemetry.KeyAgentID): true,
	string(telemetry.KeyTurnEpoch): true, string(telemetry.KeyTurnStep): true, string(telemetry.KeyLogSource): true,
}

// LogSourceNode is the source of a session's line that names none.
const LogSourceNode = "node"

func (l sessionLogs) QueryLogs(ctx context.Context, q domain.LogQuery) ([]domain.LogLine, error) {
	recs, err := l.traces.SessionLogs(ctx, telemetry.SessionLogQuery{SessionID: q.SessionID, AgentID: q.AgentID, MinLevel: q.MinLevel, After: q.After, Limit: q.Limit})
	if errors.Is(err, telemetry.ErrLogCursor) {
		return nil, domain.Invalid("after is not a log cursor", domain.FieldDetail("after", "format", err.Error()))
	}
	if err != nil {
		return nil, err
	}
	out := make([]domain.LogLine, 0, len(recs))
	for _, r := range recs {
		line := domain.LogLine{
			ID: r.ID, At: r.Time, Level: r.Level, Msg: r.Body,
			AgentID: r.Attr(telemetry.KeyAgentID), TraceID: r.TraceID, SpanID: r.SpanID,
			Source: r.Attr(telemetry.KeyLogSource), Attrs: map[string]string{},
		}
		line.Epoch, _ = strconv.ParseInt(r.Attr(telemetry.KeyTurnEpoch), 10, 64)
		line.Step, _ = strconv.ParseInt(r.Attr(telemetry.KeyTurnStep), 10, 64)
		if line.Source == "" {
			line.Source = LogSourceNode
		}
		for k, v := range r.Attributes {
			if !lineFacets[string(k)] {
				line.Attrs[string(k)] = v
			}
		}
		out = append(out, line)
	}
	return out, nil
}
