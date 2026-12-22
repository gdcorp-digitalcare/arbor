package usecase_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

type outboundOf map[string][]usecase.OutboundIngress

func (o outboundOf) Outbound(_ context.Context, session string) ([]usecase.OutboundIngress, error) {
	return o[session], nil
}

// at is a caller resolved against session id.
func at(id string) domain.Caller {
	return domain.SessionCaller(employee, domain.Session{ID: id})
}

// The read is the module's state of the session the caller was resolved
// against; a node without the module, or a session with no target, reads
// as none; a caller resolved against no session is refused.
func TestReadOutbound(t *testing.T) {
	ctx := context.Background()
	sms := usecase.OutboundIngress{Ingress: "sms", Kind: domain.OutboundWebhook, Position: 7, Delivered: 2, Failures: []usecase.OutboundFailure{}}
	u := usecase.ReadOutbound{Outbound: outboundOf{"s1": {sms}}}
	res, err := u.Do(ctx, at("s1"))
	require.NoError(t, err)
	assert.Equal(t, usecase.ReadOutboundResult{Session: "s1", Ingresses: []usecase.OutboundIngress{sms}}, res)

	res, err = u.Do(ctx, at("s2"))
	require.NoError(t, err)
	assert.Equal(t, []usecase.OutboundIngress{}, res.Ingresses)

	_, err = u.Do(ctx, domain.AppCaller(employee, "care"))
	assert.True(t, domain.HasCode(err, domain.CodeInternal), "%v", err)

	res, err = usecase.ReadOutbound{}.Do(ctx, at("s1"))
	require.NoError(t, err)
	assert.Empty(t, res.Ingresses)
}
