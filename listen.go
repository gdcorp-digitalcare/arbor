package arbor

import (
	"crypto/tls"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Transport is how the node answers: TLS whenever a certificate is at hand,
// plain HTTP only on loopback, or off loopback when the operator said so
// in as many words (--insecure-http). Development certificates come from
// mkcert into certs/ (gitignored) and are found there without flags, or
// from --tls auto's own local CA (localtls.go) under the data dir.
type Transport struct {
	TLS      bool
	CertFile string
	KeyFile  string
	// CAFile is set under --tls auto: the local CA that signed CertFile,
	// which client commands trust automatically (LocalCAPath).
	CAFile string
}

// DefaultCertFiles are where a development certificate is looked for when
// no --tls-cert/--tls-key is given: `mkcert -cert-file certs/localhost.pem
// -key-file certs/localhost-key.pem localhost 127.0.0.1 ::1`.
var DefaultCertFiles = [2]string{filepath.Join("certs", "localhost.pem"), filepath.Join("certs", "localhost-key.pem")}

// transportFor decides the transport from the config and the files present.
// cfg.TLS selects the mode: "auto" generates and maintains a local CA and
// server certificate under the data dir (localtls.go); "off" allows plain
// HTTP off loopback only together with --insecure-http; empty is today's
// behavior below (explicit --tls-cert/--tls-key, the certs/ mkcert
// default, or the loopback/--insecure-http guard).
func transportFor(cfg Config, exists func(string) bool) (Transport, error) {
	switch cfg.TLS {
	case "auto":
		if cfg.TLSCert != "" || cfg.TLSKey != "" {
			return Transport{}, domain.Invalid("tls auto and explicit certificate flags conflict",
				domain.FieldDetail("tls", "conflict", "--tls auto generates its own certificate; drop --tls-cert/--tls-key or --tls"))
		}
		tr, _, err := autoTLS(cfg.dataDir(), localServerSANs(cfg.TLSSAN), requiredSANCoverage(cfg.Listen, cfg.TLSSAN), time.Now())
		if err != nil {
			return Transport{}, err
		}
		printLocalTLSTrust(os.Stderr, tr.CAFile)
		return tr, nil
	case "off":
		if !isLoopback(cfg.Listen) && !cfg.InsecureHTTP {
			return Transport{}, domain.Invalid("plain HTTP off loopback", domain.FieldDetail("listen", "insecure",
				"listening on "+cfg.Listen+" without TLS: --tls off needs --insecure-http too, off loopback"))
		}
		return Transport{}, nil
	case "":
		// falls through to today's behavior below
	default:
		return Transport{}, domain.Invalid("unknown --tls", domain.FieldDetail("tls", "enum", cfg.TLS+" (auto | off | empty)"))
	}

	cert, key := cfg.TLSCert, cfg.TLSKey
	if cert == "" && key == "" && exists(DefaultCertFiles[0]) && exists(DefaultCertFiles[1]) {
		cert, key = DefaultCertFiles[0], DefaultCertFiles[1]
	}
	switch {
	case cert != "" && key != "":
		return Transport{TLS: true, CertFile: cert, KeyFile: key}, nil
	case cert != "" || key != "":
		return Transport{}, domain.Invalid("tls needs both a certificate and a key", domain.FieldDetail("tls", "required", "give --tls-cert and --tls-key together"))
	}
	if !isLoopback(cfg.Listen) && !cfg.InsecureHTTP {
		return Transport{}, domain.Invalid("plain HTTP off loopback", domain.FieldDetail("listen", "insecure",
			"listening on "+cfg.Listen+" without TLS: give --tls-cert/--tls-key (or drop mkcert files in certs/), or say --insecure-http"))
	}
	return Transport{}, nil
}

// isLoopback says whether a listen address binds only the local host.
func isLoopback(listen string) bool {
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		host = listen
	}
	host = strings.Trim(host, "[]")
	if host == "" || host == "localhost" {
		return host == "localhost"
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func fileExists(p string) bool { st, err := os.Stat(p); return err == nil && !st.IsDir() }

// tlsConfig is the server's TLS setup: modern minimum, HTTP/2 negotiated
// (one connection carries every SSE follow a page opens).
func tlsConfig() *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"}}
}
