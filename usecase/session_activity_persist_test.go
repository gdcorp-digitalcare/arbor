package usecase

// The indexes of a book as plain maps, for the tests that compare a book
// of the walk's fold with the reference's: a fold's book holds them as
// versions (session_activity_persist.go), the reference's as the maps.

func (b *activityBook) linkMap() map[int64]RowActivity {
	if b.pv == nil {
		return b.link
	}
	out := map[int64]RowActivity{}
	b.pv.served.each(func(s int64, l servedLink) { out[s] = l.ra })
	b.pv.direct.each(func(s int64, l RowActivity) { out[s] = l })
	return out
}

func (b *activityBook) servesMap() map[int64]LedgerServes {
	if b.pv == nil {
		return b.serves
	}
	out := map[int64]LedgerServes{}
	b.pv.serves.each(func(n int64, s LedgerServes) { out[n] = s })
	return out
}

func (b *activityBook) joinsMap() map[int64]string {
	if b.pv == nil {
		return b.joinAnswers
	}
	out := map[int64]string{}
	b.pv.joins.each(func(n int64, s string) { out[n] = s })
	return out
}

func (b *activityBook) agentMap() map[string][]turnKey {
	if b.pv == nil {
		return b.agentTurns
	}
	out := map[string][]turnKey{}
	b.eachAgent(func(a string, ks []turnKey) { out[a] = ks })
	return out
}
