package loop_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// A model call is made with its session's credentials context: the app
// and the partition, so a provider's credential resolves at the most
// specific scope of the chain (docs/configuration-model.md §7).
func TestAModelCallCarriesItsSessionsCredentials(t *testing.T) {
	h := newHarness(t)
	tc := h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"hi"}`)})
	tc.Session.Partition = "acme"
	h.run(h.request(tc))
	if assert.NotEmpty(t, h.gw.seen) {
		assert.Equal(t, domain.SecretContext{App: "care", Partition: "acme"}, h.gw.seen[0].Credentials)
	}
}
