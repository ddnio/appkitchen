package bundle

import (
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"unicode/utf16"

	"github.com/evanw/esbuild/pkg/api"
)

const (
	projectNamespace = "project"
	kitNamespace     = "kit"
)

func buildJS(runtimeDir, cacheDir string, files map[string]string, entry string, publish bool, allowDynamic bool, installErrors map[string]string) (js, css string, sourceMap []byte, diagnostics []BuildDiagnostic) {
	env := `"development"`
	mapMode := api.SourceMapExternal
	if publish {
		env = `"production"`
		mapMode = api.SourceMapNone
	}
	result := api.Build(api.BuildOptions{
		AbsWorkingDir: runtimeDir,
		EntryPoints:   []string{entry},
		Outfile:       "app.js",
		Bundle:        true,
		Format:        api.FormatIIFE,
		Platform:      api.PlatformBrowser,
		JSX:           api.JSXAutomatic,
		Target:        api.ES2020,
		Write:         false,
		LogLevel:      api.LogLevelSilent,
		TsconfigRaw:   "{}",
		// esbuild escapes HTML script closing sequences before generating mappings.
		Supported: map[string]bool{"inline-script": true},
		// Keep bundled JavaScript line endings compatible with HTML normalization.
		Charset:           api.CharsetASCII,
		MinifyWhitespace:  publish,
		MinifyIdentifiers: publish,
		MinifySyntax:      publish,
		Sourcemap:         mapMode,
		Define:            map[string]string{"process.env.NODE_ENV": env},
		Loader: map[string]api.Loader{
			".png":   api.LoaderDataURL,
			".jpg":   api.LoaderDataURL,
			".jpeg":  api.LoaderDataURL,
			".gif":   api.LoaderDataURL,
			".webp":  api.LoaderDataURL,
			".svg":   api.LoaderDataURL,
			".woff":  api.LoaderDataURL,
			".woff2": api.LoaderDataURL,
			".ttf":   api.LoaderDataURL,
			".eot":   api.LoaderDataURL,
			".wasm":  api.LoaderBinary,
		},
		Plugins: []api.Plugin{virtualFS(runtimeDir, cacheDir, files, allowDynamic, installErrors)},
	})
	for _, issue := range result.Errors {
		d := BuildDiagnostic{Message: issue.Text}
		if loc := issue.Location; loc != nil {
			d.File = sourcePath(loc.File)
			d.Line = loc.Line
			d.Col = loc.Column + 1
			if loc.Column >= 0 && loc.Column <= len(loc.LineText) {
				d.Col = len(utf16.Encode([]rune(loc.LineText[:loc.Column]))) + 1
			}
		}
		diagnostics = append(diagnostics, d)
	}
	for _, file := range result.OutputFiles {
		switch filepath.Ext(file.Path) {
		case ".js":
			js = string(file.Contents)
		case ".css":
			css = string(file.Contents)
		case ".map":
			if strings.HasSuffix(file.Path, ".js.map") {
				sourceMap = file.Contents
			}
		}
	}
	if len(diagnostics) == 0 && len(js)+len(css) > maxOutputBundleSize {
		diagnostics = append(diagnostics, BuildDiagnostic{
			Message: fmt.Sprintf("compiled bundle size exceeds limit (%d > %d bytes)", len(js)+len(css), maxOutputBundleSize),
		})
		js, css, sourceMap = "", "", nil
	}
	return
}

func virtualFS(runtimeDir, cacheDir string, files map[string]string, allowDynamic bool, installErrors map[string]string) api.Plugin {
	kit := filepath.Join(runtimeDir, "kit")
	runtimeModules := filepath.Join(runtimeDir, "node_modules")
	pkgsRoot := pkgStoreRoot(cacheDir)
	directPkgs := make(map[string]bool)
	for filePath, src := range files {
		switch strings.ToLower(path.Ext(filePath)) {
		case ".ts", ".tsx", ".js", ".jsx":
			for _, spec := range extractImportSpecifiers(src) {
				if pkg, _, err := ParsePackageImport(spec); err == nil {
					directPkgs[pkg] = true
				}
			}
		}
	}
	var thirdPartyRead atomic.Int64
	// This marker bypasses the plugin for one call to esbuild's native resolver.
	resolving := new(struct{ internal bool })
	return api.Plugin{Name: "virtual-project", Setup: func(build api.PluginBuild) {
		projectHas := func(name string) bool {
			_, ok := files[name]
			return ok
		}
		kitHas := func(name string) bool {
			info, err := os.Stat(filepath.Join(kit, filepath.FromSlash(name)))
			return err == nil && info.Mode().IsRegular()
		}
		resolveIn := func(args api.OnResolveArgs, dir string) api.ResolveResult {
			return build.Resolve(args.Path, api.ResolveOptions{
				Importer:   args.Importer,
				Namespace:  args.Namespace,
				ResolveDir: dir,
				Kind:       args.Kind,
				PluginData: resolving,
				With:       args.With,
			})
		}
		finishResolve := func(name string, resolved api.ResolveResult, allowedRoot string) (api.OnResolveResult, error) {
			if len(resolved.Errors) > 0 {
				return api.OnResolveResult{Errors: resolved.Errors, Warnings: resolved.Warnings}, nil
			}
			// Browser package mappings can legitimately resolve to an empty module.
			if resolved.Namespace != "empty" && (resolved.External || resolved.Namespace != "file" || !withinAllowedRoot(allowedRoot, resolved.Path)) {
				return api.OnResolveResult{}, fmt.Errorf("import %q resolved outside allowed node_modules", name)
			}
			sideEffects := api.SideEffectsTrue
			if !resolved.SideEffects {
				sideEffects = api.SideEffectsFalse
			}
			return api.OnResolveResult{
				Path:        resolved.Path,
				Namespace:   resolved.Namespace,
				Suffix:      resolved.Suffix,
				SideEffects: sideEffects,
				Warnings:    resolved.Warnings,
			}, nil
		}

		build.OnResolve(api.OnResolveOptions{Filter: ".*"}, func(args api.OnResolveArgs) (api.OnResolveResult, error) {
			if args.PluginData == resolving {
				return api.OnResolveResult{}, nil
			}
			name := args.Path
			lower := strings.ToLower(name)
			if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "//") {
				return api.OnResolveResult{}, fmt.Errorf("external URL imports are forbidden: %q", name)
			}
			if args.Kind == api.ResolveEntryPoint {
				if found := findFile(name, projectHas); found != "" {
					return api.OnResolveResult{Path: found, Namespace: projectNamespace}, nil
				}
				return api.OnResolveResult{}, fmt.Errorf("project entry %q not found", name)
			}
			if args.Kind == api.ResolveCSSURLToken && strings.HasPrefix(lower, "data:") {
				return api.OnResolveResult{Path: name, External: true}, nil
			}
			if args.Namespace == "file" {
				// Always resolve pre-installed runtime singletons (e.g. react, react-dom, scheduler)
				// from runtime/node_modules so packages in pkgCacheDir never bundle a duplicate React.
				if isRuntimeSingleton(name) && hasInstalledPackage(runtimeModules, rootPackageName(name)) {
					return finishResolve(name, resolveIn(args, runtimeDir), runtimeModules)
				}
				// Relative/absolute imports from inside an isolated package dir must remain within that package's node_modules.
				if pkgModRoot := pkgModulesRootForFile(pkgsRoot, args.Importer); pkgModRoot != "" {
					if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "/") {
						return finishResolve(name, resolveIn(args, args.ResolveDir), pkgModRoot)
					}
					// Bare peerDependency imports (e.g. @react-three/fiber importing "three"): first try
					// the package's own node_modules, then fall back ONLY to direct packages explicitly
					// imported by this project so peer ecosystems resolve cleanly without cross-project leaks.
					if peerPkg, _, err := ParsePackageImport(name); err == nil {
						own := resolveIn(args, args.ResolveDir)
						if len(own.Errors) == 0 {
							return finishResolve(name, own, pkgModRoot)
						}
						if directPkgs[peerPkg] && !isCoreReact(peerPkg) && hasInstalledIsolatedPackage(cacheDir, peerPkg) {
							peerDir := pkgInstalledDir(cacheDir, peerPkg)
							peerModules := filepath.Join(peerDir, "node_modules")
							return finishResolve(name, resolveIn(args, peerDir), peerModules)
						}
					}
				}
				// Native resolution shares its caches across the package's own dependency graph.
				// The file loader below enforces the allowed node_modules boundary and size limits.
				return api.OnResolveResult{}, nil
			}
			if args.Namespace == projectNamespace || args.Namespace == kitNamespace {
				switch {
				case strings.HasPrefix(name, "@/"):
					alias := path.Clean(strings.TrimPrefix(name, "@/"))
					if localPath(alias) {
						if found := findFile(path.Join("src", alias), projectHas); found != "" {
							return api.OnResolveResult{Path: found, Namespace: projectNamespace}, nil
						}
						if found := findFile(alias, kitHas); found != "" {
							return api.OnResolveResult{Path: found, Namespace: kitNamespace}, nil
						}
					}
					return api.OnResolveResult{}, fmt.Errorf("cannot resolve alias %q", name)
				case name == "." || name == ".." || strings.HasPrefix(name, "./") || strings.HasPrefix(name, "../"):
					relative := path.Join(path.Dir(args.Importer), name)
					has := projectHas
					if args.Namespace == kitNamespace {
						has = kitHas
					}
					if found := findFile(relative, has); found != "" {
						return api.OnResolveResult{Path: found, Namespace: args.Namespace}, nil
					}
					return api.OnResolveResult{}, fmt.Errorf("cannot resolve local import %q", name)
				default:
					pkgName, _, err := ParsePackageImport(name)
					if err != nil {
						return api.OnResolveResult{}, err
					}
					if hasInstalledPackage(runtimeModules, pkgName) {
						resolved := resolveIn(args, runtimeDir)
						if len(resolved.Errors) == 0 {
							return finishResolve(name, resolved, runtimeModules)
						}
						if isCoreReact(pkgName) || isRuntimeSingleton(pkgName) || !hasInstalledIsolatedPackage(cacheDir, pkgName) {
							return api.OnResolveResult{Errors: resolved.Errors, Warnings: resolved.Warnings}, nil
						}
					}
					if !isCoreReact(pkgName) && hasInstalledIsolatedPackage(cacheDir, pkgName) {
						pkgDir := pkgInstalledDir(cacheDir, pkgName)
						pkgModules := filepath.Join(pkgDir, "node_modules")
						return finishResolve(name, resolveIn(args, pkgDir), pkgModules)
					}
					if msg, ok := installErrors[pkgName]; ok {
						return api.OnResolveResult{}, fmt.Errorf("failed to install npm package %q (for import %q): %s", pkgName, name, msg)
					}
					if !isCoreReact(pkgName) && !allowDynamic {
						return api.OnResolveResult{}, fmt.Errorf("npm package %q is not installed and dynamic npm install is disabled", name)
					}
					return api.OnResolveResult{}, fmt.Errorf("cannot resolve npm package %q", name)
				}
			}
			return finishResolve(name, resolveIn(args, runtimeDir), runtimeModules)
		})
		build.OnLoad(api.OnLoadOptions{Filter: ".*", Namespace: "file"}, func(args api.OnLoadArgs) (api.OnLoadResult, error) {
			if !withinAllowedPackageModules(runtimeModules, pkgsRoot, args.Path) {
				return api.OnLoadResult{}, fmt.Errorf("import resolved outside allowed node_modules: %s", args.Path)
			}
			f, err := os.Open(args.Path)
			if err != nil {
				return api.OnLoadResult{}, err
			}
			defer f.Close()
			raw, err := io.ReadAll(io.LimitReader(f, maxThirdPartyFile+1))
			if err != nil {
				return api.OnLoadResult{}, err
			}
			size := int64(len(raw))
			if size > maxThirdPartyFile {
				return api.OnLoadResult{}, fmt.Errorf("third-party file %s exceeds max size (%d > %d bytes)", filepath.Base(args.Path), size, maxThirdPartyFile)
			}
			if total := thirdPartyRead.Add(size); total > maxThirdPartyBuild {
				return api.OnLoadResult{}, fmt.Errorf("cumulative third-party reads exceed build budget (%d > %d bytes)", total, maxThirdPartyBuild)
			}
			loader := thirdPartyLoader(args.Path)
			content := string(raw)
			// Strip input sourceMappingURL directives from third-party JS/CSS so esbuild never
			// opens sidecar .map or sourcesContent files outside this bounded OnLoad handler.
			switch loader {
			case api.LoaderJS, api.LoaderJSX, api.LoaderTS, api.LoaderTSX, api.LoaderCSS:
				content = sourceMapDirectiveRe.ReplaceAllString(content, "")
			}
			return api.OnLoadResult{
				Contents:   &content,
				Loader:     loader,
				ResolveDir: filepath.Dir(args.Path),
			}, nil
		})
		build.OnLoad(api.OnLoadOptions{Filter: ".*", Namespace: projectNamespace}, func(args api.OnLoadArgs) (api.OnLoadResult, error) {
			content := files[args.Path]
			return api.OnLoadResult{Contents: &content, Loader: sourceLoaders[path.Ext(args.Path)]}, nil
		})
		build.OnLoad(api.OnLoadOptions{Filter: ".*", Namespace: kitNamespace}, func(args api.OnLoadArgs) (api.OnLoadResult, error) {
			raw, err := os.ReadFile(filepath.Join(kit, filepath.FromSlash(args.Path)))
			if err != nil {
				return api.OnLoadResult{}, err
			}
			content := string(raw)
			return api.OnLoadResult{Contents: &content, Loader: sourceLoaders[path.Ext(args.Path)]}, nil
		})
	}}
}

var (
	sourceLoaders = map[string]api.Loader{
		".tsx": api.LoaderTSX, ".ts": api.LoaderTS, ".jsx": api.LoaderJSX, ".js": api.LoaderJS,
		".css": api.LoaderCSS, ".json": api.LoaderJSON,
	}
	thirdPartyLoaders = map[string]api.Loader{
		".js": api.LoaderJS, ".mjs": api.LoaderJS, ".cjs": api.LoaderJS,
		".jsx": api.LoaderJSX, ".ts": api.LoaderTS, ".mts": api.LoaderTS, ".cts": api.LoaderTS, ".tsx": api.LoaderTSX,
		".css": api.LoaderCSS, ".json": api.LoaderJSON,
		".png": api.LoaderDataURL, ".jpg": api.LoaderDataURL, ".jpeg": api.LoaderDataURL,
		".gif": api.LoaderDataURL, ".webp": api.LoaderDataURL, ".svg": api.LoaderDataURL,
		".woff": api.LoaderDataURL, ".woff2": api.LoaderDataURL, ".ttf": api.LoaderDataURL, ".eot": api.LoaderDataURL,
		".wasm": api.LoaderBinary, ".txt": api.LoaderText, ".glsl": api.LoaderText,
	}
	sourceMapDirectiveRe = regexp.MustCompile(`(?m)^\s*(?://|/\*)[#@]\s*sourceMappingURL=.*$`)
)

func thirdPartyLoader(filePath string) api.Loader {
	if l, ok := thirdPartyLoaders[strings.ToLower(filepath.Ext(filePath))]; ok {
		return l
	}
	return api.LoaderDefault
}

func findFile(name string, exists func(string) bool) string {
	if !localPath(name) {
		return ""
	}
	if _, ok := sourceLoaders[path.Ext(name)]; ok && exists(name) {
		return name
	}
	for _, suffix := range []string{".tsx", ".ts", ".jsx", ".js", "/index.tsx", "/index.ts", "/index.jsx", "/index.js"} {
		if exists(name + suffix) {
			return name + suffix
		}
	}
	return ""
}

func withinDir(dir, name string) bool {
	if dir == "" || !filepath.IsAbs(name) {
		return false
	}
	rel, err := filepath.Rel(dir, name)
	return err == nil && localPath(filepath.ToSlash(rel))
}

func withinAllowedRoot(root, name string) bool {
	if !withinDir(root, name) {
		return false
	}
	real, err := filepath.EvalSymlinks(name)
	if err != nil {
		return false
	}
	return withinDir(root, real)
}

func pkgModulesRootForFile(pkgsRoot, name string) string {
	if pkgsRoot == "" || !withinDir(pkgsRoot, name) {
		return ""
	}
	rel, err := filepath.Rel(pkgsRoot, name)
	if err != nil {
		return ""
	}
	slash := filepath.ToSlash(rel)
	pkgSeg, afterPkg, ok := strings.Cut(slash, "/")
	if !ok || pkgSeg == "" || strings.HasPrefix(pkgSeg, ".") {
		return ""
	}
	modSeg, rest, ok := strings.Cut(afterPkg, "/")
	if !ok || modSeg != "node_modules" || rest == "" || !localPath(rest) {
		return ""
	}
	return filepath.Join(pkgsRoot, pkgSeg, "node_modules")
}

func withinAllowedPackageModules(runtimeModules, pkgsRoot, name string) bool {
	if withinAllowedRoot(runtimeModules, name) {
		return true
	}
	pkgModRoot := pkgModulesRootForFile(pkgsRoot, name)
	if pkgModRoot == "" {
		return false
	}
	return withinAllowedRoot(pkgModRoot, name)
}
