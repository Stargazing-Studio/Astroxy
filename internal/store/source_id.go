package store

import (
	"crypto/sha1"
	"encoding/hex"
	"strings"
)

// SourceID returns a stable hex SHA-1 id for a source keyed by its name and
// url. Re-adding the same (name, url) source yields the same id so CRUD is
// idempotent.
func SourceID(name, url string) string {
	key := strings.ToLower(strings.TrimSpace(name)) + "|" + strings.TrimSpace(url)
	sum := sha1.Sum([]byte(key))
	return hex.EncodeToString(sum[:])
}
