package usecase

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// domainMessageKinds is every MessageKind constant domain declares, read
// from its source, so a kind added there is seen here.
func domainMessageKinds(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "domain", "*.go"))
	require.NoError(t, err)
	fset := token.NewFileSet()
	var out []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		require.NoError(t, err)
		for _, d := range file.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.CONST {
				continue
			}
			for _, spec := range g.Specs {
				v := spec.(*ast.ValueSpec)
				if id, ok := v.Type.(*ast.Ident); !ok || id.Name != "MessageKind" {
					continue
				}
				for _, val := range v.Values {
					if lit, ok := val.(*ast.BasicLit); ok && lit.Kind == token.STRING {
						s, err := strconv.Unquote(lit.Value)
						require.NoError(t, err)
						out = append(out, s)
					}
				}
			}
		}
	}
	sort.Strings(out)
	require.NotEmpty(t, out)
	return out
}

// Every framework message kind is told: each kind domain declares has an
// entry in heardKinds (a new kind with no words fails here), and a kind
// told in words reads no JSON, in its act or as a cause, whatever its
// payload holds.
func TestEveryFrameworkMessageKindIsToldInWords(t *testing.T) {
	kinds := domainMessageKinds(t)
	for _, k := range kinds {
		assert.Contains(t, heardKinds, k, "the message kind %q has no words in view/activity (session_activity_words.go heardKinds)", k)
	}
	assert.Contains(t, kinds, string(domain.KindInbox))

	samples := map[string]struct {
		from    string
		payload string
	}{
		string(domain.KindChildEvent):           {"back-1", `{"child":"back-1","event":"closed","spent_micros":200}`},
		string(domain.KindWake):                 {"front-1", `{"kind":"later","text":"time to look again"}`},
		string(domain.KindTerminate):            {"", `{"reason":"resolved"}`},
		string(domain.KindUnpark):               {"", `{"by":"message","reason":"crashed"}`},
		string(domain.KindInbox):                {"", `{"refuse":["customer"],"reason":"handed to a person"}`},
		string(domain.KindInboxRefused):         {"", `{"role":"customer","at":"2026-11-10T09:00:00Z"}`},
		domain.TypeHeard:                        {"back-1", `{"type":"user_msg","sender":{"principal":"participant","participant":"p1","role":"customer"},"body":{"text":"hello"}}`},
		domain.LedgerEventParticipantJoined:     {"", `{"participant":"p1","role":"customer","name":"Ana"}`},
		domain.LedgerEventParticipantLeft:       {"", `{"participant":"p1","role":"customer","name":"Ana"}`},
		domain.LedgerEventParticipantIdentified: {"", `{"participant":"p1","role":"customer","name":"Ana"}`},
	}
	for kind, how := range heardKinds {
		if how != kindWords {
			continue
		}
		sample, ok := samples[kind]
		require.True(t, ok, "a sample payload of %q for this test", kind)
		t.Run(kind, func(t *testing.T) {
			s, agents, _ := activityFixture()
			t0 := s.CreatedAt
			payload := json.RawMessage(sample.payload)
			rows := []domain.LedgerEntry{
				{Pos: 1, Entry: "message", Kind: kind, FromAgent: sample.from, ToAgent: "front-1", Seq: 1, Payload: payload, At: t0},
				{Pos: 2, Entry: "processed", Kind: kind, FromAgent: sample.from, ToAgent: "front-1", Seq: 1, Payload: payload, At: t0},
				{Pos: 3, Entry: domain.EntryStep, FromAgent: "front-1", At: t0, Step: &domain.TurnStep{AgentID: "front-1", Epoch: 1, Step: 1, Final: true}},
			}
			ops := activityRead(domain.SessionCaller(domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}, s), s, agents)
			b := ops.assemble(rows, nil)
			require.NotEmpty(t, b.activities().Slice())
			a := b.activities().At(0).public()
			require.NotEmpty(t, a.Acts)
			for _, act := range a.Acts {
				for _, c := range append([]Clause{act.Lead}, act.Rest...) {
					assert.NotContains(t, plainClause(c), "{", "%s is told in words: %q", kind, plainClause(c))
					assert.NotEmpty(t, c.Verb)
				}
			}
			for _, c := range a.Causes {
				assert.NotContains(t, c.Preview, "{", "%s's cause in words", kind)
			}
		})
	}
}

// An operator's inbox control in words (part (a)): who set it, to refuse
// whom, why; cleared, to accept everyone again.
func TestAnOperatorsInboxControlIsToldInWords(t *testing.T) {
	for _, c := range []struct{ payload, want string }{
		{`{"refuse":["customer"],"reason":"handed to a person"}`, "An operator set front to refuse the role `customer`: “handed to a person”"},
		{`{"refuse":[]}`, "An operator set front to accept everyone again"},
	} {
		s, agents, _ := activityFixture()
		t0 := s.CreatedAt
		rows := []domain.LedgerEntry{
			{Pos: 1, Entry: "message", Kind: string(domain.KindInbox), ToAgent: "front-1", Seq: 1, Payload: json.RawMessage(c.payload), At: t0},
			{Pos: 2, Entry: "processed", Kind: string(domain.KindInbox), ToAgent: "front-1", Seq: 1, Payload: json.RawMessage(c.payload), At: t0},
			{Pos: 3, Entry: domain.EntryStep, FromAgent: "front-1", At: t0, Step: &domain.TurnStep{AgentID: "front-1", Epoch: 1, Step: 1, Final: true}},
		}
		ops := activityRead(domain.SessionCaller(domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}, s), s, agents)
		a := ops.assemble(rows, nil).all[0].public()
		require.NotEmpty(t, a.Acts)
		assert.Equal(t, c.want, plainClause(a.Acts[0].Lead))
		require.NotNil(t, a.Acts[0].Inbox)
	}
}
