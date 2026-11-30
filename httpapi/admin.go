package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"appkitchen/store/sqlitestore"
)

const (
	adminMaxQuotaSetting = 100_000_000
	adminMaxGrantCredits = 10_000
	adminMaxGrantReason  = 200
)

var adminAllowedSettings = []string{
	"daily_credit_quota",
	"guest_daily_credit_quota",
	"global_daily_credit_cap",
	"guest_global_daily_credit_cap",
	"registration_mode",
}

type adminHandler func(http.ResponseWriter, *http.Request, sqlitestore.AdminActor)

// requireAdmin enforces cookie-only admin authentication on every request (completely ignoring
// X-Owner headers), re-verifies role=="admin" && status=="active" via Store.SessionUser, and
// requires CSRF + application/json Content-Type checks on all mutating HTTP methods.
func (p *platform) requireAdmin(next adminHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookieName)
		if err != nil || strings.TrimSpace(c.Value) == "" {
			send(w, http.StatusUnauthorized, map[string]string{
				"error": "请先登录管理员账号",
				"code":  "unauthorized",
			})
			return
		}
		u, err := p.Store.SessionUser(c.Value)
		if err != nil {
			send(w, http.StatusUnauthorized, map[string]string{
				"error": "登录状态已失效，请重新登录",
				"code":  "unauthorized",
			})
			return
		}
		if u.Role != "admin" || u.Status != "active" {
			send(w, http.StatusForbidden, map[string]string{
				"error": "需要管理员权限",
				"code":  "forbidden",
			})
			return
		}
		if isMutatingMethod(r.Method) {
			if !p.checkCSRF(w, r, true) {
				return
			}
			// POST/PUT/PATCH require application/json (defense against HTML form CSRF);
			// bodyless DELETE omits Content-Type (checkCSRF still rejects non-JSON Content-Type if sent).
			if r.Method != http.MethodDelete && !requireJSONContentType(w, r) {
				return
			}
		}
		actor := sqlitestore.AdminActor{
			UserID:       u.ID,
			SessionToken: c.Value,
			IPHash:       p.guestSubject(r),
		}
		next(w, r, actor)
	}
}

func adminWriteError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, sqlitestore.ErrAdminForbidden):
		send(w, http.StatusForbidden, map[string]string{
			"error": "需要管理员权限",
			"code":  "forbidden",
		})
		return true
	case errors.Is(err, sqlitestore.ErrAdminSessionInvalid):
		send(w, http.StatusUnauthorized, map[string]string{
			"error": "登录状态已失效，请重新登录",
			"code":  "unauthorized",
		})
		return true
	case errors.Is(err, sqlitestore.ErrCannotModifySelf):
		send(w, http.StatusBadRequest, map[string]string{
			"error": err.Error(),
			"code":  "cannot_modify_self",
		})
		return true
	case errors.Is(err, sqlitestore.ErrLastAdmin):
		send(w, http.StatusBadRequest, map[string]string{
			"error": err.Error(),
			"code":  "last_admin",
		})
		return true
	case errors.Is(err, sqlitestore.ErrInvalidAdminInput):
		send(w, http.StatusBadRequest, map[string]string{
			"error": err.Error(),
			"code":  "invalid_input",
		})
		return true
	default:
		return false
	}
}

func parsePositiveQueryInt(r *http.Request, name string, defaultVal int) (int, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return defaultVal, true
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 1 {
		return 0, false
	}
	return v, true
}

func parseStrictNonNegIntJSON(raw json.RawMessage, maxVal int) (int, error) {
	trimmed := strings.TrimSpace(string(raw))
	if len(trimmed) == 0 || trimmed[0] < '0' || trimmed[0] > '9' {
		return 0, errors.New("必须为非负整数")
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return 0, errors.New("必须为非负整数")
		}
	}
	v, err := strconv.Atoi(trimmed)
	if err != nil || v < 0 || (maxVal > 0 && v > maxVal) {
		return 0, errors.New("数值超出允许范围")
	}
	return v, nil
}

func parseStrictStringJSON(raw json.RawMessage) (string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", errors.New("必须为字符串")
	}
	var s string
	if err := json.Unmarshal([]byte(trimmed), &s); err != nil {
		return "", errors.New("必须为字符串")
	}
	return s, nil
}

func validDayParam(day string) bool {
	if len(day) != len("2006-01-02") {
		return false
	}
	_, err := time.Parse("2006-01-02", day)
	return err == nil
}

func (p *platform) adminOverview(w http.ResponseWriter, r *http.Request, _ sqlitestore.AdminActor) {
	cfg := p.effectiveQuotaConfig()
	day := strings.TrimSpace(r.URL.Query().Get("day"))
	if day == "" {
		day, _ = sqlitestore.QuotaDay(time.Now(), cfg.Timezone)
	} else if !validDayParam(day) {
		failure(w, http.StatusBadRequest, "day 格式必须为 YYYY-MM-DD")
		return
	}
	stats, err := p.Store.AdminOverview(day, cfg.Timezone, cfg.GlobalDailyCap)
	platformResponse(w, http.StatusOK, stats, err)
}

func (p *platform) adminListUsers(w http.ResponseWriter, r *http.Request, _ sqlitestore.AdminActor) {
	page, ok := parsePositiveQueryInt(r, "page", 1)
	if !ok {
		failure(w, http.StatusBadRequest, "page 必须为正整数")
		return
	}
	limit, ok := parsePositiveQueryInt(r, "limit", 20)
	if !ok {
		failure(w, http.StatusBadRequest, "limit 必须为正整数")
		return
	}
	if limit > 100 {
		limit = 100
	}
	cfg := p.effectiveQuotaConfig()
	day, _ := sqlitestore.QuotaDay(time.Now(), cfg.Timezone)
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	users, total, err := p.Store.AdminListUsers(q, page, limit, day, cfg.DefaultDailyCredits)
	if err != nil {
		platformResponse(w, http.StatusOK, nil, err)
		return
	}
	send(w, http.StatusOK, map[string]any{
		"users": users,
		"total": total,
		"page":  page,
		"limit": limit,
	})
}

func (p *platform) adminUpdateUser(w http.ResponseWriter, r *http.Request, actor sqlitestore.AdminActor) {
	targetID := strings.TrimSpace(r.PathValue("id"))
	if targetID == "" {
		failure(w, http.StatusBadRequest, "缺少用户 ID")
		return
	}
	var rawMap map[string]json.RawMessage
	if !object(w, r, &rawMap, false) {
		return
	}
	if len(rawMap) == 0 {
		failure(w, http.StatusBadRequest, "至少需要提供一个可更新字段")
		return
	}

	var patch sqlitestore.AdminUserPatch
	for k, rawVal := range rawMap {
		switch k {
		case "status":
			s, err := parseStrictStringJSON(rawVal)
			if err != nil || (s != "active" && s != "disabled") {
				failure(w, http.StatusBadRequest, "status 必须为 active 或 disabled")
				return
			}
			patch.Status = &s
		case "role":
			s, err := parseStrictStringJSON(rawVal)
			if err != nil || (s != "user" && s != "admin") {
				failure(w, http.StatusBadRequest, "role 必须为 user 或 admin")
				return
			}
			patch.Role = &s
		case "daily_quota":
			patch.HasDailyQuota = true
			trimmed := strings.TrimSpace(string(rawVal))
			if trimmed == "null" {
				patch.DailyQuota = nil
			} else {
				v, err := parseStrictNonNegIntJSON(rawVal, adminMaxQuotaSetting)
				if err != nil {
					failure(w, http.StatusBadRequest, "daily_quota 必须为非负整数或 null")
					return
				}
				patch.DailyQuota = &v
			}
		default:
			failure(w, http.StatusBadRequest, "不支持的字段: "+k)
			return
		}
	}

	updated, err := p.Store.AdminUpdateUser(actor, targetID, patch)
	if adminWriteError(w, err) {
		return
	}
	platformResponse(w, http.StatusOK, map[string]any{"user": updated}, err)
}

func (p *platform) adminGrantCredits(w http.ResponseWriter, r *http.Request, actor sqlitestore.AdminActor) {
	targetID := strings.TrimSpace(r.PathValue("id"))
	if targetID == "" {
		failure(w, http.StatusBadRequest, "缺少用户 ID")
		return
	}
	var rawMap map[string]json.RawMessage
	if !object(w, r, &rawMap, false) {
		return
	}
	rawCredits, ok := rawMap["credits"]
	if !ok {
		failure(w, http.StatusBadRequest, "缺少 credits 参数")
		return
	}
	credits, err := parseStrictNonNegIntJSON(rawCredits, adminMaxGrantCredits)
	if err != nil || credits < 1 {
		failure(w, http.StatusBadRequest, "credits 必须为 1..10000 的整数")
		return
	}
	reason := ""
	if rawReason, hasReason := rawMap["reason"]; hasReason && strings.TrimSpace(string(rawReason)) != "null" {
		s, err := parseStrictStringJSON(rawReason)
		if err != nil {
			failure(w, http.StatusBadRequest, "reason 必须为字符串")
			return
		}
		reason = strings.TrimSpace(s)
		if utf8.RuneCountInString(reason) > adminMaxGrantReason {
			failure(w, http.StatusBadRequest, "reason 不能超过 200 个字符")
			return
		}
	}
	for k := range rawMap {
		if k != "credits" && k != "reason" {
			failure(w, http.StatusBadRequest, "不支持的字段: "+k)
			return
		}
	}

	cfg := p.effectiveQuotaConfig()
	day, _ := sqlitestore.QuotaDay(time.Now(), cfg.Timezone)
	if err := p.Store.AdminGrantCredits(actor, targetID, day, credits, reason); err != nil {
		if adminWriteError(w, err) {
			return
		}
		platformResponse(w, http.StatusOK, nil, err)
		return
	}

	resp := map[string]any{
		"ok":      true,
		"user_id": targetID,
		"credits": credits,
		"day":     day,
	}
	if targetUser, err := p.Store.UserByID(targetID); err == nil {
		if st, qErr := p.Store.GetQuotaStatus(targetUser.ID, false, targetUser.Role == "admin", targetUser.DailyQuota, cfg); qErr == nil {
			resp["quota"] = st
		}
	}
	send(w, http.StatusOK, resp)
}

func (p *platform) adminResetPassword(w http.ResponseWriter, r *http.Request, actor sqlitestore.AdminActor) {
	targetID := strings.TrimSpace(r.PathValue("id"))
	if targetID == "" {
		failure(w, http.StatusBadRequest, "缺少用户 ID")
		return
	}
	var in struct{}
	if !object(w, r, &in, true) {
		return
	}
	if p.authHashSem != nil {
		select {
		case p.authHashSem <- struct{}{}:
			defer func() { <-p.authHashSem }()
		case <-r.Context().Done():
			failure(w, http.StatusServiceUnavailable, "请求已取消")
			return
		}
	}
	tempPassword, err := p.Store.AdminResetUserPassword(actor, targetID)
	if adminWriteError(w, err) {
		return
	}
	if err != nil {
		platformResponse(w, http.StatusOK, nil, err)
		return
	}
	send(w, http.StatusOK, map[string]any{
		"ok":            true,
		"temp_password": tempPassword,
	})
}

func (p *platform) adminListRuns(w http.ResponseWriter, r *http.Request, _ sqlitestore.AdminActor) {
	page, ok := parsePositiveQueryInt(r, "page", 1)
	if !ok {
		failure(w, http.StatusBadRequest, "page 必须为正整数")
		return
	}
	limit, ok := parsePositiveQueryInt(r, "limit", 30)
	if !ok {
		failure(w, http.StatusBadRequest, "limit 必须为正整数")
		return
	}
	if limit > 100 {
		limit = 100
	}
	day := strings.TrimSpace(r.URL.Query().Get("day"))
	if day != "" && !validDayParam(day) {
		failure(w, http.StatusBadRequest, "day 格式必须为 YYYY-MM-DD")
		return
	}
	filter := sqlitestore.AdminRunFilter{
		Subject: strings.TrimSpace(r.URL.Query().Get("subject")),
		Day:     day,
		Outcome: strings.TrimSpace(r.URL.Query().Get("outcome")),
		Page:    page,
		Limit:   limit,
	}
	runs, total, err := p.Store.AdminListRuns(filter)
	if err != nil {
		platformResponse(w, http.StatusOK, nil, err)
		return
	}
	send(w, http.StatusOK, map[string]any{
		"runs":  runs,
		"total": total,
		"page":  page,
		"limit": limit,
	})
}

func (p *platform) adminSettingsPayload() map[string]any {
	cfg := p.effectiveQuotaConfig()
	envLocked := make(map[string]bool, len(adminAllowedSettings))
	for _, key := range adminAllowedSettings {
		envLocked[key] = p.EnvLocked[key]
	}
	modelsRO := p.ModelsReadonly
	if p.Provider != nil {
		snap := p.Provider.Current()
		baseURL := sanitizeReadonlyBaseURL(snap.BaseURL)
		if baseURL == "" && p.ConnectionEnvLocked {
			baseURL = sanitizeReadonlyBaseURL(p.EnvBaseURL)
		}
		keyLast4 := snap.KeyLast4
		if keyLast4 == "" && p.ConnectionEnvLocked {
			keyLast4 = maskKeyLast4(p.EnvAPIKey)
		}
		modelsRO = ModelsReadonly{
			BaseURL:     baseURL,
			KeySet:      p.activeKeySet(snap),
			KeyLast4:    keyLast4,
			ModelFast:   snap.Models.Fast,
			ModelStrong: snap.Models.Strong,
			ModelImage:  snap.ImageModel,
		}
	}
	return map[string]any{
		"daily_credit_quota":            cfg.DefaultDailyCredits,
		"guest_daily_credit_quota":      cfg.GuestDailyCredits,
		"global_daily_credit_cap":       cfg.GlobalDailyCap,
		"guest_global_daily_credit_cap": cfg.GuestGlobalDailyCap,
		"registration_mode":             p.effectiveRegistrationMode(),
		"quota_timezone":                cfg.Timezone.String(),
		"env_locked":                    envLocked,
		"models_readonly":               modelsRO,
	}
}

func (p *platform) adminGetSettings(w http.ResponseWriter, r *http.Request, _ sqlitestore.AdminActor) {
	send(w, http.StatusOK, p.adminSettingsPayload())
}

func (p *platform) adminPatchSettings(w http.ResponseWriter, r *http.Request, actor sqlitestore.AdminActor) {
	var rawMap map[string]json.RawMessage
	if !object(w, r, &rawMap, false) {
		return
	}
	if len(rawMap) == 0 {
		failure(w, http.StatusBadRequest, "没有可更新的配置项")
		return
	}

	updates := make(map[string]any, len(rawMap))
	for k, rawVal := range rawMap {
		switch k {
		case "daily_credit_quota", "guest_daily_credit_quota", "global_daily_credit_cap", "guest_global_daily_credit_cap":
			if p.EnvLocked[k] {
				send(w, http.StatusBadRequest, map[string]string{
					"error": "配置项 " + k + " 已被环境变量锁定，无法在线修改",
					"code":  "setting_env_locked",
				})
				return
			}
			v, err := parseStrictNonNegIntJSON(rawVal, adminMaxQuotaSetting)
			if err != nil {
				failure(w, http.StatusBadRequest, k+" 必须为非负整数")
				return
			}
			updates[k] = v
		case "registration_mode":
			if p.EnvLocked[k] {
				send(w, http.StatusBadRequest, map[string]string{
					"error": "配置项 registration_mode 已被环境变量锁定，无法在线修改",
					"code":  "setting_env_locked",
				})
				return
			}
			s, err := parseStrictStringJSON(rawVal)
			if err != nil {
				failure(w, http.StatusBadRequest, "registration_mode 必须为 open 或 closed")
				return
			}
			s = strings.ToLower(strings.TrimSpace(s))
			if s != "open" && s != "closed" {
				failure(w, http.StatusBadRequest, "registration_mode 必须为 open 或 closed")
				return
			}
			updates[k] = s
		default:
			failure(w, http.StatusBadRequest, "不支持的配置项: "+k)
			return
		}
	}

	if err := p.Store.AdminUpdateSettings(actor, updates); err != nil {
		if adminWriteError(w, err) {
			return
		}
		platformResponse(w, http.StatusOK, nil, err)
		return
	}
	send(w, http.StatusOK, p.adminSettingsPayload())
}

func (p *platform) adminListAudit(w http.ResponseWriter, r *http.Request, _ sqlitestore.AdminActor) {
	page, ok := parsePositiveQueryInt(r, "page", 1)
	if !ok {
		failure(w, http.StatusBadRequest, "page 必须为正整数")
		return
	}
	limit, ok := parsePositiveQueryInt(r, "limit", 30)
	if !ok {
		failure(w, http.StatusBadRequest, "limit 必须为正整数")
		return
	}
	if limit > 100 {
		limit = 100
	}
	rows, total, err := p.Store.AdminListAudit(page, limit)
	if err != nil {
		platformResponse(w, http.StatusOK, nil, err)
		return
	}
	send(w, http.StatusOK, map[string]any{
		"audit": rows,
		"total": total,
		"page":  page,
		"limit": limit,
	})
}
