package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/joho/godotenv"

	"appkitchen/engine/bundle"
	"appkitchen/engine/llm"
	"appkitchen/engine/orchestrator"
	"appkitchen/httpapi"
	"appkitchen/platform/runner"
	"appkitchen/store/sqlitestore"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "admin" {
		if err := runAdminCLI(os.Args[2:], os.Stdin, os.Stdout); err != nil {
			log.Print(err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "showcase" {
		if err := runShowcaseCLI(os.Args[2:], os.Stdout); err != nil {
			log.Print(err)
			os.Exit(1)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx, os.Args[1:]); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

// artifactRetention bounds how long unpinned preview artifacts survive restarts.
const artifactRetention = 7 * 24 * time.Hour

// canaryTimeout covers a cold Node start plus one tiny Tailwind and esbuild build.
var canaryTimeout = 30 * time.Second

// startCompiler returns nil (react_ready=false) when no runtime is found or its canary fails.
// An explicit runtimeDir that does not work is a deployment mistake and fails startup.
func startCompiler(ctx context.Context, runtimeDir string) (*bundle.Compiler, error) {
	compiler, err := bundle.NewCompiler(runtimeDir)
	if err == nil {
		canaryCtx, cancel := context.WithTimeout(ctx, canaryTimeout)
		started := time.Now()
		err = compiler.Canary(canaryCtx)
		cancel()
		if err != nil {
			_ = compiler.Close()
		} else {
			log.Printf("React 编译器已启用：%s（canary %s）", compiler.RuntimeDir(), time.Since(started).Round(time.Millisecond))
			return compiler, nil
		}
	}
	if runtimeDir != "" {
		return nil, fmt.Errorf("React runtime 目录 %s 不可用: %w", runtimeDir, err)
	}
	log.Printf("React 编译器未启用（react_ready=false）：%v", err)
	return nil, nil
}

func envNonNegInt(name string, defaultVal int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return defaultVal, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("无效的 %s=%q（必须为非负整数）", name, raw)
	}
	return n, nil
}

func quotaConfigFromEnv() (sqlitestore.QuotaConfig, error) {
	cfg := sqlitestore.DefaultQuotaConfig()
	var err error
	if cfg.DefaultDailyCredits, err = envNonNegInt("DAILY_CREDIT_QUOTA", cfg.DefaultDailyCredits); err != nil {
		return cfg, err
	}
	if cfg.GuestDailyCredits, err = envNonNegInt("GUEST_DAILY_CREDIT_QUOTA", cfg.GuestDailyCredits); err != nil {
		return cfg, err
	}
	if cfg.GlobalDailyCap, err = envNonNegInt("GLOBAL_DAILY_CREDIT_CAP", cfg.GlobalDailyCap); err != nil {
		return cfg, err
	}
	if cfg.GuestGlobalDailyCap, err = envNonNegInt("GUEST_GLOBAL_DAILY_CREDIT_CAP", cfg.GuestGlobalDailyCap); err != nil {
		return cfg, err
	}
	if tzName := strings.TrimSpace(os.Getenv("QUOTA_TIMEZONE")); tzName != "" {
		loc, err := time.LoadLocation(tzName)
		if err != nil {
			return cfg, fmt.Errorf("无效的 QUOTA_TIMEZONE=%q: %w", tzName, err)
		}
		cfg.Timezone = loc
	}
	return cfg, nil
}

func registrationModeFromEnv() (string, error) {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv("REGISTRATION_MODE")))
	switch raw {
	case "", "open":
		return "open", nil
	case "closed":
		return "closed", nil
	default:
		return "", fmt.Errorf("无效的 REGISTRATION_MODE=%q（仅支持 open 或 closed）", raw)
	}
}

func showcaseModeFromEnv() (string, error) {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv("SHOWCASE_MODE")))
	switch raw {
	case "":
		return "", nil
	case sqlitestore.ShowcaseModeOpen, sqlitestore.ShowcaseModeCurated:
		return raw, nil
	default:
		return "", fmt.Errorf("无效的 SHOWCASE_MODE=%q（仅支持 open 或 curated）", raw)
	}
}

func envLockedFromEnv() map[string]bool {
	pairs := []struct{ settingKey, envName string }{
		{"daily_credit_quota", "DAILY_CREDIT_QUOTA"},
		{"guest_daily_credit_quota", "GUEST_DAILY_CREDIT_QUOTA"},
		{"global_daily_credit_cap", "GLOBAL_DAILY_CREDIT_CAP"},
		{"guest_global_daily_credit_cap", "GUEST_GLOBAL_DAILY_CREDIT_CAP"},
		{"registration_mode", "REGISTRATION_MODE"},
	}
	locked := make(map[string]bool, len(pairs))
	for _, p := range pairs {
		if v, ok := os.LookupEnv(p.envName); ok && strings.TrimSpace(v) != "" {
			locked[p.settingKey] = true
		}
	}
	return locked
}

func modelsReadonlyFromEnv(models llm.Models) httpapi.ModelsReadonly {
	imageModel := strings.TrimSpace(os.Getenv("LLM_IMAGE_MODEL"))
	if imageModel == "" && strings.TrimSpace(os.Getenv("LLM_BASE_URL")) != "" && strings.TrimSpace(os.Getenv("LLM_API_KEY")) != "" {
		imageModel = llm.DefaultImageModel
	}
	return httpapi.BuildModelsReadonly(
		os.Getenv("LLM_BASE_URL"),
		os.Getenv("LLM_API_KEY"),
		models,
		imageModel,
	)
}

func envBool(name string, defaultVal bool) (bool, error) {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	switch raw {
	case "":
		return defaultVal, nil
	case "1", "true", "yes", "on":
		return true, nil
	case "0", "false", "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("无效的 %s=%q（必须为 true/false 或 1/0）", name, raw)
	}
}

func isDisabledImageModel(model string) bool {
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "", "off", "none", "disabled":
		return true
	default:
		return false
	}
}

func maskKeyLast4(apiKey string) string {
	trimmed := strings.TrimSpace(apiKey)
	if len(trimmed) > 4 {
		return trimmed[len(trimmed)-4:]
	}
	return ""
}

func initLLMProvider(db *sqlitestore.Store, masterKey []byte, allowPrivate, allowInsecure bool) (
	provider *llm.Provider,
	connectionEnvLocked bool,
	envBaseURL, envAPIKey, envJSONMode string,
) {
	envBaseURL = strings.TrimSpace(os.Getenv("LLM_BASE_URL"))
	envAPIKey = strings.TrimSpace(os.Getenv("LLM_API_KEY"))
	envModelFast := strings.TrimSpace(os.Getenv("LLM_MODEL_FAST"))
	envModelStrong := strings.TrimSpace(os.Getenv("LLM_MODEL_STRONG"))
	envModelImage := strings.TrimSpace(os.Getenv("LLM_IMAGE_MODEL"))
	envJSONMode = strings.TrimSpace(os.Getenv("LLM_JSON_MODE"))
	connectionEnvLocked = envBaseURL != "" || envAPIKey != ""

	dbRow, err := db.GetModelSettings()
	if err != nil {
		log.Printf("读取数据库模型配置失败：%v", err)
	}

	var (
		activeBaseURL string
		activeAPIKey  string
		source        = "none"
		version       int
	)
	if connectionEnvLocked {
		source = "env"
		activeBaseURL = envBaseURL
		activeAPIKey = envAPIKey
	} else if dbRow != nil && strings.TrimSpace(dbRow.BaseURL) != "" && len(dbRow.APIKeyEnc) > 0 {
		source = "db"
		activeBaseURL = strings.TrimSpace(dbRow.BaseURL)
		plain, decErr := sqlitestore.OpenAPIKey(masterKey, activeBaseURL, dbRow.APIKeyEnc)
		if decErr != nil {
			log.Printf("解密数据库中的模型 API Key 失败，请在管理后台重新配置：%v", decErr)
		} else {
			activeAPIKey = plain
		}
	}

	modelFast := envModelFast
	modelStrong := envModelStrong
	modelImage := envModelImage
	if dbRow != nil {
		version = dbRow.Version
		if strings.TrimSpace(dbRow.ModelFast) != "" {
			modelFast = strings.TrimSpace(dbRow.ModelFast)
		}
		if strings.TrimSpace(dbRow.ModelStrong) != "" {
			modelStrong = strings.TrimSpace(dbRow.ModelStrong)
		}
		if dbRow.Version > 0 {
			modelImage = strings.TrimSpace(dbRow.ModelImage)
		}
	}
	if modelImage == "" && (dbRow == nil || dbRow.Version == 0) && activeBaseURL != "" && activeAPIKey != "" {
		modelImage = llm.DefaultImageModel
	}

	models := llm.Models{Fast: modelFast, Strong: modelStrong}
	pricing := llm.DefaultPricingTable()
	if dbRow != nil && strings.TrimSpace(dbRow.PricesJSON) != "" && strings.TrimSpace(dbRow.PricesJSON) != "{}" {
		pc := llm.DefaultPricingConfig()
		if err := json.Unmarshal([]byte(dbRow.PricesJSON), &pc); err == nil {
			pricing = llm.BuildPricingTable(models, modelImage, pc)
		}
	}

	var (
		normBaseURL string
		chatClient  llm.Client
		imageClient llm.ImageClient
	)
	if activeBaseURL != "" {
		validated, valErr := llm.ValidateEndpointURL(activeBaseURL, allowInsecure)
		if valErr != nil {
			log.Printf("模型网关地址无效（%v），已保持未配置状态", valErr)
		} else {
			normBaseURL = validated
		}
	}
	if normBaseURL != "" && activeAPIKey != "" && modelFast != "" && modelStrong != "" {
		safeHTTP := llm.NewSafeHTTPClient(allowPrivate)
		client, clientErr := llm.NewOpenAI(llm.Config{
			BaseURL:  normBaseURL,
			APIKey:   activeAPIKey,
			Models:   models,
			JSONMode: envJSONMode,
			HTTP:     safeHTTP,
		})
		if clientErr != nil {
			log.Printf("初始化模型客户端失败：%v", clientErr)
		} else {
			chatClient = client
			if !isDisabledImageModel(modelImage) {
				imgClient, imgErr := llm.NewOpenAIImageClient(llm.ImageConfig{
					BaseURL: normBaseURL,
					APIKey:  activeAPIKey,
					Model:   modelImage,
					HTTP:    safeHTTP,
				})
				if imgErr != nil {
					log.Printf("初始化生图客户端失败：%v", imgErr)
				} else {
					imageClient = imgClient
				}
			}
		}
	} else {
		log.Printf("模型未配置（source=%s），可在管理后台在线配置模型与费率", source)
	}

	keyLast4 := maskKeyLast4(activeAPIKey)
	if keyLast4 == "" && !connectionEnvLocked && dbRow != nil {
		keyLast4 = dbRow.APIKeyLast4
	}
	snap := &llm.ProviderSnapshot{
		Chat:       chatClient,
		Image:      imageClient,
		Models:     models,
		ImageModel: modelImage,
		Pricing:    pricing,
		Version:    version,
		BaseURL:    normBaseURL,
		KeyLast4:   keyLast4,
		Source:     source,
	}
	return llm.NewProvider(snap), connectionEnvLocked, envBaseURL, envAPIKey, envJSONMode
}

func verifyDataDirWritable(dataDir string) error {
	f, err := os.CreateTemp(dataDir, ".write-probe-*")
	if err != nil {
		return fmt.Errorf("数据目录 %s 不可写（当前 uid=%d gid=%d）：请在宿主机执行 sudo chown -R 10001:10001 ./data: %w", dataDir, os.Geteuid(), os.Getegid(), err)
	}
	probePath := f.Name()
	closeErr := f.Close()
	removeErr := os.Remove(probePath)
	if closeErr != nil {
		return fmt.Errorf("关闭数据目录写入探测文件 %s 失败: %w", probePath, closeErr)
	}
	if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
		return fmt.Errorf("清理数据目录写入探测文件 %s 失败: %w", probePath, removeErr)
	}
	return nil
}

func serve(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("server", flag.ContinueOnError)
	addr := flags.String("addr", ":8080", "HTTP 监听地址")
	data := flags.String("data", "./data/appkitchen.db", "SQLite 数据文件")
	webDir := flags.String("web-dir", "./web/dist", "前端静态目录")
	runtimeDir := flags.String("runtime-dir", "", "React runtime 目录（含 tailwind-sidecar.mjs 与 node_modules）；留空则自动查找")
	publicBaseURL := flags.String("public-base-url", "", "公开访问基础 URL（如 https://atoms.example.com）；留空则读取 PUBLIC_BASE_URL")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() > 0 {
		return errors.New("不接受位置参数")
	}
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.New("无法加载工作目录的 .env")
	}
	rawPublicBaseURL := strings.TrimSpace(*publicBaseURL)
	if rawPublicBaseURL == "" {
		rawPublicBaseURL = strings.TrimSpace(os.Getenv("PUBLIC_BASE_URL"))
	}
	resolvedPublicBaseURL, err := httpapi.ValidatePublicBaseURL(rawPublicBaseURL)
	if err != nil {
		return fmt.Errorf("无效的 public-base-url: %w", err)
	}
	trustedProxies, err := httpapi.ParseTrustedProxies(os.Getenv("TRUSTED_PROXIES"))
	if err != nil {
		return err
	}
	registrationMode, err := registrationModeFromEnv()
	if err != nil {
		return err
	}
	showcaseMode, err := showcaseModeFromEnv()
	if err != nil {
		return err
	}
	quotaCfg, err := quotaConfigFromEnv()
	if err != nil {
		return err
	}
	allowPrivateLLM, err := envBool("ALLOW_PRIVATE_LLM_BASE_URL", false)
	if err != nil {
		return err
	}
	allowInsecureLLM, err := envBool("ALLOW_INSECURE_LLM_BASE_URL", false)
	if err != nil {
		return err
	}
	reactCompiler, err := startCompiler(ctx, *runtimeDir)
	if err != nil {
		return err
	}
	var compiler bundle.Builder
	resolvedRuntime := ""
	if reactCompiler != nil {
		if *data != ":memory:" {
			reactCompiler.SetPkgCacheDir(filepath.Join(filepath.Dir(*data), "pkg-cache"))
		}
		compiler = reactCompiler
		resolvedRuntime = reactCompiler.RuntimeDir()
		defer func() {
			if err := reactCompiler.Close(); err != nil {
				log.Printf("关闭 React 编译器：%v", err)
			}
		}()
	}
	toolchainID, err := httpapi.ToolchainID(resolvedRuntime)
	if err != nil {
		return fmt.Errorf("计算 toolchain_id: %w", err)
	}
	log.Printf("toolchain_id=%s", toolchainID)

	if *data != ":memory:" {
		dataDir := filepath.Dir(*data)
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			return fmt.Errorf("创建数据目录 %s 失败（当前 uid=%d gid=%d）：请在宿主机执行 sudo chown -R 10001:10001 ./data: %w", dataDir, os.Geteuid(), os.Getegid(), err)
		}
		if err := verifyDataDirWritable(dataDir); err != nil {
			return err
		}
	}
	masterKey, err := sqlitestore.LoadOrCreateMasterKey(*data)
	if err != nil {
		return fmt.Errorf("加载模型凭据主密钥: %w", err)
	}
	db, err := sqlitestore.Open(*data)
	if err != nil {
		return fmt.Errorf("打开 SQLite: %w", err)
	}
	defer db.Close()
	db.SetToolchainID(toolchainID)
	if showcaseMode != "" {
		if err := db.EnsureDefaultShowcaseMode(showcaseMode); err != nil {
			return fmt.Errorf("初始化 SHOWCASE_MODE: %w", err)
		}
	}

	provider, connectionEnvLocked, envBaseURL, envAPIKey, envJSONMode := initLLMProvider(db, masterKey, allowPrivateLLM, allowInsecureLLM)
	initialSnap := provider.Current()
	// Preview artifacts are rebuildable; publications are pinned and never collected.
	if removed, err := db.DeleteUnpinnedArtifacts(time.Now().Add(-artifactRetention)); err != nil {
		log.Printf("清理预览产物: %v", err)
	} else if removed > 0 {
		log.Printf("清理过期预览产物 %d 个", removed)
	}

	if err := db.DeletePrefix("verify_"); err != nil {
		return fmt.Errorf("清理中断的验证数据: %w", err)
	}
	profileRoot, err := chromeProfileRoot()
	if err != nil {
		return fmt.Errorf("准备 Chrome profile 目录: %w", err)
	}
	if err := reapChromeProfiles(profileRoot); err != nil {
		log.Printf("回收 Chrome profile: %v", err)
	}
	profile, err := createChromeProfile(profileRoot)
	if err != nil {
		return fmt.Errorf("创建 Chrome profile: %w", err)
	}
	defer func() {
		if err := profile.close(); err != nil {
			log.Printf("清理 Chrome profile: %v", err)
		}
	}()

	checker, err := startVerifier(db, profile.path())
	if err != nil {
		return err
	}
	defer checker.Close()

	turns, err := runner.New(db, runner.EngineBuilder{
		Deps:     orchestrator.Deps{Checker: checker, Compiler: compiler},
		Provider: provider,
	})
	if err != nil {
		return fmt.Errorf("恢复中断的运行: %w", err)
	}
	turns.SetProvider(provider)
	turns.SetPricing(initialSnap.Pricing)
	var conceptImagesDir string
	if *data != ":memory:" {
		conceptImagesDir = filepath.Join(filepath.Dir(*data), "concept_images")
	}
	turns.EnablePlanVisuals(runner.PlanVisualsConfig{
		Provider:  provider,
		ImagesDir: conceptImagesDir,
	})
	defer func() {
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := turns.Close(shutdown); err != nil {
			log.Printf("关闭运行调度器: %v", err)
		}
	}()

	cookieSecure := strings.ToLower(strings.TrimSpace(os.Getenv("COOKIE_SECURE")))
	switch cookieSecure {
	case "", "auto":
		cookieSecure = "auto"
	case "true", "false":
	default:
		return fmt.Errorf("无效的 COOKIE_SECURE %q：仅支持 auto、true 或 false", cookieSecure)
	}

	envLocked := envLockedFromEnv()
	modelsReadonly := httpapi.BuildModelsReadonly(initialSnap.BaseURL, envAPIKey, initialSnap.Models, initialSnap.ImageModel)
	listener, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	server := &http.Server{
		Handler: httpapi.New(httpapi.Deps{
			Store: db, Runner: turns, Compiler: compiler, WebDir: *webDir, ConceptImagesDir: conceptImagesDir, PublicBaseURL: resolvedPublicBaseURL,
			Models: initialSnap.Models, LLMConfigured: provider.Configured(), ToolchainID: toolchainID,
			TrustedProxies: trustedProxies, RegistrationMode: registrationMode,
			QuotaEnabled: true, Quota: quotaCfg, Pricing: initialSnap.Pricing,
			EnvLocked: envLocked, ModelsReadonly: modelsReadonly,
			Provider: provider, MasterKey: masterKey,
			ConnectionEnvLocked: connectionEnvLocked, EnvBaseURL: envBaseURL, EnvAPIKey: envAPIKey, EnvJSONMode: envJSONMode,
			AllowPrivateLLMBaseURL: allowPrivateLLM, AllowInsecureLLMBaseURL: allowInsecureLLM,
			CookieSecure: cookieSecure,
		}),
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		// SSE sets a deadline per write and flush. Runs have a separate runner context.
		WriteTimeout: 0,
		IdleTimeout:  60 * time.Second,
	}
	log.Printf("AppKitchen 监听 %s", listener.Addr())
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(listener) }()
	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
			return err
		}
		err := <-stopped
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}
