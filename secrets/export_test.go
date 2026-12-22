package secrets

// Hooks a test waits on rather than sleeping: a drop the cache made, a
// watch that started.
func (c *Chain) OnDrop(f func(Change)) { c.dropped = f }
func (c *Chain) OnWatching(f func())   { c.watching = f }
