package loop_test

import "github.com/loaapp/arbor/domain"

// Views over a step's or a result's sends, in the shapes the tests assert
// on: the spawns (child row and boot), the messages to actors that are not
// spawns or terminates, the outbox rows, the published facts, and the
// children closed.

// spawnView is a spawn send as the child it creates and the boot it
// delivers.
type spawnView struct {
	Agent    domain.Agent
	Boot     domain.Message
	Bindings []domain.Binding
	Grant    []domain.Address
}

func spawnsOf(sends []domain.Send) []spawnView {
	var out []spawnView
	for _, s := range domain.SentSpawns(sends) {
		out = append(out, spawnView{
			Agent: s.Spawn.Agent,
			Boot: domain.Message{ID: s.ID, ToAgent: string(s.To), Kind: domain.MessageKind(s.Type), Payload: s.Body,
				DeliverAt: s.At, TraceContext: s.Trace},
			Bindings: s.Spawn.Bindings,
			Grant:    s.Grant,
		})
	}
	return out
}

// messagesOf is the actor sends that are neither spawns nor terminates of
// a child (the loop never terminates itself).
func messagesOf(sends []domain.Send) []domain.Message {
	var plain []domain.Send
	for _, s := range sends {
		if !s.IsTerminate("") {
			plain = append(plain, s)
		}
	}
	return domain.SentMessages(plain)
}

func terminatesOf(sends []domain.Send) []string { return domain.SentTerminates("", sends) }
