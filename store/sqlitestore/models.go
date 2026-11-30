package sqlitestore

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	masterKeyBytes   = 32
	apiKeyAADPrefix  = "appkitchen/llm-key/v1|"
	masterKeyEnvName = "APPKITCHEN_SECRET_KEY"
)

// ModelSettingsRow represents the single-row (id=1) persisted model and pricing configuration.
type ModelSettingsRow struct {
	BaseURL     string
	APIKeyEnc   []byte
	APIKeyLast4 string
	ModelFast   string
	ModelStrong string
	ModelImage  string
	PricesJSON  string
	Version     int
	UpdatedBy   string
	UpdatedAt   string
}

func decodeBase64MasterKey(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("主密钥不能为空")
	}
	decoded, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(trimmed)
		if err != nil {
			return nil, fmt.Errorf("主密钥不是有效的 base64 编码: %w", err)
		}
	}
	if len(decoded) != masterKeyBytes {
		return nil, fmt.Errorf("主密钥长度必须为 %d 字节，当前为 %d 字节", masterKeyBytes, len(decoded))
	}
	return decoded, nil
}

func parseMasterKeyFile(raw []byte) ([]byte, error) {
	if len(raw) == masterKeyBytes {
		out := make([]byte, masterKeyBytes)
		copy(out, raw)
		return out, nil
	}
	return decodeBase64MasterKey(string(raw))
}

// LoadOrCreateMasterKey resolves the 32-byte AES-256-GCM master key:
//  1. If APPKITCHEN_SECRET_KEY env is set, base64-decodes it and requires exact 32 bytes.
//  2. Else if dataPath != ":memory:" (and non-empty), loads <dir(dataPath)>/secret.key
//     (32 raw bytes or base64), or atomically creates it with 0600 permissions and logs 1 WARN.
//  3. Else (:memory:), generates 32 random bytes in memory.
func LoadOrCreateMasterKey(dataPath string) ([]byte, error) {
	if envRaw, ok := os.LookupEnv(masterKeyEnvName); ok && strings.TrimSpace(envRaw) != "" {
		key, err := decodeBase64MasterKey(envRaw)
		if err != nil {
			return nil, fmt.Errorf("无效的 %s: %w", masterKeyEnvName, err)
		}
		return key, nil
	}
	trimmedPath := strings.TrimSpace(dataPath)
	if trimmedPath == "" || trimmedPath == ":memory:" {
		key := make([]byte, masterKeyBytes)
		if _, err := rand.Read(key); err != nil {
			return nil, fmt.Errorf("生成内存主密钥失败: %w", err)
		}
		return key, nil
	}

	dir := filepath.Dir(trimmedPath)
	keyPath := filepath.Join(dir, "secret.key")
	if raw, err := os.ReadFile(keyPath); err == nil {
		key, parseErr := parseMasterKeyFile(raw)
		if parseErr != nil {
			return nil, fmt.Errorf("无效的主密钥文件 %s: %w", keyPath, parseErr)
		}
		return key, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("读取主密钥文件 %s 失败: %w", keyPath, err)
	}

	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("创建主密钥目录 %s 失败: %w", dir, err)
	}
	key := make([]byte, masterKeyBytes)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("生成主密钥失败: %w", err)
	}
	encoded := []byte(base64.StdEncoding.EncodeToString(key) + "\n")

	tmp, err := os.CreateTemp(dir, ".secret.key.*.tmp")
	if err != nil {
		return nil, fmt.Errorf("创建主密钥临时文件失败: %w", err)
	}
	tmpPath := tmp.Name()
	cleanupTmp := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if err := tmp.Chmod(0600); err != nil {
		cleanupTmp()
		return nil, fmt.Errorf("设置主密钥文件权限失败: %w", err)
	}
	if _, err := tmp.Write(encoded); err != nil {
		cleanupTmp()
		return nil, fmt.Errorf("写入主密钥临时文件失败: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanupTmp()
		return nil, fmt.Errorf("落盘主密钥临时文件失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("关闭主密钥临时文件失败: %w", err)
	}

	// Atomically link into place so concurrent boots never overwrite an already-created key.
	if err := os.Link(tmpPath, keyPath); err != nil {
		_ = os.Remove(tmpPath)
		if errors.Is(err, os.ErrExist) {
			raw, readErr := os.ReadFile(keyPath)
			if readErr != nil {
				return nil, fmt.Errorf("读取并发创建的主密钥文件 %s 失败: %w", keyPath, readErr)
			}
			return parseMasterKeyFile(raw)
		}
		// Fallback to atomic rename on filesystems without hard links.
		if writeErr := os.WriteFile(keyPath, encoded, 0600); writeErr != nil {
			return nil, fmt.Errorf("保存主密钥文件 %s 失败: %w", keyPath, writeErr)
		}
	} else {
		_ = os.Remove(tmpPath)
	}
	slog.Warn("已自动生成本地主密钥文件，生产环境请通过 APPKITCHEN_SECRET_KEY 环境变量注入 32 字节 base64 密钥", "path", keyPath)
	return key, nil
}

func apiKeyAAD(baseURL string) []byte {
	normalized := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	return []byte(apiKeyAADPrefix + normalized)
}

// SealAPIKey encrypts apiKey with AES-256-GCM using masterKey and AAD bound to baseURL.
// Output format: nonce(12) || ciphertext || tag(16).
func SealAPIKey(masterKey []byte, baseURL, apiKey string) ([]byte, error) {
	if len(masterKey) != masterKeyBytes {
		return nil, fmt.Errorf("主密钥长度必须为 %d 字节", masterKeyBytes)
	}
	trimmedKey := strings.TrimSpace(apiKey)
	if trimmedKey == "" {
		return nil, errors.New("API Key 不能为空")
	}
	block, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := gcm.Seal(nonce, nonce, []byte(trimmedKey), apiKeyAAD(baseURL))
	return out, nil
}

// OpenAPIKey decrypts a blob created by SealAPIKey, verifying AAD bound to baseURL.
// Fails cryptographically if baseURL changed, masterKey differs, or ciphertext was tampered.
func OpenAPIKey(masterKey []byte, baseURL string, blob []byte) (string, error) {
	if len(masterKey) != masterKeyBytes {
		return "", fmt.Errorf("主密钥长度必须为 %d 字节", masterKeyBytes)
	}
	block, err := aes.NewCipher(masterKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(blob) < gcm.NonceSize()+gcm.Overhead() {
		return "", errors.New("密文长度无效")
	}
	nonce := blob[:gcm.NonceSize()]
	ciphertext := blob[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ciphertext, apiKeyAAD(baseURL))
	if err != nil {
		return "", fmt.Errorf("解密 API Key 失败: %w", err)
	}
	return string(plain), nil
}

// GetModelSettings loads the singleton model_settings row (id=1). Returns (nil, nil) if unset.
func (s *Store) GetModelSettings() (*ModelSettingsRow, error) {
	var row ModelSettingsRow
	var keyEnc []byte
	err := s.db.QueryRow(`
		SELECT base_url, api_key_enc, api_key_last4, model_fast, model_strong, model_image,
		       prices_json, version, updated_by, updated_at
		FROM model_settings
		WHERE id = 1`).
		Scan(
			&row.BaseURL, &keyEnc, &row.APIKeyLast4, &row.ModelFast, &row.ModelStrong, &row.ModelImage,
			&row.PricesJSON, &row.Version, &row.UpdatedBy, &row.UpdatedAt,
		)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(keyEnc) > 0 {
		row.APIKeyEnc = append([]byte(nil), keyEnc...)
	}
	return &row, nil
}

// AdminSaveModelSettings verifies the admin session inside an immediate SQLite transaction,
// upserts model_settings (id=1) incrementing version, and records a redacted admin_audit entry
// containing ONLY changed field names mapped to "***".
func (s *Store) AdminSaveModelSettings(actor AdminActor, row ModelSettingsRow, changedFields []string) (int, error) {
	pricesJSON := strings.TrimSpace(row.PricesJSON)
	if pricesJSON == "" {
		pricesJSON = "{}"
	}
	if !json.Valid([]byte(pricesJSON)) {
		return 0, fmt.Errorf("%w: prices_json 必须为合法 JSON", ErrInvalidAdminInput)
	}

	auditDetail := make(map[string]string, len(changedFields))
	sortedFields := make([]string, 0, len(changedFields))
	for _, f := range changedFields {
		f = strings.TrimSpace(f)
		if f != "" {
			sortedFields = append(sortedFields, f)
		}
	}
	sort.Strings(sortedFields)
	for _, f := range sortedFields {
		auditDetail[f] = "***"
	}

	var newVersion int
	err := s.transact(func(tx *sql.Tx) error {
		if actor.SessionToken != "" {
			if err := verifyAdminSessionTx(tx, actor.SessionToken, actor.UserID); err != nil {
				return err
			}
		}
		ts := time.Now().UTC().Format(authTimeLayout)
		var keyEncArg any
		if len(row.APIKeyEnc) > 0 {
			keyEncArg = row.APIKeyEnc
		}
		if _, err := tx.Exec(`
			INSERT INTO model_settings(
				id, base_url, api_key_enc, api_key_last4,
				model_fast, model_strong, model_image, prices_json,
				version, updated_by, updated_at
			) VALUES (1, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)
			ON CONFLICT(id) DO UPDATE SET
				base_url = excluded.base_url,
				api_key_enc = excluded.api_key_enc,
				api_key_last4 = excluded.api_key_last4,
				model_fast = excluded.model_fast,
				model_strong = excluded.model_strong,
				model_image = excluded.model_image,
				prices_json = excluded.prices_json,
				version = model_settings.version + 1,
				updated_by = excluded.updated_by,
				updated_at = excluded.updated_at`,
			strings.TrimSpace(row.BaseURL),
			keyEncArg,
			strings.TrimSpace(row.APIKeyLast4),
			strings.TrimSpace(row.ModelFast),
			strings.TrimSpace(row.ModelStrong),
			strings.TrimSpace(row.ModelImage),
			pricesJSON,
			actor.UserID,
			ts,
		); err != nil {
			return err
		}
		if err := tx.QueryRow("SELECT version FROM model_settings WHERE id = 1").Scan(&newVersion); err != nil {
			return err
		}
		return insertAdminAuditTx(tx, actor.UserID, "settings.models.update", "model_settings", auditDetail, actor.IPHash, ts)
	})
	if err != nil {
		return 0, err
	}
	return newVersion, nil
}
