package memory

import (
	"regexp"
	"strings"
)

// Memory hygiene (model.md §9) for what a model remembers: a short
// snake_case key, a short text, never a secret, never an echo of the
// conversation (the loop hands remember the last message as its
// "_conversation" argument; a declared note is the app's and is not held to
// it). A behavior's own writes (methods) and operators' are not held to it.

const (
	// MaxFactChars bounds the text a model remembers under an undeclared
	// key: anything longer belongs in an artifact.
	MaxFactChars = 400
	// MaxFactKeyChars bounds an undeclared key a model remembers.
	MaxFactKeyChars = 48
)

// factKeyRE is a remembered key, normalized: lowercase letters, digits and
// underscores.
var factKeyRE = regexp.MustCompile(`^[a-z0-9_]+$`)

// NormalizeKey lowercases a key a model gave and strips a "fact:" prefix
// (the working-memory index's old spelling), so remember("Fact:Pet") and
// recall("pet") meet.
func NormalizeKey(key string) string {
	key = strings.TrimSpace(key)
	if k, ok := strings.CutPrefix(strings.ToLower(key), "fact:"); ok {
		return k
	}
	return key
}

// secret-looking values a remembered note must never carry: API keys and
// tokens, long base64/hex runs, credit-card-like digit runs (Luhn).
var (
	reAPIKeyLike = regexp.MustCompile(`\bsk-[A-Za-z0-9]{10,}\b`)
	reAWSKeyLike = regexp.MustCompile(`\bAKIA[0-9A-Z]{16,}\b`)
	reLongHex    = regexp.MustCompile(`\b[0-9a-fA-F]{32,}\b`)
	reLongBase64 = regexp.MustCompile(`\b[A-Za-z0-9+/]{32,}={0,2}\b`)
	reCardDigits = regexp.MustCompile(`[0-9][0-9 -]{11,21}[0-9]`)
)

func luhnValid(digits string) bool {
	sum, double := 0, false
	for i := len(digits) - 1; i >= 0; i-- {
		d := int(digits[i] - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return len(digits) > 0 && sum%10 == 0
}

// LooksLikeSecret reports whether text looks like a credential or a card
// number. It reads what is remembered, never the key it is remembered
// under: a name such as secret_plan or password_hint is the writer's word
// for a note, not a credential (seed 13, 2026-11-05).
func LooksLikeSecret(text string) bool {
	if reAPIKeyLike.MatchString(text) || reAWSKeyLike.MatchString(text) || reLongHex.MatchString(text) || reLongBase64.MatchString(text) {
		return true
	}
	for _, m := range reCardDigits.FindAllString(text, -1) {
		digits := strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, m)
		if len(digits) >= 13 && len(digits) <= 19 && luhnValid(digits) {
			return true
		}
	}
	return false
}

// hygiene is why a model may not remember text under key, or "": an
// undeclared key is short snake_case and its text short; no text looks
// like a credential or a card number, whatever its key.
func hygiene(key, text string, declared bool) string {
	switch {
	case !declared && (!factKeyRE.MatchString(key) || len(key) > MaxFactKeyChars):
		return "use a short snake_case key (lowercase letters, digits, underscores, at most 48 characters)"
	case strings.TrimSpace(text) == "":
		return "text is required"
	case !declared && len(text) > MaxFactChars:
		return "keep what you remember short; store long material with a tool result"
	case LooksLikeSecret(text):
		return "never remember credentials or card numbers"
	}
	return ""
}

// echoThreshold is how much of a remembered text's normalized form must
// show up as one run of the last message for remember to refuse it.
const echoThreshold = 0.8

var reNonAlphaNum = regexp.MustCompile(`[^a-z0-9]+`)

func normalizeForEcho(s string) string {
	return strings.TrimSpace(reNonAlphaNum.ReplaceAllString(strings.ToLower(s), " "))
}

func longestCommonSubstring(a, b string) int {
	if a == "" || b == "" {
		return 0
	}
	prev := make([]int, len(b)+1)
	best := 0
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		for j := 1; j <= len(b); j++ {
			if a[i-1] == b[j-1] {
				cur[j] = prev[j-1] + 1
				if cur[j] > best {
					best = cur[j]
				}
			}
		}
		prev = cur
	}
	return best
}

// EchoesConversation reports whether text is a near-copy of message: at
// least 80% of its normalized form is one run also found in message's.
func EchoesConversation(text, message string) bool {
	nf, nm := normalizeForEcho(text), normalizeForEcho(message)
	if nf == "" || nm == "" {
		return false
	}
	return float64(longestCommonSubstring(nf, nm)) >= echoThreshold*float64(len(nf))
}
