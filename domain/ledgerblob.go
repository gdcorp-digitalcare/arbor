package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// BlobRef is the content address of a ledger blob (model.md §2.12 "Fork"):
// the SHA-256 of the bytes as stored, in lower-case hex; "" for none (nil
// or empty bytes are no blob). A step's entries and an outbox row's
// payload are stored once per distinct content, in the kernel's
// ledger_blob table, and the rows name them by it, so a fork copies the
// rows and shares the bytes. No canonicalization: two spellings of one
// JSON value are two blobs.
func BlobRef(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
