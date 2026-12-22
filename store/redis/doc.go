// Package redis implements domain ephemeral abstractions on Redis-compatible stores. Production targets MemoryDB in cluster mode, so every per-session key carries a {session_id} hash tag.
package redis
