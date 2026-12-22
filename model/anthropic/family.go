package anthropic

import (
	"fmt"
	"strings"

	sdk "github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/packages/param"

	"github.com/loaapp/arbor/model"
)

// family is how a generation of models takes reasoning and sampling
// settings. The API changed shape across generations, and a request in the
// wrong shape is a 400, so one neutral Request is shaped per family.
type family int

const (
	// familyUnknown is a model this package does not recognize: a newer
	// one, or another vendor's behind an Anthropic-shaped gateway. It gets
	// what was asked, in the current shape.
	familyUnknown family = iota
	// familyBudget is Haiku 4.5 and everything older: thinking is a token
	// budget, there is no effort, sampling parameters are accepted.
	familyBudget
	// familyAdaptive is Opus 4.6 and Sonnet 4.6: adaptive thinking with an
	// effort (no xhigh), sampling parameters still accepted.
	familyAdaptive
	// familyFixed is Opus 4.7, 4.8, 5, Sonnet 5 and Haiku 5.5: adaptive thinking with
	// an effort; budget_tokens and sampling parameters are rejected.
	familyFixed
	// familyAlwaysOn is Fable 5.x, Mythos 5.x and Opus 5.5: as familyFixed,
	// and thinking cannot be turned off.
	familyAlwaysOn
)

// families maps a model id to its family, most specific first. An id is
// looked for anywhere in the name a request carries, so a platform's
// spelling (anthropic.claude-opus-5, claude-opus-4-5@20251101) and a
// gateway's prefix resolve like the bare id.
var families = []struct {
	id string
	f  family
}{
	{"claude-opus-5-5", familyAlwaysOn},
	{"claude-fable-5", familyAlwaysOn},
	{"claude-mythos-5", familyAlwaysOn},
	{"claude-opus-5", familyFixed},
	{"claude-sonnet-5", familyFixed},
	{"claude-haiku-5", familyFixed},
	{"claude-opus-4-8", familyFixed},
	{"claude-opus-4-7", familyFixed},
	{"claude-opus-4-6", familyAdaptive},
	{"claude-sonnet-4-6", familyAdaptive},
	{"claude-haiku-", familyBudget},
	{"claude-opus-4", familyBudget},
	{"claude-sonnet-4", familyBudget},
	{"claude-3", familyBudget},
}

// thinkingOffBetweenTools are the models that refuse thinking {type:
// disabled} and turn thinking off with {type: between_tools} ("The model
// does not think before responding. The short updates it writes between
// tool calls come back as thinking blocks"), as each answered live on
// 2026-11-23 (TestLiveReasoningNoneIsAnsweredOnEveryModel, the live tag;
// run it again at a model's release). Every other model it asked took
// disabled, or the always-on family's low effort, and refused
// between_tools: claude-sonnet-5, claude-haiku-5-5, claude-opus-4-6, 4-7 and
// 4-8, claude-sonnet-4-6, claude-haiku-4-5, claude-opus-5, claude-opus-5-5,
// claude-fable-5-1. A refusal here is a 400 the gateway does not retry: the
// turn fails request_invalid and the actor parks (the market-day soak of
// 2026-11-23, every lookup on claude-sonnet-5-5 at reasoning none).
var thinkingOffBetweenTools = []string{"claude-sonnet-5-5"}

// thinkingOff is how reasoning none turns thinking off on id, a family that
// can: between_tools where the model asks for it, else disabled.
func thinkingOff(id string) sdk.ThinkingConfigParamUnion {
	id = strings.ToLower(id)
	for _, m := range thinkingOffBetweenTools {
		if strings.Contains(id, m) {
			return sdk.ThinkingConfigParamUnion{OfBetweenTools: &sdk.ThinkingConfigBetweenToolsParam{}}
		}
	}
	return sdk.ThinkingConfigParamUnion{OfDisabled: &sdk.ThinkingConfigDisabledParam{}}
}

func familyOf(id string) family {
	id = strings.ToLower(id)
	for _, e := range families {
		if strings.Contains(id, e.id) {
			return e.f
		}
	}
	return familyUnknown
}

// Default output ceilings. The API requires max_tokens; a low one cuts a
// reply off mid-thought. A blocking call stays under HTTP timeouts at the
// first; a stream has room for the second. The oldest generation cannot
// produce more than the last.
const (
	DefaultMaxTokens       = 16000
	DefaultStreamMaxTokens = 64000
	legacyMaxTokens        = 4096
)

// budgets are the thinking budgets of familyBudget, by reasoning level.
var budgets = map[string]int64{"low": 1024, "medium": 4096, "high": 16384, "xhigh": 32768, "max": 32768}

// efforts are the reasoning levels of every other family.
var efforts = map[string]bool{"low": true, "medium": true, "high": true, "xhigh": true, "max": true}

// optional is a setting that is sent only when the request has it.
func optional(v *float64) param.Opt[float64] {
	if v == nil {
		return param.Opt[float64]{}
	}
	return param.NewOpt(*v)
}

// shape applies the request's reasoning and sampling settings to the body
// the way the model's family takes them, and returns what it had to
// change. Options are laid over the result, so a caller can still send any
// shape it needs.
func shape(body *sdk.MessageNewParams, req model.Request) (adjusted []string, err error) {
	f := familyOf(req.Model)
	note := func(format string, args ...any) { adjusted = append(adjusted, fmt.Sprintf(format, args...)) }

	body.MaxTokens = int64(req.MaxTokens)
	if body.MaxTokens <= 0 {
		switch {
		case strings.Contains(strings.ToLower(req.Model), "claude-3"):
			body.MaxTokens = legacyMaxTokens
		case req.Stream:
			body.MaxTokens = DefaultStreamMaxTokens
		default:
			body.MaxTokens = DefaultMaxTokens
		}
	}

	body.Temperature, body.TopP = optional(req.Temperature), optional(req.TopP)
	if f == familyFixed || f == familyAlwaysOn {
		if body.Temperature.Valid() {
			note("temperature not sent: %s does not accept sampling parameters", req.Model)
		}
		if body.TopP.Valid() {
			note("top_p not sent: %s does not accept sampling parameters", req.Model)
		}
		body.Temperature, body.TopP = optional(nil), optional(nil)
	}

	level := req.Reasoning
	switch {
	case level == "":
		return adjusted, nil
	case level == "none":
		switch {
		case f == familyBudget:
			// no thinking unless asked for
		case f == familyAlwaysOn, strings.Contains(strings.ToLower(req.Model), "claude-opus-5"):
			// Thinking cannot be turned off (or, on Opus 5, turning it off
			// makes the model write tool calls as text): the lowest effort
			// is the nearest thing.
			body.OutputConfig = sdk.OutputConfigParam{Effort: sdk.OutputConfigEffortLow}
			note("reasoning none sent as effort low: %s does not run without thinking", req.Model)
		default:
			body.Thinking = thinkingOff(req.Model)
		}
		return adjusted, nil
	case !efforts[level]:
		return nil, model.Invalid(name, fmt.Sprintf("reasoning %q is not none, low, medium, high, xhigh, or max", level))
	}

	// Thinking is on from here. The API refuses sampling parameters with it.
	if body.Temperature.Valid() || body.TopP.Valid() {
		note("temperature and top_p not sent: the API does not accept them with thinking")
		body.Temperature, body.TopP = optional(nil), optional(nil)
	}
	if f == familyBudget {
		budget := budgets[level]
		body.Thinking = sdk.ThinkingConfigParamOfEnabled(budget)
		// The budget is spent from max_tokens.
		if body.MaxTokens <= budget {
			body.MaxTokens += budget
		}
		return adjusted, nil
	}
	if f == familyAdaptive && level == "xhigh" {
		note("reasoning xhigh sent as effort high: %s has no xhigh", req.Model)
		level = "high"
	}
	// The summary is asked for: the current models return none by default,
	// which would leave the ledger blind to why a turn went the way it did.
	body.Thinking = sdk.ThinkingConfigParamUnion{OfAdaptive: &sdk.ThinkingConfigAdaptiveParam{
		Display: sdk.ThinkingConfigAdaptiveDisplaySummarized}}
	body.OutputConfig = sdk.OutputConfigParam{Effort: sdk.OutputConfigEffort(level)}
	return adjusted, nil
}
