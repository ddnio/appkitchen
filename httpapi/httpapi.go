package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"strings"

	"appkitchen/engine"
	"appkitchen/engine/bundle"
	"appkitchen/engine/llm"
	"appkitchen/harness"
	"appkitchen/platform/runner"
	"appkitchen/store/sqlitestore"
)

type Deps struct {
	Compiler      bundle.Builder
	DB            engine.DBStore
	Store         *sqlitestore.Store
	Runner        *runner.Runner
	WebDir           string
	ConceptImagesDir string
	PublicBaseURL    string
	Models        llm.Models
	LLMConfigured bool
	// ToolchainID is mixed into build keys (see ToolchainID). Ignored when Cache is set.
	ToolchainID string
	// Cache is optional; by default a 64 MiB BuildCache backed by Store is created.
	Cache *BuildCache
	// AuthRateLimit caps login/register attempts per client IP per minute; defaults to 30 when <= 0.
	AuthRateLimit int
	// TrustedProxies lists reverse proxy IPs/CIDRs whose X-Forwarded-For / X-Real-IP headers are trusted.
	TrustedProxies []netip.Prefix
	// RegistrationMode controls self-service signup: "open" (default) or "closed".
	RegistrationMode string
	// QuotaEnabled activates daily credit quota & concurrency enforcement on run creation.
	QuotaEnabled bool
	// Quota defines daily credit limits and day-boundary timezone when QuotaEnabled is true.
	Quota sqlitestore.QuotaConfig
	// Pricing optionally overrides LLM/image USD pricing rates.
	Pricing *llm.PricingTable
	// EnvLocked marks runtime settings keys locked by environment variables (cannot be mutated via Admin API).
	EnvLocked map[string]bool
	// ModelsReadonly carries sanitized read-only model configuration metadata for Admin Console.
	ModelsReadonly ModelsReadonly
	// Provider holds the live atomically-swappable LLM/image client and pricing snapshot.
	Provider *llm.Provider
	// MasterKey is the 32-byte AES-256-GCM key used to encrypt/decrypt model_settings.api_key_enc.
	MasterKey []byte
	// ConnectionEnvLocked is true when LLM_BASE_URL or LLM_API_KEY is supplied via environment variables.
	ConnectionEnvLocked bool
	// EnvBaseURL, EnvAPIKey, and EnvJSONMode carry env-supplied LLM gateway settings when ConnectionEnvLocked is true.
	EnvBaseURL  string
	EnvAPIKey   string
	EnvJSONMode string
	// AllowPrivateLLMBaseURL permits connecting to loopback/private/link-local IPs for LLM endpoints.
	AllowPrivateLLMBaseURL bool
	// AllowInsecureLLMBaseURL permits plain http:// LLM endpoints.
	AllowInsecureLLMBaseURL bool
	// ModelTestRateLimit overrides per-admin POST /api/admin/models/test rate limit per minute (defaults to 10).
	ModelTestRateLimit int
	// LiveWriteRateLimit caps mutating /api/db/live_* writes per client IP per minute (defaults to 60).
	LiveWriteRateLimit int
	// CookieSecure controls the session cookie Secure flag: "auto" (default), "true", or "false".
	CookieSecure string
}

// ModelsReadonly exposes sanitized LLM/image configuration to administrators without ever
// holding or revealing the full API key.
type ModelsReadonly struct {
	BaseURL     string `json:"base_url"`
	KeySet      bool   `json:"key_set"`
	KeyLast4    string `json:"key_last4"`
	ModelFast   string `json:"model_fast"`
	ModelStrong string `json:"model_strong"`
	ModelImage  string `json:"model_image"`
}

func sanitizeReadonlyBaseURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Opaque != "" || u.Host == "" || u.Hostname() == "" {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return ""
	}
	cleanPath := ""
	if u.Path != "" {
		p := u.Path
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		cleaned := path.Clean(p)
		if cleaned != "/" && cleaned != "." {
			cleanPath = cleaned
		}
	}
	return (&url.URL{
		Scheme: scheme,
		Host:   u.Host,
		Path:   cleanPath,
	}).String()
}

// BuildModelsReadonly constructs sanitized read-only model metadata from raw configuration,
// stripping any URL credentials/query/fragment (omitting invalid/non-HTTP(S) URLs) and
// exposing at most the final 4 characters of apiKey.
func BuildModelsReadonly(baseURL, apiKey string, models llm.Models, modelImage string) ModelsReadonly {
	trimmedKey := strings.TrimSpace(apiKey)
	keySet := trimmedKey != ""
	keyLast4 := ""
	if len(trimmedKey) > 4 {
		keyLast4 = trimmedKey[len(trimmedKey)-4:]
	}
	return ModelsReadonly{
		BaseURL:     sanitizeReadonlyBaseURL(baseURL),
		KeySet:      keySet,
		KeyLast4:    keyLast4,
		ModelFast:   strings.TrimSpace(models.Fast),
		ModelStrong: strings.TrimSpace(models.Strong),
		ModelImage:  strings.TrimSpace(modelImage),
	}
}

func New(deps Deps) http.Handler {
	if deps.Store == nil {
		return NewHarness(deps.DB)
	}
	if deps.DB == nil {
		deps.DB = deps.Store
	}
	return newPlatform(deps)
}

// NewHarness serves Chrome verification on its separate loopback listener.
// It also provides the DB-only handler used by the evaluation CLI.
func NewHarness(db engine.DBStore) http.Handler {
	return NewScopedHarness(db, nil)
}

// NewScopedHarness checks verification namespaces around the database operation.
// Request parsing and response writing are outside the scope callback.
func NewScopedHarness(db engine.DBStore, scope func(string, func() error) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/harness.html" {
			serveHarness(w, r)
			return
		}
		if r.URL.Path == "/api/db" || strings.HasPrefix(r.URL.Path, "/api/db/") {
			serveScopedDB(db, w, r, scope)
			return
		}
		http.NotFound(w, r)
	})
}

func serveHarness(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		failure(w, http.StatusMethodNotAllowed, "不支持该请求方法")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, harness.HTML())
}

var appPattern = regexp.MustCompile("^[A-Za-z0-9_-]{1,80}$")

type dbScope func(app string, operation func() error) error

func serveScopedDB(db engine.DBStore, w http.ResponseWriter, r *http.Request, scope dbScope) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/db/"), "/")
	isBatch := len(parts) == 2 && parts[1] == "_batch"
	isQuery := len(parts) == 3 && parts[2] == "_query"
	if len(parts) < 2 || len(parts) > 3 || !appPattern.MatchString(parts[0]) ||
		(!isBatch && !engine.ValidCollectionName(parts[1])) || (len(parts) == 3 && !engine.ValidRecordID(parts[2])) {
		failure(w, 400, "app_id、集合名或记录路径不合法")
		return
	}
	if db == nil {
		failure(w, 500, "DB 未配置")
		return
	}
	app, coll := parts[0], parts[1]
	var rid string
	allow := "GET, POST"
	validMethod := r.Method == http.MethodGet || r.Method == http.MethodPost
	if isBatch {
		allow = "POST"
		validMethod = r.Method == http.MethodPost
	} else if isQuery {
		allow = "POST"
		validMethod = r.Method == http.MethodPost
	} else if len(parts) == 3 {
		rid = parts[2]
		allow = "GET, PUT, PATCH, DELETE"
		validMethod = r.Method == http.MethodGet || r.Method == http.MethodPut || r.Method == http.MethodPatch || r.Method == http.MethodDelete
	}
	replacer, canReplace := db.(recordReplacer)
	reader, canRead := db.(recordQueries)
	if r.Method == http.MethodPut && !canReplace {
		validMethod = false
	}
	if (isQuery || (r.Method == http.MethodGet && rid != "")) && !canRead {
		validMethod = false
	}
	var input engine.Record
	var ops []engine.BatchOp
	var query recordQuery
	var inputErr error
	if validMethod && (r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch) {
		if isBatch {
			ops, inputErr = batch(r)
		} else if isQuery {
			query, inputErr = readRecordQuery(r)
		} else if strings.HasPrefix(app, "live_") {
			input, inputErr = recordWithLimit(r, engine.MaxRecordBytes, sqlitestore.ErrLiveRecordTooLarge)
		} else {
			input, inputErr = record(r)
		}
	}

	status := http.StatusOK
	var result any
	operation := func() error {
		if !validMethod {
			return errDBMethod
		}
		if inputErr != nil {
			return inputErr
		}
		if isBatch {
			items, err := db.Batch(r.Context(), app, ops)
			result = map[string]any{"results": items}
			return err
		}
		if isQuery {
			items, total, err := reader.QueryRecordsOrdered(r.Context(), app, coll, query.Where, query.Sort, query.Limit)
			result = map[string]any{"items": items, "total": total}
			return err
		}
		switch r.Method {
		case http.MethodGet:
			if rid != "" {
				item, err := reader.GetRecord(app, coll, rid)
				result = map[string]any{"item": item}
				return err
			}
			items, err := db.List(app, coll)
			if items == nil {
				items = []engine.Record{}
			}
			result = map[string]any{"items": items}
			return err
		case http.MethodPost:
			item, err := db.Add(app, coll, input)
			status, result = http.StatusCreated, map[string]any{"item": item}
			return err
		case http.MethodPut:
			item, err := replacer.Replace(app, coll, rid, input)
			result = map[string]any{"item": item}
			return err
		case http.MethodPatch:
			delete(input, "id")
			delete(input, "created_at")
			delete(input, "updated_at")
			item, err := db.Update(app, coll, rid, input)
			result = map[string]any{"item": item}
			return err
		default: // DELETE
			result = okResponse
			err := db.Remove(app, coll, rid)
			if errors.Is(err, engine.ErrNotFound) {
				return nil
			}
			return err
		}
	}
	var err error
	if scope != nil {
		err = scope(app, operation)
	} else {
		err = operation()
	}
	if errors.Is(err, errDBMethod) {
		w.Header().Set("Allow", allow)
		failure(w, 405, "不支持该请求方法")
		return
	}
	respond(w, status, result, err)
}

var (
	errDBMethod        = errors.New("不支持该请求方法")
	errDBSize          = errors.New("请求体不能超过 256KB")
	errDBObject        = errors.New("请求体必须是一个 JSON 对象")
	errBatchSize       = errors.New("批处理请求体不能超过 1MiB")
	errBatchOps        = fmt.Errorf("单次批处理最多 %d 个操作", maxBatchOps)
	errBatchBody       = errors.New("请求体必须包含 ops 数组")
	errLiveRateLimited = errors.New("操作过于频繁，请稍后再试")
)

const (
	maxBatchOps               = 200
	maxBatchBytes             = 1 << 20
	defaultLiveWriteRateLimit = 60
)

// recordReplacer is implemented by stores that support full-record edits (PUT).
// Missing keys are deleted; id and created_at are preserved.
type recordReplacer interface {
	Replace(app, coll, id string, data engine.Record) (engine.Record, error)
}

func record(r *http.Request) (engine.Record, error) {
	return recordWithLimit(r, engine.MaxRecordBytes, errDBSize)
}

func recordWithLimit(r *http.Request, limit int64, sizeErr error) (engine.Record, error) {
	var result engine.Record
	err := readDBJSON(r, limit, &result, sizeErr, errDBObject)
	if err == nil && result == nil {
		err = errDBObject
	}
	return result, err
}

func batch(r *http.Request) ([]engine.BatchOp, error) {
	var body struct {
		Ops []struct {
			engine.BatchOp
			Inc map[string]*float64 `json:"inc"`
		} `json:"ops"`
	}
	err := readDBJSON(r, maxBatchBytes, &body, errBatchSize, errBatchBody)
	switch {
	case err != nil:
	case body.Ops == nil:
		err = errBatchBody
	case len(body.Ops) > maxBatchOps:
		err = errBatchOps
	}
	if err != nil {
		return nil, err
	}
	ops := make([]engine.BatchOp, len(body.Ops))
	for i, op := range body.Ops {
		ops[i] = op.BatchOp
		if op.Inc != nil {
			ops[i].Inc = make(map[string]float64, len(op.Inc))
			for field, delta := range op.Inc {
				if delta == nil {
					return nil, engine.InvalidBatchOp(i, "自增量必须为数字")
				}
				ops[i].Inc[field] = *delta
			}
		}
	}
	return ops, nil
}

func readDBJSON(r *http.Request, limit int64, dest any, sizeError, bodyError error) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return sizeError
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(dest); err != nil || dec.Decode(new(any)) != io.EOF {
		return bodyError
	}
	return nil
}

func respond(w http.ResponseWriter, code int, value any, err error) {
	var condition *engine.ConditionFailedError
	switch {
	case errors.As(err, &condition):
		send(w, http.StatusConflict, map[string]any{
			"error": condition.Error(), "code": "condition_failed", "op_index": condition.OpIndex,
		})
	case errors.Is(err, errLiveRateLimited):
		w.Header().Set("Retry-After", "60")
		send(w, http.StatusTooManyRequests, map[string]string{
			"code":  "rate_limited",
			"error": "操作过于频繁，请稍后再试",
		})
	case errors.Is(err, sqlitestore.ErrLiveRecordTooLarge):
		send(w, http.StatusRequestEntityTooLarge, map[string]string{
			"code":  "record_too_large",
			"error": "单条记录大小超过限制",
		})
	case errors.Is(err, sqlitestore.ErrDemoCapacityReached):
		send(w, http.StatusConflict, map[string]string{
			"code":  "demo_capacity_reached",
			"error": "演示应用数据已达上限",
		})
	case errors.Is(err, engine.ErrNotFound):
		failure(w, 404, "记录不存在")
	case errors.Is(err, sqlitestore.ErrProjectPrivate):
		failure(w, 403, err.Error())
	case errors.Is(err, errBatchSize), errors.Is(err, errBatchOps):
		failure(w, http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, engine.ErrRecordTooLarge), errors.Is(err, errDBSize), errors.Is(err, errDBObject),
		errors.Is(err, errBatchBody), errors.Is(err, engine.ErrInvalidBatchOp), errors.Is(err, engine.ErrInvalidQuery):
		failure(w, 400, err.Error())
	case err != nil:
		failure(w, 500, "数据库操作失败")
	default:
		send(w, code, value)
	}
}

func failure(w http.ResponseWriter, code int, message string) {
	send(w, code, map[string]string{"error": message})
}

func send(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}
