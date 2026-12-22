package catalog

import (
	"time"

	"github.com/loaapp/arbor/domain"
)

// The catalog's stores keep a time to the microsecond, the finest time
// Postgres keeps, as the kernel's do (docs/2026-11-20-plan-store-branch.md): a
// time written with nanoseconds is read back cut at the microsecond by
// every store. Each store cuts its input at the top of a write with these,
// so what a write returns, what it derives (a log row, a label) and what a
// read gives are the same time. They copy what they change.

// Micro is t at the microsecond: cut, as Postgres cuts a bound time.
func Micro(t time.Time) time.Time { return t.Truncate(time.Microsecond) }

// MicroSettings is s with its UpdatedAt at the microsecond.
func MicroSettings(s domain.AppSettings) domain.AppSettings {
	s.UpdatedAt = Micro(s.UpdatedAt)
	return s
}

// MicroBuild is b with its time at the microsecond.
func MicroBuild(b Build) Build { b.CreatedAt = Micro(b.CreatedAt); return b }

// MicroRelease is r with its time at the microsecond.
func MicroRelease(r Release) Release { r.CreatedAt = Micro(r.CreatedAt); return r }

// MicroRevision is r with its times (and its settings') at the microsecond.
func MicroRevision(r Revision) Revision {
	r.CreatedAt = Micro(r.CreatedAt)
	r.Settings = MicroSettings(r.Settings)
	return r
}

// MicroLabel is l with its time at the microsecond.
func MicroLabel(l Label) Label { l.UpdatedAt = Micro(l.UpdatedAt); return l }

// MicroIngress is in with its time at the microsecond.
func MicroIngress(in Ingress) Ingress { in.UpdatedAt = Micro(in.UpdatedAt); return in }

// MicroDraft is d with every time it holds at the microsecond: its own, its
// settings', its ingresses' and each key's staging.
func MicroDraft(d Draft) Draft {
	d.UpdatedAt = Micro(d.UpdatedAt)
	d.Settings = MicroSettings(d.Settings)
	if d.Ingresses != nil {
		in := make(map[string]*Ingress, len(d.Ingresses))
		for k, v := range d.Ingresses {
			if v != nil {
				c := MicroIngress(*v)
				v = &c
			}
			in[k] = v
		}
		d.Ingresses = in
	}
	if d.Staged != nil {
		st := make(map[string]Staged, len(d.Staged))
		for k, v := range d.Staged {
			v.At = Micro(v.At)
			st[k] = v
		}
		d.Staged = st
	}
	return d
}

// MicroDoc is d with its time at the microsecond.
func MicroDoc(d SettingsDoc) SettingsDoc { d.UpdatedAt = Micro(d.UpdatedAt); return d }

// MicroPrompt is p with its time at the microsecond.
func MicroPrompt(p Prompt) Prompt { p.CreatedAt = Micro(p.CreatedAt); return p }

// MicroPriceSheet is p with its time at the microsecond.
func MicroPriceSheet(p PriceSheet) PriceSheet { p.UpdatedAt = Micro(p.UpdatedAt); return p }

// MicroProvider is p with its times at the microsecond.
func MicroProvider(p Provider) Provider {
	p.ListedAt, p.UpdatedAt = Micro(p.ListedAt), Micro(p.UpdatedAt)
	return p
}

// MicroRecipe is r with its times at the microsecond.
func MicroRecipe(r ConnectionRecipe) ConnectionRecipe {
	r.UpdatedAt = Micro(r.UpdatedAt)
	if r.Client != nil {
		c := *r.Client
		c.RegisteredAt = Micro(c.RegisteredAt)
		r.Client = &c
	}
	return r
}

// MicroTunable is v with its time at the microsecond.
func MicroTunable(v domain.TunableValue) domain.TunableValue {
	v.UpdatedAt = Micro(v.UpdatedAt)
	return v
}

// MicroSpend is r with its times at the microsecond (a copy of its hours).
func MicroSpend(r SpendRecord) SpendRecord {
	r.Opened = Micro(r.Opened)
	if r.Spent != nil {
		hs := make([]SpendHour, len(r.Spent))
		for i, h := range r.Spent {
			h.Hour, h.At = Micro(h.Hour), Micro(h.At)
			hs[i] = h
		}
		r.Spent = hs
	}
	return r
}
