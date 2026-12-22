package domain

// NewMessagePolicy is what a message that becomes due while a turn is
// running does to that turn (model.md §7.2a, the wake module's
// onNewMessage).
//
//   - steer (the default): it waits for the next step boundary and is merged
//     into the conversation there (Activation.Drain). Nothing is cancelled.
//   - redirect: it cancels only the model call in flight (nothing of that
//     call is journaled), is merged, and the call is made again with it.
//     A redirect while a tool runs degrades to steer, and redirects are
//     capped per turn (WakeConfig.MaxRedirects); past the cap, steer.
//   - interrupt: it cancels the turn (the model call and the running
//     tools) and starts a fresh one. While the agent has live children
//     (committed and not closed, or spawned this turn) it degrades to steer.
type NewMessagePolicy string

const (
	OnNewMessageSteer     NewMessagePolicy = "steer"
	OnNewMessageRedirect  NewMessagePolicy = "redirect"
	OnNewMessageInterrupt NewMessagePolicy = "interrupt"
)

// DefaultMaxRedirects bounds a turn's redirects when the wake module does
// not say.
const DefaultMaxRedirects = 3

// NewMessage is the config's policy: steer when unset or unknown.
func (c WakeConfig) NewMessage() NewMessagePolicy {
	switch c.OnNewMessage {
	case OnNewMessageRedirect, OnNewMessageInterrupt:
		return c.OnNewMessage
	}
	return OnNewMessageSteer
}

// RedirectCap is how many redirects one turn may make: MaxRedirects, or
// DefaultMaxRedirects when it is not positive.
func (c WakeConfig) RedirectCap() int {
	if c.MaxRedirects > 0 {
		return c.MaxRedirects
	}
	return DefaultMaxRedirects
}

// Interrupt is the runtime's signal to a running turn
// (Activation.Interrupts): a message the wake policy would let in became
// due and was not handed to the turn yet. Seq is that message's inbox seq.
type Interrupt struct {
	Seq  int64
	Kind MessageKind
}

// ExitInterrupted is the exit of a turn a new message ended (interrupt).
const ExitInterrupted = "interrupted"

// Ledger event kinds of the escalation.
const (
	LedgerEventRedirect  = "redirect"  // {seq, call}: a model call was cancelled and made again with a new message
	LedgerEventInterrupt = "interrupt" // {seq}: a new message ended the turn; it starts the next one
)

// InterruptedResult is the error a tool call cancelled by an interrupt is
// answered with, so the journal stays call/result paired.
const InterruptedResult = "interrupted by a new message"
