package domain

// CheckMessageID refuses a message with no id: the id is the key an insert
// is idempotent on, so an empty one would be a key shared by every message
// that has none. Every store's InsertMessage calls it first, so the three
// answer alike (req.invalid.params, field id) and write nothing.
func CheckMessageID(m Message) error {
	if m.ID == "" {
		return Invalid("a message has an id: it is the key a repeated insert is answered by",
			FieldDetail("id", "required", "the message's id, never empty"))
	}
	return nil
}
