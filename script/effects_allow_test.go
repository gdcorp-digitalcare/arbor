package script

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// What a module may stage through ctx is a positive list (EffectKinds,
// F3): a kind outside it is refused with req.invalid naming it, before
// anything is staged; there is no effect that reaches the journal or the
// model's items but the SDK's own journalFirst.
func TestAnEffectOutsideTheListIsRefusedWithItsKind(t *testing.T) {
	for _, kind := range []string{"journal", "items", "setItems", "commit", ""} {
		_, err := (&effects{}).apply(kind, json.RawMessage(`{}`))
		require.Error(t, err, kind)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", kind, err)
		de := domain.As(err)
		require.NotNil(t, de)
		require.NotEmpty(t, de.Details)
		assert.Equal(t, "effect", de.Details[0].Field)
		assert.Equal(t, "allow_list", de.Details[0].Code)
		assert.Equal(t, kind, de.Details[0].Value)
	}
}
