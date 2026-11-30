package extract

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var ErrNoFiles error = noFilesError{}

const MaxFilesPerOutput = 40

type noFilesError struct{}

func (noFilesError) Error() string { return "工程师没有输出文件或补丁" }
func (noFilesError) Unwrap() error { return ErrNoArtifact }

var (
	openTag    = regexp.MustCompile(`^<atoms-(file|edit|delete|summary)(?:\s+(path|name)="([^"]*)")?\s*(/?)>$`)
	sourcePath = regexp.MustCompile(`^src/(?:[A-Za-z0-9_-]+/)*[A-Za-z0-9_.-]+\.(?:tsx|ts|css|json)$`)
)

// ValidatePath enforces the writable React source namespace.
func ValidatePath(path string) error {
	switch {
	case path == "index.html":
		return errors.New("react 工程不接受 index.html，请输出 src/main.tsx 与 src/App.tsx")
	case len(path) > 120 || !sourcePath.MatchString(path):
		return fmt.Errorf("无效的源文件路径 %q，必须为 src/ 下的 .tsx/.ts/.css/.json 文件", path)
	case strings.HasPrefix(path, "src/lib/") || strings.HasPrefix(path, "src/components/ui/") ||
		path == "src/components/ui.tsx" || path == "src/components/ui.ts":
		return fmt.Errorf("路径 %s 被组件库别名占用，改放 src/utils/ 或 src/components/", path)
	}
	return nil
}

func (p *Parser) openMulti(tag string) bool {
	match := openTag.FindStringSubmatch(tag)
	if match == nil {
		return p.fail(fmt.Sprintf("不支持的工程师输出标签 %q", tag))
	}
	kind, attr, path, selfClosing := match[1], match[2], match[3], match[4] == "/"
	if p.hasSummary {
		return p.fail("总结必须是最后一个标签")
	}
	if kind == "summary" && attr == "" && !selfClosing {
		p.hasSummary = true
		p.end()
		p.state = summary
		return true
	}
	if kind == "summary" || (selfClosing && kind != "delete") || (attr == "name" && kind != "file") {
		return p.fail(fmt.Sprintf("不支持的工程师输出标签 %q", tag))
	}
	if path == "" {
		return p.fail("atoms-" + kind + " 必须带 path")
	}
	if err := ValidatePath(path); err != nil {
		return p.fail(err.Error())
	}
	if p.paths == nil {
		p.paths = make(map[string]string)
	}
	if previous := p.paths[path]; previous != "" {
		if previous != kind {
			return p.fail(fmt.Sprintf("文件 %s 同时被修改和删除/重写", path))
		}
		if kind != "edit" {
			return p.fail(fmt.Sprintf("重复的文件 %s", path))
		}
	} else if len(p.paths) == MaxFilesPerOutput {
		return p.fail("一次最多操作 40 个文件")
	}
	p.paths[path] = kind

	switch kind {
	case "file":
		p.end()
		p.start("write_file", path)
		p.state = file
	case "edit":
		if p.tool != "patch_file" || p.toolPath != path {
			p.end()
			p.start("patch_file", path)
		}
		p.args(tag)
		p.editPhase = 0
		p.pending = Edit{Path: path}
		p.state = edit
	case "delete":
		p.end()
		p.start("delete_file", path)
		p.end()
		p.out.Deletes = append(p.out.Deletes, path)
		if !selfClosing {
			p.state = deleteBody
		}
	}
	return true
}

func (p *Parser) closeDelete() bool {
	const tag = "</atoms-delete>"
	p.buf = strings.TrimLeftFunc(p.buf, unicode.IsSpace)
	if p.buf != "" && !utf8.FullRuneInString(p.buf) {
		return false
	}
	if len(p.buf) < len(tag) && strings.HasPrefix(tag, p.buf) {
		return false
	}
	if !strings.HasPrefix(p.buf, tag) {
		return p.fail("atoms-delete 只能包含空白")
	}
	p.buf = p.buf[len(tag):]
	p.state = outside
	return true
}
