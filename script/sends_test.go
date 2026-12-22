package script_test

import "github.com/loaapp/arbor/domain"

// Views over a step's sends, for assertions (domain.Step.Send is one ordered
// list; these pick one kind out of it).

func outboxOf(out domain.Step) []domain.OutboxEvent      { return domain.SentOutbox(out.Send) }
func messagesOf(out domain.Step) []domain.Message        { return domain.SentMessages(out.Send) }
func eventsOf(out domain.Step) []domain.LedgerEventInput { return domain.SentEvents(out.Send) }
func spawnsOf(out domain.Step) []domain.Send             { return domain.SentSpawns(out.Send) }

// sendOrder is each send as "<to> <type>", in the order the step staged it.
func sendOrder(out domain.Step) []string {
	order := make([]string, len(out.Send))
	for i, s := range out.Send {
		order[i] = string(s.To) + " " + s.Type
	}
	return order
}
