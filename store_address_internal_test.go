package arbor

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Where each store is, as the node's reflection names it: host and
// database (or the file, the bucket), never a user or a password.
func TestStoreAddressesNameNoCredential(t *testing.T) {
	for in, want := range map[string]string{
		"postgres://arbor:s3cret@db.internal:5432/arbor?sslmode=require": "db.internal:5432/arbor",
		"postgresql://db.internal/arbor":                                 "db.internal/arbor",
		"sqlite:/var/lib/arbor/arbor.db":                                 "/var/lib/arbor/arbor.db",
		"memory":                                                         "",
		"redis:cache.internal:6379":                                      "cache.internal:6379",
		"redis:redis://default:pw@cache.internal:6380/2":                 "cache.internal:6380/2",
		"s3://blobs/arbor":                                               "s3://blobs/arbor",
	} {
		assert.Equal(t, want, storeAddress(in), in)
	}
}

// The addresses of the stores a config opens, by kind: a SQLite node's
// file and its artifacts beside it; a cluster's database and cache without
// their credentials, and its bucket.
func TestStoreAddressesOfAConfig(t *testing.T) {
	assert.Equal(t, map[string]string{"coordination": "/srv/arbor/arbor.db", "ephemeral": "", "artifact": "/srv/arbor/artifacts"},
		Config{Store: "sqlite", DataDir: "/srv/arbor"}.storeAddresses())
	assert.Equal(t, map[string]string{"coordination": "db:5432/arbor", "ephemeral": "cache:6379", "artifact": "s3://blobs/arbor"},
		Config{PostgresURL: "postgres://u:p@db:5432/arbor", RedisAddr: "cache:6379", Artifacts: "s3://blobs/arbor"}.storeAddresses())
}
