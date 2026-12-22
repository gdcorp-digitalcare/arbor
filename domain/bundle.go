package domain

import (
	"crypto/sha256"
	"encoding/hex"
)

// DefinitionURN formats the identifier stamped on agents and telemetry:
// "app:name:version", version the session's release ("" for none).
func DefinitionURN(app, name string, version string) string {
	return app + ":" + name + ":" + version
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// BundleHash is the one content hash of a bundle: sha256 over the manifest
// bytes followed by the artifact bytes, hex encoded. The builder writes it,
// the publisher verifies and stores it, the loader reports it.
func BundleHash(manifest, artifact []byte) string {
	sum := sha256.New()
	sum.Write(manifest)
	sum.Write(artifact)
	return hex.EncodeToString(sum.Sum(nil))
}
