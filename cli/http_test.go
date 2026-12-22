package cli

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/domain"
)

// A response that is not the error envelope did not come from an Arbor
// node (field report finding 1): unavailable.not_arbor, exit 6, naming the
// host and where the port comes from; on every way the client reads.
func TestAResponseWithNoEnvelopeIsNotArbor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ok" {
			_, _ = w.Write([]byte("<html>not json</html>"))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	c := newClient(&cliConfig{Server: srv.URL})
	ctx := context.Background()

	assert.Equal(t, 7, ExitCode(domain.LimitBudget("spent")))
	assert.Equal(t, 7, ExitCode(domain.LimitRate("slow down")))

	check := func(err error) {
		t.Helper()
		require.Error(t, err)
		assert.Equal(t, "unavailable.not_arbor", domain.CodeOf(err))
		assert.Equal(t, 6, ExitCode(err))
		assert.Contains(t, err.Error(), srv.URL+" answered HTTP 404 with no Arbor envelope: is an Arbor node listening there? (arbor env list; arbor.yaml dev.port)")
	}
	check(c.do(ctx, http.MethodGet, "/v1/x", nil, nil))
	check(c.doRaw(ctx, http.MethodPost, "/v1/x", "text/plain", []byte("x"), nil))
	_, err := c.get(ctx, "/v1/x")
	check(err)
	check(c.stream(ctx, "/v1/x", func(string, string, string) {}))

	// a 2xx it cannot decode stays what it was
	var out map[string]any
	err = c.do(ctx, http.MethodGet, "/ok", nil, &out)
	assert.Equal(t, domain.CodeInternal, domain.CodeOf(err))
}

// genSelfSignedCA and genLeafCert build a tiny CA/leaf pair for these
// tests, standing in for what --tls auto would have generated at
// <data-dir>/tls/ca.pem — the client side only cares that the file is a CA
// certificate the server's leaf verifies against.
func genSelfSignedCA(t *testing.T) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test local CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return cert, key
}

func genLeafCert(t *testing.T, ca *x509.Certificate, caKey *ecdsa.PrivateKey, ips []string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "test leaf"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, ip := range ips {
		tmpl.IPAddresses = append(tmpl.IPAddresses, net.ParseIP(ip))
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	require.NoError(t, err)
	keyDER, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	require.NoError(t, err)
	return cert
}

func serveTLS(t *testing.T, leaf tls.Certificate) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	tlsLn := tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{leaf}})
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })}
	go func() { _ = srv.Serve(tlsLn) }()
	t.Cleanup(func() { _ = srv.Close() })
	return ln.Addr().String()
}

// A client command (arbor session/admin/seed/soak, all built on newClient)
// trusts <data-dir>/tls/ca.pem automatically — exactly what --tls auto
// leaves there — with no --ca flag.
func TestHTTPClientTrustsDataDirCAAutomatically(t *testing.T) {
	dir := t.TempDir()
	caCert, caKey := genSelfSignedCA(t)
	leaf := genLeafCert(t, caCert, caKey, []string{"127.0.0.1"})

	caPath := arbor.LocalCAPath(dir)
	require.NoError(t, os.MkdirAll(filepath.Dir(caPath), 0o755))
	require.NoError(t, os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caCert.Raw}), 0o644))

	addr := serveTLS(t, leaf)
	c := newClient(&cliConfig{Config: arbor.Config{DataDir: dir}, Server: "https://" + addr})
	_, err := c.get(context.Background(), "/")
	require.NoError(t, err, "the data dir's CA is trusted automatically, without --ca")
}

// Without that CA on disk (a data dir --tls auto never wrote to, or never
// ran against), the same server is not trusted: auto-trust is scoped to
// what is actually there, not a blanket skip-verify.
func TestHTTPClientWithoutLocalCADoesNotTrustAnUnknownServer(t *testing.T) {
	caCert, caKey := genSelfSignedCA(t)
	leaf := genLeafCert(t, caCert, caKey, []string{"127.0.0.1"})
	addr := serveTLS(t, leaf)

	c := newClient(&cliConfig{Config: arbor.Config{DataDir: t.TempDir()}, Server: "https://" + addr})
	_, err := c.get(context.Background(), "/")
	require.Error(t, err, "an unrelated local CA is never trusted implicitly")
}

// --ca (explicit) keeps working the same way, independent of the data dir.
func TestHTTPClientExplicitCAFlagStillWorks(t *testing.T) {
	dir := t.TempDir()
	caCert, caKey := genSelfSignedCA(t)
	leaf := genLeafCert(t, caCert, caKey, []string{"127.0.0.1"})
	caPath := filepath.Join(dir, "rootCA.pem")
	require.NoError(t, os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caCert.Raw}), 0o644))

	addr := serveTLS(t, leaf)
	c := newClient(&cliConfig{CA: caPath, Server: "https://" + addr})
	_, err := c.get(context.Background(), "/")
	require.NoError(t, err)
}
