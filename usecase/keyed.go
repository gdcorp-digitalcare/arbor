package usecase

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// A write under a key (domain.IdempotencyKeyHeader, docs/model.md §7.2 "A
// key on a post"): the key's one meaning is "this is the same write as the
// one before", so what a key names is derived, never stored beside it. A
// message's id is the hash of the caller of record, the actor it is for and
// the key; a session's external id the hash of the caller of record, the
// address it opens at and the key. The store's insert is idempotent on the
// id, and a retry lands on the first attempt's row.

const (
	// KeyedMessagePrefix is the recognisable start of a keyed message's id.
	KeyedMessagePrefix = "key:"
	// KeyedExternalPrefix starts the external id a keyed open derives: a
	// caller's own external id never starts with it (req.invalid.params,
	// field external_id), so a derived one is never a caller's.
	KeyedExternalPrefix = "key:"
)

// AnonymousKeyWindow is how long a key answers an anonymous caller: the
// session token a repeat of an anonymous open is handed is the first
// caller's own, so the key is a bearer secret and holds for ten minutes
// (by the session's created time, on the injected clock). After it the repeat
// is conflict.idempotency_key, detail code expired.
const AnonymousKeyWindow = 10 * time.Minute

// AnonymousKeyFloor is the shortest key an anonymous open takes: it
// derives the session an unguessable key hands a token for.
const AnonymousKeyFloor = 32

// recordOf is the caller of record a key is the caller's own under: the
// identity's subject (the person, when a service acts for them) and the
// subject of the service that acted for them, so "S for P" differs from
// "S" alone and from "P" alone; for an anonymous caller (whose subject is
// the same for everyone) the participant id as well, when it has one.
func recordOf(id domain.Identity, participant string) []string {
	rec := []string{id.Subject, ""}
	if id.Actor != nil {
		rec[1] = id.Actor.Subject
	}
	if id.IsAnonymous() {
		rec = append(rec, participant)
	}
	return rec
}

// keyedHash is the digest of parts, each length-prefixed so no two lists
// of parts share a spelling.
func keyedHash(parts ...string) string {
	h := sha256.New()
	var n [4]byte
	for _, p := range parts {
		binary.BigEndian.PutUint32(n[:], uint32(len(p)))
		h.Write(n[:])
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// KeyedMessageID is the id of the message a post under key lands as, for
// the caller c (as resolved against the session) posting to agentID.
func KeyedMessageID(c domain.Caller, agentID, key string) string {
	var pid string
	if c.Participant != nil {
		pid = c.Participant.ID
	}
	parts := append([]string{"message"}, recordOf(c.Identity, pid)...)
	return KeyedMessagePrefix + keyedHash(append(parts, agentID, key)...)
}

// KeyedExternalID is the external id a keyed open derives: the caller of
// record, the address (app, ingress or revision, partition, root) and the
// key.
func KeyedExternalID(id domain.Identity, app, ingress, revision, partition, root, key string) string {
	parts := append([]string{"open"}, recordOf(id, "")...)
	return KeyedExternalPrefix + keyedHash(append(parts, app, ingress, revision, partition, root, key)...)
}

// The prefixes of the external ids the node derives itself: a keyed open's
// (KeyedExternalPrefix), an A2A context's and a schedule's firing's
// (FiringKey). A caller's own external id never starts with one.
const (
	A2AExternalPrefix      = "a2a:"
	ScheduleExternalPrefix = "schedule:"
)

// AnonymousExternalIDFloor is the shortest external id an anonymous caller
// gives: for them it is the only thing that identifies them once their
// session token (24 hours) has expired, so it is random and kept by the
// client, never a business key. The floor is on what the caller gave, never
// on an id the node derived.
const AnonymousExternalIDFloor = 32

var reservedExternalPrefixes = []string{KeyedExternalPrefix, A2AExternalPrefix, ScheduleExternalPrefix}

// WithNodeExternalID is the command with an external id the node itself
// derived (the A2A open's): the one way past the reserved prefixes and the
// floor. It is a method, not a field, so no body a caller sends reaches it.
func (c CreateSessionCmd) WithNodeExternalID(id string) CreateSessionCmd {
	c.ExternalID, c.nodeID = id, true
	return c
}

// refuseExternalID refuses an external id the caller gave that starts with a
// prefix the node derives its own under, and an anonymous caller's under the
// floor.
func refuseExternalID(identity domain.Identity, external string) error {
	if external == "" {
		return nil
	}
	for _, p := range reservedExternalPrefixes {
		if strings.HasPrefix(external, p) {
			return domain.Invalid("external_id may not start with "+p,
				domain.FieldDetail("external_id", "reserved", "ids starting with "+strings.Join(reservedExternalPrefixes, ", ")+" are the ones Arbor derives itself"))
		}
	}
	if identity.IsAnonymous() && len(external) < AnonymousExternalIDFloor {
		return domain.Invalid("an anonymous open takes an external_id of at least 32 characters",
			domain.FieldDetail("external_id", "too_short", "for an anonymous caller the external_id is the only thing that identifies them once their token expires: mint it randomly (a UUID), keep it on the client, at least 32 characters, never a ticket number or other business key"))
	}
	return nil
}
