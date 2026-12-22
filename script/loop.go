package script

import "github.com/loaapp/arbor/domain"

// The loop seam is the domain's (domain.LoopRunner); these names are kept so
// the host's callers read naturally.
type (
	LoopRunner  = domain.LoopRunner
	LoopRequest = domain.LoopRequest
	LoopResult  = domain.LoopResult
	Tool        = domain.LoopTool
)
