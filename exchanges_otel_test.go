package arbor_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

func TestExchangesOTelDefaultsToMetadataAndRejectsTheUnknown(t *testing.T) {
	for in, want := range map[string]telemetry.GenAIMode{"": telemetry.GenAIMetadata, "metadata": telemetry.GenAIMetadata,
		"content": telemetry.GenAIContent, "off": telemetry.GenAIOff} {
		got, err := arbor.Config{ExchangesOTel: in}.ExchangesOTelMode()
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	_, err := arbor.Config{ExchangesOTel: "all"}.ExchangesOTelMode()
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), err)
}
