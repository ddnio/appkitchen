package sqlitestore

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"appkitchen/engine/llm"
)

const (
	maxAdminQuotaSetting = 100_000_000
	maxAdminGrantCredits = 10_000
	maxAdminGrantReason  = 200
	tempPasswordLength   = 14
	tempPasswordAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
)

var (
	ErrCannotModifySelf    = errors.New("不能禁用或降级当前登录的管理员账号")
	ErrLastAdmin           = errors.New("不能禁用或降级最后一个有效管理员")
	ErrInvalidAdminInput   = errors.New("管理员操作参数无效")
	ErrAdminSessionInvalid = errors.New("管理员登录状态已失效，请重新登录")
	ErrAdminForbidden      = errors.New("需要管理员权限")
)

// AdminActor identifies the administrator performing a mutation. When SessionToken is non-empty,
// every admin write method re-verifies the session + active admin status inside its immediate
// SQLite transaction before mutating state or appending admin_audit.
type AdminActor struct {
	UserID       string
	SessionToken string
	IPHash       string
}

type AdminOverviewStats struct {
	Day               string  `json:"day"`
	Timezone          string  `json:"timezone"`
	TodayRuns         int     `json:"today_runs"`
	TodayDoneRuns     int     `json:"today_done_runs"`
	TodayErrorRuns    int     `json:"today_error_runs"`
	TodayStoppedRuns  int     `json:"today_stopped_runs"`
	TodayWaitingRuns  int     `json:"today_waiting_runs"`
	TodayCostUSD      float64 `json:"today_cost_usd"`
	TodayCredits      int     `json:"today_credits"`
	TodayTokensIn     int     `json:"today_tokens_in"`
	TodayTokensOut    int     `json:"today_tokens_out"`
	TodayImages       int     `json:"today_images"`
	ActiveUsersToday  int     `json:"active_users_today"`
	TotalUsers        int     `json:"total_users"`
	TotalProjects     int     `json:"total_projects"`
	PublishedProjects int     `json:"published_projects"`
	GlobalDailyCap    int     `json:"global_daily_cap"`
	GlobalUsedCredits int     `json:"global_used_credits"`
}

type AdminUserRow struct {
	ID                  string    `json:"id"`
	Email               string    `json:"email"`
	Name                string    `json:"name"`
	Role                string    `json:"role"`
	Status              string    `json:"status"`
	DailyQuota          *int      `json:"daily_quota"`
	EffectiveDailyQuota int       `json:"effective_daily_quota"`
	TodayUsedCredits    int       `json:"today_used_credits"`
	ProjectCount        int       `json:"project_count"`
	PublishedCount      int       `json:"published_count"`
	LastLoginAt         string    `json:"last_login_at"`
	CreatedAt           time.Time `json:"created_at"`
}

type AdminUserPatch struct {
	Status        *string
	Role          *string
	HasDailyQuota bool
	DailyQuota    *int
}

type AdminRunFilter struct {
	Subject string
	Day     string
	Outcome string
	Page    int
	Limit   int
}

type AdminRunRow struct {
	RunID      string  `json:"run_id"`
	Subject    string  `json:"subject"`
	UserEmail  string  `json:"user_email"`
	ProjectID  string  `json:"project_id"`
	Kind       string  `json:"kind"`
	Day        string  `json:"day"`
	Cost       int     `json:"cost"`
	TokensIn   int     `json:"tokens_in"`
	TokensOut  int     `json:"tokens_out"`
	ImageCount int     `json:"image_count"`
	CostUSD    float64 `json:"cost_usd"`
	Status     string  `json:"status"`
	Outcome    string  `json:"outcome"`
	Model      string  `json:"model"`
	DurationMS int64   `json:"duration_ms"`
	CreatedAt  string  `json:"created_at"`
	SettledAt  string  `json:"settled_at"`
}

type AdminAuditRow struct {
	ID         int64           `json:"id"`
	ActorID    string          `json:"actor_id"`
	ActorEmail string          `json:"actor_email"`
	Action     string          `json:"action"`
	Target     string          `json:"target"`
	Detail     json.RawMessage `json:"detail"`
	DetailJSON string          `json:"detail_json"`
	IPHash     string          `json:"ip_hash"`
	CreatedAt  string          `json:"created_at"`
}

func verifyAdminSessionTx(tx *sql.Tx, sessionToken, expectedActorID string) error {
	sessionToken = strings.TrimSpace(sessionToken)
	if sessionToken == "" {
		return ErrAdminSessionInvalid
	}
	tokenHash := hashSessionToken(sessionToken)
	var uid, role, status, expiresRaw string
	err := tx.QueryRow(`
		SELECT u.id, u.role, u.status, s.expires_at
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ?`, tokenHash).
		Scan(&uid, &role, &status, &expiresRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAdminSessionInvalid
	}
	if err != nil {
		return err
	}
	expiresAt, parseErr := parseAuthTime(expiresRaw)
	if parseErr != nil || !expiresAt.After(time.Now().UTC()) {
		_, _ = tx.Exec("DELETE FROM sessions WHERE token_hash = ?", tokenHash)
		return ErrAdminSessionInvalid
	}
	if uid != expectedActorID || status != "active" {
		return ErrAdminSessionInvalid
	}
	if role != "admin" {
		return fmt.Errorf("%w: %w", ErrAdminForbidden, ErrAdminSessionInvalid)
	}
	return nil
}

func insertAdminAuditTx(tx *sql.Tx, actorID, action, target string, detail any, ipHash, ts string) error {
	detailJSON := "{}"
	if detail != nil {
		raw, err := json.Marshal(detail)
		if err != nil {
			return err
		}
		detailJSON = string(raw)
	}
	if ts == "" {
		ts = time.Now().UTC().Format(authTimeLayout)
	}
	_, err := tx.Exec(`
		INSERT INTO admin_audit(actor_id, action, target, detail_json, ip_hash, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		actorID, action, target, detailJSON, ipHash, ts,
	)
	return err
}

func randHex(nBytes int) (string, error) {
	if nBytes <= 0 {
		return "", errors.New("randHex length must be positive")
	}
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func generateTempPassword(length int) (string, error) {
	maxIdx := big.NewInt(int64(len(tempPasswordAlphabet)))
	out := make([]byte, length)
	for i := range out {
		n, err := rand.Int(rand.Reader, maxIdx)
		if err != nil {
			return "", err
		}
		out[i] = tempPasswordAlphabet[n.Int64()]
	}
	return string(out), nil
}

func escapeLike(raw string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(raw)
}

func clampPagination(page, limit, defaultLimit int) (int, int, int) {
	if page < 1 {
		page = 1
	}
	if limit <= 0 {
		limit = defaultLimit
	}
	if limit > 100 {
		limit = 100
	}
	return page, limit, (page - 1) * limit
}

// GetSiteSettings reads multiple keys from site_settings in a single query.
func (s *Store) GetSiteSettings(keys ...string) (map[string]json.RawMessage, error) {
	out := make(map[string]json.RawMessage, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(keys))
	args := make([]any, len(keys))
	for i, k := range keys {
		placeholders[i] = "?"
		args[i] = k
	}
	rows, err := s.db.Query(
		"SELECT key, value_json FROM site_settings WHERE key IN ("+strings.Join(placeholders, ",")+")",
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, raw string
		if err := rows.Scan(&k, &raw); err != nil {
			return nil, err
		}
		out[k] = json.RawMessage(raw)
	}
	return out, rows.Err()
}

// AdminOverview aggregates today's runs, usage, costs, active subjects, user/project totals,
// and site-wide daily cap consumption in a single consistent snapshot.
func (s *Store) AdminOverview(day string, tz *time.Location, globalCap int) (AdminOverviewStats, error) {
	if tz == nil {
		tz = time.UTC
	}
	day = strings.TrimSpace(day)
	if day == "" {
		day, _ = QuotaDay(time.Now(), tz)
	}
	stats := AdminOverviewStats{
		Day:            day,
		Timezone:       tz.String(),
		GlobalDailyCap: globalCap,
	}
	err := s.transact(func(tx *sql.Tx) error {
		var posMicros int64
		if err := tx.QueryRow(`
			SELECT
				COUNT(*),
				COALESCE(SUM(CASE WHEN outcome = 'done' THEN 1 ELSE 0 END), 0),
				COALESCE(SUM(CASE WHEN outcome = 'error' THEN 1 ELSE 0 END), 0),
				COALESCE(SUM(CASE WHEN outcome = 'stopped' THEN 1 ELSE 0 END), 0),
				COALESCE(SUM(CASE WHEN outcome = 'waiting_user' THEN 1 ELSE 0 END), 0),
				COALESCE(SUM(CASE WHEN cost_usd_micros > 0 THEN cost_usd_micros ELSE 0 END), 0),
				COALESCE(SUM(CASE WHEN cost > 0 THEN cost ELSE 0 END), 0),
				COALESCE(SUM(tokens_in), 0),
				COALESCE(SUM(tokens_out), 0),
				COALESCE(SUM(image_count), 0),
				COUNT(DISTINCT subject)
			FROM usage_ledger
			WHERE day = ? AND kind != 'admin_grant'`, day).
			Scan(
				&stats.TodayRuns,
				&stats.TodayDoneRuns,
				&stats.TodayErrorRuns,
				&stats.TodayStoppedRuns,
				&stats.TodayWaitingRuns,
				&posMicros,
				&stats.TodayCredits,
				&stats.TodayTokensIn,
				&stats.TodayTokensOut,
				&stats.TodayImages,
				&stats.ActiveUsersToday,
			); err != nil {
			return err
		}
		stats.TodayCostUSD = float64(posMicros) / 1e6

		globalCredits, err := queryGlobalUsedCredits(tx, day, false)
		if err != nil {
			return err
		}
		stats.GlobalUsedCredits = globalCredits

		if err := tx.QueryRow("SELECT COUNT(*) FROM users").Scan(&stats.TotalUsers); err != nil {
			return err
		}
		if err := tx.QueryRow(`
			SELECT COUNT(*),
			       COALESCE(SUM(CASE WHEN published_version_n > 0 AND COALESCE(publish_slug, '') != '' THEN 1 ELSE 0 END), 0)
			FROM projects`).Scan(&stats.TotalProjects, &stats.PublishedProjects); err != nil {
			return err
		}
		return nil
	})
	return stats, err
}

// AdminListUsers returns paginated users matching optional email/name substring q along with
// today's used credits, effective daily quota, and project counts.
func (s *Store) AdminListUsers(q string, page, limit int, day string, defaultDailyQuota int) ([]AdminUserRow, int, error) {
	_, limit, offset := clampPagination(page, limit, 20)
	day = strings.TrimSpace(day)
	if day == "" {
		day, _ = QuotaDay(time.Now(), time.UTC)
	}
	search := strings.ToLower(strings.TrimSpace(q))
	whereClause := ""
	var filterArgs []any
	if search != "" {
		pattern := "%" + escapeLike(search) + "%"
		whereClause = " WHERE LOWER(u.email) LIKE ? ESCAPE '\\' OR LOWER(u.name) LIKE ? ESCAPE '\\'"
		filterArgs = []any{pattern, pattern}
	}

	var total int
	items := []AdminUserRow{}
	err := s.transact(func(tx *sql.Tx) error {
		if err := tx.QueryRow("SELECT COUNT(*) FROM users u"+whereClause, filterArgs...).Scan(&total); err != nil {
			return err
		}
		queryArgs := make([]any, 0, len(filterArgs)+5)
		queryArgs = append(queryArgs, llm.USDMicrosPerCredit, llm.USDMicrosPerCredit, day)
		queryArgs = append(queryArgs, filterArgs...)
		queryArgs = append(queryArgs, limit, offset)

		rows, err := tx.Query(`
			SELECT
				u.id, u.email, u.name, u.role, u.status, u.daily_quota, u.last_login_at, u.created_at,
				COALESCE((
					SELECT SUM(CASE
						WHEN cost != 0 THEN cost
						WHEN cost_usd_micros > 0 THEN (cost_usd_micros + ? - 1) / ?
						ELSE 0
					END)
					FROM usage_ledger
					WHERE subject = u.id AND day = ? AND status IN ('reserved', 'charged')
				), 0) AS today_used_credits,
				COALESCE((SELECT COUNT(*) FROM projects p WHERE p.owner = u.id), 0) AS project_count,
				COALESCE((SELECT COUNT(*) FROM projects p WHERE p.owner = u.id AND p.published_version_n > 0 AND COALESCE(p.publish_slug, '') != ''), 0) AS published_count
			FROM users u`+whereClause+`
			ORDER BY u.created_at DESC, u.id DESC
			LIMIT ? OFFSET ?`, queryArgs...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var row AdminUserRow
			var dailyQuota sql.NullInt64
			var createdRaw string
			var usedCredits int
			if err := rows.Scan(
				&row.ID, &row.Email, &row.Name, &row.Role, &row.Status,
				&dailyQuota, &row.LastLoginAt, &createdRaw,
				&usedCredits, &row.ProjectCount, &row.PublishedCount,
			); err != nil {
				return err
			}
			created, err := parseAuthTime(createdRaw)
			if err != nil {
				return err
			}
			row.CreatedAt = created
			row.DailyQuota = scanDailyQuota(dailyQuota)
			if usedCredits < 0 {
				usedCredits = 0
			}
			row.TodayUsedCredits = usedCredits
			switch {
			case row.Role == "admin":
				row.EffectiveDailyQuota = 0
			case row.DailyQuota != nil:
				row.EffectiveDailyQuota = *row.DailyQuota
			default:
				row.EffectiveDailyQuota = defaultDailyQuota
			}
			items = append(items, row)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// AdminUpdateUser atomically updates a user's status, role, and/or personal daily_quota,
// enforces self-modification and last-admin invariants, revokes sessions on disable,
// and appends an admin_audit record in the same SQLite immediate transaction.
func (s *Store) AdminUpdateUser(actor AdminActor, targetUserID string, patch AdminUserPatch) (User, error) {
	if patch.Status != nil && *patch.Status != "active" && *patch.Status != "disabled" {
		return User{}, fmt.Errorf("%w: status 必须为 active 或 disabled", ErrInvalidAdminInput)
	}
	if patch.Role != nil && *patch.Role != "user" && *patch.Role != "admin" {
		return User{}, fmt.Errorf("%w: role 必须为 user 或 admin", ErrInvalidAdminInput)
	}
	if patch.HasDailyQuota && patch.DailyQuota != nil {
		if *patch.DailyQuota < 0 || *patch.DailyQuota > maxAdminQuotaSetting {
			return User{}, fmt.Errorf("%w: daily_quota 必须为 0..%d 的整数", ErrInvalidAdminInput, maxAdminQuotaSetting)
		}
	}
	if patch.Status == nil && patch.Role == nil && !patch.HasDailyQuota {
		return User{}, fmt.Errorf("%w: 至少需要提供一个可更新字段", ErrInvalidAdminInput)
	}

	var updated User
	err := s.transact(func(tx *sql.Tx) error {
		if actor.SessionToken != "" {
			if err := verifyAdminSessionTx(tx, actor.SessionToken, actor.UserID); err != nil {
				return err
			}
		}
		var cur User
		var createdRaw string
		var curQuotaNull sql.NullInt64
		if err := tx.QueryRow(`
			SELECT id, email, name, role, status, daily_quota, last_login_at, created_at
			FROM users WHERE id = ?`, targetUserID).
			Scan(&cur.ID, &cur.Email, &cur.Name, &cur.Role, &cur.Status, &curQuotaNull, &cur.LastLoginAt, &createdRaw); err != nil {
			return found(err)
		}
		created, err := parseAuthTime(createdRaw)
		if err != nil {
			return err
		}
		cur.CreatedAt = created
		cur.DailyQuota = scanDailyQuota(curQuotaNull)

		newRole := cur.Role
		if patch.Role != nil {
			newRole = *patch.Role
		}
		newStatus := cur.Status
		if patch.Status != nil {
			newStatus = *patch.Status
		}
		newQuota := cur.DailyQuota
		if patch.HasDailyQuota {
			if patch.DailyQuota == nil {
				newQuota = nil
			} else {
				v := *patch.DailyQuota
				newQuota = &v
			}
		}

		// Invariant 1: Admin cannot disable or demote self.
		if actor.UserID == targetUserID {
			if (patch.Status != nil && *patch.Status == "disabled") ||
				(patch.Role != nil && *patch.Role != "admin") {
				return ErrCannotModifySelf
			}
		}

		// Invariant 2: Cannot disable or demote the last active admin.
		if cur.Role == "admin" && cur.Status == "active" && (newRole != "admin" || newStatus != "active") {
			var otherActiveAdmins int
			if err := tx.QueryRow(
				"SELECT COUNT(*) FROM users WHERE role = 'admin' AND status = 'active' AND id != ?",
				targetUserID,
			).Scan(&otherActiveAdmins); err != nil {
				return err
			}
			if otherActiveAdmins == 0 {
				return ErrLastAdmin
			}
		}

		var quotaArg any
		if newQuota != nil {
			quotaArg = *newQuota
		}
		ts := time.Now().UTC().Format(authTimeLayout)
		if err := changed(tx.Exec(`
			UPDATE users SET role = ?, status = ?, daily_quota = ?, updated_at = ?
			WHERE id = ?`,
			newRole, newStatus, quotaArg, ts, targetUserID,
		)); err != nil {
			return err
		}

		if newStatus == "disabled" {
			if _, err := tx.Exec("DELETE FROM sessions WHERE user_id = ?", targetUserID); err != nil {
				return err
			}
		}

		diff := map[string]any{}
		if patch.Status != nil {
			diff["status"] = map[string]any{"from": cur.Status, "to": newStatus}
		}
		if patch.Role != nil {
			diff["role"] = map[string]any{"from": cur.Role, "to": newRole}
		}
		if patch.HasDailyQuota {
			diff["daily_quota"] = map[string]any{"from": cur.DailyQuota, "to": newQuota}
		}
		if err := insertAdminAuditTx(tx, actor.UserID, "user.update", targetUserID, diff, actor.IPHash, ts); err != nil {
			return err
		}

		updated = cur
		updated.Role = newRole
		updated.Status = newStatus
		updated.DailyQuota = newQuota
		return nil
	})
	return updated, err
}

// AdminGrantCredits inserts a negative admin_grant ledger entry and transactional audit log
// to immediately grant bonus daily credits to targetUserID.
func (s *Store) AdminGrantCredits(actor AdminActor, targetUserID, day string, credits int, reason string) error {
	if credits < 1 || credits > maxAdminGrantCredits {
		return fmt.Errorf("%w: credits 必须在 1..%d 之间", ErrInvalidAdminInput, maxAdminGrantCredits)
	}
	reason = strings.TrimSpace(reason)
	if utf8.RuneCountInString(reason) > maxAdminGrantReason {
		return fmt.Errorf("%w: reason 不能超过 %d 个字符", ErrInvalidAdminInput, maxAdminGrantReason)
	}
	day = strings.TrimSpace(day)
	if day == "" {
		day, _ = QuotaDay(time.Now(), time.UTC)
	}

	return s.transact(func(tx *sql.Tx) error {
		if actor.SessionToken != "" {
			if err := verifyAdminSessionTx(tx, actor.SessionToken, actor.UserID); err != nil {
				return err
			}
		}
		var existing string
		if err := tx.QueryRow("SELECT id FROM users WHERE id = ?", targetUserID).Scan(&existing); err != nil {
			return found(err)
		}
		suffix, err := randHex(8)
		if err != nil {
			return err
		}
		runID := "grant_" + suffix
		ts := time.Now().UTC().Format(authTimeLayout)
		costMicros := -int64(credits) * llm.USDMicrosPerCredit
		if _, err := tx.Exec(`
			INSERT INTO usage_ledger(
				run_id, subject, project_id, kind, parent_run_id, day,
				cost, tokens_in, tokens_out, image_count, cost_usd_micros,
				status, outcome, model, duration_ms, created_at, settled_at
			) VALUES (?, ?, '', 'admin_grant', '', ?, ?, 0, 0, 0, ?, 'charged', 'done', '', 0, ?, ?)`,
			runID, targetUserID, day, -credits, costMicros, ts, ts,
		); err != nil {
			return err
		}
		detail := map[string]any{
			"run_id":  runID,
			"day":     day,
			"credits": credits,
			"reason":  reason,
		}
		return insertAdminAuditTx(tx, actor.UserID, "quota.grant", targetUserID, detail, actor.IPHash, ts)
	})
}

// AdminResetUserPassword generates a 14-char CSPRNG alphanumeric temporary password, updates the
// user's PBKDF2 password_hash, revokes all active sessions, and logs a sanitized audit record
// (never recording the password).
func (s *Store) AdminResetUserPassword(actor AdminActor, targetUserID string) (string, error) {
	// Fast pre-checks before paying PBKDF2 cost; authoritative verification still runs inside tx.
	if actor.SessionToken != "" {
		if err := s.transact(func(tx *sql.Tx) error {
			return verifyAdminSessionTx(tx, actor.SessionToken, actor.UserID)
		}); err != nil {
			return "", err
		}
	}
	if _, err := s.UserByID(targetUserID); err != nil {
		return "", err
	}
	tempPassword, err := generateTempPassword(tempPasswordLength)
	if err != nil {
		return "", err
	}
	hash, err := HashPassword(tempPassword)
	if err != nil {
		return "", err
	}
	err = s.transact(func(tx *sql.Tx) error {
		if actor.SessionToken != "" {
			if err := verifyAdminSessionTx(tx, actor.SessionToken, actor.UserID); err != nil {
				return err
			}
		}
		ts := time.Now().UTC().Format(authTimeLayout)
		if err := changed(tx.Exec(
			"UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?",
			hash, ts, targetUserID,
		)); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM sessions WHERE user_id = ?", targetUserID); err != nil {
			return err
		}
		return insertAdminAuditTx(tx, actor.UserID, "user.reset_password", targetUserID, nil, actor.IPHash, ts)
	})
	if err != nil {
		return "", err
	}
	return tempPassword, nil
}

// AdminListRuns returns paginated usage_ledger rows filtered by optional subject, day, and outcome.
func (s *Store) AdminListRuns(filter AdminRunFilter) ([]AdminRunRow, int, error) {
	_, limit, offset := clampPagination(filter.Page, filter.Limit, 30)
	var conds []string
	var args []any
	if sub := strings.TrimSpace(filter.Subject); sub != "" {
		conds = append(conds, "l.subject = ?")
		args = append(args, sub)
	}
	if day := strings.TrimSpace(filter.Day); day != "" {
		conds = append(conds, "l.day = ?")
		args = append(args, day)
	}
	if outcome := strings.TrimSpace(filter.Outcome); outcome != "" {
		conds = append(conds, "l.outcome = ?")
		args = append(args, outcome)
	}
	whereClause := ""
	if len(conds) > 0 {
		whereClause = " WHERE " + strings.Join(conds, " AND ")
	}

	var total int
	items := []AdminRunRow{}
	err := s.transact(func(tx *sql.Tx) error {
		if err := tx.QueryRow("SELECT COUNT(*) FROM usage_ledger l"+whereClause, args...).Scan(&total); err != nil {
			return err
		}
		queryArgs := make([]any, 0, len(args)+2)
		queryArgs = append(queryArgs, args...)
		queryArgs = append(queryArgs, limit, offset)
		rows, err := tx.Query(`
			SELECT
				l.run_id, l.subject, COALESCE(u.email, ''), l.project_id, l.kind, l.day,
				l.cost, l.tokens_in, l.tokens_out, l.image_count, l.cost_usd_micros,
				l.status, l.outcome, l.model, l.duration_ms, l.created_at, l.settled_at
			FROM usage_ledger l
			LEFT JOIN users u ON u.id = l.subject`+whereClause+`
			ORDER BY l.created_at DESC, l.run_id DESC
			LIMIT ? OFFSET ?`, queryArgs...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r AdminRunRow
			var micros int64
			if err := rows.Scan(
				&r.RunID, &r.Subject, &r.UserEmail, &r.ProjectID, &r.Kind, &r.Day,
				&r.Cost, &r.TokensIn, &r.TokensOut, &r.ImageCount, &micros,
				&r.Status, &r.Outcome, &r.Model, &r.DurationMS, &r.CreatedAt, &r.SettledAt,
			); err != nil {
				return err
			}
			r.CostUSD = float64(micros) / 1e6
			items = append(items, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// AdminListAudit returns paginated admin_audit records newest-first with actor_email joined.
func (s *Store) AdminListAudit(page, limit int) ([]AdminAuditRow, int, error) {
	_, limit, offset := clampPagination(page, limit, 30)
	var total int
	items := []AdminAuditRow{}
	err := s.transact(func(tx *sql.Tx) error {
		if err := tx.QueryRow("SELECT COUNT(*) FROM admin_audit").Scan(&total); err != nil {
			return err
		}
		rows, err := tx.Query(`
			SELECT a.id, a.actor_id, COALESCE(u.email, ''), a.action, a.target, a.detail_json, a.ip_hash, a.created_at
			FROM admin_audit a
			LEFT JOIN users u ON u.id = a.actor_id
			ORDER BY a.id DESC
			LIMIT ? OFFSET ?`, limit, offset)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r AdminAuditRow
			if err := rows.Scan(
				&r.ID, &r.ActorID, &r.ActorEmail, &r.Action, &r.Target, &r.DetailJSON, &r.IPHash, &r.CreatedAt,
			); err != nil {
				return err
			}
			if json.Valid([]byte(r.DetailJSON)) {
				r.Detail = json.RawMessage(r.DetailJSON)
			} else {
				r.Detail = json.RawMessage("{}")
			}
			items = append(items, r)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

var allowedAdminSettingKeys = map[string]string{
	"daily_credit_quota":            "int",
	"guest_daily_credit_quota":      "int",
	"global_daily_credit_cap":       "int",
	"guest_global_daily_credit_cap": "int",
	"registration_mode":             "registration_mode",
}

func normalizeAdminSettingValue(key string, raw any) (any, []byte, error) {
	kind, ok := allowedAdminSettingKeys[key]
	if !ok {
		return nil, nil, fmt.Errorf("%w: 不支持的配置项 %q", ErrInvalidAdminInput, key)
	}
	switch kind {
	case "int":
		var n int
		switch v := raw.(type) {
		case int:
			n = v
		case int32:
			n = int(v)
		case int64:
			if v < 0 || v > maxAdminQuotaSetting {
				return nil, nil, fmt.Errorf("%w: %s 必须为 0..%d 的整数", ErrInvalidAdminInput, key, maxAdminQuotaSetting)
			}
			n = int(v)
		case json.Number:
			s := v.String()
			parsed, err := strconv.Atoi(s)
			if err != nil {
				return nil, nil, fmt.Errorf("%w: %s 必须为非负整数", ErrInvalidAdminInput, key)
			}
			n = parsed
		default:
			return nil, nil, fmt.Errorf("%w: %s 必须为非负整数", ErrInvalidAdminInput, key)
		}
		if n < 0 || n > maxAdminQuotaSetting {
			return nil, nil, fmt.Errorf("%w: %s 必须为 0..%d 的整数", ErrInvalidAdminInput, key, maxAdminQuotaSetting)
		}
		encoded, err := json.Marshal(n)
		return n, encoded, err
	case "registration_mode":
		s, ok := raw.(string)
		if !ok {
			return nil, nil, fmt.Errorf("%w: registration_mode 必须为 open 或 closed", ErrInvalidAdminInput)
		}
		s = strings.ToLower(strings.TrimSpace(s))
		if s != "open" && s != "closed" {
			return nil, nil, fmt.Errorf("%w: registration_mode 必须为 open 或 closed", ErrInvalidAdminInput)
		}
		encoded, err := json.Marshal(s)
		return s, encoded, err
	default:
		return nil, nil, fmt.Errorf("%w: 不支持的配置项 %q", ErrInvalidAdminInput, key)
	}
}

// AdminUpdateSettings atomically validates and upserts allowed runtime settings into site_settings
// and writes a transactional admin_audit record in the same SQLite immediate transaction.
func (s *Store) AdminUpdateSettings(actor AdminActor, updates map[string]any) error {
	if len(updates) == 0 {
		return fmt.Errorf("%w: 没有可更新的配置项", ErrInvalidAdminInput)
	}
	keys := make([]string, 0, len(updates))
	for k := range updates {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	encodedValues := make(map[string][]byte, len(keys))
	normalizedValues := make(map[string]any, len(keys))
	for _, k := range keys {
		norm, encoded, err := normalizeAdminSettingValue(k, updates[k])
		if err != nil {
			return err
		}
		normalizedValues[k] = norm
		encodedValues[k] = encoded
	}

	return s.transact(func(tx *sql.Tx) error {
		if actor.SessionToken != "" {
			if err := verifyAdminSessionTx(tx, actor.SessionToken, actor.UserID); err != nil {
				return err
			}
		}
		ts := time.Now().UTC().Format(authTimeLayout)
		for _, k := range keys {
			if _, err := tx.Exec(`
				INSERT INTO site_settings(key, value_json, updated_by, updated_at)
				VALUES (?, ?, ?, ?)
				ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
				k, string(encodedValues[k]), actor.UserID, ts,
			); err != nil {
				return err
			}
		}
		return insertAdminAuditTx(tx, actor.UserID, "settings.update", "site_settings", normalizedValues, actor.IPHash, ts)
	})
}
