package static

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"regexp"
	"sort"
	"strings"

	"appkitchen/engine"
	"appkitchen/engine/bundle"
	"appkitchen/engine/extract"
)

var (
	rootMount    = regexp.MustCompile(`\bgetElementById\s*\(\s*["']root["']\s*\)`)
	reactBanned  = regexp.MustCompile(`\b(?:XMLHttpRequest\b|(?:fetch|WebSocket|EventSource)\s*\(|window\s*\.\s*open\s*\(|dangerouslySetInnerHTML\b)|<(?:script|link|iframe)\b`)
	moduleImport = regexp.MustCompile(`\b(?:import\b\s*(?:[\w$*,\s{}]+?\bfrom\s*)?|export\b\s*(?:type\b\s*)?(?:\{[^}]*\}|\*(?:\s+as\s+[\w$]+)?)\s*\bfrom\s*)["']([^"'\n]+)["']`)
	jsxResource  = regexp.MustCompile(`(?s)<([a-z][a-z0-9]*)\b([^<>]*?)>`)
	jsxAttribute = regexp.MustCompile(`\b(srcSet|src|href|xlinkHref|poster|data|background)\s*=\s*(?:\{\s*)?["'\x60]([^"'\x60]*?)["'\x60]`)
	kitAliases   = wordSet("@/components/ui @/lib/db @/lib/cn")
)

// CheckFiles checks model-owned TSX/TS, then compiles to expose syntax and
// dependency diagnostics in the same repair round.
func CheckFiles(ctx context.Context, compiler bundle.Builder, files map[string]string, testIDs map[string]engine.TestID) (*bundle.BuildOutput, []engine.Issue, error) {
	total := 0
	for _, source := range files {
		total += len(source)
		if total > maxSourceBytes {
			return nil, []engine.Issue{{Rule: "S5", Message: "工程源码超过 512 KiB"}}, nil
		}
	}
	issues := []engine.Issue{}
	for _, entry := range []string{"src/main.tsx", "src/App.tsx"} {
		if _, ok := files[entry]; !ok {
			issues = append(issues, engine.Issue{Rule: "S1", File: entry, Message: "缺少入口文件 " + entry})
		}
	}
	valid := make(map[string]string, len(files))
	visibleSources := make(map[string]string, len(files))
	type moduleIssue struct {
		file, name string
		line       int
	}
	moduleIssues := make(map[moduleIssue]bool)
	for _, file := range sortedKeys(files) {
		source := files[file]
		if err := extract.ValidatePath(file); err != nil {
			issues = append(issues, engine.Issue{Rule: "S1", File: file, Message: err.Error()})
			continue
		}
		valid[file] = source
		tsx := strings.HasSuffix(file, ".tsx")
		lex := lexTSX(source, tsx)
		code := string(lex.visible)
		visibleSources[file] = code
		add := func(rule, message string, offset int) {
			line, col := position(source, offset)
			issues = append(issues, engine.Issue{Rule: rule, File: file, Line: line, Col: col, Message: message})
		}
		if file == "src/main.tsx" && firstCodeMatch(rootMount, code, lex.literal) == nil {
			add("S1", "入口文件必须挂载到 #root", 0)
		}
		for _, rule := range bannedJS {
			if rule.name != "import" {
				if hit := firstCodeMatch(rule.pattern, code, lex.literal); hit != nil {
					add("S3", "禁用 "+rule.name, hit[0])
				}
			}
		}
		if hit := firstCodeMatch(reactBanned, code, lex.literal); hit != nil {
			add("S3", "禁用 "+strings.TrimSpace(code[hit[0]:hit[1]]), hit[0])
		} else if hit := firstCodeMatch(scriptExternal, code, lex.literal); hit != nil {
			add("S3", "禁用外链", hit[0])
		}
		for _, tag := range jsxResource.FindAllStringSubmatchIndex(code, -1) {
			if !tsx || lex.literal[tag[0]] {
				continue
			}
			name := code[tag[2]:tag[3]]
			if name == "script" || name == "link" || name == "iframe" {
				continue
			}
			for _, attr := range jsxAttribute.FindAllStringSubmatchIndex(code[tag[4]:tag[5]], -1) {
				key := strings.ToLower(code[tag[4]+attr[2] : tag[4]+attr[3]])
				if key == "xlinkhref" {
					key = "xlink:href"
				}
				value := code[tag[4]+attr[4] : tag[4]+attr[5]]
				if htmlResource(name, key, value) {
					add("S3", fmt.Sprintf("禁用外链 %s[%s]", name, key), tag[4]+attr[0])
				}
			}
		}
		if offset := firstCSSExternal(code); offset >= 0 {
			add("S3", "禁用 CSS 外链", offset)
		}
		if tsx {
			for _, offset := range deadButtons(code) {
				line, col := position(source, offset)
				slog.Debug("Button 未直接绑定动作或表单提交", "rule", "S6", "file", file, "line", line, "col", col)
			}
		}
		for _, hit := range moduleImport.FindAllStringSubmatchIndex(code, -1) {
			if lex.literal[hit[0]] {
				continue
			}
			name := code[hit[2]:hit[3]]
			if kitAliases[name] {
				continue
			}
			isLocal := name == "." || name == ".." || strings.HasPrefix(name, "./") || strings.HasPrefix(name, "../") || strings.HasPrefix(name, "@/")
			if isLocal {
				if resolveSource(files, file, name) {
					continue
				}
				add("S2", "找不到模块 "+name, hit[2])
			} else {
				lower := strings.ToLower(name)
				if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "//") {
					add("S3", "禁用外链依赖 "+name, hit[2])
				} else if _, _, err := bundle.ParsePackageImport(name); err != nil {
					if errors.Is(err, bundle.ErrNodeBuiltin) {
						add("S3", "禁用依赖 "+name+"（浏览器不支持 Node.js 内置模块）", hit[2])
					} else {
						add("S3", "禁用依赖 "+name+"（无效的 npm 包名）", hit[2])
					}
				} else {
					continue
				}
			}
			moduleIssues[moduleIssue{file, name, issues[len(issues)-1].Line}] = true
		}
	}
	for _, id := range sortedKeys(testIDs) {
		found := false
		for _, code := range visibleSources {
			if strings.Contains(code, `"`+id+`"`) || strings.Contains(code, "'"+id+"'") || strings.Contains(code, "`"+id+"`") {
				found = true
				break
			}
		}
		if !found {
			issues = append(issues, engine.Issue{Rule: "S4", Message: "缺少 data-testid " + id})
		}
	}
	if compiler == nil {
		return nil, issues, errors.New("缺少 React 编译器")
	}
	out, err := compiler.Build(ctx, bundle.BuildInput{Files: valid, Mode: bundle.ModeVerify})
	if err != nil && !strings.HasPrefix(err.Error(), "esbuild:") && !strings.HasPrefix(err.Error(), "tailwind:") {
		return out, issues, err
	}
	if out == nil {
		return nil, issues, errors.New("编译器没有返回结果")
	}
	for _, d := range out.Diagnostics {
		if _, hasEntry := valid["src/main.tsx"]; !hasEntry && d.File == "" && strings.Contains(d.Message, "project entry") {
			continue
		}
		duplicate := false
		for m := range moduleIssues {
			if m.file == d.File && m.line == d.Line && strings.Contains(d.Message, fmt.Sprintf("%q", m.name)) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			issues = append(issues, engine.Issue{Rule: "S2", File: d.File, Line: d.Line, Col: d.Col, Message: d.Message})
		}
	}
	if err != nil && len(out.Diagnostics) == 0 {
		issues = append(issues, engine.Issue{Rule: "S2", Message: err.Error()})
	}
	return out, issues, nil
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func resolveSource(files map[string]string, file, name string) bool {
	target := path.Join(path.Dir(file), name)
	if strings.HasPrefix(name, "@/") {
		target = path.Join("src", strings.TrimPrefix(name, "@/"))
	}
	for _, suffix := range []string{"", ".tsx", ".ts", "/index.tsx", "/index.ts"} {
		candidate := target + suffix
		if _, ok := files[candidate]; ok && extract.ValidatePath(candidate) == nil {
			return true
		}
	}
	return false
}
