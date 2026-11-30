package static

import (
	"regexp"
	"sort"
	"strings"
)

var eventHandlerProp = regexp.MustCompile(`^on[A-Z]\w*$`)

type buttonScanner struct {
	source string
	dead   []int
}

func deadButtons(source string) []int {
	s := buttonScanner{source: source}
	s.code(0, false, false)
	sort.Ints(s.dead)
	return s.dead
}

// Scan JavaScript expressions and descend into JSX when a complete tag is
// found. Quoted values and comments have already-known boundaries, so a
// string, type argument or nested prop expression cannot become a Button prop.
func (s *buttonScanner) code(start int, stopAtBrace, inForm bool) int {
	for i := start; i < len(s.source); i++ {
		switch s.source[i] {
		case '\'', '"', '`':
			i = s.quoted(i) - 1
		case '{':
			i = s.code(i+1, true, inForm) - 1
		case '}':
			if stopAtBrace {
				return i + 1
			}
		case '<':
			if end := s.element(i, inForm); end > i {
				i = end - 1
			}
		}
	}
	return len(s.source)
}

func (s *buttonScanner) element(start int, inForm bool) int {
	name, i := s.name(start + 1)
	if name == "" && (i == len(s.source) || s.source[i] != '>') {
		return start
	}
	dead := len(s.dead)
	action, buttonType := false, false
	for i = s.space(i); i < len(s.source); i = s.space(i) {
		switch {
		case strings.HasPrefix(s.source[i:], "/>"):
			s.button(start, name, action, buttonType, inForm)
			return i + 2
		case s.source[i] == '>':
			if end := s.children(i+1, name, inForm || name == "form"); end != 0 {
				s.button(start, name, action, buttonType, inForm)
				return end
			}
			s.dead = s.dead[:dead]
			return start
		case s.source[i] == '{':
			action = action || strings.HasPrefix(s.source[s.space(i+1):], "...")
			i = s.code(i+1, true, inForm)
			continue
		}
		prop, next := s.name(i)
		if prop == "" {
			s.dead = s.dead[:dead]
			return start
		}
		i = s.space(next)
		value := ""
		hasValue := i < len(s.source) && s.source[i] == '='
		if hasValue {
			i = s.space(i + 1)
			if i == len(s.source) {
				break
			}
			switch s.source[i] {
			case '\'', '"':
				next = s.quoted(i)
				value = s.source[i:next]
			case '{':
				next = s.code(i+1, true, inForm)
				value = strings.TrimSpace(strings.TrimSuffix(s.source[i+1:next], "}"))
			default:
				s.dead = s.dead[:dead]
				return start
			}
			i = next
		}
		switch {
		case prop == "form" || eventHandlerProp.MatchString(prop):
			action = action || hasValue
		case prop == "asChild", prop == "disabled":
			action = true
		case prop == "type":
			switch strings.Trim(value, "\"'`") {
			case "button":
				buttonType = true
			case "submit":
				action = true
			}
		}
	}
	s.dead = s.dead[:dead]
	return start
}

func (s *buttonScanner) children(start int, name string, inForm bool) int {
	for i := start; i < len(s.source); i++ {
		switch s.source[i] {
		case '{':
			i = s.code(i+1, true, inForm) - 1
		case '<':
			if strings.HasPrefix(s.source[i:], "</") {
				closeName, next := s.name(i + 2)
				next = s.space(next)
				if closeName == name && next < len(s.source) && s.source[next] == '>' {
					return next + 1
				}
				return 0
			}
			end := s.element(i, inForm)
			if end == i {
				return 0
			}
			i = end - 1
		}
	}
	return 0
}

func (s *buttonScanner) button(offset int, name string, action, buttonType, inForm bool) {
	if name == "Button" && !action && (buttonType || !inForm) {
		s.dead = append(s.dead, offset)
	}
}

func (s *buttonScanner) name(start int) (string, int) {
	i := start
	for i < len(s.source) {
		ch := s.source[i]
		if (ch < 'a' || ch > 'z') && (ch < 'A' || ch > 'Z') && (ch < '0' || ch > '9') &&
			ch != '_' && ch != '$' && ch != '-' && ch != '.' && ch != ':' {
			break
		}
		i++
	}
	return s.source[start:i], i
}

func (s *buttonScanner) space(start int) int {
	for start < len(s.source) && strings.ContainsRune(" \r\n\t", rune(s.source[start])) {
		start++
	}
	return start
}

func (s *buttonScanner) quoted(start int) int {
	for i := start + 1; i < len(s.source); i++ {
		if s.source[i] == s.source[start] {
			return i + 1
		}
		if s.source[i] == '\\' {
			i++
		}
	}
	return len(s.source)
}
