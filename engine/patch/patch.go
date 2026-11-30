package patch

import (
	"errors"
	"fmt"
	"html"
	"log/slog"
	"regexp"
	"strings"

	"appkitchen/engine/extract"
)

// ErrTooLarge describes an advisory logged for a large, successfully applied patch.
var ErrTooLarge = errors.New("补丁累计替换超过一半代码")

// EditFailure identifies a rejected hunk by its zero-based index in the output.
type EditFailure struct {
	Path    string
	Index   int
	Reason  string
	Nearest string
}

func (e EditFailure) Error() string {
	label := fmt.Sprintf("补丁 %d", e.Index+1)
	if e.Path != "" {
		label = e.Path + " " + label
	}
	return label + "：" + e.Reason
}

var prefix = regexp.MustCompile(`^\s*\d+\| ?`)

func stripNumbers(value string) string {
	lines := strings.Split(value, "\n")
	for _, line := range lines {
		if !prefix.MatchString(line) {
			return value
		}
	}
	for i, line := range lines {
		lines[i] = prefix.ReplaceAllString(line, "")
	}
	return strings.Join(lines, "\n")
}

func Numbered(source string) string {
	var result strings.Builder
	for i, line := range strings.Split(source, "\n") {
		if i > 0 {
			result.WriteByte('\n')
		}
		fmt.Fprintf(&result, "%4d| %s", i+1, line)
	}
	return result.String()
}

type match struct{ start, end int }

func exact(source, needle string) []match {
	var result []match
	for offset := 0; offset < len(source); {
		pos := strings.Index(source[offset:], needle)
		if pos < 0 {
			break
		}
		start := offset + pos
		result = append(result, match{start, start + len(needle)})
		if len(result) > 1 {
			break
		}
		offset = start + 1
	}
	return result
}

type sourceLines struct {
	trimmed []string
	offsets []int
	ends    []int
}

func splitLines(source string) sourceLines {
	var result sourceLines
	for start := 0; ; {
		n := strings.IndexAny(source[start:], "\r\n")
		end := len(source)
		if n >= 0 {
			end = start + n
		}
		result.trimmed = append(result.trimmed, strings.TrimSpace(source[start:end]))
		result.offsets = append(result.offsets, start)
		result.ends = append(result.ends, end)
		if n < 0 {
			return result
		}
		start = end + 1
		if source[end] == '\r' && start < len(source) && source[start] == '\n' {
			start++
		}
	}
}

func (s sourceLines) span(first, last int) match {
	return match{s.offsets[first], s.ends[last]}
}

func loose(source sourceLines, needle []string) []match {
	var result []match
	for first := 0; first+len(needle) <= len(source.trimmed); first++ {
		last := first + len(needle) - 1
		if equalLines(source.trimmed[first:last+1], needle) {
			result = append(result, source.span(first, last))
			if len(result) > 1 {
				break
			}
		}
	}
	return result
}

func equalLines(a, b []string) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

var xmlEntityUnescaper = strings.NewReplacer(
	"&lt;", "<",
	"&gt;", ">",
	"&quot;", `"`,
	"&#39;", "'",
	"&apos;", "'",
	"&amp;", "&",
)

func matchEdit(source, search string) ([]match, bool) {
	if matches := exact(source, search); len(matches) > 0 {
		return matches, false
	}
	return loose(splitLines(source), splitLines(search).trimmed), true
}

func applyEdit(source, search, replacement string) (string, EditFailure, int) {
	if strings.TrimSpace(search) == "" {
		return source, EditFailure{Reason: "search 为空"}, 0
	}
	matches := exact(source, search)
	indent := false
	stripped := stripNumbers(search)
	if len(matches) == 0 && stripped != search {
		search = stripped
		if strings.TrimSpace(search) == "" {
			return source, EditFailure{Reason: "search 为空"}, 0
		}
		matches = exact(source, search)
	}
	if search == stripped {
		replacement = stripNumbers(replacement)
	}
	if len(matches) == 0 {
		matches, indent = loose(splitLines(source), splitLines(search).trimmed), true
	}
	if len(matches) == 0 {
		if unescaped := html.UnescapeString(search); unescaped != search && strings.TrimSpace(unescaped) != "" {
			search = unescaped
			matches, indent = matchEdit(source, search)
			if len(matches) > 0 {
				replacement = xmlEntityUnescaper.Replace(replacement)
			}
		}
	}
	if len(matches) == 0 {
		matches, indent = anchorMatches(splitLines(source), splitLines(search).trimmed), true
	}
	if len(matches) == 0 {
		return source, EditFailure{Reason: "没有匹配", Nearest: nearest(source, search)}, 0
	}
	m := matches[0]
	if len(matches) > 1 {
		return source, EditFailure{Reason: "匹配多处", Nearest: source[m.start:m.end]}, 0
	}
	old := source[m.start:m.end]
	if indent {
		replacement = reindent(replacement, commonIndent(search), commonIndent(old))
	}
	return source[:m.start] + replacement + source[m.end:], EditFailure{}, lines(old)
}

func commonIndent(source string) string {
	lines := splitLines(source)
	margin := ""
	found := false
	for i, line := range lines.trimmed {
		if line == "" {
			continue
		}
		raw := source[lines.offsets[i]:lines.ends[i]]
		if !found {
			margin = raw[:len(raw)-len(strings.TrimLeft(raw, " \t"))]
			found = true
		}
		for !strings.HasPrefix(raw, margin) {
			margin = margin[:len(margin)-1]
		}
	}
	return margin
}

func reindent(replacement, from, to string) string {
	if from == to || strings.TrimSpace(replacement) == "" {
		return replacement
	}
	// A model may return a differently indented block. In that case use
	// the common indentation of the replacement as its starting margin.
	margin := commonIndent(replacement)
	if strings.HasPrefix(margin, from) {
		margin = from
	}
	lines := splitLines(replacement)
	var result strings.Builder
	for i, start := range lines.offsets {
		end := len(replacement)
		if i+1 < len(lines.offsets) {
			end = lines.offsets[i+1]
		}
		if lines.trimmed[i] != "" {
			result.WriteString(to)
			start += len(margin)
		}
		result.WriteString(replacement[start:end])
	}
	return result.String()
}

// Apply returns the original source on any failure.
func Apply(source string, edits []extract.Edit) (string, error) {
	if len(edits) == 0 {
		return source, errors.New("没有补丁块")
	}
	result, failures := apply(source, edits, nil, true)
	if len(failures) > 0 {
		return source, failures[0]
	}
	return result, nil
}

func apply(source string, edits []extract.Edit, indices []int, warnLarge bool) (string, []EditFailure) {
	result := source
	replaced := 0
	var failures []EditFailure
	for i, edit := range edits {
		updated, failure, count := applyEdit(result, edit.Search, edit.Replace)
		if failure.Reason != "" {
			failure.Path, failure.Index = edit.Path, i
			if indices != nil {
				failure.Index = indices[i]
			}
			failures = append(failures, failure)
			continue
		}
		result = updated
		replaced += count
	}
	if len(failures) > 0 {
		return source, failures
	}
	if warnLarge && replaced*2 > lines(source) {
		slog.Warn(ErrTooLarge.Error(), "path", edits[0].Path, "hint", "大改可用 <atoms-file> 重写该文件")
	}
	return result, nil
}

func lines(source string) int {
	count := len(splitLines(source).trimmed)
	if strings.HasSuffix(source, "\n") || strings.HasSuffix(source, "\r") {
		count--
	}
	return count
}
