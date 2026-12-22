package usecase

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A fold the loop made without the model (K-74) has no model call to show,
// so the Activity view tells it as an act of its own, in words; a fold the
// model wrote is not told that way (it is a model call, as it was).
func TestAFoldWithoutTheModelIsAnActOfItsOwn(t *testing.T) {
	for name, tc := range map[string]struct {
		model string
		told  bool
	}{"without the model": {"none", true}, "by a model": {"gpt-x", false}} {
		t.Run(name, func(t *testing.T) {
			s, agents, rows := idsFixture()
			item := domain.UserText("No summary was written.")
			item.Arbor = &domain.ItemMeta{Kind: domain.ItemKindCompaction, Compaction: &domain.Compaction{FromEpoch: 1, ThroughEpoch: 3}}
			entries, _ := json.Marshal([]domain.Item{item})
			rows[2].Step.Entries = entries
			rows[2].Step.Notes = []domain.Note{{Type: domain.LoopNoteType(domain.LedgerEventCompacted),
				Body: json.RawMessage(`{"model":"` + tc.model + `","cause":"length","from_epoch":1,"through_epoch":3}`)}}
			b := idsRead(s, agents, rows[0].At.Add(1)).assemble(rows, nil)
			var texts []string
			for _, ab := range b.activities().Slice() {
				for _, a := range ab.acts {
					if a.Kind == ActNoted && strings.HasPrefix(a.Text, "Folded") {
						texts = append(texts, a.Text)
					}
				}
			}
			if tc.told {
				require.Len(t, texts, 1)
				assert.Equal(t, "Folded turns 1–3 without the model: it returned no summary (length)", texts[0])
			} else {
				assert.Empty(t, texts)
			}
		})
	}
}
