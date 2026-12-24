package credentials

// Entries is how many cache entries the source holds.
func (s *Source) Entries() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}
