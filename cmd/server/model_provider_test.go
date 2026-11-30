package main

import (
	"testing"

	"appkitchen/engine/llm"
	"appkitchen/store/sqlitestore"
)

func TestEnvBool(t *testing.T) {
	t.Setenv("ALLOW_PRIVATE_LLM_BASE_URL", "")
	v, err := envBool("ALLOW_PRIVATE_LLM_BASE_URL", false)
	if err != nil || v {
		t.Fatalf("empty default false: v=%v err=%v", v, err)
	}
	t.Setenv("ALLOW_PRIVATE_LLM_BASE_URL", "true")
	v, err = envBool("ALLOW_PRIVATE_LLM_BASE_URL", false)
	if err != nil || !v {
		t.Fatalf("true: v=%v err=%v", v, err)
	}
	t.Setenv("ALLOW_PRIVATE_LLM_BASE_URL", "invalid")
	if _, err := envBool("ALLOW_PRIVATE_LLM_BASE_URL", false); err == nil {
		t.Fatal("expected error for invalid bool")
	}
}

func TestInitLLMProviderDBAndEnvPrecedence(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	masterKey, err := sqlitestore.LoadOrCreateMasterKey(":memory:")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Neither env nor DB configured -> unconfigured provider, source="none".
	t.Setenv("LLM_BASE_URL", "")
	t.Setenv("LLM_API_KEY", "")
	t.Setenv("LLM_MODEL_FAST", "")
	t.Setenv("LLM_MODEL_STRONG", "")
	t.Setenv("LLM_IMAGE_MODEL", "")
	prov, locked, _, _, _ := initLLMProvider(db, masterKey, false, false)
	if locked || prov.Configured() || prov.Current().Source != "none" {
		t.Fatalf("expected unconfigured source=none, got locked=%v snap=%+v", locked, prov.Current())
	}

	// 2. Save DB config -> rebooting initLLMProvider restores encrypted key + models + pricing!
	enc, err := sqlitestore.SealAPIKey(masterKey, "https://db-gw.example.com/v1", "sk-db-boot-key-9999")
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.AdminSaveModelSettings(sqlitestore.AdminActor{UserID: "usr_boot"}, sqlitestore.ModelSettingsRow{
		BaseURL:     "https://db-gw.example.com/v1",
		APIKeyEnc:   enc,
		APIKeyLast4: "9999",
		ModelFast:   "fast-db",
		ModelStrong: "strong-db",
		ModelImage:  "off",
		PricesJSON:  `{"fast_input_per_1m_usd":0.1,"fast_output_per_1m_usd":0.4,"strong_input_per_1m_usd":3,"strong_output_per_1m_usd":12,"image_per_unit_usd":0.02}`,
	}, []string{"base_url", "api_key"})
	if err != nil {
		t.Fatal(err)
	}

	provDB, locked, _, _, _ := initLLMProvider(db, masterKey, false, false)
	snap := provDB.Current()
	if locked || !provDB.Configured() || snap.Source != "db" || snap.BaseURL != "https://db-gw.example.com/v1" ||
		snap.Models.Fast != "fast-db" || snap.Models.Strong != "strong-db" || snap.Image != nil || snap.Version != 1 {
		t.Fatalf("unexpected DB-restored provider: locked=%v snap=%+v", locked, snap)
	}
	if rate := snap.Pricing.RateFor("strong-db", false); rate.InputPer1MUSD != 3 || rate.OutputPer1MUSD != 12 {
		t.Fatalf("unexpected DB-restored pricing: %+v", rate)
	}

	// 3. Env gateway locks connection (source="env") while still honoring hot-edited DB model names & pricing!
	t.Setenv("LLM_BASE_URL", "https://env-gw.example.com/v1")
	t.Setenv("LLM_API_KEY", "sk-env-boot-key-1111")
	t.Setenv("LLM_MODEL_FAST", "env-default-fast")
	t.Setenv("LLM_MODEL_STRONG", "env-default-strong")
	provEnv, locked, _, _, _ := initLLMProvider(db, masterKey, false, false)
	envSnap := provEnv.Current()
	if !locked || !provEnv.Configured() || envSnap.Source != "env" ||
		envSnap.BaseURL != "https://env-gw.example.com/v1" || envSnap.KeyLast4 != "1111" ||
		envSnap.Models.Fast != "fast-db" || envSnap.Models.Strong != "strong-db" {
		t.Fatalf("unexpected env-locked provider with DB model overrides: locked=%v snap=%+v", locked, envSnap)
	}
	_ = llm.DefaultPricingTable()
}
