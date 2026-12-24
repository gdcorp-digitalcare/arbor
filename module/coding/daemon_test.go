package coding_test

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding"
)

const addrToken = "wst_ADDRTOKEN-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func TestADaemonAddressIsNeverPrintedWithItsToken(t *testing.T) {
	a := coding.DaemonAddress{Endpoint: "http://127.0.0.1:7443/mcp", Token: addrToken, Provisioned: true}
	for _, got := range []string{fmt.Sprint(a), fmt.Sprintf("%+v", a), fmt.Sprintf("%#v", a), fmt.Sprintf("%v", &a)} {
		assert.NotContains(t, got, addrToken)
	}
	j, err := json.Marshal(a)
	require.NoError(t, err)
	assert.NotContains(t, string(j), addrToken)
	var buf strings.Builder
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("dial", "to", a, "ptr", &a)
	assert.NotContains(t, buf.String(), addrToken)
	assert.Contains(t, buf.String(), "127.0.0.1:7443")
}
