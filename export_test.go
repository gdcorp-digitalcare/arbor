package arbor

// WithUntimedEphemeral leaves the node's ephemeral store untimed
// (ephemeral_timed.go), for the benchmark that measures what the timing costs.
func WithUntimedEphemeral() Option { return func(d *Deps) { d.untimedEphemeral = true } }

// OutboundWaitSessions is outboundWaitSessions: the outbound loop's bound
// on the sessions it waits on apart, from the readers' pool.
var OutboundWaitSessions = outboundWaitSessions
var WarnRetiredFleetKeys = warnRetiredFleetKeys
