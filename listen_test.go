package arbor

import (
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// TLS whenever a certificate is at hand; plain HTTP only on loopback unless
// the operator says --insecure-http.
func TestTransportPolicy(t *testing.T) {
	none := func(string) bool { return false }
	certs := func(p string) bool { return p == DefaultCertFiles[0] || p == DefaultCertFiles[1] }

	tr, err := transportFor(Config{Listen: "127.0.0.1:8080"}, none)
	require.NoError(t, err)
	assert.False(t, tr.TLS, "loopback may be plain")
	tr, err = transportFor(Config{Listen: "localhost:8080"}, none)
	require.NoError(t, err)
	assert.False(t, tr.TLS)
	tr, err = transportFor(Config{Listen: "[::1]:8080"}, none)
	require.NoError(t, err)
	assert.False(t, tr.TLS)

	_, err = transportFor(Config{Listen: "0.0.0.0:8787"}, none)
	require.Error(t, err, "off loopback without TLS is refused")
	assert.True(t, domain.HasCode(err, "req.invalid"))
	tr, err = transportFor(Config{Listen: "0.0.0.0:8787", InsecureHTTP: true}, none)
	require.NoError(t, err)
	assert.False(t, tr.TLS, "unless said in as many words")
	tr, err = transportFor(Config{Listen: ":8787"}, none)
	require.Error(t, err, "an empty host is every interface")
	_ = tr

	tr, err = transportFor(Config{Listen: "0.0.0.0:8787"}, certs)
	require.NoError(t, err)
	assert.True(t, tr.TLS, "mkcert files in certs/ are found without flags")
	assert.Equal(t, DefaultCertFiles[0], tr.CertFile)
	tr, err = transportFor(Config{Listen: "127.0.0.1:8080", TLSCert: "a.pem", TLSKey: "a-key.pem"}, none)
	require.NoError(t, err)
	assert.Equal(t, Transport{TLS: true, CertFile: "a.pem", KeyFile: "a-key.pem"}, tr, "explicit files win, loopback or not")
	_, err = transportFor(Config{Listen: "127.0.0.1:8080", TLSCert: "a.pem"}, none)
	require.Error(t, err, "a certificate without its key")
}

// --tls off keeps the loopback/--insecure-http guard and never consults
// --tls-cert/--tls-key or the certs/ mkcert default.
func TestTransportPolicyTLSOff(t *testing.T) {
	certs := func(p string) bool { return p == DefaultCertFiles[0] || p == DefaultCertFiles[1] }

	tr, err := transportFor(Config{Listen: "127.0.0.1:8080", TLS: "off"}, certs)
	require.NoError(t, err)
	assert.False(t, tr.TLS)

	_, err = transportFor(Config{Listen: "0.0.0.0:8787", TLS: "off"}, certs)
	require.Error(t, err, "off loopback without --insecure-http is still refused")
	assert.True(t, domain.HasCode(err, "req.invalid"))

	tr, err = transportFor(Config{Listen: "0.0.0.0:8787", TLS: "off", InsecureHTTP: true}, certs)
	require.NoError(t, err)
	assert.False(t, tr.TLS, "--tls off never serves TLS, even with mkcert files present")
}

func TestTransportPolicyUnknownTLSMode(t *testing.T) {
	_, err := transportFor(Config{Listen: "127.0.0.1:8080", TLS: "bogus"}, func(string) bool { return false })
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
}

func TestTransportPolicyTLSAutoConflictsWithExplicitCertFlags(t *testing.T) {
	_, err := transportFor(Config{
		Listen: "127.0.0.1:8080", TLS: "auto", TLSCert: "a.pem", TLSKey: "a-key.pem", DataDir: t.TempDir(),
	}, func(string) bool { return false })
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
}

// An in-process HTTPS listener using --tls auto's own certificate, answered
// by a client that trusts only the data dir's CA (LocalCAPath) — the same
// CA a client command auto-trusts (cli/http.go's httpClient) —
// modeled on the package's other in-process serve tests (run_shutdown_test.go,
// users_test.go): a real net.Listener and a real TLS handshake, not a fake.
func TestTLSAutoInProcessServeAnsweredByClientTrustingDataDirCA(t *testing.T) {
	dir := t.TempDir()
	tr, err := transportFor(Config{Listen: "127.0.0.1:0", TLS: "auto", DataDir: dir}, func(string) bool { return false })
	require.NoError(t, err)
	require.True(t, tr.TLS)
	require.Equal(t, LocalCAPath(dir), tr.CAFile)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := &http.Server{
		Handler:   http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }),
		TLSConfig: tlsConfig(),
	}
	go func() { _ = srv.ServeTLS(ln, tr.CertFile, tr.KeyFile) }()
	defer srv.Close()

	url := "https://" + ln.Addr().String() + "/"

	// Without trusting the CA, the handshake fails.
	untrusting := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}}
	_, err = untrusting.Get(url)
	require.Error(t, err, "an unknown local CA is not trusted by default")

	// Trusting the data dir's CA (exactly what a client command does
	// automatically): the handshake succeeds.
	caPEM, err := os.ReadFile(tr.CAFile)
	require.NoError(t, err)
	pool := x509.NewCertPool()
	require.True(t, pool.AppendCertsFromPEM(caPEM))
	trusting := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}}
	var res *http.Response
	require.Eventually(t, func() bool {
		res, err = trusting.Get(url)
		return err == nil
	}, 2*time.Second, 10*time.Millisecond, "the server came up and answered over TLS")
	defer res.Body.Close()
	assert.Equal(t, http.StatusNoContent, res.StatusCode)
}
