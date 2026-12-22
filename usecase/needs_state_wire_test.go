//go:build measure

package usecase_test

import "github.com/loaapp/arbor/usecase"

// wireNeedAnswers wires the answers read the way the root does: over the
// (counted) kernel's store and the clock.
func wireNeedAnswers(cs *countingStore, e *env, s *usecase.SessionViews, ev *usecase.EnvViews, av *usecase.AppViews) {
	answers := usecase.CallAnswers{Coord: cs, Clock: e.clock}
	s.Answers, ev.Answers = answers, answers
	av.Env = *ev
}
