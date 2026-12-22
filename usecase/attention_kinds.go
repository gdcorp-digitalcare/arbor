package usecase

import (
	"context"
	"sort"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// views/attention's tunable_drift and unpriced items (console asks E2 and
// E1).

// driftItems is one tunable_drift item per registered key the fleet has
// drifted on (configKey's Drift over the nodes views/attention read):
// Nodes the fresh nodes whose value differs (from the fleet's value when
// one is set, else every node reporting the key, since they disagree),
// Values every fresh node's; since the put when the key is set, else
// since the newest of the reporting nodes started.
func driftItems(values map[string]domain.TunableValue, nodes []NodeStatus) []AttentionItem {
	var out []AttentionItem
	started := map[string]time.Time{}
	for _, n := range nodes {
		started[n.ID] = n.StartedAt
	}
	for _, t := range domain.TunableKeys().All() {
		k := configKey(t, values, nodes)
		if !k.Drift {
			continue
		}
		it := AttentionItem{Kind: "tunable_drift", Key: k.Key, Values: k.Nodes, Nodes: []string{}}
		if k.Set {
			it.Value, it.Set, it.By, it.Since = k.Value, true, k.By, k.UpdatedAt
		}
		for id, v := range k.Nodes {
			if !k.Set || v != canonical(t, k.Value) {
				it.Nodes = append(it.Nodes, id)
			}
			if !k.Set && started[id].After(it.Since) {
				it.Since = started[id]
			}
		}
		sort.Strings(it.Nodes)
		out = append(out, it)
	}
	return out
}

// UnpricedWindow is how far back views/attention counts the unpriced
// calls: the fleet's metrics keep six hours (telemetry/fleet
// SeriesRetention), a node's own a day.
const UnpricedWindow = 6 * time.Hour

// unpricedStep is the step the window is read in; the steps' increases
// summed are the window's.
const unpricedStep = 5 * time.Minute

// unpriced is the unpriced item: the calls the metric arbor.llm.unpriced
// counted over UnpricedWindow, by provider record and model, App when one
// app alone made them, LastAt the end of the last step that counted one.
// None counted, the metric unknown, or the metrics component absent or
// failing: no item (never one counting zero), and the view is still
// served.
func (u EnvViews) unpriced(ctx context.Context, now time.Time) (AttentionItem, bool) {
	if u.Series == nil {
		return AttentionItem{}, false
	}
	res, err := u.Series.MetricSeries(ctx, telemetry.SeriesQuery{Name: telemetry.MetricLLMUnpriced, Window: UnpricedWindow, Step: unpricedStep, Until: now, Agg: telemetry.AggSum})
	if err != nil {
		return AttentionItem{}, false // unknown, unavailable or failing: no item
	}
	it := AttentionItem{Kind: "unpriced", Since: now.Add(-UnpricedWindow)}
	idx := map[[2]string]int{}
	apps := map[string]bool{}
	var last float64
	for _, line := range res.Series {
		var n float64
		for _, p := range line.Points {
			if p[1] > 0 {
				n += p[1]
				if p[0] > last {
					last = p[0]
				}
			}
		}
		if n <= 0 {
			continue
		}
		apps[line.Dimensions[string(telemetry.KeyBundleApp)]] = true
		key := [2]string{line.Dimensions[string(telemetry.KeyModelProvider)], line.Dimensions[string(telemetry.KeyLLMModel)]}
		i, ok := idx[key]
		if !ok {
			i = len(it.Models)
			idx[key] = i
			it.Models = append(it.Models, AttentionModel{Provider: key[0], Model: key[1]})
		}
		it.Models[i].Count += int64(n)
		it.Count += int64(n)
	}
	if it.Count == 0 {
		return AttentionItem{}, false
	}
	if len(apps) == 1 {
		for a := range apps {
			it.App = a
		}
	}
	at := time.Unix(int64(last), 0).UTC()
	if at.After(now) {
		at = now
	}
	it.LastAt = &at
	sort.SliceStable(it.Models, func(i, j int) bool {
		if it.Models[i].Count != it.Models[j].Count {
			return it.Models[i].Count > it.Models[j].Count
		}
		return it.Models[i].Provider+"/"+it.Models[i].Model < it.Models[j].Provider+"/"+it.Models[j].Model
	})
	return it, true
}
