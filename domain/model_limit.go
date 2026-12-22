package domain

import (
	"errors"
	"strings"
	"time"
)

// ModelLimit is a model endpoint's refusal for a limit at the edge, as the
// runtime and a bundle's onModelFailure hook read it (docs/model.md §3.2
// "Fallback", §2.9): a budget spent (Code CodeLimitBudget: nothing is
// retried until something changes) or a request ceiling that named its wait
// (CodeLimitRate: tried again after exactly that wait). The model package's
// errors and the model gateway's exhaustion carry one (ModelLimiter); the
// runtime never imports them.
type ModelLimit struct {
	Code         string        // CodeLimitBudget | CodeLimitRate
	ProviderCode string        // the endpoint's own code (limit.budget, insufficient_quota, rate_limit_exceeded, ...)
	Message      string        // the endpoint's own message, in its words
	Details      []Detail      // the endpoint's details ({field: limit, value: app_budget}, {field: resets_at, ...})
	ResetsAt     time.Time     // when a spent budget renews, when the endpoint said (for the person: nothing waits on it)
	RetryAfter   time.Duration // a rate limit's wait, from Retry-After in seconds
	RetryAt      time.Time     // a rate limit's wait, from Retry-After as a date
}

// Budget says the limit is a spent budget.
func (l ModelLimit) Budget() bool { return l.Code == CodeLimitBudget }

// Wait is a rate limit's wait from now: RetryAfter, or the time until
// RetryAt; zero when it named none.
func (l ModelLimit) Wait(now time.Time) time.Duration {
	if l.RetryAfter > 0 {
		return l.RetryAfter
	}
	if !l.RetryAt.IsZero() && l.RetryAt.After(now) {
		return l.RetryAt.Sub(now)
	}
	return 0
}

// ModelLimiter is a failure that is a limit at the edge, or is not (ok
// false: a mix of a spent budget and an outage is not).
type ModelLimiter interface {
	ModelLimit() (ModelLimit, bool)
}

// ModelLimitOf is the limit err is, read from the first ModelLimiter in
// its chain; ok is false when there is none or it is not a limit.
func ModelLimitOf(err error) (ModelLimit, bool) {
	var l ModelLimiter
	if !errors.As(err, &l) {
		return ModelLimit{}, false
	}
	return l.ModelLimit()
}

// ModelFailureKind is a model failure that names its class (the model
// package's: transient, rate_limited, budget, auth, ...) and the provider's
// own error code.
type ModelFailureKind interface {
	ModelFailure() (class, providerCode string)
}

// ModelFailureOf is the class and the provider's code of the first
// ModelFailureKind in err's chain; both empty when there is none.
func ModelFailureOf(err error) (class, providerCode string) {
	var k ModelFailureKind
	if !errors.As(err, &k) {
		return "", ""
	}
	return k.ModelFailure()
}

// BudgetSpentMessage is what a park for a spent budget tells the person
// (the "message" of its park and "error" events, docs/model.md §2.9): that
// the app's model budget is spent, in the provider's own words after it,
// and what lifts it: an operator raising it, or the time it resets when the
// provider named one (a prepaid balance does not reset). No header or
// credential is ever part of it: the provider's message is its error
// object's, never the request.
func BudgetSpentMessage(provider string, resetsAt time.Time) string {
	var b strings.Builder
	b.WriteString("This app's model budget is spent")
	if said := strings.TrimRight(strings.TrimSpace(provider), ". "); said != "" {
		b.WriteString(": ")
		b.WriteString(said)
	}
	b.WriteString(". An operator can raise it")
	if !resetsAt.IsZero() {
		b.WriteString(", or it resets at ")
		b.WriteString(resetsAt.UTC().Format(time.RFC3339))
	}
	b.WriteString(".")
	return b.String()
}
