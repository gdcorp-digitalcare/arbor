package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

type sheetFn func(context.Context, usecase.SheetQuery) (usecase.Sheet, error)

func (f sheetFn) Do(ctx context.Context, q usecase.SheetQuery) (usecase.Sheet, error) {
	return f(ctx, q)
}

// The sheet routes pass the release and the draft flag through, render the
// sheet in the agreed wire shape (docs/2026-10-07-design-drafter.md §2), serve its
// Markdown as text/markdown, and are an operator's.
func TestSheetWireShape(t *testing.T) {
	e := newEnv(t)
	var got usecase.SheetQuery
	yes := true
	e.deps.CapabilitySheet = sheetFn(func(_ context.Context, q usecase.SheetQuery) (usecase.Sheet, error) {
		got = q
		if q.App == "nope" {
			return usecase.Sheet{}, domain.NotFound("release", "nope")
		}
		s := usecase.Sheet{App: q.App, Release: "3.0.0", Revision: 12, Markdown: "# Capability sheet: shop\n", Sections: []usecase.SheetSection{
			{Key: "about", Title: "About", Text: "A shop.", Rows: []usecase.SheetRow{{Label: "release", Text: "v3"}}},
			{Key: "needs", Title: "Needs", Rows: []usecase.SheetRow{{Label: "var KEY", Text: "set", OK: &yes, Cells: map[string]string{"k": "v"}}}},
			{Key: "session", Title: "A session", Rows: []usecase.SheetRow{}},
		}}
		if q.Draft {
			s.Revision = 0
		}
		return s, nil
	})
	tok := bearer(e.token(t, "emp", domain.AudienceEmployee, domain.ScopeAdminRead))

	rec := do(t, e.handler(), http.MethodGet, "/v1/admin/apps/shop/sheet", nil, tok)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, usecase.SheetQuery{App: "shop"}, got)
	assert.JSONEq(t, `{"app": "shop", "release": "3.0.0", "revision": 12, "markdown": "# Capability sheet: shop\n", "sections": [
		{"key": "about", "title": "About", "text": "A shop.", "rows": [{"label": "release", "text": "v3", "ok": null, "cells": null}]},
		{"key": "needs", "title": "Needs", "text": "", "rows": [{"label": "var KEY", "text": "set", "ok": true, "cells": {"k": "v"}}]},
		{"key": "session", "title": "A session", "text": "", "rows": []}]}`, rec.Body.String())

	for q, want := range map[string]usecase.SheetQuery{
		"?release=2.0.0":       {App: "shop", Release: "2.0.0"},
		"?release=0.1.0-dev.3": {App: "shop", Release: "0.1.0-dev.3"},
		"?draft=1":             {App: "shop", Draft: true},
		"?draft=true&release":  {App: "shop", Draft: true},
	} {
		rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/shop/sheet"+q, nil, tok)
		require.Equal(t, http.StatusOK, rec.Code, "%s: %s", q, rec.Body.String())
		assert.Equal(t, want, got, q)
	}
	body := decode(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/shop/sheet?draft=1", nil, tok))
	assert.Nil(t, body["revision"], "no revision: null")

	for _, bad := range []string{"x2", "v2", "2"} {
		decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/shop/sheet?release="+bad, nil, tok), http.StatusBadRequest)
	}
	env := decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/shop/sheet?release=x2", nil, tok), http.StatusBadRequest)
	assert.Equal(t, "release", env.Details[0].Field)
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/shop/sheet?draft=maybe", nil, tok), http.StatusBadRequest)
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/nope/sheet", nil, tok), http.StatusNotFound)

	rec = do(t, e.handler(), http.MethodGet, "/v1/admin/apps/shop/sheet.md?release=3.0.0", nil, tok)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "text/markdown; charset=utf-8", rec.Header().Get("Content-Type"))
	assert.Equal(t, "# Capability sheet: shop\n", rec.Body.String())
	assert.Equal(t, usecase.SheetQuery{App: "shop", Release: "3.0.0"}, got)

	cust := bearer(e.token(t, "cust", domain.AudienceCustomer, domain.ScopeSessionsRead))
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/shop/sheet", nil, cust), http.StatusForbidden)
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/shop/sheet.md", nil, cust), http.StatusForbidden)
	e.deps.CapabilitySheet = nil
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/shop/sheet", nil, tok), http.StatusServiceUnavailable)
	decodeErr(t, do(t, e.handler(), http.MethodGet, "/v1/admin/apps/shop/sheet.md", nil, tok), http.StatusServiceUnavailable)
}
