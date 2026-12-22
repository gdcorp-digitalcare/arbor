package domain

import "fmt"

// CodeIdempotencyKey refuses a keyed write whose key already names another
// write: the first one with this key landed with another body (a message
// posted under a key with other content than the one stored under it).
// Not retryable: the key belongs to the first write, and a retry of the
// second could never be told from a new one. Detail field Idempotency-Key.
const CodeIdempotencyKey = "conflict.idempotency_key"

// IdempotencyKeyHeader is the request header a caller's write carries its
// key in (docs/model.md §7.2, "A key on a post"): the one name every keyed
// route reads.
const IdempotencyKeyHeader = "Idempotency-Key"

// MaxIdempotencyKey is the longest key, in characters.
const MaxIdempotencyKey = 256

// CheckIdempotencyKey is the key a request's Idempotency-Key header values
// carry: "" when the header is absent (no key, no promise), the key when
// it is one to MaxIdempotencyKey visible ASCII characters (no space, no
// control character), req.invalid.params with the detail field
// Idempotency-Key otherwise (an empty value or a second header included).
// One function for every route that reads the header: the edge's own and
// the resource modules' (which cannot import the edge).
func CheckIdempotencyKey(values []string) (string, error) {
	if len(values) == 0 {
		return "", nil
	}
	bad := func(why string) error {
		return Invalid("Idempotency-Key is invalid", FieldDetail(IdempotencyKeyHeader, "format", why))
	}
	if len(values) > 1 {
		return "", bad("send the header once")
	}
	key := values[0]
	if key == "" || len(key) > MaxIdempotencyKey {
		return "", bad(fmt.Sprintf("a key is 1 to %d visible ASCII characters", MaxIdempotencyKey))
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x21 || key[i] > 0x7e {
			return "", bad(fmt.Sprintf("a key is 1 to %d visible ASCII characters", MaxIdempotencyKey))
		}
	}
	return key, nil
}

// ErrIdempotencyKey is CodeIdempotencyKey's refusal: the key was used by a
// write with another body. It carries no key: the caller knows what it sent,
// and details travel.
func ErrIdempotencyKey() *Error {
	return Conflict(CodeIdempotencyKey, "this Idempotency-Key was used by another request with a different body").
		WithDetails(Detail{Field: IdempotencyKeyHeader, Code: "reused", Message: "send a new key for a different request, or the same body again"}).
		WithRetryable(false)
}

// ErrIdempotencyKeyExpired refuses a repeat under a key that answered an
// anonymous open (a bearer secret for ten minutes) after its window: the
// detail code is expired, and nothing is handed over or opened.
func ErrIdempotencyKeyExpired() *Error {
	return Conflict(CodeIdempotencyKey, "this Idempotency-Key no longer answers: an anonymous open's key holds for ten minutes").
		WithDetails(Detail{Field: IdempotencyKeyHeader, Code: "expired", Message: "open a new session with a new key"}).
		WithRetryable(false)
}
