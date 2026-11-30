package bundle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	maxPackageNameLen         = 128
	maxNewPackagesPerBuild    = 8
	npmInstallTimeout         = 45 * time.Second
	npmWaitDelay              = 3 * time.Second
	defaultNPMRegistry        = "https://registry.npmjs.org"
	defaultMaxTotalCacheBytes = int64(512 * 1024 * 1024) // 512 MiB total across <pkgCacheDir>/pkgs
	minPkgCacheMaxMB          = 64
	maxPkgCacheMaxMB          = 16384
)

// Resource caps for dynamic npm packages and third-party bundle inputs/outputs.
// Declared as vars so unit tests can exercise tight limits without writing tens of megabytes.
var (
	maxPkgBytes         int64 = 64 * 1024 * 1024         // 64 MiB unpacked per package dir
	maxPkgFiles               = 2500                     // max files per package dir
	maxTotalCacheBytes  int64 = defaultMaxTotalCacheBytes // 512 MiB total across <pkgCacheDir>/pkgs
	maxThirdPartyFile   int64 = 4 * 1024 * 1024          // 4 MiB max single third-party file read
	maxThirdPartyBuild  int64 = 24 * 1024 * 1024         // 24 MiB cumulative third-party reads per build
	maxOutputBundleSize       = 12 * 1024 * 1024         // 12 MiB max compiled JS + CSS output
)

var (
	// ErrNodeBuiltin indicates an import targets a Node.js built-in module unavailable in browsers.
	ErrNodeBuiltin = errors.New("Node.js built-in module is not available in browser apps")
	// ErrInvalidPackage indicates a bare import specifier is not a valid npm package name.
	ErrInvalidPackage = errors.New("invalid npm package name")

	npmPkgNamePattern = regexp.MustCompile(`^(@[a-z0-9-~][a-z0-9-._~]*/)?[a-z0-9-~][a-z0-9-._~]*$`)
)

// nodeBuiltins lists Node.js core modules that cannot run in self-contained browser bundles.
var nodeBuiltins = map[string]bool{
	"assert":              true,
	"async_hooks":         true,
	"buffer":              true,
	"child_process":       true,
	"cluster":             true,
	"console":             true,
	"constants":           true,
	"crypto":              true,
	"dgram":               true,
	"diagnostics_channel": true,
	"dns":                 true,
	"domain":              true,
	"events":              true,
	"fs":                  true,
	"http":                true,
	"http2":               true,
	"https":               true,
	"inspector":           true,
	"module":              true,
	"net":                 true,
	"os":                  true,
	"path":                true,
	"perf_hooks":          true,
	"process":             true,
	"punycode":            true,
	"querystring":         true,
	"readline":            true,
	"repl":                true,
	"stream":              true,
	"string_decoder":      true,
	"sys":                 true,
	"timers":              true,
	"tls":                 true,
	"trace_events":        true,
	"tty":                 true,
	"url":                 true,
	"util":                true,
	"v8":                  true,
	"vm":                  true,
	"wasi":                true,
	"worker_threads":      true,
	"zlib":                true,
}

// runtimeSingletons are pre-installed core libraries that must always resolve as singletons
// from runtime/node_modules (even when imported by dynamically installed packages in pkgCacheDir).
var runtimeSingletons = map[string]bool{
	"react":                   true,
	"react-dom":               true,
	"scheduler":               true,
	"use-sync-external-store": true,
	"lucide-react":            true,
	"recharts":                true,
}

type pkgInstallFunc func(ctx context.Context, installDir string, pkgs []string) error

type pkgInstallFlight struct {
	done chan struct{}
	err  error
}

// IsNodeBuiltin reports whether specifier refers to a Node.js built-in module (e.g. "fs", "node:path").
func IsNodeBuiltin(specifier string) bool {
	if strings.HasPrefix(strings.ToLower(specifier), "node:") {
		return true
	}
	root, _, _ := strings.Cut(specifier, "/")
	return nodeBuiltins[root]
}

// ParsePackageImport validates a bare npm import specifier and splits it into the root package name
// (e.g. "three" or "@radix-ui/react-slider") and optional subpath (e.g. "addons/controls/OrbitControls.js").
func ParsePackageImport(specifier string) (pkgName, subpath string, err error) {
	if specifier == "" || strings.ContainsAny(specifier, " \t\r\n\x00\\") {
		return "", "", fmt.Errorf("%w: %q", ErrInvalidPackage, specifier)
	}
	if strings.HasPrefix(strings.ToLower(specifier), "node:") {
		return "", "", fmt.Errorf("%w: %q", ErrNodeBuiltin, specifier)
	}
	if strings.Contains(specifier, ":") || strings.HasPrefix(specifier, "/") || strings.HasPrefix(specifier, ".") {
		return "", "", fmt.Errorf("%w: %q", ErrInvalidPackage, specifier)
	}
	if strings.HasPrefix(specifier, "@") {
		parts := strings.SplitN(specifier, "/", 3)
		if len(parts) < 2 || parts[0] == "@" || parts[1] == "" {
			return "", "", fmt.Errorf("%w: %q", ErrInvalidPackage, specifier)
		}
		if strings.HasPrefix(parts[0], "@-") || strings.HasPrefix(parts[1], "-") {
			return "", "", fmt.Errorf("%w: %q", ErrInvalidPackage, specifier)
		}
		pkgName = parts[0] + "/" + parts[1]
		if len(parts) == 3 {
			if parts[2] == "" {
				return "", "", fmt.Errorf("%w: %q", ErrInvalidPackage, specifier)
			}
			subpath = parts[2]
		}
	} else {
		root, rest, hasSub := strings.Cut(specifier, "/")
		if hasSub && rest == "" {
			return "", "", fmt.Errorf("%w: %q", ErrInvalidPackage, specifier)
		}
		if strings.HasPrefix(root, "-") {
			return "", "", fmt.Errorf("%w: %q", ErrInvalidPackage, specifier)
		}
		pkgName = root
		subpath = rest
	}
	if len(pkgName) > maxPackageNameLen || strings.Contains(pkgName, "..") || !npmPkgNamePattern.MatchString(pkgName) {
		return "", "", fmt.Errorf("%w: %q", ErrInvalidPackage, specifier)
	}
	if nodeBuiltins[pkgName] {
		return "", "", fmt.Errorf("%w: %q", ErrNodeBuiltin, specifier)
	}
	if subpath != "" {
		if subpath != path.Clean(subpath) || !localPath(subpath) || strings.Contains(subpath, "..") {
			return "", "", fmt.Errorf("%w: %q", ErrInvalidPackage, specifier)
		}
	}
	return pkgName, subpath, nil
}

// encodePkgDirName maps a validated npm package name injectively to a single safe directory name.
// Valid npm package names never contain '+', so replacing '/' in scoped packages is collision-free.
func encodePkgDirName(pkgName string) string {
	return strings.ReplaceAll(pkgName, "/", "+")
}

func pkgStoreRoot(cacheDir string) string {
	if cacheDir == "" {
		return ""
	}
	return filepath.Join(cacheDir, "pkgs")
}

func pkgInstalledDir(cacheDir, pkgName string) string {
	if cacheDir == "" || pkgName == "" {
		return ""
	}
	return filepath.Join(pkgStoreRoot(cacheDir), encodePkgDirName(pkgName))
}

func pkgInstalledModulesDir(cacheDir, pkgName string) string {
	dir := pkgInstalledDir(cacheDir, pkgName)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "node_modules")
}

func rootPackageName(specifier string) string {
	if strings.HasPrefix(specifier, "@") {
		parts := strings.SplitN(specifier, "/", 3)
		if len(parts) >= 2 {
			return parts[0] + "/" + parts[1]
		}
		return specifier
	}
	root, _, _ := strings.Cut(specifier, "/")
	return root
}

func isRuntimeSingleton(specifier string) bool {
	if specifier == "" || strings.HasPrefix(specifier, ".") || strings.HasPrefix(specifier, "/") || strings.HasPrefix(specifier, "#") {
		return false
	}
	return runtimeSingletons[rootPackageName(specifier)]
}

func isCoreReact(pkgName string) bool {
	return pkgName == "react" || pkgName == "react-dom"
}

func allowDynamicNPM() bool {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv("ALLOW_DYNAMIC_NPM")))
	return raw != "false" && raw != "0"
}

func hasInstalledPackage(modulesDir, pkgName string) bool {
	if modulesDir == "" || pkgName == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(modulesDir, filepath.FromSlash(pkgName), "package.json"))
	return err == nil && info.Mode().IsRegular()
}

func hasInstalledIsolatedPackage(cacheDir, pkgName string) bool {
	return hasInstalledPackage(pkgInstalledModulesDir(cacheDir, pkgName), pkgName)
}

func writeMinimalPackageJSON(dir string) error {
	const minimal = "{\n  \"name\": \"appkitchen-pkg-entry\",\n  \"private\": true,\n  \"dependencies\": {}\n}\n"
	return os.WriteFile(filepath.Join(dir, "package.json"), []byte(minimal), 0o644)
}

func resolveCachePath(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return filepath.Clean(dir)
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	var tail []string
	cur := abs
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{real}, tail...)
			return filepath.Join(parts...)
		}
	}
}

func npmInstallArgs(pkgs []string) []string {
	args := make([]string, 0, 6+len(pkgs))
	args = append(args,
		"install",
		"--ignore-scripts",
		"--no-audit",
		"--no-fund",
		"--prefer-offline",
		"--legacy-peer-deps",
	)
	return append(args, pkgs...)
}

var allowedNPMEnvKeys = map[string]bool{
	"PATH":                true,
	"HOME":                true,
	"TMPDIR":              true,
	"HTTP_PROXY":          true,
	"HTTPS_PROXY":         true,
	"NO_PROXY":            true,
	"http_proxy":          true,
	"https_proxy":         true,
	"no_proxy":            true,
	"NPM_CONFIG_REGISTRY": true,
}

// sanitizedNPMEnv strips server secrets from the child environment and enforces npm hardening config.
func sanitizedNPMEnv(environ []string) []string {
	env := make([]string, 0, len(allowedNPMEnvKeys)+8)
	for _, entry := range environ {
		key, _, ok := strings.Cut(entry, "=")
		if ok && allowedNPMEnvKeys[key] {
			env = append(env, entry)
		}
	}
	env = append(env,
		"npm_config_ignore_scripts=true",
		"npm_config_allow_git=none",
		"npm_config_allow_remote=none",
		"npm_config_git=/nonexistent",
		"npm_config_audit=false",
		"npm_config_fund=false",
		"npm_config_package_lock=true",
	)
	return env
}

func defaultNPMInstall(ctx context.Context, installDir string, pkgs []string) error {
	npmCacheDir := filepath.Join(installDir, ".npm-cache")
	cmd := exec.CommandContext(ctx, "npm", npmInstallArgs(pkgs)...)
	cmd.Dir = installDir
	cmd.Env = append(sanitizedNPMEnv(os.Environ()), "npm_config_cache="+npmCacheDir)
	cmd.WaitDelay = npmWaitDelay
	output, err := cmd.CombinedOutput()
	_ = os.RemoveAll(npmCacheDir)
	if err == nil {
		return nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("npm install timed out after %s", npmInstallTimeout)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if summary := summarizeNPMError(string(output)); summary != "" {
		return errors.New(summary)
	}
	return err
}

func summarizeNPMError(output string) string {
	var picked []string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "npm error ") || strings.HasPrefix(lower, "npm err! ") {
			if strings.Contains(lower, "complete log of this run") || strings.Contains(lower, "a complete log") {
				continue
			}
			picked = append(picked, line)
			if len(picked) == 3 {
				break
			}
		}
	}
	msg := strings.Join(picked, "; ")
	if msg == "" {
		msg = strings.TrimSpace(output)
	}
	const maxLen = 320
	if len(msg) > maxLen {
		msg = msg[:maxLen] + "..."
	}
	return msg
}

func configuredRegistryOrigin() (scheme, host string, err error) {
	raw := strings.TrimSpace(os.Getenv("NPM_CONFIG_REGISTRY"))
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("npm_config_registry"))
	}
	if raw == "" {
		raw = defaultNPMRegistry
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", fmt.Errorf("invalid npm registry URL %q: %w", raw, err)
	}
	scheme = strings.ToLower(u.Scheme)
	if (scheme != "https" && scheme != "http") || u.Host == "" || u.User != nil {
		return "", "", fmt.Errorf("invalid npm registry URL %q", raw)
	}
	return scheme, normalizeHostPort(scheme, strings.ToLower(u.Host)), nil
}

func normalizeHostPort(scheme, host string) string {
	switch scheme {
	case "https":
		return strings.TrimSuffix(host, ":443")
	case "http":
		return strings.TrimSuffix(host, ":80")
	default:
		return host
	}
}

func verifyResolvedRegistryURL(resolved, allowedScheme, allowedHost string) error {
	trimmed := strings.TrimSpace(resolved)
	if trimmed == "" {
		return errors.New("lockfile package entry missing resolved URL")
	}
	lower := strings.ToLower(trimmed)
	for _, banned := range []string{"file:", "link:", "git+", "git:", "ssh:", "github:", "gitlab:", "bitbucket:"} {
		if strings.HasPrefix(lower, banned) {
			return fmt.Errorf("forbidden non-registry dependency specifier %q", trimmed)
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("invalid resolved URL %q: %w", trimmed, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "https" && scheme != "http") || u.Host == "" || u.User != nil {
		return fmt.Errorf("disallowed resolved URL %q", trimmed)
	}
	host := normalizeHostPort(scheme, strings.ToLower(u.Host))
	if scheme != allowedScheme || host != allowedHost {
		return fmt.Errorf("resolved URL %q does not match allowed registry %s://%s", trimmed, allowedScheme, allowedHost)
	}
	return nil
}

type npmLockfile struct {
	Packages     map[string]npmLockPackage    `json:"packages"`
	Dependencies map[string]npmLockDependency `json:"dependencies"`
}

type npmLockPackage struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Resolved string `json:"resolved"`
	Link     bool   `json:"link"`
	InBundle bool   `json:"inBundle"`
}

type npmLockDependency struct {
	Version      string                       `json:"version"`
	Resolved     string                       `json:"resolved"`
	Bundled      bool                         `json:"bundled"`
	Dependencies map[string]npmLockDependency `json:"dependencies"`
}

func verifyLockfileRegistry(tmpDir, pkgName string) error {
	raw, err := os.ReadFile(filepath.Join(tmpDir, "package-lock.json"))
	if err != nil {
		return fmt.Errorf("missing or unreadable package-lock.json: %w", err)
	}
	var lock npmLockfile
	if err := json.Unmarshal(raw, &lock); err != nil {
		return fmt.Errorf("invalid package-lock.json: %w", err)
	}
	if len(lock.Packages) == 0 && len(lock.Dependencies) == 0 {
		return errors.New("package-lock.json contains no resolved packages")
	}
	allowedScheme, allowedHost, err := configuredRegistryOrigin()
	if err != nil {
		return err
	}
	if len(lock.Packages) > 0 {
		topKey := "node_modules/" + pkgName
		if top, ok := lock.Packages[topKey]; ok {
			if top.Name != "" && top.Name != pkgName {
				return fmt.Errorf("package alias mismatch for %q: lockfile resolved %q", pkgName, top.Name)
			}
		}
		for key, entry := range lock.Packages {
			if key == "" {
				continue
			}
			if entry.Link {
				return fmt.Errorf("local link dependency %q is forbidden", key)
			}
			if entry.InBundle && entry.Resolved == "" {
				continue
			}
			if err := verifyResolvedRegistryURL(entry.Resolved, allowedScheme, allowedHost); err != nil {
				return fmt.Errorf("dependency %q: %w", key, err)
			}
		}
	}
	var checkDeps func(deps map[string]npmLockDependency) error
	checkDeps = func(deps map[string]npmLockDependency) error {
		for name, dep := range deps {
			if dep.Bundled && dep.Resolved == "" {
				continue
			}
			if err := verifyResolvedRegistryURL(dep.Resolved, allowedScheme, allowedHost); err != nil {
				return fmt.Errorf("dependency %q: %w", name, err)
			}
			if len(dep.Dependencies) > 0 {
				if err := checkDeps(dep.Dependencies); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return checkDeps(lock.Dependencies)
}

func verifyInstalledManifest(tmpDir, pkgName string) error {
	realTmp := resolveCachePath(tmpDir)
	modulesDir := filepath.Join(realTmp, "node_modules")
	manifestPath := filepath.Join(modulesDir, filepath.FromSlash(pkgName), "package.json")
	info, err := os.Lstat(manifestPath)
	if err != nil {
		return fmt.Errorf("installed package %q missing package.json: %w", pkgName, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("installed package %q package.json must be a regular file", pkgName)
	}
	realManifest, err := filepath.EvalSymlinks(manifestPath)
	if err != nil || !withinDir(modulesDir, realManifest) {
		return fmt.Errorf("installed package %q manifest escapes node_modules", pkgName)
	}
	raw, err := os.ReadFile(realManifest)
	if err != nil {
		return fmt.Errorf("read manifest for %q: %w", pkgName, err)
	}
	var manifest struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return fmt.Errorf("invalid package.json for %q: %w", pkgName, err)
	}
	if manifest.Name != pkgName {
		return fmt.Errorf("package identity mismatch: expected %q, got %q", pkgName, manifest.Name)
	}
	return nil
}

func effectiveMaxTotalCacheBytes() int64 {
	if maxTotalCacheBytes != defaultMaxTotalCacheBytes {
		return maxTotalCacheBytes
	}
	raw := strings.TrimSpace(os.Getenv("PKG_CACHE_MAX_MB"))
	if raw == "" {
		return maxTotalCacheBytes
	}
	mb, err := strconv.Atoi(raw)
	if err != nil || mb < minPkgCacheMaxMB || mb > maxPkgCacheMaxMB {
		return maxTotalCacheBytes
	}
	return int64(mb) * 1024 * 1024
}

func verifyPackageLimits(tmpDir, pkgsRoot string) error {
	realTmp := resolveCachePath(tmpDir)
	var pkgBytes int64
	fileCount := 0
	err := filepath.WalkDir(realTmp, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == realTmp {
			return nil
		}
		fileCount++
		if fileCount > maxPkgFiles {
			return fmt.Errorf("package exceeds max file count (%d > %d)", fileCount, maxPkgFiles)
		}
		if d.IsDir() {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			linkTarget, err := os.Readlink(p)
			if err != nil {
				return err
			}
			resolved := linkTarget
			if !filepath.IsAbs(resolved) {
				resolved = filepath.Join(filepath.Dir(p), resolved)
			}
			resolved = filepath.Clean(resolved)
			if !withinDir(realTmp, resolved) {
				return fmt.Errorf("symlink %q escapes package directory", filepath.Base(p))
			}
			if realTarget, err := filepath.EvalSymlinks(p); err == nil && !withinDir(realTmp, realTarget) {
				return fmt.Errorf("symlink %q escapes package directory", filepath.Base(p))
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		pkgBytes += info.Size()
		if pkgBytes > maxPkgBytes {
			return fmt.Errorf("package unpacked size exceeds limit (%d > %d bytes)", pkgBytes, maxPkgBytes)
		}
		return nil
	})
	if err != nil {
		return err
	}

	existingBytes, err := dirDiskUsage(pkgsRoot)
	if err != nil {
		return err
	}
	cacheLimit := effectiveMaxTotalCacheBytes()
	if existingBytes+pkgBytes > cacheLimit {
		return fmt.Errorf("package cache total size exceeds limit (%d > %d bytes)", existingBytes+pkgBytes, cacheLimit)
	}
	return nil
}

func dirDiskUsage(root string) (int64, error) {
	if root == "" {
		return 0, nil
	}
	if _, err := os.Stat(root); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	var total int64
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		total += info.Size()
		return nil
	})
	return total, err
}

// scanMissingPackages scans project JS/TS files for valid bare npm imports that are not yet
// present in either runtimeModules or cacheDir/pkgs/<encodedPkg>.
func scanMissingPackages(files map[string]string, runtimeModules, cacheDir string) []string {
	seen := make(map[string]bool)
	var missing []string
	paths := make([]string, 0, len(files))
	for name := range files {
		switch path.Ext(name) {
		case ".ts", ".tsx", ".js", ".jsx":
			paths = append(paths, name)
		}
	}
	slices.Sort(paths)
	for _, name := range paths {
		for _, spec := range extractImportSpecifiers(files[name]) {
			if isIgnoredForInstall(spec) {
				continue
			}
			pkgName, _, err := ParsePackageImport(spec)
			if err != nil {
				// Invalid names and Node built-ins are rejected with file:line:col by esbuild.
				continue
			}
			if isCoreReact(pkgName) {
				// Core React singletons must always come from runtime/node_modules.
				continue
			}
			if seen[pkgName] {
				continue
			}
			if hasInstalledPackage(runtimeModules, pkgName) || hasInstalledIsolatedPackage(cacheDir, pkgName) {
				seen[pkgName] = true
				continue
			}
			seen[pkgName] = true
			missing = append(missing, pkgName)
		}
	}
	slices.Sort(missing)
	return missing
}

func isIgnoredForInstall(spec string) bool {
	if spec == "" || spec == "." || spec == ".." ||
		strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../") || strings.HasPrefix(spec, "@/") {
		return true
	}
	lower := strings.ToLower(spec)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "//") || strings.HasPrefix(lower, "data:")
}

// extractImportSpecifiers extracts static ES import/export module specifiers while skipping
// comments, string literals, template literals, and type-only imports/exports.
func extractImportSpecifiers(src string) []string {
	var specs []string
	n := len(src)
	i := 0
	var prevNonSpace byte

	skipWSAndComments := func(pos int) int {
		for pos < n {
			c := src[pos]
			if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
				pos++
				continue
			}
			if c == '/' && pos+1 < n && src[pos+1] == '/' {
				pos += 2
				for pos < n && src[pos] != '\n' {
					pos++
				}
				continue
			}
			if c == '/' && pos+1 < n && src[pos+1] == '*' {
				pos += 2
				for pos+1 < n && !(src[pos] == '*' && src[pos+1] == '/') {
					pos++
				}
				if pos+1 < n {
					pos += 2
				} else {
					pos = n
				}
				continue
			}
			break
		}
		return pos
	}

	readQuoted := func(pos int) (string, int, bool) {
		if pos >= n || (src[pos] != '"' && src[pos] != '\'') {
			return "", pos, false
		}
		quote := src[pos]
		pos++
		start := pos
		for pos < n {
			c := src[pos]
			if c == '\\' {
				pos += 2
				continue
			}
			if c == '\n' || c == '\r' {
				return "", pos, false
			}
			if c == quote {
				return src[start:pos], pos + 1, true
			}
			pos++
		}
		return "", pos, false
	}

	readWord := func(pos int) (string, int) {
		start := pos
		for pos < n && isIdentPart(src[pos]) {
			pos++
		}
		return src[start:pos], pos
	}

	// scanFromString scans tokens after "import"/"export" up to `from "..."` and returns the specifier.
	scanFromString := func(pos int) (string, int, bool) {
		braceDepth := 0
		closedBraces := false
		for pos < n {
			pos = skipWSAndComments(pos)
			if pos >= n {
				return "", pos, false
			}
			c := src[pos]
			switch {
			case c == '{':
				if closedBraces {
					return "", pos, false
				}
				braceDepth++
				pos++
			case c == '}':
				if braceDepth == 0 {
					return "", pos, false
				}
				braceDepth--
				if braceDepth == 0 {
					closedBraces = true
				}
				pos++
			case c == ',' || c == '*':
				if closedBraces {
					return "", pos, false
				}
				pos++
			case isIdentStart(c):
				word, next := readWord(pos)
				pos = next
				if braceDepth == 0 && word == "from" {
					pos = skipWSAndComments(pos)
					if spec, after, ok := readQuoted(pos); ok {
						return spec, after, true
					}
					return "", pos, false
				}
				if closedBraces {
					return "", pos, false
				}
			default:
				return "", pos, false
			}
		}
		return "", pos, false
	}

	for i < n {
		c := src[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			i++
			continue
		}
		// Line comment
		if c == '/' && i+1 < n && src[i+1] == '/' {
			i += 2
			for i < n && src[i] != '\n' {
				i++
			}
			continue
		}
		// Block comment
		if c == '/' && i+1 < n && src[i+1] == '*' {
			i += 2
			for i+1 < n && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			if i+1 < n {
				i += 2
			} else {
				i = n
			}
			continue
		}
		// String literal (single/double quoted strings cannot span unescaped newlines;
		// stopping at '\n' also prevents JSX apostrophes like "Don't" from swallowing lines).
		if c == '"' || c == '\'' {
			quote := c
			i++
			for i < n {
				if src[i] == '\\' {
					i += 2
					continue
				}
				if src[i] == quote || src[i] == '\n' {
					i++
					break
				}
				i++
			}
			prevNonSpace = quote
			continue
		}
		// Template literal
		if c == '`' {
			i++
			for i < n {
				if src[i] == '\\' {
					i += 2
					continue
				}
				if src[i] == '`' {
					i++
					break
				}
				i++
			}
			prevNonSpace = '`'
			continue
		}
		// Identifier / keyword
		if isIdentStart(c) {
			word, next := readWord(i)
			if prevNonSpace != '.' && (word == "import" || word == "export") {
				pos := skipWSAndComments(next)
				if word == "import" && pos < n {
					// Side-effect import: import "pkg"
					if src[pos] == '"' || src[pos] == '\'' {
						if spec, after, ok := readQuoted(pos); ok {
							specs = append(specs, spec)
							i = after
							prevNonSpace = '"'
							continue
						}
					} else if src[pos] == '(' {
						// Static-string dynamic import: import("pkg")
						argPos := skipWSAndComments(pos + 1)
						if spec, after, ok := readQuoted(argPos); ok {
							afterWS := skipWSAndComments(after)
							if afterWS < n && (src[afterWS] == ')' || src[afterWS] == ',') {
								specs = append(specs, spec)
								i = after
								prevNonSpace = '"'
								continue
							}
						}
					} else if src[pos] != '.' {
						// Skip type-only `import type ...` (unless `import type from "pkg"`).
						skipType := false
						if isIdentStart(src[pos]) {
							w2, p2 := readWord(pos)
							if w2 == "type" {
								p3 := skipWSAndComments(p2)
								if p3 < n {
									w3, _ := readWord(p3)
									if w3 != "from" && src[p3] != ',' {
										skipType = true
									}
								}
							}
						}
						if !skipType {
							if spec, after, ok := scanFromString(pos); ok {
								specs = append(specs, spec)
								i = after
								prevNonSpace = '"'
								continue
							}
						}
					}
				} else if word == "export" && pos < n {
					if src[pos] == '{' || src[pos] == '*' {
						if spec, after, ok := scanFromString(pos); ok {
							specs = append(specs, spec)
							i = after
							prevNonSpace = '"'
							continue
						}
					}
				}
			}
			i = next
			prevNonSpace = 'a'
			continue
		}
		prevNonSpace = c
		i++
	}
	return specs
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' || c == '$'
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}

func (c *Compiler) currentPkgCacheDir() string {
	c.pkgMu.Lock()
	defer c.pkgMu.Unlock()
	return c.pkgCacheDir
}

func (c *Compiler) ensurePackages(ctx context.Context, files map[string]string) (cacheDir string, installErrors map[string]string, limitDiag string, err error) {
	cacheDir = c.currentPkgCacheDir()
	runtimeModules := filepath.Join(c.runtimeDir, "node_modules")
	// Fast lock-free check: already-committed immutable package dirs never wait on installs.
	missing := scanMissingPackages(files, runtimeModules, cacheDir)
	if len(missing) == 0 {
		return cacheDir, nil, "", nil
	}
	if !allowDynamicNPM() {
		return cacheDir, nil, "", nil
	}
	if len(missing) > maxNewPackagesPerBuild {
		return cacheDir, nil, fmt.Sprintf("too many new npm packages in one build (%d > %d): %s", len(missing), maxNewPackagesPerBuild, strings.Join(missing, ", ")), nil
	}

	for _, pkgName := range missing {
		if err := ctx.Err(); err != nil {
			return cacheDir, installErrors, "", err
		}
		if installErr := c.installIsolatedPackage(ctx, cacheDir, pkgName); installErr != nil {
			if ctx.Err() != nil {
				return cacheDir, installErrors, "", ctx.Err()
			}
			if installErrors == nil {
				installErrors = make(map[string]string, len(missing))
			}
			installErrors[pkgName] = installErr.Error()
		}
	}
	return resolveCachePath(cacheDir), installErrors, "", nil
}

// installIsolatedPackage installs a single direct npm package into a temporary directory,
// verifies its manifest, lockfile registry URLs, and resource limits, then atomically commits
// it to <cacheDir>/pkgs/<encodedPkg>. Concurrent requests for the same package deduplicate,
// and waiting on either in-flight work or the install semaphore respects ctx cancellation.
func (c *Compiler) installIsolatedPackage(ctx context.Context, cacheDir, pkgName string) error {
	if hasInstalledIsolatedPackage(cacheDir, pkgName) {
		return nil
	}
	flightKey := cacheDir + "\x00" + pkgName
	c.pkgMu.Lock()
	if hasInstalledIsolatedPackage(cacheDir, pkgName) {
		c.pkgMu.Unlock()
		return nil
	}
	if existing, ok := c.inFlight[flightKey]; ok {
		c.pkgMu.Unlock()
		select {
		case <-existing.done:
			if hasInstalledIsolatedPackage(cacheDir, pkgName) {
				return nil
			}
			return existing.err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	flight := &pkgInstallFlight{done: make(chan struct{})}
	c.inFlight[flightKey] = flight
	installer := c.pkgInstaller
	if installer == nil {
		installer = defaultNPMInstall
	}
	c.pkgMu.Unlock()

	var installErr error
	defer func() {
		flight.err = installErr
		c.pkgMu.Lock()
		delete(c.inFlight, flightKey)
		c.pkgMu.Unlock()
		close(flight.done)
	}()

	// Context-cancellable install semaphore: cache hits never enter here, and queued installs cancel cleanly.
	select {
	case c.installSem <- struct{}{}:
		defer func() { <-c.installSem }()
	case <-ctx.Done():
		installErr = ctx.Err()
		return installErr
	}

	if hasInstalledIsolatedPackage(cacheDir, pkgName) {
		return nil
	}
	if err := ctx.Err(); err != nil {
		installErr = err
		return installErr
	}

	pkgsRoot := pkgStoreRoot(cacheDir)
	if err := os.MkdirAll(pkgsRoot, 0o755); err != nil {
		installErr = fmt.Errorf("prepare package store: %w", err)
		return installErr
	}
	realCacheDir := resolveCachePath(cacheDir)
	pkgsRoot = pkgStoreRoot(realCacheDir)

	tmpDir, err := os.MkdirTemp(realCacheDir, ".tmp-*")
	if err != nil {
		installErr = fmt.Errorf("create temp install dir: %w", err)
		return installErr
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(tmpDir)
		}
	}()

	if err := writeMinimalPackageJSON(tmpDir); err != nil {
		installErr = fmt.Errorf("write temp package.json: %w", err)
		return installErr
	}

	installCtx, cancel := context.WithTimeout(ctx, npmInstallTimeout)
	defer cancel()

	if err := installer(installCtx, tmpDir, []string{pkgName}); err != nil {
		installErr = err
		return installErr
	}
	if err := ctx.Err(); err != nil {
		installErr = err
		return installErr
	}
	if err := verifyInstalledManifest(tmpDir, pkgName); err != nil {
		installErr = err
		return installErr
	}
	if err := verifyLockfileRegistry(tmpDir, pkgName); err != nil {
		installErr = err
		return installErr
	}
	if err := verifyPackageLimits(tmpDir, pkgsRoot); err != nil {
		installErr = err
		return installErr
	}

	finalDir := pkgInstalledDir(realCacheDir, pkgName)
	if err := os.Rename(tmpDir, finalDir); err != nil {
		// Another process or goroutine may have committed the exact same immutable package first.
		if hasInstalledIsolatedPackage(realCacheDir, pkgName) {
			return nil
		}
		installErr = fmt.Errorf("commit package %q: %w", pkgName, err)
		return installErr
	}
	committed = true
	return nil
}
