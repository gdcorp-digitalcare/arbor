package catalog_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// A provider record's put refuses an unknown header placeholder, naming
// the key; {app} and {partition} stand.
func TestAProviderRecordChecksHeaderPlaceholders(t *testing.T) {
	p := catalog.Provider{Name: "loa", API: "chat", BaseURL: "https://gw.example/v1", Headers: map[string]string{"x-loa-app": "{app}", "x-loa-partition": "{partition}"}}
	assert.NoError(t, p.Validate())
	p.Headers["x-loa-tenant"] = "{tenant}"
	err := p.Validate()
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Equal(t, "headers.x-loa-tenant", domain.As(err).Details[0].Field)
}

// A credential source is an app's: a provider record, the fleet's, takes no
// ${credential:<name>} anywhere.
func TestAProviderRecordTakesNoCredentialReference(t *testing.T) {
	for _, mut := range []func(p *catalog.Provider){
		func(p *catalog.Provider) { p.Headers = map[string]string{"authorization": "Bearer ${credential:gw}"} },
		func(p *catalog.Provider) { p.APIKey = "${credential:gw}" },
		func(p *catalog.Provider) { p.BaseURL = "https://${credential:gw}.example/v1" },
	} {
		p := catalog.Provider{Name: "loa", API: "chat", BaseURL: "https://gw.example/v1"}
		mut(&p)
		err := p.Validate()
		assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	}
}
