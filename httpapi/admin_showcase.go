package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"appkitchen/store/sqlitestore"
)

func parseStrictIntJSON(raw json.RawMessage, minVal, maxVal int) (int, error) {
	trimmed := strings.TrimSpace(string(raw))
	if len(trimmed) == 0 {
		return 0, errors.New("必须为整数")
	}
	start := 0
	if trimmed[0] == '-' {
		if len(trimmed) == 1 {
			return 0, errors.New("必须为整数")
		}
		start = 1
	}
	for i := start; i < len(trimmed); i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return 0, errors.New("必须为整数")
		}
	}
	v, err := strconv.Atoi(trimmed)
	if err != nil || v < minVal || v > maxVal {
		return 0, errors.New("数值超出允许范围")
	}
	return v, nil
}

func (p *platform) adminGetShowcase(w http.ResponseWriter, r *http.Request, _ sqlitestore.AdminActor) {
	mode, err := p.Store.GetShowcaseMode()
	if err != nil {
		platformResponse(w, http.StatusOK, nil, err)
		return
	}
	items, err := p.Store.AdminListShowcase()
	if err != nil {
		platformResponse(w, http.StatusOK, nil, err)
		return
	}
	var homeExamples any
	if raw, ok, err := p.Store.GetSiteSetting("home_examples"); err == nil && ok && json.Valid(raw) {
		homeExamples = raw
	}
	send(w, http.StatusOK, map[string]any{
		"showcase_mode": mode,
		"items":         items,
		"home_examples": homeExamples,
	})
}

func (p *platform) adminSetShowcaseMode(w http.ResponseWriter, r *http.Request, actor sqlitestore.AdminActor) {
	var rawMap map[string]json.RawMessage
	if !object(w, r, &rawMap, false) {
		return
	}
	for k := range rawMap {
		if k != "showcase_mode" {
			failure(w, http.StatusBadRequest, "不支持的字段: "+k)
			return
		}
	}
	rawMode, ok := rawMap["showcase_mode"]
	if !ok {
		failure(w, http.StatusBadRequest, "缺少 showcase_mode 字段")
		return
	}
	mode, err := parseStrictStringJSON(rawMode)
	if err != nil {
		failure(w, http.StatusBadRequest, "showcase_mode 必须为 curated 或 open")
		return
	}
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != sqlitestore.ShowcaseModeCurated && mode != sqlitestore.ShowcaseModeOpen {
		failure(w, http.StatusBadRequest, "showcase_mode 必须为 curated 或 open")
		return
	}
	if err := p.Store.AdminSetShowcaseMode(actor, mode); err != nil {
		if adminWriteError(w, err) {
			return
		}
		platformResponse(w, http.StatusOK, nil, err)
		return
	}
	send(w, http.StatusOK, map[string]any{
		"ok":            true,
		"showcase_mode": mode,
	})
}

func (p *platform) adminUpsertShowcaseEntry(w http.ResponseWriter, r *http.Request, actor sqlitestore.AdminActor) {
	projectID := strings.TrimSpace(r.PathValue("projectId"))
	if projectID == "" {
		failure(w, http.StatusBadRequest, "缺少项目 ID")
		return
	}
	var rawMap map[string]json.RawMessage
	if !object(w, r, &rawMap, false) {
		return
	}
	for k := range rawMap {
		if k != "state" && k != "rank" && k != "expected_version" {
			failure(w, http.StatusBadRequest, "不支持的字段: "+k)
			return
		}
	}
	rawState, ok := rawMap["state"]
	if !ok {
		failure(w, http.StatusBadRequest, "缺少 state 字段")
		return
	}
	state, err := parseStrictStringJSON(rawState)
	if err != nil {
		failure(w, http.StatusBadRequest, "state 必须为 featured 或 hidden")
		return
	}
	state = strings.ToLower(strings.TrimSpace(state))
	if state != sqlitestore.ShowcaseStateFeatured && state != sqlitestore.ShowcaseStateHidden {
		failure(w, http.StatusBadRequest, "state 必须为 featured 或 hidden")
		return
	}
	rank := 0
	if rawRank, hasRank := rawMap["rank"]; hasRank && strings.TrimSpace(string(rawRank)) != "null" {
		v, err := parseStrictIntJSON(rawRank, -100_000, 100_000)
		if err != nil {
			failure(w, http.StatusBadRequest, "rank 必须为整数")
			return
		}
		rank = v
	}
	var expectedVersion *int
	if rawVer, hasVer := rawMap["expected_version"]; hasVer && strings.TrimSpace(string(rawVer)) != "null" {
		v, err := parseStrictNonNegIntJSON(rawVer, 1_000_000)
		if err != nil || v < 1 {
			failure(w, http.StatusBadRequest, "expected_version 必须为正整数")
			return
		}
		expectedVersion = &v
	}

	if err := p.Store.AdminUpsertShowcaseEntryWithVersion(actor, projectID, state, rank, expectedVersion); err != nil {
		if errors.Is(err, sqlitestore.ErrShowcaseVersionConflict) {
			send(w, http.StatusConflict, map[string]string{
				"code":  "version_conflict",
				"error": err.Error(),
			})
			return
		}
		if adminWriteError(w, err) {
			return
		}
		platformResponse(w, http.StatusOK, nil, err)
		return
	}
	send(w, http.StatusOK, map[string]any{
		"ok":         true,
		"project_id": projectID,
		"state":      state,
		"rank":       rank,
	})
}

func (p *platform) adminReorderShowcase(w http.ResponseWriter, r *http.Request, actor sqlitestore.AdminActor) {
	var rawMap map[string]json.RawMessage
	if !object(w, r, &rawMap, false) {
		return
	}
	for k := range rawMap {
		if k != "items" {
			failure(w, http.StatusBadRequest, "不支持的字段: "+k)
			return
		}
	}
	rawItems, ok := rawMap["items"]
	if !ok {
		failure(w, http.StatusBadRequest, "缺少 items 字段")
		return
	}
	var elemList []json.RawMessage
	if err := json.Unmarshal(rawItems, &elemList); err != nil || len(elemList) == 0 {
		failure(w, http.StatusBadRequest, "items 必须为非空数组")
		return
	}
	if len(elemList) > 500 {
		failure(w, http.StatusBadRequest, "单次排序最多支持 500 项")
		return
	}
	updates := make([]sqlitestore.ShowcaseRankUpdate, 0, len(elemList))
	for _, rawElem := range elemList {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(rawElem, &obj); err != nil || obj == nil {
			failure(w, http.StatusBadRequest, "items 每项必须为 JSON 对象")
			return
		}
		for k := range obj {
			if k != "project_id" && k != "rank" {
				failure(w, http.StatusBadRequest, "items 包含不支持的字段: "+k)
				return
			}
		}
		rawPID, hasPID := obj["project_id"]
		if !hasPID {
			failure(w, http.StatusBadRequest, "items 缺少 project_id 字段")
			return
		}
		pid, err := parseStrictStringJSON(rawPID)
		if err != nil || strings.TrimSpace(pid) == "" {
			failure(w, http.StatusBadRequest, "project_id 必须为非空字符串")
			return
		}
		rawRank, hasRank := obj["rank"]
		if !hasRank {
			failure(w, http.StatusBadRequest, "items 缺少 rank 字段")
			return
		}
		rank, err := parseStrictIntJSON(rawRank, -100_000, 100_000)
		if err != nil {
			failure(w, http.StatusBadRequest, "rank 必须为整数")
			return
		}
		updates = append(updates, sqlitestore.ShowcaseRankUpdate{
			ProjectID: strings.TrimSpace(pid),
			Rank:      rank,
		})
	}
	if err := p.Store.AdminReorderShowcase(actor, updates); err != nil {
		if adminWriteError(w, err) {
			return
		}
		platformResponse(w, http.StatusOK, nil, err)
		return
	}
	send(w, http.StatusOK, map[string]any{
		"ok":      true,
		"updated": len(updates),
	})
}

func (p *platform) adminDeleteShowcaseEntry(w http.ResponseWriter, r *http.Request, actor sqlitestore.AdminActor) {
	projectID := strings.TrimSpace(r.PathValue("projectId"))
	if projectID == "" {
		failure(w, http.StatusBadRequest, "缺少项目 ID")
		return
	}
	var in struct{}
	if !object(w, r, &in, true) {
		return
	}
	if err := p.Store.AdminDeleteShowcaseEntry(actor, projectID); err != nil {
		if adminWriteError(w, err) {
			return
		}
		platformResponse(w, http.StatusOK, nil, err)
		return
	}
	send(w, http.StatusOK, map[string]any{
		"ok":         true,
		"project_id": projectID,
	})
}

func (p *platform) adminTakedownProject(w http.ResponseWriter, r *http.Request, actor sqlitestore.AdminActor) {
	projectID := strings.TrimSpace(r.PathValue("projectId"))
	if projectID == "" {
		failure(w, http.StatusBadRequest, "缺少项目 ID")
		return
	}
	var in struct{}
	if !object(w, r, &in, true) {
		return
	}
	p.namespaces.Lock()
	err := p.Store.AdminTakedownProject(actor, projectID)
	p.namespaces.Unlock()
	if err != nil {
		if adminWriteError(w, err) {
			return
		}
		platformResponse(w, http.StatusOK, nil, err)
		return
	}
	send(w, http.StatusOK, map[string]any{
		"ok":         true,
		"project_id": projectID,
	})
}

func (p *platform) adminResetShowcaseData(w http.ResponseWriter, r *http.Request, actor sqlitestore.AdminActor) {
	projectID := strings.TrimSpace(r.PathValue("projectId"))
	if projectID == "" {
		failure(w, http.StatusBadRequest, "缺少项目 ID")
		return
	}
	var in struct{}
	if !object(w, r, &in, true) {
		return
	}
	p.namespaces.Lock()
	err := p.Store.AdminResetShowcaseData(actor, projectID)
	p.namespaces.Unlock()
	if err != nil {
		if adminWriteError(w, err) {
			return
		}
		platformResponse(w, http.StatusOK, nil, err)
		return
	}
	send(w, http.StatusOK, map[string]any{
		"ok":         true,
		"project_id": projectID,
	})
}

func parseHomeExamplesArrayJSON(raw json.RawMessage) ([]sqlitestore.HomeExample, error) {
	var rawItems []json.RawMessage
	if err := json.Unmarshal(raw, &rawItems); err != nil {
		return nil, errors.New("home_examples 必须为示例数组或 null")
	}
	if len(rawItems) > sqlitestore.MaxHomeExamples {
		return nil, errors.New("home_examples 最多包含 8 项")
	}
	items := make([]sqlitestore.HomeExample, 0, len(rawItems))
	for _, rawItem := range rawItems {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(rawItem, &obj); err != nil || obj == nil {
			return nil, errors.New("home_examples 每项必须为 JSON 对象")
		}
		var ex sqlitestore.HomeExample
		for k, v := range obj {
			s, err := parseStrictStringJSON(v)
			if err != nil {
				return nil, errors.New("home_examples 字段 " + k + " 必须为字符串")
			}
			switch k {
			case "id":
				ex.ID = s
			case "title":
				ex.Title = s
			case "subtitle":
				ex.Subtitle = s
			case "tag":
				ex.Tag = s
			case "icon":
				ex.Icon = s
			case "prompt":
				ex.Prompt = s
			default:
				return nil, errors.New("home_examples 包含不支持的字段: " + k)
			}
		}
		items = append(items, ex)
	}
	return sqlitestore.ValidateHomeExamples(items)
}

func (p *platform) adminSetHomeExamples(w http.ResponseWriter, r *http.Request, actor sqlitestore.AdminActor) {
	var rawMap map[string]json.RawMessage
	if !object(w, r, &rawMap, false) {
		return
	}
	for k := range rawMap {
		if k != "home_examples" {
			failure(w, http.StatusBadRequest, "不支持的字段: "+k)
			return
		}
	}
	rawExamples, ok := rawMap["home_examples"]
	if !ok {
		failure(w, http.StatusBadRequest, "缺少 home_examples 字段")
		return
	}
	trimmed := strings.TrimSpace(string(rawExamples))
	var payloadJSON string
	var responseExamples any
	if trimmed == "null" {
		payloadJSON = "null"
		responseExamples = nil
	} else {
		validated, err := parseHomeExamplesArrayJSON(rawExamples)
		if err != nil {
			send(w, http.StatusBadRequest, map[string]string{
				"error": err.Error(),
				"code":  "invalid_input",
			})
			return
		}
		if len(validated) == 0 {
			payloadJSON = "null"
			responseExamples = nil
		} else {
			encoded, err := json.Marshal(validated)
			if err != nil {
				platformResponse(w, http.StatusOK, nil, err)
				return
			}
			payloadJSON = string(encoded)
			responseExamples = validated
		}
	}

	if err := p.Store.AdminSetHomeExamples(actor, payloadJSON); err != nil {
		if adminWriteError(w, err) {
			return
		}
		platformResponse(w, http.StatusOK, nil, err)
		return
	}
	send(w, http.StatusOK, map[string]any{
		"ok":            true,
		"home_examples": responseExamples,
	})
}
