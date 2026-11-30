package brief

import (
	"fmt"
	"regexp"
	"strings"

	"appkitchen/engine"
	"appkitchen/engine/patch"
)

type Problem struct {
	Category, Message string
	File              string
	Line              int
}

func First(report engine.Report) *Problem {
	problems := Top(report, 1)
	if len(problems) == 0 {
		return nil
	}
	return &problems[0]
}

// Top prioritizes static, load and acceptance failures before one layout error.
func Top(report engine.Report, n int) []Problem {
	n = min(n, 3)
	if n <= 0 {
		return nil
	}
	problems := make([]Problem, 0, n)
	seen := make(map[Problem]bool)
	add := func(problem Problem) bool {
		if !seen[problem] {
			seen[problem] = true
			problems = append(problems, problem)
		}
		return len(problems) == n
	}
	for _, rule := range []string{"S2", "truncated", "S3", "S1", "S5", "S4"} {
		for _, issue := range report.Issues {
			if issue.Rule != rule {
				continue
			}
			category := rule
			if rule == "S4" {
				category = "testid"
			}
			if add(Problem{Category: category, Message: issue.Message, File: issue.File, Line: issue.Line}) {
				return problems
			}
		}
	}
	if err := report.Load.FirstError; err != nil && add(Problem{Category: "runtime", Message: err.Msg, File: err.File, Line: err.Line}) {
		return problems
	}
	if report.Load.Blank && add(Problem{Category: "blank", Message: "加载后页面白屏"}) {
		return problems
	}
	if len(report.Load.MissingTestIDs) > 0 && add(Problem{Category: "testid", Message: "加载后缺少 " + strings.Join(report.Load.MissingTestIDs, ", ")}) {
		return problems
	}
	seenChecks := make(map[string]bool)
	for _, check := range report.Checks {
		if check.Pass || seenChecks[check.ID] {
			continue
		}
		seenChecks[check.ID] = true
		problem := Problem{Category: "acceptance", Message: check.ID + " " + check.Reason}
		if check.Error != nil {
			problem.File, problem.Line = check.Error.File, check.Error.Line
			cause := Problem{Category: "runtime", Message: check.Error.Msg, File: problem.File, Line: problem.Line}
			if seen[cause] {
				continue
			}
			seen[cause] = true
		}
		if add(problem) {
			return problems
		}
	}
	for _, issue := range report.Lint {
		if issue.Severity == "error" {
			message := strings.TrimSpace(strings.Join([]string{issue.Rule, issue.Viewport, issue.Selector, issue.Message}, " "))
			add(Problem{Category: "layout", Message: message})
			break
		}
	}
	return problems
}

var quoted = regexp.MustCompile(`"[^"]*"|'[^']*'|\x60[^\x60]*\x60`)
var digits = regexp.MustCompile(`\d+`)

func Same(a, b *Problem) bool {
	if a == nil || b == nil || a.Category != b.Category || a.File != b.File {
		return false
	}
	normalize := func(s string) string { return digits.ReplaceAllString(quoted.ReplaceAllString(s, "''"), "#") }
	return normalize(a.Message) == normalize(b.Message) && a.Line-b.Line <= 3 && b.Line-a.Line <= 3
}

func hintFor(p Problem) string {

	switch {
	case strings.Contains(p.Message, "Cannot read properties of null"):
		return "检查选择器是否与真实元素相符，并确认绑定和读取发生在元素渲染后。"
	case strings.Contains(p.Message, "is not defined"):
		return "检查变量声明、拼写、作用域和初始化顺序。"
	case strings.Contains(p.Message, "SecurityError") || strings.Contains(p.Message, "localStorage"):
		return "用 window.db 做持久化，移除沙箱禁止的存储 API。"
	case strings.Contains(p.Message, "页面发生跳转"):
		return "在 submit 处理器中先调用 preventDefault，并检查按钮的 type。"
	case p.Category == "S2":
		return "修正指定位置的 JavaScript 语法并检查相邻括号、引号和模板字符串。"
	case p.Category == "truncated":
		return "输出闭合标签及完整 HTML。"
	case p.Category == "blank":
		return "先渲染页面骨架，再异步加载数据，检查错误处理和隐藏样式。"
	case p.Category == "testid":
		return "按规格书原样输出 data-testid，静态元素首屏即应存在。"
	case p.Category == "acceptance":
		return "按失败步骤复现并修复该项行为，保留既有回归检查。"
	case p.Category == "layout":
		return "在指定视口检查目标及其容器的布局和样式。"
	}
	return "只处理本次指出的问题，保留其余功能和 testid。"
}

func Build(p Problem, source string) string {
	if p.File != "" {
		return BuildFiles(p, map[string]string{p.File: source})
	}
	return format(p, fmt.Sprintf(" @L%d", p.Line), hintFor(p), source)
}

func BuildFiles(p Problem, files map[string]string) string {
	location := ""
	if p.File != "" {
		location = " @" + p.File
		if p.Line > 0 {
			location += fmt.Sprintf(":%d", p.Line)
		}
	}
	return format(p, location, reactHint(p), files[p.File])
}

func reactHint(p Problem) string {
	switch {
	case strings.Contains(p.Message, "Maximum update depth exceeded") || strings.Contains(p.Message, "Too many re-renders"):
		return "useEffect 或渲染期间的 setState 造成循环：依赖改为稳定值，派生数据用 useMemo。"
	case strings.Contains(p.Message, "Objects are not valid as a React child"):
		return "JSX 中渲染了对象，改为渲染其字段或 String()。"
	case strings.Contains(p.Message, "is not a function") && strings.Contains(p.Message, "map"):
		return "数据可能尚未加载或不是数组，初始值用 [] 并检查 db 返回。"
	case strings.Contains(p.Message, `Each child in a list should have a unique "key"`):
		return "列表项 key 用记录 id。"
	case strings.Contains(p.Message, "useToast must be used inside"):
		return "main.tsx 必须用 <ToastProvider> 包住 <App />。"
	case p.Category == "S2":
		return "修正指定文件和行的 TypeScript/JSX 语法，检查标签闭合、括号、本地模块路径或 npm 包名称与导出。"
	case p.Category == "S3" && (strings.Contains(p.Message, "禁用依赖") || strings.Contains(p.Message, "禁用外链依赖")):
		return "只能导入浏览器可用的 npm 包、@/components/ui、@/lib/db、@/lib/cn 和工程内文件；禁止外链 URL 导入、Node.js 内置模块（如 fs/path/child_process）和无效包名。"
	case p.Category == "parse_error":
		return "修正上述产物格式问题后，重新输出完整的 atoms-file 块。"
	case p.Category == "truncated":
		return "输出被截断：改用补丁，或把大文件拆成多个组件文件。"
	default:
		return hintFor(p)
	}
}

func format(p Problem, location, hint, source string) string {
	text := fmt.Sprintf("%s%s：%s\n%s", p.Category, location, p.Message, hint)
	if p.Line > 0 && source != "" {
		lines := strings.Split(patch.Numbered(source), "\n")
		first, last := max(0, p.Line-6), min(len(lines), p.Line+5)
		if first < last {
			text += "\n" + strings.Join(lines[first:last], "\n")
		}
	}
	return text
}

func BuildAll(problems []Problem, source string) string {
	briefs := make([]string, 0, len(problems))
	for _, problem := range problems {
		briefs = append(briefs, Build(problem, source))
	}
	return strings.Join(briefs, "\n\n")
}

func BuildAllFiles(problems []Problem, files map[string]string) string {
	briefs := make([]string, 0, len(problems))
	for _, problem := range problems {
		briefs = append(briefs, BuildFiles(problem, files))
	}
	return strings.Join(briefs, "\n\n")
}
