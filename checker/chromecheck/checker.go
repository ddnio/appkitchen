package chromecheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/inspector"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"appkitchen/engine"
)

type Checker struct {
	baseURL   string
	db        engine.DBStore
	slots     chan struct{}
	closeOnce sync.Once
	closed    chan struct{}
	pool      *browserPool
}

type browser struct {
	ctx   context.Context
	stop  func()
	ready chan struct{}
	err   error
}

type browserPool struct {
	sync.Mutex
	browser    *browser
	refs       int
	profileDir string
}

var sharedPool browserPool

var errTargetCrashed = errors.New("Chrome target crashed")

func New(baseURL string, db engine.DBStore, concurrency int) *Checker {
	return newChecker(baseURL, db, concurrency, &sharedPool)
}

// NewWithProfile runs a dedicated browser whose user-data directory is managed
// by the caller. Evaluation callers can continue to use New.
func NewWithProfile(baseURL string, db engine.DBStore, concurrency int, profileDir string) *Checker {
	return newChecker(baseURL, db, concurrency, &browserPool{profileDir: profileDir})
}

func newChecker(baseURL string, db engine.DBStore, concurrency int, pool *browserPool) *Checker {
	if concurrency < 1 {
		concurrency = 1
	}
	pool.Lock()
	pool.refs++
	pool.Unlock()
	return &Checker{baseURL: strings.TrimRight(baseURL, "/"), db: db, slots: make(chan struct{}, concurrency), closed: make(chan struct{}), pool: pool}
}

func (c *Checker) Close() {
	c.closeOnce.Do(func() {
		close(c.closed)
		c.pool.Lock()
		defer c.pool.Unlock()
		c.pool.refs--
		if c.pool.refs == 0 && c.pool.browser != nil {
			c.pool.browser.stop()
			c.pool.browser = nil
		}
	})
}

func (c *Checker) getBrowser() (*browser, error) {
	c.pool.Lock()
	defer c.pool.Unlock()
	select {
	case <-c.closed:
		return nil, errors.New("Chrome 检查器已关闭")
	default:
	}
	if c.pool.browser != nil {
		return c.pool.browser, nil
	}
	opts := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	// chromedp implicitly adds --no-sandbox when running as UID 0, so treat root as unsandboxed too.
	noSandbox := isEnvTrue(os.Getenv("CHROME_NO_SANDBOX")) || os.Geteuid() == 0
	allowSwiftShader := isEnvTrue(os.Getenv("CHROME_ALLOW_SWIFTSHADER"))
	opts = append(opts, chromedp.Headless, chromedp.NoFirstRun, chromedp.NoDefaultBrowserCheck, chromedp.WindowSize(1280, 800))
	if !noSandbox || allowSwiftShader {
		// Enable SwiftShader software WebGL when Chrome's OS sandbox is active (or explicitly opted in),
		// avoiding unsafe SwiftShader JIT inside unsandboxed production containers by default.
		opts = append(opts,
			chromedp.Flag("disable-gpu", false),
			chromedp.Flag("use-angle", "swiftshader"),
			chromedp.Flag("enable-unsafe-swiftshader", true),
		)
	} else {
		opts = append(opts, chromedp.DisableGPU)
	}
	if path := os.Getenv("CHROME_PATH"); path != "" {
		opts = append(opts, chromedp.ExecPath(path))
	}
	if noSandbox {
		opts = append(opts, chromedp.NoSandbox, chromedp.Flag("disable-dev-shm-usage", true))
	}
	if c.pool.profileDir != "" {
		opts = append(opts, chromedp.UserDataDir(c.pool.profileDir))
	}
	alloc, closeAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	ctx, closeRoot := chromedp.NewContext(alloc, chromedp.WithErrorf(logCDP))
	instance := &browser{ctx: ctx, ready: make(chan struct{}), stop: func() { closeRoot(); closeAlloc() }}
	c.pool.browser = instance
	go func() {
		instance.err = chromedp.Run(ctx)
		close(instance.ready)
	}()
	return instance, nil
}

func isEnvTrue(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

func logCDP(format string, args ...any) {
	message := fmt.Sprintf(format, args...)
	// These optional notifications use enums introduced after the Go 1.22 CDP binding.
	switch message {
	case "could not unmarshal event: unknown IPAddressSpace value: Loopback",
		"could not unmarshal event: unknown ClientNavigationReason value: initialFrameNavigation":
		return
	}
	log.Printf("Chrome DevTools: %s", message)
}

func (p *browserPool) invalidate(instance *browser) {
	p.Lock()
	defer p.Unlock()
	if p.browser == instance {
		p.browser.stop()
		p.browser = nil
	}
}

var prefixPattern = regexp.MustCompile("^[A-Za-z0-9_-]{1,75}$")

func checkBudgetMS(limit int) int {
	if limit <= 0 {
		return engine.DefaultLimits().CheckMS
	}
	return limit
}

func verificationTimeout(checks, checkMS int) time.Duration {
	return 10*time.Second + time.Duration(checks)*time.Duration(checkBudgetMS(checkMS))*time.Millisecond
}

func (c *Checker) Run(ctx context.Context, input engine.VerifyInput) (report engine.Report, err error) {
	started := time.Now()
	defer func() {
		if err != nil {
			report.Unverified = true
			report.MS = int(time.Since(started).Milliseconds())
		}
	}()
	if !prefixPattern.MatchString(input.AppPrefix) || c.db == nil {
		return engine.Report{}, errors.New("Chrome 检查器需要合法的 app_prefix 和 DBStore")
	}
	behavior, cancel := context.WithTimeout(ctx, verificationTimeout(len(input.Checks), input.Limits.CheckMS))
	defer cancel()
	select {
	case <-behavior.Done():
		return engine.Report{}, behavior.Err()
	case <-c.closed:
		return engine.Report{}, errors.New("Chrome 检查器已关闭")
	case c.slots <- struct{}{}:
	}
	defer func() { <-c.slots }()
	defer func() {
		if cleanupErr := c.db.DeletePrefix(input.AppPrefix); cleanupErr != nil {
			if err != nil {
				err = errors.Join(err, cleanupErr)
				return
			}
			slog.Warn("清理验证数据失败", "app_prefix", input.AppPrefix, "err", cleanupErr)
		}
	}()
	if input.Limits == (engine.Limits{}) {
		input.Limits = engine.DefaultLimits()
	}
	input.Limits.CheckMS = checkBudgetMS(input.Limits.CheckMS)
	acceptance := input
	acceptance.Seed = nil
	raw, err := json.Marshal(acceptance)
	if err != nil {
		return engine.Report{}, err
	}

	for attempt := 0; attempt < 2; attempt++ {
		instance, err := c.getBrowser()
		if err != nil {
			return engine.Report{}, err
		}
		select {
		case <-behavior.Done():
			return engine.Report{}, behavior.Err()
		case <-instance.ready:
		}
		if instance.err != nil {
			c.pool.invalidate(instance)
			return engine.Report{}, fmt.Errorf("启动 Chrome: %w", instance.err)
		}
		report, err = c.verify(behavior, instance, string(raw))
		if err == nil {
			cancel()
			if report.Load.HarnessError == nil {
				c.visualCheck(ctx, instance, input, &report)
			}
			return report, nil
		}
		crash := errors.Is(err, context.Canceled) || errors.Is(err, errTargetCrashed) || strings.Contains(strings.ToLower(err.Error()), "target crashed")
		if behavior.Err() != nil || !crash || attempt != 0 {
			return report, err
		}
		c.pool.invalidate(instance)
		if err := c.db.DeletePrefix(input.AppPrefix); err != nil {
			return report, err
		}
	}
	return report, err
}

func (c *Checker) verify(ctx context.Context, instance *browser, raw string) (engine.Report, error) {
	tab, closeTab := chromedp.NewContext(instance.ctx)
	defer closeTab()
	task, cancel := context.WithCancelCause(tab)
	defer cancel(nil)
	stop := context.AfterFunc(ctx, func() { cancel(ctx.Err()) })
	defer stop()
	chromedp.ListenTarget(task, func(ev any) {
		if _, ok := ev.(*inspector.EventTargetCrashed); ok {
			cancel(errTargetCrashed)
		}
	})
	var report engine.Report
	err := chromedp.Run(task,
		chromedp.EmulateViewport(1280, 800),
		chromedp.Navigate(c.baseURL+"/harness.html?mode=verify"),
		chromedp.Poll("typeof window.atomsHarness?.verify === 'function'", nil),
		evaluatePromise("window.atomsHarness.verify("+raw+")", &report),
	)
	if err != nil {
		if cause := context.Cause(task); cause != nil {
			err = cause
		}
		return report, fmt.Errorf("Chrome 验证: %w", err)
	}
	if report.Load.HarnessError != nil {
		report.Unverified = true
	}
	return report, nil
}

const visualBudget = 5 * time.Second

type viewport struct {
	name                      string
	width, height             int64
	namespace, shortNamespace string
}

var visualViewports = []viewport{
	{"d1280", 1280, 800, "-seeded", "-d-s"},
	{"m375", 375, 812, "-m375-seeded", "-m-s"},
}

func (v viewport) appID(prefix string) string {
	if len(prefix)+len(v.namespace) > 80 {
		// The loopback DB only permits namespaces rooted at the run prefix.
		return prefix + v.shortNamespace
	}
	return prefix + v.namespace
}

func evaluatePromise(expression string, result any) chromedp.EvaluateAction {
	return chromedp.Evaluate(expression, result, func(params *runtime.EvaluateParams) *runtime.EvaluateParams {
		return params.WithAwaitPromise(true)
	})
}

func (c *Checker) visualCheck(ctx context.Context, instance *browser, input engine.VerifyInput, report *engine.Report) {
	started := time.Now()
	defer func() { report.MS += int(time.Since(started).Milliseconds()) }()
	report.Screenshots = make(map[string][]byte, len(visualViewports))
	// The browser needs only the document and timing options for the visual pass.
	raw, err := json.Marshal(engine.VerifyInput{HTML: input.HTML, Engine: input.Engine, Limits: input.Limits})
	if err != nil {
		slog.Warn("无法准备视觉检查", "err", err)
		return
	}
	for _, view := range visualViewports {
		if ctx.Err() != nil {
			break
		}
		if err := c.checkViewport(ctx, instance, input, string(raw), view, report); err != nil {
			slog.Warn("视觉检查未完成", "viewport", view.name, "app_prefix", input.AppPrefix, "err", err)
		}
	}
}

func (c *Checker) checkViewport(parent context.Context, instance *browser, input engine.VerifyInput, raw string, view viewport, report *engine.Report) error {
	tab, closeTab := chromedp.NewContext(instance.ctx)
	defer closeTab()
	ctx, cancel := context.WithTimeout(tab, visualBudget)
	defer cancel()
	stop := context.AfterFunc(parent, cancel)
	defer stop()
	deadline, _ := ctx.Deadline()
	app := view.appID(input.AppPrefix)
	if len(input.Seed) != 0 {
		store, ok := c.db.(interface {
			SeedNamespace(string, map[string][]engine.Record) (int, error)
		})
		if !ok {
			return errors.New("DBStore 不支持初始化演示数据")
		}
		if _, err := store.SeedNamespace(app, input.Seed); err != nil {
			return fmt.Errorf("初始化演示数据: %w", err)
		}
	}
	remaining := func() int64 { return max(1, time.Until(deadline).Milliseconds()) }
	var screenshot []byte
	var layout, actions []engine.LintIssue
	ids, err := json.Marshal(input.StaticTestIDs)
	if err != nil {
		return err
	}
	err = chromedp.Run(ctx,
		chromedp.EmulateViewport(view.width, view.height),
		chromedp.Navigate(c.baseURL+"/harness.html?mode=verify&visual=1"),
		chromedp.Poll("typeof window.atomsHarness?.openLint === 'function'", nil),
		chromedp.ActionFunc(func(ctx context.Context) error {
			return evaluatePromise(fmt.Sprintf("window.atomsHarness.openLint(%s,%q,%d)", raw, app, remaining()), nil).Do(ctx)
		}),
		chromedp.CaptureScreenshot(&screenshot),
		chromedp.ActionFunc(func(ctx context.Context) error {
			expression := fmt.Sprintf("window.atomsHarness.lint({static_testids:%s||[],mobile:%t},%d)", ids, view.width == 375, remaining())
			return evaluatePromise(expression, &layout).Do(ctx)
		}),
		chromedp.ActionFunc(func(ctx context.Context) error {
			if remaining() < 250 {
				return nil
			}
			return evaluatePromise(fmt.Sprintf("window.atomsHarness.lint({actions:true},%d)", remaining()), &actions).Do(ctx)
		}),
	)
	for _, issue := range append(layout, actions...) {
		issue.Viewport = view.name
		report.Lint = append(report.Lint, issue)
	}
	if len(screenshot) > 0 {
		report.Screenshots[view.name] = screenshot
		if view.name == "d1280" {
			report.Screenshot = screenshot
		}
	}
	return err
}

var _ engine.Checker = (*Checker)(nil)
