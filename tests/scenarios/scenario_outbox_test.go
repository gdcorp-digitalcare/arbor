package scenarios_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// chatterApp is a table that, asked for a burst of n, emits n lines to
// everyone and, every tenth line, a whisper to each participant alone.
const chatterApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const table = actor('table', { state: { sent: 0 } }).wake('chat').participants(['gm', 'player']).receive(async (ctx, batch) => {
  for (const m of batch) {
    if (!isMessage(m, 'user_msg')) continue;
    const n = Number(m.body.text.split(' ')[1] ?? '0');
    for (let i = 0; i < n; i++) {
      ctx.state.sent += 1;
      ctx.emit('line', { n: ctx.state.sent });
      if (ctx.state.sent % 10 === 0) {
        for (const p of ctx.participants) ctx.emit('whisper', { text: 'whisper-for-' + p.id, n: ctx.state.sent }, { for: p.id });
      }
    }
  }
});

export default bundle({ app: 'chatter', roots: [table], session: { roles: { gm: { max: 1, principal: true }, player: { max: 4 } }, exposed: [table] } });
`

// A participant rebuilds the conversation from the outbox (§4.1 "a
// participant reads the outbox, from the first entry"): after more than 200
// entries she reads from zero, in pages, in process and over HTTP, and gets
// every line once, in order, with her own whispers and never another
// participant's; she resumes from the cursor after another burst and gets
// exactly the new entries; following the outbox (SSE) from zero streams
// the same entries.
func scnOutboxRebuild(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(chatterApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"gm": {domain.AdmitAudience("player"), domain.AdmitAudience(domain.AudienceService)}, "player": []domain.Admit{domain.AdmitAudience("player")}}})
	ana, bo := n.Identity("ana", "player"), n.Identity("bo", "player")
	sid := n.Open(app, nil).Session.ID
	seats := map[string]string{}
	for _, p := range []arbortest.Caller{ana, bo} {
		seat, err := arbortest.CallAs(p.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "player"})
		require.NoError(t, err)
		seats[p.Subject] = seat.ID
	}
	table := n.Say(sid, "table", "burst 120", ana)
	n.Say(sid, "table", "burst 110", bo)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return countKind(r, table, "line") == 230 })

	c, err := n.App.Callers.Session(ana.Context(n.Ctx), sid)
	require.NoError(t, err)
	pages := func(after int64, limit int) ([]domain.OutsideEntry, int64, int) {
		t.Helper()
		var out []domain.OutsideEntry
		reads := 0
		for {
			res, err := n.App.ReadOutbox.Do(ana.Context(n.Ctx), c, usecase.ReadOutboxQuery{After: after, Limit: limit})
			require.NoError(t, err)
			reads++
			out = append(out, res.Entries...)
			if len(res.Entries) > 0 {
				// at or past the last entry returned: the cursor also moves
				// past what the filter hid from her
				assert.GreaterOrEqual(t, res.Next, res.Entries[len(res.Entries)-1].Pos, "next is past what was read")
			}
			after = res.Next
			if !res.More {
				return out, after, reads
			}
		}
	}
	whole, cursor, reads := pages(0, 37)
	assert.Greater(t, reads, 6, "paged")
	lines := checkOutbox(t, whole, seats["ana"], seats["bo"])
	assert.Equal(t, 230, lines, "every line once, in order")

	// the same through the HTTP route, a page of 50 at a time
	var http50 []int64
	for after := int64(0); ; {
		code, body := arbortest.HTTPGet(t, n, fmt.Sprintf("/v1/apps/%s/sessions/%s/outbox?after=%d&limit=50", app, sid, after), ana.Token)
		require.Equal(t, http.StatusOK, code, body)
		var page struct {
			Entries []struct {
				Pos int64 `json:"pos"`
			} `json:"entries"`
			Next struct {
				After int64 `json:"after"`
			} `json:"next"`
			More bool `json:"more"`
		}
		require.NoError(t, json.Unmarshal([]byte(body), &page))
		assert.NotContains(t, body, "whisper-for-"+seats["bo"], "never another participant's whisper")
		for _, e := range page.Entries {
			http50 = append(http50, e.Pos)
		}
		after = page.Next.After
		if !page.More {
			break
		}
	}
	assert.Equal(t, positions(whole), http50, "the route reads what the use case reads")

	// resumed from the cursor after another burst: exactly the new entries
	n.Say(sid, "table", "burst 30", bo)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return countKind(r, table, "line") == 260 })
	more, _, _ := pages(cursor, 37)
	for _, e := range more {
		assert.Greater(t, e.Pos, cursor)
	}
	newLines := 0
	for _, e := range more {
		if e.Kind == "line" {
			newLines++
		}
	}
	assert.Equal(t, 30, newLines, "the resumed read is the new burst only")
	all := checkOutbox(t, append(whole, more...), seats["ana"], seats["bo"])
	assert.Equal(t, 260, all)

	// following from zero streams the same entries
	streamed := followOutbox(t, n, app, sid, ana.Token, len(whole)+len(more))
	assert.Equal(t, positions(append(whole, more...)), streamed, "the follow streams what the reads return")
}

// checkOutbox asserts what a participant's outbox read holds: the lines in
// order with no gap or repeat, her whispers, never another's, positions
// rising; it returns the number of lines.
func checkOutbox(t *testing.T, entries []domain.OutsideEntry, mine, theirs string) int {
	t.Helper()
	lines, whispers := 0, 0
	last := int64(0)
	for _, e := range entries {
		assert.Greater(t, e.Pos, last, "positions rise")
		last = e.Pos
		switch e.Kind {
		case "line":
			var p struct {
				N int `json:"n"`
			}
			require.NoError(t, json.Unmarshal(e.Payload, &p))
			lines++
			assert.Equal(t, lines, p.N, "line %d in its place", lines)
		case "whisper":
			whispers++
			assert.Contains(t, string(e.Payload), "whisper-for-"+mine, "her own whisper")
			assert.Equal(t, domain.ForParticipant(mine), e.For, "addressed to her")
		}
		assert.NotContains(t, string(e.Payload), "whisper-for-"+theirs, "never another participant's whisper")
	}
	assert.Equal(t, lines/10, whispers, "one whisper per ten lines")
	return lines
}

func positions(entries []domain.OutsideEntry) []int64 {
	out := make([]int64, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Pos)
	}
	return out
}

func countKind(r usecase.ReadLedgerResult, agent, kind string) int {
	c := 0
	for _, e := range r.Entries {
		if e.Entry == "outbox" && e.Kind == kind && e.FromAgent == agent {
			c++
		}
	}
	return c
}

// followOutbox follows the session's outbox over SSE from zero until want
// entry frames arrive, and returns their ids (positions).
func followOutbox(t *testing.T, n *arbortest.Node, app, sid, token string, want int) []int64 {
	t.Helper()
	ctx, cancel := context.WithTimeout(n.Ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, n.URL()+"/v1/apps/"+app+"/sessions/"+sid+"/outbox?follow=true&limit=64&poll=50ms", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := n.Server().Client().Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	require.Equal(t, http.StatusOK, res.StatusCode)
	var out []int64
	event := ""
	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for sc.Scan() && len(out) < want {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "id: ") && event == "entry":
			pos, err := strconv.ParseInt(strings.TrimPrefix(line, "id: "), 10, 64)
			require.NoError(t, err)
			out = append(out, pos)
		}
	}
	require.Len(t, out, want, "the follow streamed every entry")
	return out
}
