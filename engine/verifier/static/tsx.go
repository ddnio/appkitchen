package static

import (
	"regexp"
	"strings"
)

// tsxLex keeps a byte-aligned view for source rules that need literal values
// (imports, attributes, URL calls, testids). The literal mask distinguishes
// those values from executable code when looking for the start of a match.
type tsxLex struct {
	source  string
	visible []byte
	literal []bool
	jsx     bool
}

func lexTSX(source string, jsx bool) *tsxLex {
	s := &tsxLex{source: source, visible: []byte(source), literal: make([]bool, len(source)), jsx: jsx}
	s.expression(0, false)
	return s
}

func (s *tsxLex) mask(start, end int, blank bool) {
	for i := start; i < end; i++ {
		s.literal[i] = true
		if blank && s.source[i] != '\n' && s.source[i] != '\r' {
			s.visible[i] = ' '
		}
	}
}

func (s *tsxLex) expression(i int, nested bool) int {
	operand := true // JSX and regex literals can start where an operand is expected.
	for i < len(s.source) {
		ch := s.source[i]
		switch {
		case strings.HasPrefix(s.source[i:], "//"):
			end := i + 2
			for end < len(s.source) && s.source[end] != '\n' && s.source[end] != '\r' {
				end++
			}
			s.mask(i, end, true)
			i = end
		case strings.HasPrefix(s.source[i:], "/*"):
			end := len(s.source)
			if close := strings.Index(s.source[i+2:], "*/"); close >= 0 {
				end = i + 4 + close
			}
			s.mask(i, end, true)
			i = end
		case ch == '\'' || ch == '"':
			i = s.quoted(i, true)
			operand = false
		case ch == '`':
			i = s.template(i)
			operand = false
		case ch == '{':
			i = s.expression(i+1, true)
			operand = false
		case ch == '}':
			if nested {
				return i + 1
			}
			i++
			operand = true
		case ch == '<' && s.jsx:
			if end := s.element(i); end > i {
				i = end
				operand = false
			} else {
				i++
			}
		case ch == '/' && operand:
			if end := s.regex(i); end > i {
				s.mask(i, end, false)
				i = end
				operand = false
			} else {
				i++
			}
		case isJSName(ch):
			start := i
			for i < len(s.source) && isJSName(s.source[i]) {
				i++
			}
			switch s.source[start:i] {
			case "return", "yield", "throw", "await", "case", "void", "typeof", "delete", "in", "of", "else", "default":
				operand = true
			default:
				operand = false
			}
		case strings.HasPrefix(s.source[i:], "++"), strings.HasPrefix(s.source[i:], "--"):
			i += 2
		case ch == '>' && i > 0 && s.source[i-1] == '=':
			operand = true
			i++
		default:
			if !isTSXSpace(ch) {
				operand = ch != ')' && ch != ']' && ch != '>'
			}
			i++
		}
	}
	return i
}

func (s *tsxLex) quoted(start int, escape bool) int {
	end := start + 1
	for end < len(s.source) {
		ch := s.source[end]
		end++
		if ch == s.source[start] {
			break
		}
		if escape {
			if ch == '\\' && end < len(s.source) {
				end++
			} else if ch == '\r' || ch == '\n' {
				break
			}
		}
	}
	s.mask(start, end, false)
	return end
}

func (s *tsxLex) template(start int) int {
	segment := start
	i := start + 1
	for i < len(s.source) {
		switch {
		case s.source[i] == '\\':
			i = min(i+2, len(s.source))
		case s.source[i] == '`':
			s.mask(segment, i+1, false)
			return i + 1
		case strings.HasPrefix(s.source[i:], "${"):
			s.mask(segment, i+2, false)
			i = s.expression(i+2, true)
			segment = i
		default:
			i++
		}
	}
	s.mask(segment, i, false)
	return i
}

func (s *tsxLex) regex(start int) int {
	inClass := false
	for i := start + 1; i < len(s.source); i++ {
		switch s.source[i] {
		case '\r', '\n':
			return start
		case '\\':
			i++
		case '[':
			inClass = true
		case ']':
			inClass = false
		case '/':
			if !inClass {
				for i++; i < len(s.source) && isJSName(s.source[i]); i++ {
				}
				return i
			}
		}
	}
	return start
}

func (s *tsxLex) element(start int) int {
	name, i := s.name(start + 1)
	if i == len(s.source) || (name == "" && s.source[i] != '>') {
		return start
	}
	for i = s.space(i); i < len(s.source); i = s.space(i) {
		switch {
		case strings.HasPrefix(s.source[i:], "/>"):
			return i + 2
		case s.source[i] == '>':
			// A TypeScript angle-bracket type parameter can look like an
			// opening tag. Require a corresponding JSX closer before entering text.
			if !strings.Contains(s.source[i+1:], "</"+name) {
				return start
			}
			return s.children(start, i+1, name)
		case s.source[i] == '{':
			i = s.expression(i+1, true)
		default:
			prop, next := s.name(i)
			if prop == "" {
				return start
			}
			i = s.space(next)
			if i < len(s.source) && s.source[i] == '=' {
				i = s.space(i + 1)
				if i == len(s.source) {
					return start
				}
				switch s.source[i] {
				case '\'', '"':
					i = s.quoted(i, false)
				case '{':
					i = s.expression(i+1, true)
				default:
					return start
				}
			}
		}
	}
	return start
}

func (s *tsxLex) children(open, start int, name string) int {
	text := start
	for i := start; i < len(s.source); {
		switch s.source[i] {
		case '{':
			s.mask(text, i, true)
			i = s.expression(i+1, true)
			text = i
		case '<':
			if strings.HasPrefix(s.source[i:], "</") {
				closeName, end := s.name(i + 2)
				end = s.space(end)
				if closeName == name && end < len(s.source) && s.source[end] == '>' {
					s.mask(text, i, true)
					return end + 1
				}
				return open
			}
			end := s.element(i)
			if end == i {
				return open
			}
			s.mask(text, i, true)
			i, text = end, end
		default:
			i++
		}
	}
	return open
}

func (s *tsxLex) name(start int) (string, int) {
	i := start
	for i < len(s.source) {
		ch := s.source[i]
		if !isJSName(ch) && ch != '-' && ch != '.' && ch != ':' {
			break
		}
		i++
	}
	return s.source[start:i], i
}

func (s *tsxLex) space(i int) int {
	for i < len(s.source) && isTSXSpace(s.source[i]) {
		i++
	}
	return i
}

func isTSXSpace(ch byte) bool {
	return ch == ' ' || ch == '\n' || ch == '\r' || ch == '\t' || ch == '\f' || ch == '\v'
}

func isJSName(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' || ch == '$' || ch >= 0x80
}

func firstCodeMatch(pattern *regexp.Regexp, code string, literal []bool) []int {
	for _, hit := range pattern.FindAllStringIndex(code, -1) {
		if !literal[hit[0]] {
			return hit
		}
	}
	return nil
}
