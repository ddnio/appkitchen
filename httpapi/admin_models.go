package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"appkitchen/engine/llm"
	"appkitchen/store/sqlitestore"
)

const (
	defaultModelTestRateLimit = 10
	modelTestTimeout          = 10 * time.Second
	modelTestMaxBodyBytes     = 4 * 1024
	maxModelNameLength        = 128
	maxPricingRateUSD         = 1000.0
)

func maskKeyLast4(apiKey string) string {
	trimmed := strings.TrimSpace(apiKey)
	if len(trimmed) > 4 {
		return trimmed[len(trimmed)-4:]
	}
	return ""
}

func isDisabledImageModel(model string) bool {
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "", "off", "none", "disabled":
		return true
	default:
		return false
	}
}

func validModelName(name string) bool {
	if name == "" || len(name) > maxModelNameLength {
		return false
	}
	for _, r := range name {
		if r <= 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func parseStrictFloatJSON(raw json.RawMessage, minVal, maxVal float64) (float64, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed[0] == '"' || trimmed[0] == '{' || trimmed[0] == '[' || trimmed == "true" || trimmed == "false" {
		return 0, errors.New("必须为有效数字")
	}
	var v float64
	if err := json.Unmarshal([]byte(trimmed), &v); err != nil {
		return 0, errors.New("必须为有效数字")
	}
	if math.IsNaN(v) || math.IsInf(v, 0) || v < minVal || v > maxVal {
		return 0, fmt.Errorf("费率必须在 %g 到 %g 之间", minVal, maxVal)
	}
	return v, nil
}

func (p *platform) activeKeySet(snap *llm.ProviderSnapshot) bool {
	if p.ConnectionEnvLocked {
		return strings.TrimSpace(p.EnvAPIKey) != ""
	}
	if snap != nil && (snap.Chat != nil || snap.KeyLast4 != "") {
		return true
	}
	if p.Store != nil {
		if row, err := p.Store.GetModelSettings(); err == nil && row != nil && len(row.APIKeyEnc) > 0 {
			return true
		}
	}
	return false
}

func (p *platform) adminModelsPayload() map[string]any {
	var (
		baseURL     string
		keySet      bool
		keyLast4    string
		source      = "none"
		modelFast   string
		modelStrong string
		modelImage  string
		pricing     = llm.DefaultPricingConfig()
		version     int
	)

	if p.Provider != nil {
		snap := p.Provider.Current()
		baseURL = sanitizeReadonlyBaseURL(snap.BaseURL)
		if baseURL == "" && p.ConnectionEnvLocked {
			baseURL = sanitizeReadonlyBaseURL(p.EnvBaseURL)
		}
		keySet = p.activeKeySet(snap)
		keyLast4 = snap.KeyLast4
		if keyLast4 == "" && p.ConnectionEnvLocked {
			keyLast4 = maskKeyLast4(p.EnvAPIKey)
		}
		if p.ConnectionEnvLocked {
			source = "env"
		} else if snap.Source == "db" || (baseURL != "" && keySet) {
			source = "db"
		} else {
			source = "none"
		}
		modelFast = snap.Models.Fast
		modelStrong = snap.Models.Strong
		modelImage = snap.ImageModel
		pricing = snap.Pricing.EffectivePricingConfig(snap.Models, snap.ImageModel)
		version = snap.Version
	} else {
		baseURL = sanitizeReadonlyBaseURL(p.ModelsReadonly.BaseURL)
		keySet = p.ModelsReadonly.KeySet
		keyLast4 = p.ModelsReadonly.KeyLast4
		if p.ConnectionEnvLocked {
			source = "env"
		} else if baseURL != "" && keySet {
			source = "db"
		}
		modelFast = p.ModelsReadonly.ModelFast
		modelStrong = p.ModelsReadonly.ModelStrong
		modelImage = p.ModelsReadonly.ModelImage
		if p.Pricing != nil {
			pricing = p.Pricing.EffectivePricingConfig(llm.Models{Fast: modelFast, Strong: modelStrong}, modelImage)
		}
	}

	return map[string]any{
		"base_url":                baseURL,
		"key_set":                 keySet,
		"key_last4":               keyLast4,
		"connection_source":       source,
		"connection_env_locked":   p.ConnectionEnvLocked,
		"model_fast":              modelFast,
		"model_strong":            modelStrong,
		"model_image":             modelImage,
		"pricing":                 pricing,
		"version":                 version,
		"allow_private_base_url":  p.AllowPrivateLLMBaseURL,
		"allow_insecure_base_url": p.AllowInsecureLLMBaseURL,
	}
}

func (p *platform) adminGetModels(w http.ResponseWriter, r *http.Request, _ sqlitestore.AdminActor) {
	send(w, http.StatusOK, p.adminModelsPayload())
}

func (p *platform) adminPatchModels(w http.ResponseWriter, r *http.Request, actor sqlitestore.AdminActor) {
	var rawMap map[string]json.RawMessage
	if !object(w, r, &rawMap, false) {
		return
	}
	if len(rawMap) == 0 {
		failure(w, http.StatusBadRequest, "没有可更新的模型配置项")
		return
	}

	var (
		hasBaseURL, hasAPIKey, hasModelFast, hasModelStrong, hasModelImage, hasPricing bool
		reqBaseURL, reqAPIKey, reqModelFast, reqModelStrong, reqModelImage             string
		pricingPatch                                                                   map[string]float64
	)

	for k, rawVal := range rawMap {
		switch k {
		case "base_url":
			s, err := parseStrictStringJSON(rawVal)
			if err != nil {
				failure(w, http.StatusBadRequest, "base_url 必须为字符串")
				return
			}
			hasBaseURL = true
			reqBaseURL = strings.TrimSpace(s)
		case "api_key":
			s, err := parseStrictStringJSON(rawVal)
			if err != nil {
				failure(w, http.StatusBadRequest, "api_key 必须为字符串")
				return
			}
			hasAPIKey = true
			reqAPIKey = strings.TrimSpace(s)
		case "model_fast":
			s, err := parseStrictStringJSON(rawVal)
			if err != nil {
				failure(w, http.StatusBadRequest, "model_fast 必须为字符串")
				return
			}
			hasModelFast = true
			reqModelFast = strings.TrimSpace(s)
		case "model_strong":
			s, err := parseStrictStringJSON(rawVal)
			if err != nil {
				failure(w, http.StatusBadRequest, "model_strong 必须为字符串")
				return
			}
			hasModelStrong = true
			reqModelStrong = strings.TrimSpace(s)
		case "model_image":
			s, err := parseStrictStringJSON(rawVal)
			if err != nil {
				failure(w, http.StatusBadRequest, "model_image 必须为字符串")
				return
			}
			hasModelImage = true
			reqModelImage = strings.TrimSpace(s)
		case "pricing":
			trimmed := strings.TrimSpace(string(rawVal))
			if len(trimmed) == 0 || trimmed[0] != '{' {
				failure(w, http.StatusBadRequest, "pricing 必须为 JSON 对象")
				return
			}
			var rawPricing map[string]json.RawMessage
			if err := json.Unmarshal([]byte(trimmed), &rawPricing); err != nil || len(rawPricing) == 0 {
				failure(w, http.StatusBadRequest, "pricing 必须为非空 JSON 对象")
				return
			}
			pricingPatch = make(map[string]float64, len(rawPricing))
			for pk, pv := range rawPricing {
				switch pk {
				case "fast_input_per_1m_usd", "fast_output_per_1m_usd",
					"strong_input_per_1m_usd", "strong_output_per_1m_usd",
					"image_per_unit_usd":
					v, err := parseStrictFloatJSON(pv, 0, maxPricingRateUSD)
					if err != nil {
						failure(w, http.StatusBadRequest, pk+" "+err.Error())
						return
					}
					pricingPatch[pk] = v
				default:
					failure(w, http.StatusBadRequest, "不支持的费率字段: "+pk)
					return
				}
			}
			hasPricing = true
		default:
			failure(w, http.StatusBadRequest, "不支持的配置字段: "+k)
			return
		}
	}

	if p.ConnectionEnvLocked {
		const envLockedMsg = "网关连接由环境变量锁定，仅支持热修改模型名与费率"
		if hasAPIKey && reqAPIKey != "" {
			failure(w, http.StatusBadRequest, envLockedMsg)
			return
		}
		if hasBaseURL {
			normReq := strings.TrimRight(reqBaseURL, "/")
			normEnv := strings.TrimRight(strings.TrimSpace(p.EnvBaseURL), "/")
			if normReq != normEnv || (!hasModelFast && !hasModelStrong && !hasModelImage && !hasPricing) {
				failure(w, http.StatusBadRequest, envLockedMsg)
				return
			}
		}
		if hasAPIKey && !hasModelFast && !hasModelStrong && !hasModelImage && !hasPricing {
			failure(w, http.StatusBadRequest, envLockedMsg)
			return
		}
	}

	p.modelMu.Lock()
	defer p.modelMu.Unlock()

	dbRow, err := p.Store.GetModelSettings()
	if err != nil {
		platformResponse(w, http.StatusOK, nil, err)
		return
	}

	var curSnap *llm.ProviderSnapshot
	if p.Provider != nil {
		curSnap = p.Provider.Current()
	}

	var (
		dbBaseURL      string
		dbKeyEnc       []byte
		dbKeyLast4     string
		activeBaseURL  string
		activeAPIKey   string
		activeKeyLast4 string
		activeSource   string
		changedFields  []string
	)

	if p.ConnectionEnvLocked {
		if dbRow != nil {
			dbBaseURL = dbRow.BaseURL
			dbKeyEnc = dbRow.APIKeyEnc
			dbKeyLast4 = dbRow.APIKeyLast4
		}
		activeSource = "env"
		envURL := strings.TrimSpace(p.EnvBaseURL)
		if envURL != "" {
			normEnv, err := llm.ValidateEndpointURL(envURL, p.AllowInsecureLLMBaseURL)
			if err != nil {
				failure(w, http.StatusBadRequest, "环境变量 LLM_BASE_URL 无效: "+err.Error())
				return
			}
			activeBaseURL = normEnv
		}
		activeAPIKey = strings.TrimSpace(p.EnvAPIKey)
		activeKeyLast4 = maskKeyLast4(activeAPIKey)
	} else {
		curDBBaseURL := ""
		if dbRow != nil {
			curDBBaseURL = strings.TrimRight(strings.TrimSpace(dbRow.BaseURL), "/")
		}
		if hasBaseURL {
			normURL, err := llm.ValidateEndpointURL(reqBaseURL, p.AllowInsecureLLMBaseURL)
			if err != nil {
				failure(w, http.StatusBadRequest, err.Error())
				return
			}
			if normURL != curDBBaseURL {
				if reqAPIKey == "" {
					failure(w, http.StatusBadRequest, "修改网关地址时必须重新填写 API Key")
					return
				}
				changedFields = append(changedFields, "base_url")
			}
			dbBaseURL = normURL
		} else {
			if curDBBaseURL == "" {
				failure(w, http.StatusBadRequest, "请先填写网关地址 (Base URL)")
				return
			}
			normURL, err := llm.ValidateEndpointURL(curDBBaseURL, p.AllowInsecureLLMBaseURL)
			if err != nil {
				failure(w, http.StatusBadRequest, err.Error())
				return
			}
			dbBaseURL = normURL
		}

		if reqAPIKey != "" {
			enc, err := sqlitestore.SealAPIKey(p.MasterKey, dbBaseURL, reqAPIKey)
			if err != nil {
				failure(w, http.StatusBadRequest, err.Error())
				return
			}
			dbKeyEnc = enc
			dbKeyLast4 = maskKeyLast4(reqAPIKey)
			activeAPIKey = reqAPIKey
			changedFields = append(changedFields, "api_key")
		} else {
			if dbRow == nil || len(dbRow.APIKeyEnc) == 0 {
				failure(w, http.StatusBadRequest, "修改网关地址时必须重新填写 API Key")
				return
			}
			plain, err := sqlitestore.OpenAPIKey(p.MasterKey, curDBBaseURL, dbRow.APIKeyEnc)
			if err != nil {
				failure(w, http.StatusBadRequest, "无法解密已保存的 API Key，请重新填写")
				return
			}
			dbKeyEnc = dbRow.APIKeyEnc
			dbKeyLast4 = dbRow.APIKeyLast4
			activeAPIKey = plain
		}

		activeBaseURL = dbBaseURL
		activeKeyLast4 = dbKeyLast4
		activeSource = "db"
	}

	// Resolve model names.
	curFast, curStrong, curImage := "", "", ""
	if curSnap != nil {
		curFast = curSnap.Models.Fast
		curStrong = curSnap.Models.Strong
		curImage = curSnap.ImageModel
	} else {
		curFast = p.ModelsReadonly.ModelFast
		curStrong = p.ModelsReadonly.ModelStrong
		curImage = p.ModelsReadonly.ModelImage
	}

	modelFast := curFast
	if hasModelFast {
		if reqModelFast != curFast {
			changedFields = append(changedFields, "model_fast")
		}
		modelFast = reqModelFast
	}
	modelStrong := curStrong
	if hasModelStrong {
		if reqModelStrong != curStrong {
			changedFields = append(changedFields, "model_strong")
		}
		modelStrong = reqModelStrong
	}
	modelImage := curImage
	if hasModelImage {
		if reqModelImage != curImage {
			changedFields = append(changedFields, "model_image")
		}
		modelImage = reqModelImage
	}

	if !validModelName(modelFast) {
		failure(w, http.StatusBadRequest, "model_fast 不能为空且不能包含空白或控制字符")
		return
	}
	if !validModelName(modelStrong) {
		failure(w, http.StatusBadRequest, "model_strong 不能为空且不能包含空白或控制字符")
		return
	}
	if !isDisabledImageModel(modelImage) && !validModelName(modelImage) {
		failure(w, http.StatusBadRequest, "model_image 必须为有效的模型名或 off")
		return
	}

	// Resolve pricing config.
	var newPricing llm.PricingConfig
	if curSnap != nil && curSnap.Pricing != nil {
		newPricing = curSnap.Pricing.EffectivePricingConfig(curSnap.Models, curSnap.ImageModel)
	} else if p.Pricing != nil {
		newPricing = p.Pricing.EffectivePricingConfig(llm.Models{Fast: curFast, Strong: curStrong}, curImage)
	} else {
		newPricing = llm.DefaultPricingConfig()
	}
	if hasPricing {
		if v, ok := pricingPatch["fast_input_per_1m_usd"]; ok {
			newPricing.FastInputPer1MUSD = v
		}
		if v, ok := pricingPatch["fast_output_per_1m_usd"]; ok {
			newPricing.FastOutputPer1MUSD = v
		}
		if v, ok := pricingPatch["strong_input_per_1m_usd"]; ok {
			newPricing.StrongInputPer1MUSD = v
		}
		if v, ok := pricingPatch["strong_output_per_1m_usd"]; ok {
			newPricing.StrongOutputPer1MUSD = v
		}
		if v, ok := pricingPatch["image_per_unit_usd"]; ok {
			newPricing.ImagePerUnitUSD = v
		}
		changedFields = append(changedFields, "pricing")
	}
	pricesBytes, err := json.Marshal(newPricing)
	if err != nil {
		platformResponse(w, http.StatusOK, nil, err)
		return
	}

	if len(changedFields) == 0 {
		for k := range rawMap {
			changedFields = append(changedFields, k)
		}
	}

	// Construct new clients & PricingTable BEFORE touching the database.
	models := llm.Models{Fast: modelFast, Strong: modelStrong}
	pricingTable := llm.BuildPricingTable(models, modelImage, newPricing)
	var (
		chatClient  llm.Client
		imageClient llm.ImageClient
	)
	if activeBaseURL != "" && activeAPIKey != "" {
		safeHTTP := llm.NewSafeHTTPClient(p.AllowPrivateLLMBaseURL)
		chatClient, err = llm.NewOpenAI(llm.Config{
			BaseURL:  activeBaseURL,
			APIKey:   activeAPIKey,
			Models:   models,
			JSONMode: p.EnvJSONMode,
			HTTP:     safeHTTP,
		})
		if err != nil {
			failure(w, http.StatusBadRequest, err.Error())
			return
		}
		if !isDisabledImageModel(modelImage) {
			imgClient, imgErr := llm.NewOpenAIImageClient(llm.ImageConfig{
				BaseURL: activeBaseURL,
				APIKey:  activeAPIKey,
				Model:   modelImage,
				HTTP:    safeHTTP,
			})
			if imgErr != nil {
				failure(w, http.StatusBadRequest, imgErr.Error())
				return
			}
			imageClient = imgClient
		}
	}

	// Persist DB + audit atomically; ONLY swap Provider after commit succeeds!
	newVersion, err := p.Store.AdminSaveModelSettings(actor, sqlitestore.ModelSettingsRow{
		BaseURL:     dbBaseURL,
		APIKeyEnc:   dbKeyEnc,
		APIKeyLast4: dbKeyLast4,
		ModelFast:   modelFast,
		ModelStrong: modelStrong,
		ModelImage:  modelImage,
		PricesJSON:  string(pricesBytes),
	}, changedFields)
	if err != nil {
		if adminWriteError(w, err) {
			return
		}
		platformResponse(w, http.StatusOK, nil, err)
		return
	}

	if p.Provider != nil {
		p.Provider.Swap(&llm.ProviderSnapshot{
			Chat:       chatClient,
			Image:      imageClient,
			Models:     models,
			ImageModel: modelImage,
			Pricing:    pricingTable,
			Version:    newVersion,
			BaseURL:    activeBaseURL,
			KeyLast4:   activeKeyLast4,
			Source:     activeSource,
		})
	}
	send(w, http.StatusOK, p.adminModelsPayload())
}

func (p *platform) resolveActiveConnection() (activeBaseURL, activeAPIKey string, activeModels llm.Models, err error) {
	p.modelMu.Lock()
	defer p.modelMu.Unlock()

	if p.Provider != nil {
		activeModels = p.Provider.Models()
	}
	if p.ConnectionEnvLocked {
		rawURL := strings.TrimSpace(p.EnvBaseURL)
		if rawURL != "" {
			if norm, normErr := llm.ValidateEndpointURL(rawURL, p.AllowInsecureLLMBaseURL); normErr == nil {
				activeBaseURL = norm
			} else {
				activeBaseURL = strings.TrimRight(rawURL, "/")
			}
		}
		activeAPIKey = strings.TrimSpace(p.EnvAPIKey)
		return activeBaseURL, activeAPIKey, activeModels, nil
	}
	if p.Store == nil {
		return "", "", activeModels, nil
	}
	row, err := p.Store.GetModelSettings()
	if err != nil || row == nil {
		return "", "", activeModels, err
	}
	activeBaseURL = strings.TrimRight(strings.TrimSpace(row.BaseURL), "/")
	if len(row.APIKeyEnc) > 0 && activeBaseURL != "" {
		plain, decErr := sqlitestore.OpenAPIKey(p.MasterKey, activeBaseURL, row.APIKeyEnc)
		if decErr != nil {
			return activeBaseURL, "", activeModels, nil
		}
		activeAPIKey = plain
	}
	return activeBaseURL, activeAPIKey, activeModels, nil
}

func checkModelsFound(body []byte, wantFast, wantStrong string) bool {
	targets := make([]string, 0, 2)
	if wantFast != "" {
		targets = append(targets, wantFast)
	}
	if wantStrong != "" && wantStrong != wantFast {
		targets = append(targets, wantStrong)
	}

	var parsed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil {
		if len(targets) == 0 {
			return len(parsed.Data) > 0
		}
		foundSet := make(map[string]struct{}, len(parsed.Data))
		for _, item := range parsed.Data {
			foundSet[item.ID] = struct{}{}
		}
		for _, target := range targets {
			if _, ok := foundSet[target]; !ok {
				return false
			}
		}
		return true
	}

	// Body may have been truncated at the 4KB cap; do a safe substring check for JSON-encoded IDs.
	raw := string(body)
	if len(targets) == 0 {
		return strings.Contains(raw, `"id"`)
	}
	for _, target := range targets {
		encoded, err := json.Marshal(target)
		if err != nil {
			return false
		}
		needleCompact := `"id":` + string(encoded)
		needleSpaced := `"id": ` + string(encoded)
		if !strings.Contains(raw, needleCompact) && !strings.Contains(raw, needleSpaced) {
			return false
		}
	}
	return true
}

func (p *platform) adminTestModels(w http.ResponseWriter, r *http.Request, actor sqlitestore.AdminActor) {
	if p.modelTestLimiter != nil && !p.modelTestLimiter.allow(actor.UserID, time.Now()) {
		w.Header().Set("Retry-After", "60")
		send(w, http.StatusTooManyRequests, map[string]string{
			"error": "测试连接过于频繁，请稍后再试",
			"code":  "rate_limited",
		})
		return
	}

	var rawMap map[string]json.RawMessage
	if !object(w, r, &rawMap, true) {
		return
	}
	var reqBaseURL, reqAPIKey, reqModelFast, reqModelStrong string
	for k, rawVal := range rawMap {
		s, err := parseStrictStringJSON(rawVal)
		if err != nil {
			failure(w, http.StatusBadRequest, k+" 必须为字符串")
			return
		}
		switch k {
		case "base_url":
			reqBaseURL = strings.TrimSpace(s)
		case "api_key":
			reqAPIKey = strings.TrimSpace(s)
		case "model_fast":
			reqModelFast = strings.TrimSpace(s)
		case "model_strong":
			reqModelStrong = strings.TrimSpace(s)
		default:
			failure(w, http.StatusBadRequest, "不支持的测试字段: "+k)
			return
		}
	}

	activeBaseURL, activeAPIKey, activeModels, err := p.resolveActiveConnection()
	if err != nil {
		platformResponse(w, http.StatusOK, nil, err)
		return
	}

	var targetURL string
	if reqBaseURL != "" {
		normURL, err := llm.ValidateEndpointURL(reqBaseURL, p.AllowInsecureLLMBaseURL)
		if err != nil {
			failure(w, http.StatusBadRequest, err.Error())
			return
		}
		targetURL = normURL
	} else {
		if activeBaseURL == "" {
			failure(w, http.StatusBadRequest, "请提供网关地址 (Base URL)")
			return
		}
		normURL, err := llm.ValidateEndpointURL(activeBaseURL, p.AllowInsecureLLMBaseURL)
		if err != nil {
			failure(w, http.StatusBadRequest, err.Error())
			return
		}
		targetURL = normURL
	}

	// Anti-exfiltration rule: never send a stored API key to any URL other than the active URL.
	var targetKey string
	if reqAPIKey != "" {
		targetKey = reqAPIKey
	} else {
		if reqBaseURL != "" && targetURL != activeBaseURL {
			failure(w, http.StatusBadRequest, "测试新网关地址时必须提供 API Key")
			return
		}
		if activeAPIKey == "" {
			failure(w, http.StatusBadRequest, "尚未配置 API Key，请提供 API Key 进行测试")
			return
		}
		targetKey = activeAPIKey
	}

	wantFast := reqModelFast
	if wantFast == "" {
		wantFast = activeModels.Fast
	}
	wantStrong := reqModelStrong
	if wantStrong == "" {
		wantStrong = activeModels.Strong
	}

	ctx, cancel := context.WithTimeout(r.Context(), modelTestTimeout)
	defer cancel()

	client := llm.NewSafeHTTPClient(p.AllowPrivateLLMBaseURL)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL+"/models", nil)
	if err != nil {
		failure(w, http.StatusBadRequest, "构建测试请求失败")
		return
	}
	httpReq.Header.Set("Authorization", "Bearer "+targetKey)
	httpReq.Header.Set("Accept", "application/json")

	start := time.Now()
	res, err := client.Do(httpReq)
	latencyMS := time.Since(start).Milliseconds()
	if err != nil {
		safeErr := llm.SafeTransportError(err)
		send(w, http.StatusOK, map[string]any{
			"ok":          false,
			"http_status": 0,
			"latency_ms":  latencyMS,
			"model_found": false,
			"error":       llm.RedactSecret(safeErr.Error(), targetKey),
		})
		return
	}
	defer res.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(res.Body, modelTestMaxBodyBytes))
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		send(w, http.StatusOK, map[string]any{
			"ok":          true,
			"http_status": res.StatusCode,
			"latency_ms":  latencyMS,
			"model_found": checkModelsFound(body, wantFast, wantStrong),
			"error":       "",
		})
		return
	}

	errMsg := fmt.Sprintf("上游网关返回 HTTP %d", res.StatusCode)
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		errMsg = fmt.Sprintf("上游网关返回重定向 HTTP %d（已禁止跳转）", res.StatusCode)
	}
	send(w, http.StatusOK, map[string]any{
		"ok":          false,
		"http_status": res.StatusCode,
		"latency_ms":  latencyMS,
		"model_found": false,
		"error":       llm.RedactSecret(errMsg, targetKey),
	})
}
