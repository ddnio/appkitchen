package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"appkitchen/engine/llm"
	"appkitchen/store/sqlitestore"
)

func TestAdminCLICreateAndPromote(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "admin-cli.db")

	// 1. Create admin via --password-stdin.
	var stdout bytes.Buffer
	err := runAdminCLI([]string{
		"create",
		"--data", dbPath,
		"--email", "Boss@Example.com",
		"--name", "Site Admin",
		"--password-stdin",
	}, strings.NewReader("super-secret-pass\n"), &stdout)
	if err != nil {
		t.Fatalf("admin create failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "boss@example.com") || !strings.Contains(stdout.String(), "role=admin") {
		t.Fatalf("unexpected stdout: %q", stdout.String())
	}

	// Verify stored in SQLite with role=admin and valid PBKDF2 hash.
	db, err := sqlitestore.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := db.UserByEmail("boss@example.com")
	if err != nil {
		t.Fatalf("UserByEmail: %v", err)
	}
	if admin.Role != "admin" || admin.Name != "Site Admin" || admin.Status != "active" {
		t.Fatalf("unexpected admin record: %+v", admin)
	}
	if !sqlitestore.VerifyPassword("super-secret-pass", admin.PasswordHash) {
		t.Fatal("stored password hash did not verify")
	}

	// Create a regular user directly in DB, then close DB before calling promote CLI.
	regHash, err := sqlitestore.HashPassword("user-pass-1234")
	if err != nil {
		t.Fatal(err)
	}
	regular, err := db.CreateUser("member@example.com", "Member", regHash)
	if err != nil {
		t.Fatal(err)
	}
	if regular.Role != "user" {
		t.Fatalf("expected regular user role='user', got %q", regular.Role)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// 2. Promote regular user to admin via CLI.
	stdout.Reset()
	err = runAdminCLI([]string{
		"promote",
		"--data", dbPath,
		"--email", "MEMBER@example.com",
	}, nil, &stdout)
	if err != nil {
		t.Fatalf("admin promote failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "member@example.com") {
		t.Fatalf("unexpected promote stdout: %q", stdout.String())
	}

	db, err = sqlitestore.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	promoted, err := db.UserByEmail("member@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if promoted.Role != "admin" {
		t.Fatalf("promoted user role = %q, want admin", promoted.Role)
	}

	// 3. Validation failures: short password, invalid email, unknown promote email.
	if err := runAdminCLI([]string{"create", "--data", dbPath, "--email", "short@example.com", "--password", "1234567"}, nil, &stdout); err == nil {
		t.Fatal("expected error for < 8 char password")
	}
	if err := runAdminCLI([]string{"create", "--data", dbPath, "--email", "not-an-email", "--password", "12345678"}, nil, &stdout); err == nil {
		t.Fatal("expected error for invalid email")
	}
	if err := runAdminCLI([]string{"promote", "--data", dbPath, "--email", "missing@example.com"}, nil, &stdout); err == nil {
		t.Fatal("expected error promoting nonexistent user")
	}
}

func TestServeRejectsInvalidPhaseAEnvVars(t *testing.T) {
	t.Run("invalid TRUSTED_PROXIES", func(t *testing.T) {
		t.Setenv("TRUSTED_PROXIES", "not-a-cidr/99")
		if err := serve(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "TRUSTED_PROXIES") {
			t.Fatalf("expected TRUSTED_PROXIES error, got %v", err)
		}
	})
	t.Run("invalid REGISTRATION_MODE", func(t *testing.T) {
		t.Setenv("REGISTRATION_MODE", "invite_only")
		if err := serve(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "REGISTRATION_MODE") {
			t.Fatalf("expected REGISTRATION_MODE error, got %v", err)
		}
	})
	t.Run("invalid QUOTA_TIMEZONE", func(t *testing.T) {
		t.Setenv("QUOTA_TIMEZONE", "Mars/Olympus")
		if err := serve(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "QUOTA_TIMEZONE") {
			t.Fatalf("expected QUOTA_TIMEZONE error, got %v", err)
		}
	})
	t.Run("negative DAILY_CREDIT_QUOTA", func(t *testing.T) {
		t.Setenv("DAILY_CREDIT_QUOTA", "-5")
		if err := serve(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "DAILY_CREDIT_QUOTA") {
			t.Fatalf("expected DAILY_CREDIT_QUOTA error, got %v", err)
		}
	})
}

func TestEnvLockedAndModelsReadonlyFromEnv(t *testing.T) {
	t.Setenv("DAILY_CREDIT_QUOTA", "150")
	t.Setenv("GUEST_DAILY_CREDIT_QUOTA", "")
	t.Setenv("GLOBAL_DAILY_CREDIT_CAP", "1000")
	t.Setenv("GUEST_GLOBAL_DAILY_CREDIT_CAP", "")
	t.Setenv("REGISTRATION_MODE", "closed")

	locked := envLockedFromEnv()
	if !locked["daily_credit_quota"] || locked["guest_daily_credit_quota"] ||
		!locked["global_daily_credit_cap"] || locked["guest_global_daily_credit_cap"] ||
		!locked["registration_mode"] {
		t.Fatalf("unexpected envLocked = %+v", locked)
	}

	t.Setenv("LLM_BASE_URL", "https://api.example.com/v1")
	t.Setenv("LLM_API_KEY", "sk-secret-key-abcd")
	t.Setenv("LLM_IMAGE_MODEL", "")
	ro := modelsReadonlyFromEnv(llm.Models{Fast: "gpt-6.1-terra", Strong: "gpt-6.2-sol"})
	if !ro.KeySet || ro.KeyLast4 != "abcd" || ro.BaseURL != "https://api.example.com/v1" ||
		ro.ModelFast != "gpt-6.1-terra" || ro.ModelStrong != "gpt-6.2-sol" || ro.ModelImage != llm.DefaultImageModel {
		t.Fatalf("unexpected modelsReadonly = %+v", ro)
	}

	// Short key (<=4 chars) must NEVER expose its full value.
	t.Setenv("LLM_API_KEY", "1234")
	roShort := modelsReadonlyFromEnv(llm.Models{})
	if !roShort.KeySet || roShort.KeyLast4 != "" {
		t.Fatalf("short key should have key_set=true and empty key_last4, got %+v", roShort)
	}
}
