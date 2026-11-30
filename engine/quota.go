package engine

import (
	"errors"
	"time"
)

var (
	ErrQuotaExceeded           = errors.New("今日积分已用完")
	ErrCapacityExhausted       = errors.New("今日全站构建额度已满，请明日再试")
	ErrGuestGenerationDisabled = errors.New("请登录后开始构建")
	ErrTooManyConcurrentRuns   = errors.New("当前已有运行中的任务，请稍候")
	ErrClarifyNotPending       = errors.New("当前没有待回答的澄清问题")
)

// QuotaConfig defines site-wide daily credit quota limits and day-boundary timezone.
type QuotaConfig struct {
	DefaultDailyCredits int
	GuestDailyCredits   int
	GlobalDailyCap      int
	GuestGlobalDailyCap int
	Timezone            *time.Location
}

// DefaultQuotaConfig returns the default production quota settings (100 user / 0 guest, UTC).
// Registered users receive daily credits upon sign-up; guests can browse/demo freely and are
// prompted to sign in to build unless an admin explicitly enables guest trial credits.
func DefaultQuotaConfig() QuotaConfig {
	return QuotaConfig{
		DefaultDailyCredits: 100,
		GuestDailyCredits:   0,
		GlobalDailyCap:      0,
		GuestGlobalDailyCap: 0,
		Timezone:            time.UTC,
	}
}

// QuotaStatus describes a subject's current daily credit balance for API responses.
type QuotaStatus struct {
	Limit     int    `json:"limit"`
	Used      int    `json:"used"`
	Remaining int    `json:"remaining"`
	Unlimited bool   `json:"unlimited"`
	Unit      string `json:"unit"`
	ResetsAt  string `json:"resets_at"`
}

// RunQuotaCheck carries subject and policy parameters checked atomically when starting a run.
type RunQuotaCheck struct {
	Subject       string
	IsGuest       bool
	IsAdmin       bool
	Kind          string
	ParentRunID   string
	PersonalLimit *int
	Policy        QuotaConfig
}

// RunUsageSettlement carries final measured usage settled when a run finishes.
type RunUsageSettlement struct {
	RunID            string
	Outcome          string
	CommittedVersion int
	TokensIn         int
	TokensOut        int
	ImageCount       int
	CostUSDMicros    int64
	Credits          int
	Model            string
	DurationMS       int64
}
