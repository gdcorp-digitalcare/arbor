package tokens

// Idle waits until every fetch the source started has landed: a test's
// way to see a refresh that runs while its caller was served the cached
// token, without a sleep.
func Idle(s *Source) { s.wg.Wait() }

// NewKeyFrom is NewKey over a test's generator.
var NewKeyFrom = newKey
