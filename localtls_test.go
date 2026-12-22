package arbor

import (
	"crypto/x509"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalTLSGeneratesCAAndServerCert(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	full := localServerSANs([]string{"extra.example"})
	required := []string{"extra.example"}

	tr, changed, err := autoTLS(dir, full, required, now)
	require.NoError(t, err)
	assert.True(t, changed, "first run generates both the CA and the server cert")
	assert.True(t, tr.TLS)
	assert.Equal(t, filepath.Join(LocalTLSDir(dir), localServerCertFile), tr.CertFile)
	assert.Equal(t, filepath.Join(LocalTLSDir(dir), localServerKeyFile), tr.KeyFile)
	assert.Equal(t, filepath.Join(LocalTLSDir(dir), localCACertFile), tr.CAFile)

	caCert, _, err := loadECKeyPair(filepath.Join(LocalTLSDir(dir), localCACertFile), filepath.Join(LocalTLSDir(dir), localCAKeyFile))
	require.NoError(t, err)
	assert.True(t, caCert.IsCA)
	hostname, _ := os.Hostname()
	assert.Equal(t, "Arbor local CA "+hostname, caCert.Subject.CommonName)
	assert.WithinDuration(t, now.Add(localCAValidity), caCert.NotAfter, time.Hour)

	serverCert, _, err := loadECKeyPair(tr.CertFile, tr.KeyFile)
	require.NoError(t, err)
	assert.WithinDuration(t, now.Add(localServerValidity), serverCert.NotAfter, time.Hour)
	for _, want := range []string{"localhost", "extra.example"} {
		assert.True(t, certCoversSAN(serverCert, want), "SAN %s present", want)
	}
	for _, want := range []string{"127.0.0.1", "::1"} {
		assert.True(t, certCoversSAN(serverCert, want), "SAN %s present", want)
	}

	// the server leaf verifies against the CA
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	_, err = serverCert.Verify(x509.VerifyOptions{DNSName: "localhost", Roots: pool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})
	require.NoError(t, err, "the server certificate verifies against the CA")

	// key files are 0600; the dir and certs are not required to be
	if runtime.GOOS != "windows" {
		for _, p := range []string{filepath.Join(LocalTLSDir(dir), localCAKeyFile), filepath.Join(LocalTLSDir(dir), localServerKeyFile)} {
			st, err := os.Stat(p)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o600), st.Mode().Perm(), "%s is 0600", p)
		}
	}
}

func TestLocalTLSReusedOnSecondStart(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	full := localServerSANs(nil)

	_, changed, err := autoTLS(dir, full, nil, now)
	require.NoError(t, err)
	require.True(t, changed)
	caBefore, err := os.ReadFile(filepath.Join(LocalTLSDir(dir), localCACertFile))
	require.NoError(t, err)
	serverBefore, err := os.ReadFile(filepath.Join(LocalTLSDir(dir), localServerCertFile))
	require.NoError(t, err)

	// A later start, shortly after: both files are reused as is.
	tr, changed, err := autoTLS(dir, full, nil, now.Add(24*time.Hour))
	require.NoError(t, err)
	assert.False(t, changed, "nothing regenerated on a plain restart")
	assert.True(t, tr.TLS)
	caAfter, err := os.ReadFile(filepath.Join(LocalTLSDir(dir), localCACertFile))
	require.NoError(t, err)
	serverAfter, err := os.ReadFile(filepath.Join(LocalTLSDir(dir), localServerCertFile))
	require.NoError(t, err)
	assert.Equal(t, caBefore, caAfter, "the CA is never rotated by a later start")
	assert.Equal(t, serverBefore, serverAfter, "the server cert is reused when still fresh and covering")
}

func TestLocalTLSRegeneratesOnNewSAN(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	_, _, err := autoTLS(dir, localServerSANs(nil), nil, now)
	require.NoError(t, err)
	caBefore, err := os.ReadFile(filepath.Join(LocalTLSDir(dir), localCACertFile))
	require.NoError(t, err)

	// A new --tls-san value the current certificate does not cover forces
	// a regeneration of the server leaf, but never the CA.
	tr, changed, err := autoTLS(dir, localServerSANs([]string{"new.example"}), []string{"new.example"}, now.Add(time.Hour))
	require.NoError(t, err)
	assert.True(t, changed, "an uncovered SAN forces regeneration")
	serverCert, _, err := loadECKeyPair(tr.CertFile, tr.KeyFile)
	require.NoError(t, err)
	assert.True(t, certCoversSAN(serverCert, "new.example"))

	caAfter, err := os.ReadFile(filepath.Join(LocalTLSDir(dir), localCACertFile))
	require.NoError(t, err)
	assert.Equal(t, caBefore, caAfter, "the CA is untouched by a server-cert regeneration")
}

func TestLocalTLSRegeneratesNearExpiry(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	full := localServerSANs(nil)

	_, _, err := autoTLS(dir, full, nil, now)
	require.NoError(t, err)
	serverBefore, err := os.ReadFile(filepath.Join(LocalTLSDir(dir), localServerCertFile))
	require.NoError(t, err)

	// Just outside the 30-day renewal window: still the same certificate.
	_, changed, err := autoTLS(dir, full, nil, now.Add(localServerValidity-localServerRenewWindow-24*time.Hour))
	require.NoError(t, err)
	assert.False(t, changed, "not yet within the renewal window")

	// Inside the 30-day renewal window: regenerated.
	tr, changed, err := autoTLS(dir, full, nil, now.Add(localServerValidity-localServerRenewWindow+24*time.Hour))
	require.NoError(t, err)
	assert.True(t, changed, "within 30 days of expiry: regenerated")
	serverAfter, err := os.ReadFile(filepath.Join(LocalTLSDir(dir), localServerCertFile))
	require.NoError(t, err)
	assert.NotEqual(t, serverBefore, serverAfter)
	assert.True(t, tr.TLS)
}

func TestRequiredSANCoverageAndListenHost(t *testing.T) {
	assert.Empty(t, listenHostForSANs("127.0.0.1:8080"), "loopback is always already covered")
	assert.Empty(t, listenHostForSANs(":8787"), "an unspecified host is every interface")
	assert.Empty(t, listenHostForSANs("localhost:8080"))
	assert.Equal(t, "arbor.example.internal", listenHostForSANs("arbor.example.internal:8787"))
	assert.Equal(t, "10.0.0.5", listenHostForSANs("10.0.0.5:8787"))

	assert.ElementsMatch(t, []string{"arbor.example.internal", "extra.example"},
		requiredSANCoverage("arbor.example.internal:8787", []string{"extra.example"}))
	assert.ElementsMatch(t, []string{"extra.example"}, requiredSANCoverage("127.0.0.1:8080", []string{"extra.example"}))
}

func TestLocalServerSANsIncludesDefaultsAndExtrasDeduplicated(t *testing.T) {
	hostname, _ := os.Hostname()
	sans := localServerSANs([]string{"EXTRA.example", "localhost"})
	assert.Contains(t, sans, "localhost")
	assert.Contains(t, sans, "127.0.0.1")
	assert.Contains(t, sans, "::1")
	assert.Contains(t, sans, hostname)
	assert.Contains(t, sans, "EXTRA.example")
	seen := map[string]int{}
	for _, s := range sans {
		seen[s]++
	}
	assert.LessOrEqual(t, seen["localhost"], 1, "localhost named twice is deduplicated")
}
