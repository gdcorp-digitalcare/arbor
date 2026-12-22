package connections

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// Credentials is the module as the credential seam (domain.Credentials,
// docs/2026-11-10-design-connections.md §5-§7): what an egress point asks for a
// connection's token on behalf of the actor making the call. The root hands
// it to arbor:http and the MCP tool source.
func (m *Module) Credentials() domain.Credentials { return credentials{m} }

type credentials struct{ m *Module }

// holderFor is who's holder of kind serves.
func holderFor(who domain.CallerOfRecord, kind domain.ConnectionHolder) Holder {
	switch kind {
	case domain.HolderParticipant:
		return ParticipantHolder(who.App, who.Subject)
	case domain.HolderPartition:
		return PartitionHolder(who.App, who.Partition)
	}
	return AppHolder(who.App)
}

// addressee is whom a hold for kind waits on: the participant the actor
// acts for, the partition's role, or the operators for the app's.
func addressee(who domain.CallerOfRecord, decl domain.ConnectionDecl, kind domain.ConnectionHolder) domain.CallAddressee {
	switch kind {
	case domain.HolderParticipant:
		return domain.CallAddressee{Participant: who.Principal.Participant}
	case domain.HolderPartition:
		return domain.CallAddressee{Role: decl.Role}
	}
	return domain.CallAddressee{Operators: true}
}

// For implements domain.Credentials: the first holder of the order with a
// live token (Refresh), else a hold for the first, its authorize URL
// minted (Authorize, the session the call came from on its state).
func (c credentials) For(ctx context.Context, who domain.CallerOfRecord, name string, decl domain.ConnectionDecl) (domain.ConnectionCredential, *domain.ConnectionHold, error) {
	cred, ok, err := c.Live(ctx, who, name, decl)
	if err != nil || ok {
		return cred, nil, err
	}
	order := who.Holders(decl)
	first := order[0]
	h := holderFor(who, first)
	a, err := c.m.Authorize(ctx, AuthorizeCmd{Holder: h, Name: name, Decl: decl, Session: who.Session})
	if err != nil {
		return domain.ConnectionCredential{}, nil, err
	}
	if who.CallID != "" {
		// the tool call holds: the callback that connects the holder
		// answers it (answerWaits), until the hold's own timeout
		now := c.m.d.Clock.Now().UTC()
		w := Wait{Holder: h, Name: name, Session: who.Session, Agent: who.Agent, CallID: who.CallID, CreatedAt: now, ExpiresAt: now.Add(c.m.d.HoldTimeout)}
		if err := c.m.d.Store.PutWait(ctx, w); err != nil {
			return domain.ConnectionCredential{}, nil, err
		}
	}
	return domain.ConnectionCredential{}, &domain.ConnectionHold{Connection: name, URL: a.URL, Holder: first, To: addressee(who, decl, first)}, nil
}

// Live implements domain.Credentials: For's walk, with no hold minted.
func (c credentials) Live(ctx context.Context, who domain.CallerOfRecord, name string, decl domain.ConnectionDecl) (domain.ConnectionCredential, bool, error) {
	order := who.Holders(decl)
	if len(order) == 0 {
		return domain.ConnectionCredential{}, false, domain.ConnectionPrincipalRefusal(name, who, decl)
	}
	for _, kind := range order {
		h := holderFor(who, kind)
		tok, err := c.m.Refresh(ctx, h, name)
		if domain.HasCode(err, CodeNotConnected) {
			continue
		}
		if err != nil {
			return domain.ConnectionCredential{}, false, err
		}
		cred := domain.ConnectionCredential{Connection: name, Holder: kind, Key: h.Key, Access: tok.Access}
		if kind == domain.HolderParticipant {
			cred.ActedFor = who.Subject
		}
		return cred, true, nil
	}
	return domain.ConnectionCredential{}, false, nil
}

// Expire implements domain.Credentials.
func (c credentials) Expire(ctx context.Context, who domain.CallerOfRecord, cred domain.ConnectionCredential) error {
	err := c.m.Expire(ctx, Holder{App: who.App, Kind: cred.Holder, Key: cred.Key}, cred.Connection)
	if domain.HasCode(err, CodeNotConnected) {
		return nil // revoked meanwhile: nothing to expire
	}
	return err
}

// Status implements domain.Credentials: the first holder of the order with
// a connection that is not expired, else the first holder as it stands.
func (c credentials) Status(ctx context.Context, who domain.CallerOfRecord, name string, decl domain.ConnectionDecl) (domain.ConnectionStatus, error) {
	order := who.Holders(decl)
	if len(order) == 0 {
		return domain.ConnectionStatus{}, domain.ConnectionPrincipalRefusal(name, who, decl)
	}
	var first *domain.ConnectionStatus
	for _, kind := range order {
		st, err := c.m.d.Store.GetStatus(ctx, holderFor(who, kind), name)
		out := domain.ConnectionStatus{Name: name, Holder: kind}
		switch {
		case domain.HasCode(err, CodeStatusNotFound):
		case err != nil:
			return domain.ConnectionStatus{}, err
		default:
			out.Expired, out.Scopes = st.Expired, st.Scopes
			if !st.ExpiresAt.IsZero() {
				at := st.ExpiresAt
				out.ExpiresAt = &at
			}
			out.Connected = !st.Expired
		}
		if out.Connected {
			return out, nil
		}
		if first == nil {
			first = &out
		}
	}
	return *first, nil
}
