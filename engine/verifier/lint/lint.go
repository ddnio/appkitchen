package lint

import "appkitchen/engine"

// ErrorCount counts findings that can affect candidate ranking.
func ErrorCount(issues []engine.LintIssue) int {
	count := 0
	for _, issue := range issues {
		if issue.Severity == "error" {
			count++
		}
	}
	return count
}
