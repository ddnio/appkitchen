package extract

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var ErrTruncated = errors.New("工程师输出的标签未闭合")
var ErrNoArtifact = errors.New("工程师没有输出 HTML 或补丁")

type Edit struct{ Path, Search, Replace string }
type File struct{ Path, Content string }
type Options struct{ Multi bool }
type Output struct {
	HTML         string
	TaggedFile   bool
	Files        []File
	UnclosedFile string
	Edits        []Edit
	Deletes      []string
	Summary      string
	Outside      string
}
type Callbacks struct {
	Start func(tool, path string)
	Args  func(delta string)
	End   func()
}

type state int

const (
	outside state = iota
	file
	edit
	search
	replace
	summary
	deleteBody
)
const (
	fileOpen     = `<atoms-file name="index.html">`
	fileClose    = "</atoms-file>"
	editOpen     = "<atoms-edit>"
	editClose    = "</atoms-edit>"
	searchOpen   = "<atoms-search>"
	searchClose  = "</atoms-search>"
	replaceOpen  = "<atoms-replace>"
	replaceClose = "</atoms-replace>"
	summaryOpen  = "<atoms-summary>"
	summaryClose = "</atoms-summary>"
	tail         = 15
)

type Parser struct {
	callbacks                             Callbacks
	options                               Options
	paths                                 map[string]string
	toolPath                              string
	state                                 state
	buf, outsideText                      string
	value                                 strings.Builder
	out                                   Output
	pending                               Edit
	editPhase                             int
	tool                                  string
	tagged, hasFile, hasSummary, finished bool
	err                                   error
}

func New(cb Callbacks) *Parser { return NewWith(cb, Options{}) }

func NewWith(cb Callbacks, options Options) *Parser {
	return &Parser{callbacks: cb, options: options}
}

func (p *Parser) Feed(delta string) {
	if p.finished || p.err != nil {
		return
	}
	p.buf += delta
	for p.err == nil {
		switch p.state {
		case outside:
			if !p.open() {
				return
			}
		case deleteBody:
			if !p.closeDelete() {
				return
			}
		case edit:
			if !p.editTag() {
				return
			}
		case file, search, replace, summary:
			if !p.readBody() {
				return
			}
		}
	}
}

func (p *Parser) open() bool {
	i := strings.Index(p.buf, "<atoms-")
	if i < 0 {
		if len(p.buf) > tail {
			cut := utf8Boundary(p.buf, len(p.buf)-tail)
			p.outsideText += p.buf[:cut]
			p.buf = p.buf[cut:]
		}
		return false
	}
	p.outsideText += p.buf[:i]
	p.buf = p.buf[i:]
	j := strings.IndexByte(p.buf, '>')
	if j < 0 {
		return false
	}
	tag := p.buf[:j+1]
	p.buf = p.buf[j+1:]
	p.tagged = true
	if p.options.Multi {
		return p.openMulti(tag)
	}
	switch tag {
	case fileOpen, `<atoms-file path="index.html">`:
		if p.hasFile || p.tool != "" || p.hasSummary {
			return p.fail("重复或混用工程师输出标签")
		}
		p.hasFile = true
		p.state = file
		p.start("write_file", "index.html")
	case editOpen:
		if p.hasFile || p.hasSummary {
			return p.fail("重复或混用工程师输出标签")
		}
		if p.tool == "" {
			p.start("apply_patch", "index.html")
		}
		p.args(tag)
		p.editPhase = 0
		p.pending = Edit{}
		p.state = edit
	case summaryOpen:
		if p.hasSummary {
			return p.fail("重复的总结标签")
		}
		p.hasSummary = true
		p.end()
		p.state = summary
	default:
		return p.fail(fmt.Sprintf("不支持的工程师输出标签 %q", tag))
	}
	return true
}

func (p *Parser) editTag() bool {
	tag := []string{searchOpen, replaceOpen, editClose}[p.editPhase]
	trimmed := strings.TrimLeftFunc(p.buf, unicode.IsSpace)
	p.args(p.buf[:len(p.buf)-len(trimmed)])
	p.buf = trimmed
	if p.buf != "" && !utf8.FullRuneInString(p.buf) {
		return false
	}
	if strings.HasPrefix(tag, p.buf) && len(p.buf) < len(tag) {
		return false
	}
	if !strings.HasPrefix(p.buf, tag) {
		return p.fail("补丁必须按 search、replace、edit 闭合的顺序输出")
	}
	p.args(tag)
	p.buf = p.buf[len(tag):]
	switch tag {
	case searchOpen:
		p.state = search
	case replaceOpen:
		p.state = replace
	case editClose:
		p.out.Edits = append(p.out.Edits, p.pending)
		p.state = outside
	}
	return true
}

func (p *Parser) readBody() bool {
	var closeTag string
	switch p.state {
	case file:
		closeTag = fileClose
	case summary:
		closeTag = summaryClose
	case search:
		closeTag = searchClose
	case replace:
		closeTag = replaceClose
	}
	i := strings.Index(p.buf, closeTag)
	if i < 0 {
		if len(p.buf) > tail {
			p.consume(utf8Boundary(p.buf, len(p.buf)-tail))
		}
		return false
	}
	p.consume(i)
	p.buf = p.buf[len(closeTag):]
	value := p.value.String()
	p.value.Reset()
	switch p.state {
	case file:
		if p.options.Multi {
			p.out.Files = append(p.out.Files, File{p.toolPath, trimNewline(value)})
		} else {
			p.out.HTML = trimFence(trimNewline(value))
		}
		p.out.TaggedFile = true
		p.end()
		p.state = outside
	case summary:
		p.out.Summary = strings.TrimSpace(value)
		p.state = outside
	case search:
		p.pending.Search = trimNewline(value)
		p.args(closeTag)
		p.editPhase = 1
		p.state = edit
	case replace:
		p.pending.Replace = trimNewline(value)
		p.args(closeTag)
		p.editPhase = 2
		p.state = edit
	}
	return true
}

func utf8Boundary(s string, i int) int {
	for i > 0 && i < len(s) && !utf8.RuneStart(s[i]) {
		i--
	}
	return i
}

func (p *Parser) consume(n int) {
	data := p.buf[:n]
	p.value.WriteString(data)
	if p.state != summary {
		p.args(data)
	}
	p.buf = p.buf[n:]
}

func (p *Parser) fail(msg string) bool {
	p.err = errors.New(msg)
	return false
}

func (p *Parser) start(tool, path string) {
	p.tool, p.toolPath = tool, path
	if p.callbacks.Start != nil {
		p.callbacks.Start(tool, path)
	}
}
func (p *Parser) args(delta string) {
	if delta != "" && p.callbacks.Args != nil {
		p.callbacks.Args(delta)
	}
}
func (p *Parser) end() {
	if p.tool != "" && p.callbacks.End != nil {
		p.callbacks.End()
	}
	p.tool = ""
}

func (p *Parser) Finish() (Output, error) {
	if p.finished {
		return p.out, p.err
	}
	p.finished = true
	defer p.end()
	if p.err != nil {
		return p.out, p.err
	}
	if p.state == summary && (p.out.TaggedFile || len(p.out.Edits) > 0 || len(p.out.Deletes) > 0) {
		p.state = outside
		p.buf = ""
	}
	if p.state != outside || strings.HasPrefix(p.buf, "<atoms-") {
		if p.options.Multi && p.state == file {
			p.out.UnclosedFile = p.toolPath
		}
		p.err = ErrTruncated
		return p.out, p.err
	}
	if p.tagged || p.options.Multi {
		p.out.Outside = strings.TrimSpace(p.outsideText + p.buf)
	} else {
		p.out.HTML = fallback(p.outsideText + p.buf)
		if p.out.HTML != "" {
			p.start("write_file", "index.html")
			p.args(p.out.HTML)
		}
	}
	if p.options.Multi {
		if len(p.out.Files)+len(p.out.Edits)+len(p.out.Deletes) == 0 {
			p.err = ErrNoFiles
		}
	} else if strings.TrimSpace(p.out.HTML) == "" && len(p.out.Edits) == 0 {
		p.err = ErrNoArtifact
	}
	return p.out, p.err
}

func Parse(raw string) (Output, error) {
	return ParseWith(raw, Options{})
}

func ParseWith(raw string, options Options) (Output, error) {
	p := NewWith(Callbacks{}, options)
	p.Feed(raw)
	return p.Finish()
}

func trimNewline(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	return strings.TrimSuffix(strings.TrimPrefix(s, "\n"), "\n")
}

func trimFence(s string) string {
	t := strings.TrimSpace(s)
	firstLine, body, ok := strings.Cut(t, "\n")
	if ok && (strings.EqualFold(firstLine, "```html") || firstLine == "```") && strings.HasSuffix(body, "\n```") {
		return strings.TrimSuffix(body, "\n```")
	}
	return s
}

var fence = regexp.MustCompile("(?is)```html[ \\t]*\\r?\\n(.*?)\\r?\\n[ \\t]*```")
var document = regexp.MustCompile(`(?is)<!doctype\b.*?</html\s*>`)
var body = regexp.MustCompile(`(?is)<body\b[^>]*>.*?</body\s*>`)

func fallback(raw string) string {
	if match := fence.FindStringSubmatch(raw); match != nil && strings.TrimSpace(match[1]) != "" {
		return match[1]
	}
	if match := document.FindString(raw); match != "" {
		return match
	}
	if match := body.FindString(raw); match != "" {
		return "<html>" + match + "</html>"
	}
	return ""
}
