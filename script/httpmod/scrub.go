package httpmod

import (
	"bytes"
	"net/url"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// scrubber keeps a call's secrets out of everything recorded or returned
// (docs/2026-10-10-design-http.md §3 "Redaction"): the endpoint's credential header
// and query parameter are shown as domain.Redacted, and every resolved
// secret of minSecretLen characters or more is replaced wherever it
// appears: in the URL, a header, a body (one a server echoed included).
type scrubber struct {
	secrets []string
	header  string // the credential's header, lower-case
	query   string // the credential's query parameter
}

func newScrubber() *scrubber { return &scrubber{} }

// add keeps a resolved secret to scrub.
func (s *scrubber) add(secret string) {
	if len(secret) >= minSecretLen {
		s.secrets = append(s.secrets, secret)
	}
}

// hide names the credential's header and query parameter.
func (s *scrubber) hide(header, query string) {
	s.header, s.query = strings.ToLower(header), query
}

// hidden says a header carries the credential.
func (s *scrubber) hidden(name string) bool {
	return s.header != "" && strings.EqualFold(name, s.header)
}

func (s *scrubber) scrub(v string) string {
	for _, x := range s.secrets {
		v = strings.ReplaceAll(v, x, domain.Redacted)
	}
	return v
}

func (s *scrubber) scrubBytes(b []byte) []byte {
	for _, x := range s.secrets {
		b = bytes.ReplaceAll(b, []byte(x), []byte(domain.Redacted))
	}
	return b
}

// url is u as recorded: the credential's parameter Redacted, user info
// dropped, secrets scrubbed.
func (s *scrubber) url(u *url.URL) string {
	c := *u
	c.User = nil
	if s.query != "" {
		q := c.Query()
		if q.Has(s.query) {
			q.Set(s.query, domain.Redacted)
			c.RawQuery = q.Encode()
		}
	}
	return s.scrub(c.String())
}
