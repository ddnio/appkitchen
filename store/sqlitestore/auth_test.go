package sqlitestore

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"appkitchen/engine"
)

func TestPBKDF2KnownVectorAndHashVerify(t *testing.T) {
	// Standard PBKDF2-HMAC-SHA256 test vector: password="password", salt="salt", c=1, dkLen=32.
	dk := pbkdf2SHA256([]byte("password"), []byte("salt"), 1, 32)
	const want1 = "120fb6cffcf8b32c43e7225256c4f837a86548c92ccc35480805987cb70be17b"
	if got := hex.EncodeToString(dk); got != want1 {
		t.Fatalf("pbkdf2(c=1) = %s, want %s", got, want1)
	}
	// Standard PBKDF2-HMAC-SHA256 test vector: password="password", salt="salt", c=4096, dkLen=32.
	dk4096 := pbkdf2SHA256([]byte("password"), []byte("salt"), 4096, 32)
	const want4096 = "c5e478d59288c841aa530db6845c4c8d962893a001ce4e11a4963873aa98134a"
	if got := hex.EncodeToString(dk4096); got != want4096 {
		t.Fatalf("pbkdf2(c=4096) = %s, want %s", got, want4096)
	}

	h1, err := HashPassword("s3cret-pass!")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	h2, err := HashPassword("s3cret-pass!")
	if err != nil {
		t.Fatalf("HashPassword second: %v", err)
	}
	if h1 == h2 {
		t.Fatalf("expected unique salts for identical passwords")
	}
	formatRe := regexp.MustCompile(`^pbkdf2_sha256\$210000\$[0-9a-f]{32}\$[0-9a-f]{64}$`)
	if !formatRe.MatchString(h1) {
		t.Fatalf("unexpected hash format: %q", h1)
	}
	if !VerifyPassword("s3cret-pass!", h1) {
		t.Fatal("VerifyPassword rejected valid password")
	}
	if VerifyPassword("wrong-pass!", h1) {
		t.Fatal("VerifyPassword accepted wrong password")
	}
	for _, bad := range []string{
		"",
		"plain$210000$abcd$ef01",
		"pbkdf2_sha256$100$00112233445566778899aabbccddeeff$00112233445566778899aabbccddeeff",
		"pbkdf2_sha256$210000$nothex$00112233445566778899aabbccddeeff",
		"pbkdf2_sha256$210000$00112233$00112233445566778899aabbccddeeff",
	} {
		if VerifyPassword("s3cret-pass!", bad) {
			t.Fatalf("VerifyPassword accepted malformed hash %q", bad)
		}
	}
}

func TestUsersSessionsAndClaimGuestProjects(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	hash, err := HashPassword("strong-pass-123")
	if err != nil {
		t.Fatal(err)
	}
	user, err := store.CreateUser("  Alice@Example.COM ", "Alice", hash)
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if !regexp.MustCompile(`^usr_[0-9a-f]{12}$`).MatchString(user.ID) {
		t.Fatalf("unexpected user id %q", user.ID)
	}
	if user.Email != "alice@example.com" || user.Name != "Alice" || user.CreatedAt.IsZero() {
		t.Fatalf("unexpected user: %+v", user)
	}

	// Duplicate email (case-insensitive) fails with ErrEmailTaken.
	if _, err := store.CreateUser("alice@example.com", "Alice2", hash); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("duplicate email err = %v, want ErrEmailTaken", err)
	}

	byEmail, err := store.UserByEmail("ALICE@example.com")
	if err != nil || byEmail.ID != user.ID || byEmail.PasswordHash != hash {
		t.Fatalf("UserByEmail: %+v, %v", byEmail, err)
	}
	byID, err := store.UserByID(user.ID)
	if err != nil || byID.Email != user.Email || byID.Name != user.Name {
		t.Fatalf("UserByID: %+v, %v", byID, err)
	}
	if _, err := store.UserByEmail("nobody@example.com"); !errors.Is(err, engine.ErrNotFound) {
		t.Fatalf("missing UserByEmail err = %v, want ErrNotFound", err)
	}
	if _, err := store.UserByID("usr_000000000000"); !errors.Is(err, engine.ErrNotFound) {
		t.Fatalf("missing UserByID err = %v, want ErrNotFound", err)
	}

	// Session creation stores only sha256(rawToken).
	rawToken, err := store.CreateSession(user.ID, time.Hour)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if len(rawToken) != 64 {
		t.Fatalf("expected 64-char hex raw token, got len %d", len(rawToken))
	}
	var storedHash string
	if err := store.db.QueryRow("SELECT token_hash FROM sessions WHERE user_id = ?", user.ID).Scan(&storedHash); err != nil {
		t.Fatalf("query sessions: %v", err)
	}
	sum := sha256.Sum256([]byte(rawToken))
	wantHash := hex.EncodeToString(sum[:])
	if storedHash != wantHash || storedHash == rawToken {
		t.Fatalf("session token_hash = %q, want sha256 %q", storedHash, wantHash)
	}

	gotUser, err := store.SessionUser(rawToken)
	if err != nil || gotUser.ID != user.ID {
		t.Fatalf("SessionUser: %+v, %v", gotUser, err)
	}

	// DeleteSession revokes access and is idempotent.
	if err := store.DeleteSession(rawToken); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if _, err := store.SessionUser(rawToken); !errors.Is(err, engine.ErrNotFound) {
		t.Fatalf("deleted SessionUser err = %v, want ErrNotFound", err)
	}
	if err := store.DeleteSession(rawToken); err != nil {
		t.Fatalf("idempotent DeleteSession: %v", err)
	}

	// Expired session is rejected AND removed from sessions table.
	expiredToken, err := store.CreateSession(user.ID, -time.Second)
	if err != nil {
		t.Fatalf("CreateSession expired: %v", err)
	}
	if _, err := store.SessionUser(expiredToken); !errors.Is(err, engine.ErrNotFound) {
		t.Fatalf("expired SessionUser err = %v, want ErrNotFound", err)
	}
	var remaining int
	if err := store.db.QueryRow("SELECT COUNT(*) FROM sessions WHERE token_hash = ?", hashSessionToken(expiredToken)).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 0 {
		t.Fatalf("expired session row was not deleted (count=%d)", remaining)
	}

	// Guest project count & claim.
	guest := "own_guest123456"
	other := "own_other999999"
	otherUser := "usr_abcdef123456"
	p1, err := store.CreateOwnedProject(guest, "游客应用 1")
	if err != nil {
		t.Fatal(err)
	}
	p2, err := store.CreateOwnedProject(guest, "游客应用 2")
	if err != nil {
		t.Fatal(err)
	}
	pOther, err := store.CreateOwnedProject(other, "别人游客应用")
	if err != nil {
		t.Fatal(err)
	}
	pUser, err := store.CreateOwnedProject(otherUser, "别的用户应用")
	if err != nil {
		t.Fatal(err)
	}

	cnt, err := store.CountOwnerProjects(guest)
	if err != nil || cnt != 2 {
		t.Fatalf("CountOwnerProjects(%q) = %d, %v", guest, cnt, err)
	}
	// Reject non-own_ prefixes strictly.
	for _, bad := range []string{"", "alice", "own_", otherUser} {
		if _, err := store.ClaimGuestProjects(bad, user.ID); !errors.Is(err, ErrInvalidGuestID) {
			t.Fatalf("ClaimGuestProjects(%q) err = %v, want ErrInvalidGuestID", bad, err)
		}
	}
	// Verify otherUser's project was untouched.
	projUser, err := store.Project(pUser)
	if err != nil || projUser.Owner != otherUser {
		t.Fatalf("other user project modified: %+v, %v", projUser, err)
	}

	claimed, err := store.ClaimGuestProjects(guest, user.ID)
	if err != nil || claimed != 2 {
		t.Fatalf("ClaimGuestProjects = %d, %v, want 2", claimed, err)
	}
	for _, pid := range []string{p1, p2} {
		pr, err := store.Project(pid)
		if err != nil || pr.Owner != user.ID {
			t.Fatalf("claimed project %s owner = %q, want %q", pid, pr.Owner, user.ID)
		}
	}
	if pr, err := store.Project(pOther); err != nil || pr.Owner != other {
		t.Fatalf("unrelated guest project changed: %+v, %v", pr, err)
	}
	if cnt, err := store.CountOwnerProjects(guest); err != nil || cnt != 0 {
		t.Fatalf("guest remaining count = %d, %v", cnt, err)
	}
	// Claiming again is idempotent and returns 0.
	if claimedAgain, err := store.ClaimGuestProjects(guest, user.ID); err != nil || claimedAgain != 0 {
		t.Fatalf("re-claim = %d, %v, want 0", claimedAgain, err)
	}
}

func TestMigrateAuthTablesIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an older database with projects only and no users/sessions tables.
	if _, err := raw.Exec(`CREATE TABLE projects (
		id TEXT PRIMARY KEY, owner TEXT NOT NULL, name TEXT NOT NULL,
		publish_slug TEXT UNIQUE, published_version_n INTEGER NOT NULL DEFAULT 0,
		clarify_used INTEGER NOT NULL DEFAULT 0, pending_clarify_json TEXT NOT NULL DEFAULT 'null',
		created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := Open(path)
	if err != nil {
		t.Fatalf("Open legacy db: %v", err)
	}
	defer store.Close()

	// Running migrate a second time is also idempotent.
	if err := store.transact(migrate); err != nil {
		t.Fatalf("second migrate: %v", err)
	}

	u, err := store.CreateUser("legacy@example.com", "Legacy", "pbkdf2_sha256$210000$00112233445566778899aabbccddeeff$00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff")
	if err != nil || !strings.HasPrefix(u.ID, "usr_") {
		t.Fatalf("CreateUser after migration: %+v, %v", u, err)
	}

	// Verify idx_sessions_expires exists after migration.
	var idxName string
	if err := store.db.QueryRow("SELECT name FROM sqlite_master WHERE type='index' AND name='idx_sessions_expires'").Scan(&idxName); err != nil || idxName != "idx_sessions_expires" {
		t.Fatalf("missing idx_sessions_expires: %q, %v", idxName, err)
	}
}

func TestAtomicRegisterWithSessionAndExpiredSessionPurge(t *testing.T) {
	store, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	hash, err := HashPassword("strong-pass-123")
	if err != nil {
		t.Fatal(err)
	}

	// Prepare guest projects and verify atomic RegisterWithSession creates user, claims projects, and issues a valid session.
	guest := "own_atomicguest12"
	p1, err := store.CreateOwnedProject(guest, "原子认领1")
	if err != nil {
		t.Fatal(err)
	}
	p2, err := store.CreateOwnedProject(guest, "原子认领2")
	if err != nil {
		t.Fatal(err)
	}

	user, tok, claimed, err := store.RegisterWithSession("atomic@example.com", "Atomic", hash, guest, true, time.Hour)
	if err != nil {
		t.Fatalf("RegisterWithSession: %v", err)
	}
	if !strings.HasPrefix(user.ID, "usr_") || claimed != 2 || len(tok) != 64 {
		t.Fatalf("unexpected RegisterWithSession result: user=%+v claimed=%d tokLen=%d", user, claimed, len(tok))
	}
	gotUser, err := store.SessionUser(tok)
	if err != nil || gotUser.ID != user.ID {
		t.Fatalf("SessionUser after RegisterWithSession: %+v, %v", gotUser, err)
	}
	for _, pid := range []string{p1, p2} {
		pr, err := store.Project(pid)
		if err != nil || pr.Owner != user.ID {
			t.Fatalf("project %s owner = %q, want %q", pid, pr.Owner, user.ID)
		}
	}

	// Duplicate email fails atomically without claiming new guest projects or inserting extra sessions.
	guest2 := "own_atomicguest34"
	p3, err := store.CreateOwnedProject(guest2, "不应被认领")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := store.RegisterWithSession("ATOMIC@example.com", "Dup", hash, guest2, true, time.Hour); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("duplicate RegisterWithSession err = %v, want ErrEmailTaken", err)
	}
	if pr, err := store.Project(p3); err != nil || pr.Owner != guest2 {
		t.Fatalf("duplicate RegisterWithSession touched guest project: %+v, %v", pr, err)
	}
	var sessionCount int
	if err := store.db.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&sessionCount); err != nil || sessionCount != 1 {
		t.Fatalf("expected 1 session after failed duplicate register, got %d, %v", sessionCount, err)
	}

	// Opportunistic expiry cleanup: create an already-expired session, then create a fresh session and confirm the expired one is purged.
	if _, err := store.CreateSession(user.ID, -time.Second); err != nil {
		t.Fatalf("CreateSession expired: %v", err)
	}
	if err := store.db.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&sessionCount); err != nil || sessionCount != 2 {
		t.Fatalf("expected 2 sessions before purge, got %d, %v", sessionCount, err)
	}
	freshTok, claimedLogin, err := store.CreateSessionWithClaim(user.ID, guest2, true, time.Hour)
	if err != nil || claimedLogin != 1 || len(freshTok) != 64 {
		t.Fatalf("CreateSessionWithClaim: tokLen=%d claimed=%d err=%v", len(freshTok), claimedLogin, err)
	}
	if err := store.db.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&sessionCount); err != nil || sessionCount != 2 {
		t.Fatalf("expected expired session purged (2 active sessions remaining), got %d, %v", sessionCount, err)
	}
}
