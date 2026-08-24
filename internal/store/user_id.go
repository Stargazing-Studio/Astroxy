package store

import (
	"crypto/sha1"
	"encoding/hex"
	"strings"
)

// UserID returns a stable hex SHA-1 id for a user keyed by username. Mirrors
// SourceID so user CRUD is idempotent: re-creating the same username yields the
// same id. The seed admin (cmd/astroxy main.go seedUsers) uses the literal id
// "admin"; any user created through the API gets a hashed id, so the two never
// collide. Username uniqueness is enforced separately at the store layer
// (ErrUsernameTaken), so id collisions are impossible in practice.
func UserID(username string) string {
	key := strings.ToLower(strings.TrimSpace(username))
	sum := sha1.Sum([]byte(key))
	return hex.EncodeToString(sum[:])
}
