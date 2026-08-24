package store

import (
	"context"
	"errors"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Role is the RBAC capability tier a User is assigned. The tiers form a strict
// superset chain: admin ⊇ operator ⊇ viewer.
//
//   - admin:    full access, including user management (/api/users*), config
//               import/export, backup/restore.
//   - operator: read/write on nodes, sources, distribution, and config; no user
//               management, no backup/restore.
//   - viewer:   read-only across the console.
type Role string

const (
	// RoleAdmin is the unrestricted tier.
	RoleAdmin Role = "admin"
	// RoleOperator can run mutating operations on the operational surface but
	// cannot manage users or perform backup/restore.
	RoleOperator Role = "operator"
	// RoleViewer is read-only.
	RoleViewer Role = "viewer"
)

// ValidRole reports whether r is one of the recognized tiers. Unknown roles are
// treated as viewer at the enforcement layer, but a persisted record should
// never carry one — Validate rejects it on the import path.
func ValidRole(r Role) bool {
	switch r {
	case RoleAdmin, RoleOperator, RoleViewer:
		return true
	}
	return false
}

// ErrUserNotFound is returned by GetUser when no user has the given ID, and by
// GetUserByUsername when no user has the given username.
var ErrUserNotFound = errors.New("user not found")

// ErrUsernameTaken is returned by SaveUser when a second user with the same
// Username would collide with an existing one (usernames are unique).
var ErrUsernameTaken = errors.New("username already taken")

// User is a managed console account. PasswordHash is a bcrypt hash; the
// plaintext password is never stored. TotpSecret + TotpEnabled hold the 2FA
// state (C10); BackupCodes is the set of bcrypt-hashed one-time backup codes
// (plotted once at enable time). CreatedAt is immutable after creation.
type User struct {
	ID           string    `json:"id"`
	Username     string    `json:"username"`
	PasswordHash string    `json:"password_hash"`
	Role         Role      `json:"role"`
	TotpSecret   string    `json:"totp_secret,omitempty"`
	TotpEnabled  bool      `json:"totp_enabled"`
	BackupCodes  []string  `json:"backup_codes,omitempty"` // bcrypt hashes
	CreatedAt    time.Time `json:"created_at"`
	// PasswordChangedAt records when the password was last changed. It is
	// stamped by handleChangePassword and persisted (json round-trips) so it
	// is available for audit and future session-staleness checks; current
	// per-user session revocation is performed by InvalidateUserSessions
	// scanning by Username, not by comparing a session-stamped
	// PasswordChangedAt. Zero means "never changed / legacy record".
	PasswordChangedAt time.Time `json:"password_changed_at,omitempty"`
	// Disabled suspends a user without deleting them; a disabled user cannot
	// log in and their outstanding sessions are not honored (the login path
	// rejects them before issuing a token).
	Disabled bool `json:"disabled"`
}

// HashPassword returns a bcrypt hash of pw. The cost is the bcrypt.DefaultCost
// (10) — sufficient for an interactive login path that already rate-limits per
// IP, and fast enough that seeding the bootstrap admin at startup is not
// noticeable.
func HashPassword(pw string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(h), nil
}

// VerifyPassword reports whether pw matches the stored bcrypt hash. It is
// constant-time by construction (bcrypt.CompareHashAndPassword). A malformed
// hash yields a non-nil error which we treat as "no match" rather than panicing.
func VerifyPassword(hash, pw string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}

// HashBackupCode returns a bcrypt hash of a single backup code. Backup codes
// are one-time, so the slightly higher per-use verify cost is acceptable.
func HashBackupCode(code string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(code), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(h), nil
}

// VerifyBackupCode reports whether code matches any of the stored backup-code
// hashes. The matching hash index is returned so the caller can revoke it
// (one-time use); -1 means no match.
func VerifyBackupCode(codes []string, code string) int {
	for i, h := range codes {
		if bcrypt.CompareHashAndPassword([]byte(h), []byte(code)) == nil {
			return i
		}
	}
	return -1
}

// UserStore is the optional users CRUD surface. The concrete Store interface
// embeds it, so every store implementation must provide users CRUD. Tests
// that build a memStore get it for free.
type UserStore interface {
	SaveUser(ctx context.Context, u User) error
	GetUser(ctx context.Context, id string) (User, error)
	GetUserByUsername(ctx context.Context, username string) (User, error)
	ListUsers(ctx context.Context) ([]User, error)
	DeleteUser(ctx context.Context, id string) error
}
