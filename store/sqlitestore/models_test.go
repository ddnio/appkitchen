package sqlitestore

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadOrCreateMasterKey(t *testing.T) {
	t.Run("env valid 32-byte base64", func(t *testing.T) {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			t.Fatal(err)
		}
		t.Setenv(masterKeyEnvName, base64.StdEncoding.EncodeToString(raw))
		got, err := LoadOrCreateMasterKey(":memory:")
		if err != nil {
			t.Fatalf("LoadOrCreateMasterKey env: %v", err)
		}
		if !bytes.Equal(got, raw) {
			t.Fatalf("key mismatch")
		}
	})

	t.Run("env invalid base64 or wrong length", func(t *testing.T) {
		t.Setenv(masterKeyEnvName, "!!!not-base64!!!")
		if _, err := LoadOrCreateMasterKey(":memory:"); err == nil {
			t.Fatal("expected error for invalid base64")
		}
		t.Setenv(masterKeyEnvName, base64.StdEncoding.EncodeToString([]byte("too-short")))
		if _, err := LoadOrCreateMasterKey(":memory:"); err == nil {
			t.Fatal("expected error for short key")
		}
	})

	t.Run("file auto-create 0600 and reload", func(t *testing.T) {
		t.Setenv(masterKeyEnvName, "")
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "appkitchen.db")
		k1, err := LoadOrCreateMasterKey(dbPath)
		if err != nil {
			t.Fatalf("create key file: %v", err)
		}
		if len(k1) != 32 {
			t.Fatalf("len(k1) = %d, want 32", len(k1))
		}
		keyPath := filepath.Join(dir, "secret.key")
		info, err := os.Stat(keyPath)
		if err != nil {
			t.Fatalf("stat secret.key: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0600 {
			t.Fatalf("secret.key perm = %o, want 0600", perm)
		}
		k2, err := LoadOrCreateMasterKey(dbPath)
		if err != nil {
			t.Fatalf("reload key file: %v", err)
		}
		if !bytes.Equal(k1, k2) {
			t.Fatal("reloaded key differs from created key")
		}
	})

	t.Run("file raw 32 bytes supported", func(t *testing.T) {
		t.Setenv(masterKeyEnvName, "")
		dir := t.TempDir()
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "secret.key"), raw, 0600); err != nil {
			t.Fatal(err)
		}
		got, err := LoadOrCreateMasterKey(filepath.Join(dir, "appkitchen.db"))
		if err != nil {
			t.Fatalf("load raw secret.key: %v", err)
		}
		if !bytes.Equal(got, raw) {
			t.Fatal("raw key mismatch")
		}
	})

	t.Run("memory generates 32 bytes", func(t *testing.T) {
		t.Setenv(masterKeyEnvName, "")
		k, err := LoadOrCreateMasterKey(":memory:")
		if err != nil || len(k) != 32 {
			t.Fatalf("memory key err=%v len=%d", err, len(k))
		}
	})
}

func TestSealAndOpenAPIKeyWithAAD(t *testing.T) {
	masterKey := make([]byte, 32)
	if _, err := rand.Read(masterKey); err != nil {
		t.Fatal(err)
	}
	baseURL := "https://api.example.com/v1"
	secret := "sk-live-secret-key-987654321"

	blob1, err := SealAPIKey(masterKey, baseURL, secret)
	if err != nil {
		t.Fatalf("SealAPIKey: %v", err)
	}
	blob2, err := SealAPIKey(masterKey, baseURL, secret)
	if err != nil {
		t.Fatalf("SealAPIKey 2: %v", err)
	}
	if bytes.Equal(blob1, blob2) {
		t.Fatal("distinct seals must use fresh random nonces")
	}
	if bytes.Contains(blob1, []byte(secret)) {
		t.Fatal("ciphertext must not contain plaintext secret")
	}

	got, err := OpenAPIKey(masterKey, baseURL, blob1)
	if err != nil {
		t.Fatalf("OpenAPIKey: %v", err)
	}
	if got != secret {
		t.Fatalf("OpenAPIKey = %q, want %q", got, secret)
	}

	// Trailing slash normalization matches canonical AAD.
	gotSlash, err := OpenAPIKey(masterKey, baseURL+"/", blob1)
	if err != nil || gotSlash != secret {
		t.Fatalf("OpenAPIKey trailing slash err=%v got=%q", err, gotSlash)
	}

	// Changing base_url MUST fail cryptographically via AAD mismatch!
	if _, err := OpenAPIKey(masterKey, "https://evil.attacker.com/v1", blob1); err == nil {
		t.Fatal("expected AAD verification failure when base_url changed")
	}

	// Wrong master key MUST fail!
	wrongKey := make([]byte, 32)
	copy(wrongKey, masterKey)
	wrongKey[0] ^= 0xff
	if _, err := OpenAPIKey(wrongKey, baseURL, blob1); err == nil {
		t.Fatal("expected decryption failure with wrong master key")
	}

	// Tampered ciphertext MUST fail!
	tampered := append([]byte(nil), blob1...)
	tampered[len(tampered)-1] ^= 0x01
	if _, err := OpenAPIKey(masterKey, baseURL, tampered); err == nil {
		t.Fatal("expected authentication failure on tampered ciphertext")
	}
}

func TestAdminSaveModelSettingsSessionReverifyAndRedactedAudit(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Empty DB returns nil, nil.
	empty, err := db.GetModelSettings()
	if err != nil || empty != nil {
		t.Fatalf("GetModelSettings empty = (%+v, %v), want (nil, nil)", empty, err)
	}

	hash, err := HashPassword("admin-pass-123")
	if err != nil {
		t.Fatal(err)
	}
	admin, err := db.CreateAdminUser("admin@example.com", "Admin", hash)
	if err != nil {
		t.Fatal(err)
	}
	token, err := db.CreateSession(admin.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	actor := AdminActor{UserID: admin.ID, SessionToken: token, IPHash: "ip:admin1"}

	masterKey, err := LoadOrCreateMasterKey(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	secret := "sk-super-secret-live-key-4321"
	enc, err := SealAPIKey(masterKey, "https://api.example.com/v1", secret)
	if err != nil {
		t.Fatal(err)
	}

	v1, err := db.AdminSaveModelSettings(actor, ModelSettingsRow{
		BaseURL:     "https://api.example.com/v1",
		APIKeyEnc:   enc,
		APIKeyLast4: "4321",
		ModelFast:   "gpt-6.1-terra",
		ModelStrong: "gpt-6.2-sol",
		ModelImage:  "gpt-image-2.6-flare",
		PricesJSON:  `{"fast_input_per_1m_usd":0.5}`,
	}, []string{"base_url", "api_key", "model_fast", "model_strong"})
	if err != nil {
		t.Fatalf("AdminSaveModelSettings v1: %v", err)
	}
	if v1 != 1 {
		t.Fatalf("v1 = %d, want 1", v1)
	}

	row, err := db.GetModelSettings()
	if err != nil || row == nil {
		t.Fatalf("GetModelSettings: row=%+v err=%v", row, err)
	}
	if row.Version != 1 || row.BaseURL != "https://api.example.com/v1" || row.APIKeyLast4 != "4321" {
		t.Fatalf("unexpected row: %+v", row)
	}
	plain, err := OpenAPIKey(masterKey, row.BaseURL, row.APIKeyEnc)
	if err != nil || plain != secret {
		t.Fatalf("decrypt from DB failed: err=%v plain=%q", err, plain)
	}

	// Audit entry MUST exist, action="settings.models.update", ONLY changed field names mapped to "***", NEVER leaking secret!
	audits, total, err := db.AdminListAudit(1, 10)
	if err != nil || total != 1 || len(audits) != 1 {
		t.Fatalf("AdminListAudit = (%d, %+v, %v)", total, audits, err)
	}
	a := audits[0]
	if a.Action != "settings.models.update" || a.Target != "model_settings" {
		t.Fatalf("unexpected audit action/target: %+v", a)
	}
	if strings.Contains(a.DetailJSON, secret) || strings.Contains(a.DetailJSON, "4321") || strings.Contains(a.DetailJSON, "api.example.com") {
		t.Fatalf("SECURITY VIOLATION: audit detail leaked sensitive value: %s", a.DetailJSON)
	}
	var detail map[string]string
	if err := json.Unmarshal([]byte(a.DetailJSON), &detail); err != nil {
		t.Fatalf("unmarshal audit detail: %v", err)
	}
	for _, field := range []string{"base_url", "api_key", "model_fast", "model_strong"} {
		if detail[field] != "***" {
			t.Fatalf("detail[%q] = %q, want *** (full=%+v)", field, detail[field], detail)
		}
	}
	if len(detail) != 4 {
		t.Fatalf("expected exactly 4 changed fields in audit, got %+v", detail)
	}

	// Second save increments version to 2.
	v2, err := db.AdminSaveModelSettings(actor, ModelSettingsRow{
		BaseURL:     row.BaseURL,
		APIKeyEnc:   row.APIKeyEnc,
		APIKeyLast4: row.APIKeyLast4,
		ModelFast:   "gpt-6.1-fast-v2",
		ModelStrong: row.ModelStrong,
		ModelImage:  row.ModelImage,
		PricesJSON:  row.PricesJSON,
	}, []string{"model_fast"})
	if err != nil || v2 != 2 {
		t.Fatalf("AdminSaveModelSettings v2: v=%d err=%v", v2, err)
	}

	// Revoked admin session MUST be rejected inside transaction without modifying DB!
	if err := db.DeleteSession(token); err != nil {
		t.Fatal(err)
	}
	_, err = db.AdminSaveModelSettings(actor, ModelSettingsRow{
		BaseURL:     row.BaseURL,
		APIKeyEnc:   row.APIKeyEnc,
		APIKeyLast4: row.APIKeyLast4,
		ModelFast:   "should-not-save",
		ModelStrong: row.ModelStrong,
		ModelImage:  row.ModelImage,
		PricesJSON:  row.PricesJSON,
	}, []string{"model_fast"})
	if !errors.Is(err, ErrAdminSessionInvalid) {
		t.Fatalf("expected ErrAdminSessionInvalid after session delete, got %v", err)
	}
	after, err := db.GetModelSettings()
	if err != nil || after.Version != 2 || after.ModelFast != "gpt-6.1-fast-v2" {
		t.Fatalf("DB mutated despite revoked session: %+v, %v", after, err)
	}

	// Demoted admin MUST receive ErrAdminForbidden!
	token2, err := db.CreateSession(admin.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.Exec("UPDATE users SET role = 'user' WHERE id = ?", admin.ID); err != nil {
		t.Fatal(err)
	}
	_, err = db.AdminSaveModelSettings(AdminActor{UserID: admin.ID, SessionToken: token2}, *after, []string{"model_fast"})
	if !errors.Is(err, ErrAdminForbidden) {
		t.Fatalf("expected ErrAdminForbidden for demoted admin, got %v", err)
	}
}
