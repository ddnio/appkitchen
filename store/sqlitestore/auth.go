package sqlitestore

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"appkitchen/engine"
)

const (
	pbkdf2Algorithm  = "pbkdf2_sha256"
	pbkdf2Iterations = 210_000
	pbkdf2SaltBytes  = 16
	pbkdf2KeyBytes   = 32
	pbkdf2MinIter    = 10_000
	pbkdf2MaxIter    = 5_000_000
	sessionRawBytes  = 32
	// Fixed-width UTC RFC3339Nano so SQLite lexical ordering matches chronological order.
	authTimeLayout = "2006-01-02T15:04:05.000000000Z"
)

var (
	ErrEmailTaken       = errors.New("该邮箱已被注册")
	ErrInvalidGuestID   = errors.New("无效的游客标识")
	ErrAccountDisabled  = errors.New("该账号已被禁用")
	ErrCredentialsStale = errors.New("邮箱或密码不正确")
)

type User struct {
	ID          string    `json:"id"`
	Email       string    `json:"email"`
	Name        string    `json:"name"`
	Role        string    `json:"role"`
	Status      string    `json:"status,omitempty"`
	DailyQuota  *int      `json:"daily_quota,omitempty"`
	LastLoginAt string    `json:"last_login_at,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

type UserWithPassword struct {
	User
	PasswordHash string
}

// pbkdf2SHA256 implements RFC 2898 PBKDF2 with HMAC-SHA256 using only the Go standard library.
func pbkdf2SHA256(password, salt []byte, iter, keyLen int) []byte {
	prf := hmac.New(sha256.New, password)
	hashLen := prf.Size()
	numBlocks := (keyLen + hashLen - 1) / hashLen

	var buf [4]byte
	dk := make([]byte, 0, numBlocks*hashLen)
	u := make([]byte, hashLen)
	for block := 1; block <= numBlocks; block++ {
		prf.Reset()
		prf.Write(salt)
		buf[0] = byte(block >> 24)
		buf[1] = byte(block >> 16)
		buf[2] = byte(block >> 8)
		buf[3] = byte(block)
		prf.Write(buf[:4])
		dk = prf.Sum(dk)
		t := dk[len(dk)-hashLen:]
		copy(u, t)

		for n := 2; n <= iter; n++ {
			prf.Reset()
			prf.Write(u)
			u = u[:0]
			u = prf.Sum(u)
			for x := range u {
				t[x] ^= u[x]
			}
		}
	}
	return dk[:keyLen]
}

// HashPassword hashes password with PBKDF2-HMAC-SHA256 (210,000 iterations, 16-byte CSPRNG salt, 32-byte key).
func HashPassword(password string) (string, error) {
	var salt [pbkdf2SaltBytes]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return "", err
	}
	key := pbkdf2SHA256([]byte(password), salt[:], pbkdf2Iterations, pbkdf2KeyBytes)
	return fmt.Sprintf("%s$%d$%s$%s",
		pbkdf2Algorithm,
		pbkdf2Iterations,
		hex.EncodeToString(salt[:]),
		hex.EncodeToString(key),
	), nil
}

// VerifyPassword verifies a plaintext password against a stored PBKDF2-HMAC-SHA256 hash in constant time.
func VerifyPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != pbkdf2Algorithm {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < pbkdf2MinIter || iter > pbkdf2MaxIter {
		return false
	}
	salt, err := hex.DecodeString(parts[2])
	if err != nil || len(salt) < 8 {
		return false
	}
	want, err := hex.DecodeString(parts[3])
	if err != nil || len(want) < 16 {
		return false
	}
	got := pbkdf2SHA256([]byte(password), salt, iter, len(want))
	return subtle.ConstantTimeCompare(got, want) == 1
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func hashSessionToken(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

func parseAuthTime(raw string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func scanDailyQuota(v sql.NullInt64) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int64)
	return &n
}

func createUserTx(tx *sql.Tx, email, name, passwordHash string) (User, error) {
	return createUserWithRoleTx(tx, email, name, passwordHash, "user")
}

func createUserWithRoleTx(tx *sql.Tx, email, name, passwordHash, role string) (User, error) {
	cleanEmail := normalizeEmail(email)
	cleanName := strings.TrimSpace(name)
	if role == "" {
		role = "user"
	}
	var existing string
	err := tx.QueryRow("SELECT id FROM users WHERE email = ?", cleanEmail).Scan(&existing)
	if err == nil {
		return User{}, ErrEmailTaken
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return User{}, err
	}
	id, err := token("usr_")
	if err != nil {
		return User{}, err
	}
	created := time.Now().UTC()
	ts := created.Format(authTimeLayout)
	if _, err := tx.Exec(
		"INSERT INTO users(id, email, name, password_hash, role, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 'active', ?, ?)",
		id, cleanEmail, cleanName, passwordHash, role, ts, ts,
	); err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return User{}, ErrEmailTaken
		}
		return User{}, err
	}
	return User{
		ID:        id,
		Email:     cleanEmail,
		Name:      cleanName,
		Role:      role,
		Status:    "active",
		CreatedAt: created,
	}, nil
}

func insertSessionTx(tx *sql.Tx, userID string, ttl time.Duration) (string, error) {
	var raw [sessionRawBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	rawToken := hex.EncodeToString(raw[:])
	tokenHash := hashSessionToken(rawToken)
	created := time.Now().UTC()
	expires := created.Add(ttl)
	createdStr := created.Format(authTimeLayout)
	if _, err := tx.Exec("DELETE FROM sessions WHERE expires_at <= ?", createdStr); err != nil {
		return "", err
	}
	if _, err := tx.Exec(
		"INSERT INTO sessions(token_hash, user_id, expires_at, created_at) VALUES (?, ?, ?, ?)",
		tokenHash, userID, expires.Format(authTimeLayout), createdStr,
	); err != nil {
		return "", err
	}
	if _, err := tx.Exec(
		"UPDATE users SET last_login_at = ?, updated_at = ? WHERE id = ?",
		createdStr, createdStr, userID,
	); err != nil {
		return "", err
	}
	return rawToken, nil
}

func claimGuestProjectsTx(tx *sql.Tx, guestOwner, userID string) (int, error) {
	if !strings.HasPrefix(guestOwner, "own_") || len(guestOwner) <= len("own_") || strings.TrimSpace(userID) == "" {
		return 0, ErrInvalidGuestID
	}
	res, err := tx.Exec(
		"UPDATE projects SET owner = ?, updated_at = ? WHERE owner = ?",
		userID, now(), guestOwner,
	)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return int(n), nil
}

func (s *Store) CreateUser(email, name, passwordHash string) (User, error) {
	var user User
	err := s.transact(func(tx *sql.Tx) error {
		var err error
		user, err = createUserTx(tx, email, name, passwordHash)
		return err
	})
	return user, err
}

// RegisterWithSession creates the user, optionally claims guest projects, and creates an active session
// inside a single SQLite transaction so failures leave no orphan user or undelivered session.
func (s *Store) RegisterWithSession(email, name, passwordHash, guestOwner string, claimGuest bool, ttl time.Duration) (User, string, int, error) {
	var user User
	var rawToken string
	var claimed int
	err := s.transact(func(tx *sql.Tx) error {
		var err error
		user, err = createUserTx(tx, email, name, passwordHash)
		if err != nil {
			return err
		}
		if claimGuest && strings.HasPrefix(guestOwner, "own_") && len(guestOwner) > len("own_") {
			claimed, err = claimGuestProjectsTx(tx, guestOwner, user.ID)
			if err != nil {
				return err
			}
		}
		rawToken, err = insertSessionTx(tx, user.ID, ttl)
		return err
	})
	return user, rawToken, claimed, err
}

// CreateSessionForVerifiedLogin atomically re-verifies inside an immediate SQLite transaction
// that the user still exists, remains active, and still has expectedPasswordHash before
// creating a new session and stamping last_login_at.
func (s *Store) CreateSessionForVerifiedLogin(userID, expectedPasswordHash string, ttl time.Duration) (string, error) {
	var rawToken string
	err := s.transact(func(tx *sql.Tx) error {
		var status, passwordHash string
		if err := tx.QueryRow(
			"SELECT status, password_hash FROM users WHERE id = ?",
			userID,
		).Scan(&status, &passwordHash); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrCredentialsStale
			}
			return err
		}
		if status != "active" {
			return ErrAccountDisabled
		}
		if subtle.ConstantTimeCompare([]byte(passwordHash), []byte(expectedPasswordHash)) != 1 {
			return ErrCredentialsStale
		}
		var err error
		rawToken, err = insertSessionTx(tx, userID, ttl)
		return err
	})
	return rawToken, err
}

// CreateSessionWithClaim optionally claims guest projects and creates an active session atomically.
func (s *Store) CreateSessionWithClaim(userID, guestOwner string, claimGuest bool, ttl time.Duration) (string, int, error) {
	var rawToken string
	var claimed int
	err := s.transact(func(tx *sql.Tx) error {
		var err error
		if claimGuest && strings.HasPrefix(guestOwner, "own_") && len(guestOwner) > len("own_") {
			claimed, err = claimGuestProjectsTx(tx, guestOwner, userID)
			if err != nil {
				return err
			}
		}
		rawToken, err = insertSessionTx(tx, userID, ttl)
		return err
	})
	return rawToken, claimed, err
}

func (s *Store) CreateAdminUser(email, name, passwordHash string) (User, error) {
	var user User
	err := s.transact(func(tx *sql.Tx) error {
		var err error
		user, err = createUserWithRoleTx(tx, email, name, passwordHash, "admin")
		return err
	})
	return user, err
}

func (s *Store) PromoteUserToAdmin(email string) (User, error) {
	cleanEmail := normalizeEmail(email)
	var user User
	err := s.transact(func(tx *sql.Tx) error {
		ts := time.Now().UTC().Format(authTimeLayout)
		if err := changed(tx.Exec(
			"UPDATE users SET role = 'admin', updated_at = ? WHERE email = ?",
			ts, cleanEmail,
		)); err != nil {
			return err
		}
		var createdRaw string
		var dailyQuota sql.NullInt64
		if err := tx.QueryRow(
			"SELECT id, email, name, role, status, daily_quota, last_login_at, created_at FROM users WHERE email = ?",
			cleanEmail,
		).Scan(&user.ID, &user.Email, &user.Name, &user.Role, &user.Status, &dailyQuota, &user.LastLoginAt, &createdRaw); err != nil {
			return found(err)
		}
		created, err := parseAuthTime(createdRaw)
		if err != nil {
			return err
		}
		user.DailyQuota = scanDailyQuota(dailyQuota)
		user.CreatedAt = created
		return nil
	})
	return user, err
}

func (s *Store) DisableUser(userID string) error {
	return s.transact(func(tx *sql.Tx) error {
		ts := time.Now().UTC().Format(authTimeLayout)
		if err := changed(tx.Exec(
			"UPDATE users SET status = 'disabled', updated_at = ? WHERE id = ?",
			ts, userID,
		)); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM sessions WHERE user_id = ?", userID)
		return err
	})
}

func (s *Store) UserByEmail(email string) (UserWithPassword, error) {
	cleanEmail := normalizeEmail(email)
	var u UserWithPassword
	var createdRaw string
	var dailyQuota sql.NullInt64
	err := s.db.QueryRow(
		"SELECT id, email, name, role, status, daily_quota, last_login_at, password_hash, created_at FROM users WHERE email = ?",
		cleanEmail,
	).Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.Status, &dailyQuota, &u.LastLoginAt, &u.PasswordHash, &createdRaw)
	if err != nil {
		return UserWithPassword{}, found(err)
	}
	created, err := parseAuthTime(createdRaw)
	if err != nil {
		return UserWithPassword{}, err
	}
	u.DailyQuota = scanDailyQuota(dailyQuota)
	u.CreatedAt = created
	return u, nil
}

func (s *Store) UserByID(id string) (User, error) {
	var u User
	var createdRaw string
	var dailyQuota sql.NullInt64
	err := s.db.QueryRow(
		"SELECT id, email, name, role, status, daily_quota, last_login_at, created_at FROM users WHERE id = ?",
		id,
	).Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.Status, &dailyQuota, &u.LastLoginAt, &createdRaw)
	if err != nil {
		return User{}, found(err)
	}
	created, err := parseAuthTime(createdRaw)
	if err != nil {
		return User{}, err
	}
	u.DailyQuota = scanDailyQuota(dailyQuota)
	u.CreatedAt = created
	return u, nil
}

func (s *Store) CreateSession(userID string, ttl time.Duration) (string, error) {
	var rawToken string
	err := s.transact(func(tx *sql.Tx) error {
		var err error
		rawToken, err = insertSessionTx(tx, userID, ttl)
		return err
	})
	return rawToken, err
}

func (s *Store) SessionUser(rawToken string) (User, error) {
	if strings.TrimSpace(rawToken) == "" {
		return User{}, engine.ErrNotFound
	}
	tokenHash := hashSessionToken(rawToken)
	var user User
	expired := false
	err := s.transact(func(tx *sql.Tx) error {
		var createdRaw, expiresRaw string
		var dailyQuota sql.NullInt64
		err := tx.QueryRow(`
			SELECT u.id, u.email, u.name, u.role, u.status, u.daily_quota, u.last_login_at, u.created_at, s.expires_at
			FROM sessions s
			JOIN users u ON u.id = s.user_id
			WHERE s.token_hash = ? AND u.status = 'active'`, tokenHash).
			Scan(&user.ID, &user.Email, &user.Name, &user.Role, &user.Status, &dailyQuota, &user.LastLoginAt, &createdRaw, &expiresRaw)
		if err != nil {
			return found(err)
		}
		expiresAt, parseErr := parseAuthTime(expiresRaw)
		if parseErr != nil || !expiresAt.After(time.Now().UTC()) {
			expired = true
			_, delErr := tx.Exec("DELETE FROM sessions WHERE token_hash = ?", tokenHash)
			return delErr
		}
		created, err := parseAuthTime(createdRaw)
		if err != nil {
			return err
		}
		user.DailyQuota = scanDailyQuota(dailyQuota)
		user.CreatedAt = created
		return nil
	})
	if err != nil {
		return User{}, err
	}
	if expired {
		return User{}, engine.ErrNotFound
	}
	return user, nil
}

func (s *Store) DeleteSession(rawToken string) error {
	if strings.TrimSpace(rawToken) == "" {
		return nil
	}
	_, err := s.db.Exec("DELETE FROM sessions WHERE token_hash = ?", hashSessionToken(rawToken))
	return err
}

func (s *Store) CountOwnerProjects(owner string) (int, error) {
	if owner == "" {
		return 0, nil
	}
	var count int
	err := s.db.QueryRow("SELECT COUNT(*) FROM projects WHERE owner = ?", owner).Scan(&count)
	return count, err
}

func (s *Store) ClaimGuestProjects(guestOwner, userID string) (int, error) {
	if !strings.HasPrefix(guestOwner, "own_") || len(guestOwner) <= len("own_") || strings.TrimSpace(userID) == "" {
		return 0, ErrInvalidGuestID
	}
	var affected int
	err := s.transact(func(tx *sql.Tx) error {
		var err error
		affected, err = claimGuestProjectsTx(tx, guestOwner, userID)
		return err
	})
	return affected, err
}
