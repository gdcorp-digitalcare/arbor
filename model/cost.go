package model

import (
	"math"
	"net/http"
	"strconv"
	"strings"
)

// costHeaders are response headers in which a gateway reports what a call
// cost, in US dollars. LiteLLM (and gateways built on it) sends the first.
var costHeaders = []string{"x-litellm-response-cost"}

// CostFromHeaders returns the cost a provider or a gateway in front of it
// reported for the call, in micro-dollars, or nil when it reported none.
// A reported cost wins over any price sheet (model.md §17.2).
func CostFromHeaders(h http.Header) *int64 {
	for _, name := range costHeaders {
		v := strings.TrimSpace(h.Get(name))
		if v == "" {
			continue
		}
		usd, err := strconv.ParseFloat(v, 64)
		if err != nil || usd < 0 || math.IsNaN(usd) || math.IsInf(usd, 0) {
			continue
		}
		micros := int64(math.Round(usd * 1e6))
		return &micros
	}
	return nil
}
