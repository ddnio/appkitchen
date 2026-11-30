package sqlitestore

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/events"
	"appkitchen/engine/llm"
)

var (
	ErrQuotaExceeded           = engine.ErrQuotaExceeded
	ErrCapacityExhausted       = engine.ErrCapacityExhausted
	ErrGuestGenerationDisabled = engine.ErrGuestGenerationDisabled
	ErrTooManyConcurrentRuns   = engine.ErrTooManyConcurrentRuns
	ErrClarifyNotPending       = engine.ErrClarifyNotPending
)

type QuotaConfig = engine.QuotaConfig
type QuotaStatus = engine.QuotaStatus
type RunQuotaCheck = engine.RunQuotaCheck
type RunUsageSettlement = engine.RunUsageSettlement

const (
	maxUserConcurrentRuns         = 2
	maxGuestConcurrentRuns        = 1
	globalInFlightEstimateCredits = 30 // 30 credits conservative in-flight estimate per reserved run
	guestHMACSecretKey            = "guest_hmac_secret"
)

func DefaultQuotaConfig() QuotaConfig {
	return engine.DefaultQuotaConfig()
}

// QuotaDay returns the YYYY-MM-DD day bucket in tz (defaulting to UTC) and the UTC timestamp
// of the next local midnight when the daily quota resets.
func QuotaDay(now time.Time, tz *time.Location) (string, time.Time) {
	if tz == nil {
		tz = time.UTC
	}
	local := now.In(tz)
	y, m, d := local.Date()
	nextMidnight := time.Date(y, m, d+1, 0, 0, 0, 0, tz)
	return local.Format("2006-01-02"), nextMidnight.UTC()
}

// querySubjectUsedCredits sums integer ledger credits for subject on day across reserved and
// charged rows (including negative admin_grant offsets). Using per-run integer cost keeps
// user daily quota 100% reconciled with per-run timeline pills and admin ledger totals.
func querySubjectUsedCredits(q queryer, subject, day string) (int, error) {
	if subject == "" {
		return 0, nil
	}
	var sum int
	err := q.QueryRow(`
		SELECT COALESCE(SUM(
			CASE
				WHEN cost != 0 THEN cost
				WHEN cost_usd_micros > 0 THEN (cost_usd_micros + ? - 1) / ?
				ELSE 0
			END
		), 0)
		FROM usage_ledger
		WHERE subject = ? AND day = ? AND status IN ('reserved', 'charged')`,
		llm.USDMicrosPerCredit, llm.USDMicrosPerCredit, subject, day,
	).Scan(&sum)
	if sum < 0 {
		sum = 0
	}
	return sum, err
}

// queryGlobalUsedCredits computes conservative site-wide (or guest-wide) daily usage in whole
// credits: positive integer cost on charged rows (excluding negative admin bonus grants),
// ceil(cost_usd_micros / 10000) on refunded rows that incurred real upstream spend, plus
// 30 credits conservative in-flight estimate per currently reserved run.
func queryGlobalUsedCredits(q queryer, day string, guestsOnly bool) (int, error) {
	query := `
		SELECT
			COALESCE(SUM(CASE
				WHEN status = 'charged' AND cost > 0 THEN cost
				WHEN status = 'charged' AND cost = 0 AND cost_usd_micros > 0 THEN (cost_usd_micros + ? - 1) / ?
				WHEN status = 'refunded' AND cost_usd_micros > 0 THEN (cost_usd_micros + ? - 1) / ?
				ELSE 0
			END), 0)
			+ COALESCE(SUM(CASE WHEN status = 'reserved' THEN 1 ELSE 0 END), 0) * ?
		FROM usage_ledger
		WHERE day = ?`
	if guestsOnly {
		query += ` AND subject LIKE 'ip:%'`
	}
	var sum int
	err := q.QueryRow(
		query,
		llm.USDMicrosPerCredit, llm.USDMicrosPerCredit,
		llm.USDMicrosPerCredit, llm.USDMicrosPerCredit,
		globalInFlightEstimateCredits,
		day,
	).Scan(&sum)
	return sum, err
}

// GetQuotaStatus computes the subject's daily credit usage and remaining balance as of now.
func (s *Store) GetQuotaStatus(subject string, isGuest, isAdmin bool, personalLimit *int, cfg QuotaConfig) (QuotaStatus, error) {
	return s.GetQuotaStatusAt(time.Now(), subject, isGuest, isAdmin, personalLimit, cfg)
}

// GetQuotaStatusAt computes the subject's daily credit usage and remaining balance at a specific instant.
func (s *Store) GetQuotaStatusAt(at time.Time, subject string, isGuest, isAdmin bool, personalLimit *int, cfg QuotaConfig) (QuotaStatus, error) {
	day, resetsAt := QuotaDay(at, cfg.Timezone)
	used, err := querySubjectUsedCredits(s.db, subject, day)
	if err != nil {
		return QuotaStatus{}, err
	}
	status := QuotaStatus{
		Used:     used,
		Unit:     "credits",
		ResetsAt: resetsAt.UTC().Format(time.RFC3339),
	}
	if isAdmin {
		status.Unlimited = true
		return status, nil
	}
	if isGuest {
		if cfg.GuestDailyCredits < 0 {
			status.Unlimited = true
			return status, nil
		}
		status.Limit = cfg.GuestDailyCredits
		if status.Limit > used {
			status.Remaining = status.Limit - used
		}
		return status, nil
	}
	limit := cfg.DefaultDailyCredits
	if personalLimit != nil {
		limit = *personalLimit
	}
	if limit <= 0 {
		status.Unlimited = true
		return status, nil
	}
	status.Limit = limit
	if limit > used {
		status.Remaining = limit - used
	}
	return status, nil
}

// BeginRunWithQuota starts a run and atomically reserves a slot in usage_ledger inside the same
// immediate SQLite transaction as pending-state checks, active_runs, and the initial RunStarted event.
func (s *Store) BeginRunWithQuota(projectID, runID, message string, q *RunQuotaCheck) (events.Event, error) {
	started := time.Now().UTC()
	source := "chat"
	if q != nil && strings.TrimSpace(q.Kind) != "" {
		source = strings.TrimSpace(q.Kind)
	}
	payload, err := json.Marshal(map[string]string{
		"user_message": message,
		"source":       source,
	})
	if err != nil {
		return events.Event{}, err
	}
	e := events.Event{
		ProjectID: projectID,
		RunID:     runID,
		TS:        started.Format(time.RFC3339Nano),
		Type:      events.RunStarted,
		Payload:   payload,
	}
	inserted, seq, err := s.beginRunEventWithQuotaAt(e, started, q)
	if err != nil {
		return events.Event{}, err
	}
	if !inserted {
		return events.Event{}, errors.New("项目已有进行中的运行")
	}
	e.Seq = seq
	return e, nil
}

// BeginRunEventWithQuota records an active run, enforces and reserves quota, and appends e in one transaction.
func (s *Store) BeginRunEventWithQuota(e events.Event, started time.Time, q *RunQuotaCheck) (bool, error) {
	inserted, _, err := s.beginRunEventWithQuotaAt(e, started, q)
	return inserted, err
}

func (s *Store) beginRunEventWithQuotaAt(e events.Event, started time.Time, q *RunQuotaCheck) (bool, int64, error) {
	if started.IsZero() {
		started = time.Now().UTC()
	}
	var inserted bool
	var seq int64
	err := s.transact(func(tx *sql.Tx) error {
		var pendingPlanRaw, pendingClarifyRaw string
		if err := tx.QueryRow(
			"SELECT pending_plan_json, pending_clarify_json FROM projects WHERE id = ?",
			e.ProjectID,
		).Scan(&pendingPlanRaw, &pendingClarifyRaw); err != nil {
			return found(err)
		}

		kind := "chat"
		parentRunID := ""
		exemptPersonalQuota := false

		if q != nil {
			if k := strings.TrimSpace(q.Kind); k != "" {
				kind = k
			}
			parentRunID = strings.TrimSpace(q.ParentRunID)

			// Validate pending state BEFORE touching active_runs so invalid/forged continuations
			// fail cleanly without mutating active_runs or cancelling visuals.
			switch kind {
			case "plan_approve":
				var pp *engine.PendingPlan
				if err := json.Unmarshal([]byte(pendingPlanRaw), &pp); err != nil {
					return err
				}
				if pp == nil || strings.TrimSpace(pp.RunID) == "" {
					return engine.ErrPlanStale
				}
				if parentRunID != "" && !pp.MatchesRun(parentRunID) {
					return engine.ErrPlanStale
				}
				parentRunID = pp.RunID
				var priorCount int
				if err := tx.QueryRow(
					"SELECT COUNT(*) FROM usage_ledger WHERE parent_run_id = ? AND kind = ?",
					parentRunID, kind,
				).Scan(&priorCount); err != nil {
					return err
				}
				exemptPersonalQuota = priorCount == 0

			case "clarify_answer":
				var pc *engine.PendingClarify
				if err := json.Unmarshal([]byte(pendingClarifyRaw), &pc); err != nil {
					return err
				}
				if pc == nil || strings.TrimSpace(pc.RunID) == "" {
					return ErrClarifyNotPending
				}
				if parentRunID != "" && pc.RunID != parentRunID {
					return ErrClarifyNotPending
				}
				parentRunID = pc.RunID
				var priorCount int
				if err := tx.QueryRow(
					"SELECT COUNT(*) FROM usage_ledger WHERE parent_run_id = ? AND kind = ?",
					parentRunID, kind,
				).Scan(&priorCount); err != nil {
					return err
				}
				exemptPersonalQuota = priorCount == 0
			}
		}

		result, err := tx.Exec(`
			INSERT INTO active_runs(project_id, run_id, started_at)
			VALUES (?, ?, ?)
			ON CONFLICT(project_id) DO NOTHING`, e.ProjectID, e.RunID, started.UnixNano())
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}

		if q != nil {
			day, _ := QuotaDay(started, q.Policy.Timezone)
			if q.IsGuest && q.Policy.GuestDailyCredits == 0 {
				return ErrGuestGenerationDisabled
			}
			if !exemptPersonalQuota {
				if !q.IsAdmin {
					limit := q.Policy.DefaultDailyCredits
					if q.IsGuest {
						limit = q.Policy.GuestDailyCredits
					} else if q.PersonalLimit != nil {
						limit = *q.PersonalLimit
					}
					if limit > 0 {
						usedCredits, err := querySubjectUsedCredits(tx, q.Subject, day)
						if err != nil {
							return err
						}
						if usedCredits >= limit {
							return ErrQuotaExceeded
						}
					}
				}
			}
			// Global safety caps and per-subject concurrency cap ALWAYS apply to ALL runs,
			// including first-time plan_approve and clarify_answer continuations, and include
			// the incoming run's conservative in-flight estimate (30 credits).
			if q.Policy.GlobalDailyCap > 0 {
				globalCredits, err := queryGlobalUsedCredits(tx, day, false)
				if err != nil {
					return err
				}
				if globalCredits+globalInFlightEstimateCredits > q.Policy.GlobalDailyCap {
					return ErrCapacityExhausted
				}
			}
			if q.IsGuest && q.Policy.GuestGlobalDailyCap > 0 {
				guestGlobalCredits, err := queryGlobalUsedCredits(tx, day, true)
				if err != nil {
					return err
				}
				if guestGlobalCredits+globalInFlightEstimateCredits > q.Policy.GuestGlobalDailyCap {
					return ErrCapacityExhausted
				}
			}
			var reservedCount int
			if err := tx.QueryRow(`
				SELECT COUNT(*)
				FROM usage_ledger
				WHERE subject = ? AND status = 'reserved'`,
				q.Subject,
			).Scan(&reservedCount); err != nil {
				return err
			}
			maxConcurrent := maxUserConcurrentRuns
			if q.IsGuest {
				maxConcurrent = maxGuestConcurrentRuns
			}
			if reservedCount >= maxConcurrent {
				return ErrTooManyConcurrentRuns
			}
			if _, err := tx.Exec(`
				INSERT INTO usage_ledger(run_id, subject, project_id, kind, parent_run_id, day, cost, cost_usd_micros, status, created_at)
				VALUES (?, ?, ?, ?, ?, ?, 1, 0, 'reserved', ?)`,
				e.RunID, q.Subject, e.ProjectID, kind, parentRunID, day, started.UTC().Format(authTimeLayout),
			); err != nil {
				return err
			}
		}

		seq, err = appendEvent(tx, e)
		if err != nil {
			return err
		}
		inserted = true
		return nil
	})
	return inserted, seq, err
}

func settleRunUsageTx(q queryer, u RunUsageSettlement) error {
	if strings.TrimSpace(u.RunID) == "" {
		return nil
	}
	var status string
	var cost int
	var costMicros int64
	switch {
	case u.Outcome == "error" && u.CommittedVersion == 0:
		status = "refunded"
		cost = 0
		costMicros = max(int64(0), u.CostUSDMicros)
	case u.Outcome == "stopped":
		if u.CostUSDMicros > 0 || u.Credits > 0 || u.TokensIn > 0 || u.TokensOut > 0 || u.ImageCount > 0 {
			status = "charged"
			costMicros = u.CostUSDMicros
			if costMicros <= 0 && u.Credits > 0 {
				costMicros = int64(u.Credits) * llm.USDMicrosPerCredit
			}
			if costMicros <= 0 {
				costMicros = llm.USDMicrosPerCredit
			}
			cost = llm.CreditsForUSDMicros(costMicros)
			if cost < 1 {
				cost = 1
			}
		} else {
			status = "refunded"
			cost = 0
			costMicros = 0
		}
	default:
		status = "charged"
		costMicros = u.CostUSDMicros
		if costMicros <= 0 && u.Credits > 0 {
			costMicros = int64(u.Credits) * llm.USDMicrosPerCredit
		}
		if costMicros <= 0 {
			costMicros = llm.USDMicrosPerCredit
		}
		cost = llm.CreditsForUSDMicros(costMicros)
		if cost < 1 {
			cost = 1
		}
	}
	settledAt := time.Now().UTC().Format(authTimeLayout)
	_, err := q.Exec(`
		UPDATE usage_ledger
		SET status = ?, cost = ?, tokens_in = ?, tokens_out = ?, image_count = ?,
		    cost_usd_micros = ?, outcome = ?, model = ?, duration_ms = ?, settled_at = ?
		WHERE run_id = ? AND status = 'reserved'`,
		status, cost, max(0, u.TokensIn), max(0, u.TokensOut), max(0, u.ImageCount),
		costMicros, u.Outcome, u.Model, max(int64(0), u.DurationMS), settledAt,
		u.RunID,
	)
	return err
}

// SettleRunUsage finalizes a reserved usage_ledger row according to outcome and measured usage.
func (s *Store) SettleRunUsage(u RunUsageSettlement) error {
	return settleRunUsageTx(s.db, u)
}

// AddRunUsage atomically adds incremental async visual usage (Ideator + concept images)
// onto an existing usage_ledger row without ever altering status or creating orphan rows.
func (s *Store) AddRunUsage(runID string, tokensIn, tokensOut, imageCount int, costUSDMicros int64, _ *llm.PricingTable) error {
	if strings.TrimSpace(runID) == "" {
		return nil
	}
	if tokensIn < 0 {
		tokensIn = 0
	}
	if tokensOut < 0 {
		tokensOut = 0
	}
	if imageCount < 0 {
		imageCount = 0
	}
	if costUSDMicros < 0 {
		costUSDMicros = 0
	}
	if tokensIn == 0 && tokensOut == 0 && imageCount == 0 && costUSDMicros == 0 {
		return nil
	}
	_, err := s.db.Exec(`
		UPDATE usage_ledger
		SET tokens_in = tokens_in + ?,
		    tokens_out = tokens_out + ?,
		    image_count = image_count + ?,
		    cost_usd_micros = cost_usd_micros + ?,
		    cost = CASE
		        WHEN status = 'charged' THEN MAX(cost, (cost_usd_micros + ? + 9999) / 10000)
		        ELSE cost
		    END
		WHERE run_id = ?`,
		tokensIn, tokensOut, imageCount, costUSDMicros, costUSDMicros, runID,
	)
	return err
}

// GetSiteSetting reads a raw JSON value from site_settings by key.
func (s *Store) GetSiteSetting(key string) (json.RawMessage, bool, error) {
	var raw string
	err := s.db.QueryRow("SELECT value_json FROM site_settings WHERE key = ?", key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return json.RawMessage(raw), true, nil
}

// SetSiteSetting upserts a JSON setting into site_settings.
func (s *Store) SetSiteSetting(key string, value json.RawMessage, updatedBy string) error {
	if !json.Valid(value) {
		return errors.New("site_settings value 不是有效的 JSON")
	}
	ts := time.Now().UTC().Format(authTimeLayout)
	_, err := s.db.Exec(`
		INSERT INTO site_settings(key, value_json, updated_by, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
		key, string(value), updatedBy, ts,
	)
	return err
}

// EnsureGuestHMACSecret loads or atomically creates a persistent 32-byte random secret in
// site_settings so guest IP hashes remain stable across server restarts.
func (s *Store) EnsureGuestHMACSecret() ([]byte, error) {
	var secret []byte
	err := s.transact(func(tx *sql.Tx) error {
		var raw string
		err := tx.QueryRow("SELECT value_json FROM site_settings WHERE key = ?", guestHMACSecretKey).Scan(&raw)
		if err == nil {
			var hexStr string
			if json.Unmarshal([]byte(raw), &hexStr) == nil {
				if decoded, decErr := hex.DecodeString(strings.TrimSpace(hexStr)); decErr == nil && len(decoded) == 32 {
					secret = decoded
					return nil
				}
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			return err
		}
		encoded, err := json.Marshal(hex.EncodeToString(buf))
		if err != nil {
			return err
		}
		ts := time.Now().UTC().Format(authTimeLayout)
		if _, err := tx.Exec(`
			INSERT INTO site_settings(key, value_json, updated_by, updated_at)
			VALUES (?, ?, 'system', ?)
			ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
			guestHMACSecretKey, string(encoded), ts,
		); err != nil {
			return err
		}
		secret = buf
		return nil
	})
	return secret, err
}
