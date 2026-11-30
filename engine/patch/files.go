package patch

import (
	"errors"
	"fmt"
	"maps"
	"strings"

	"appkitchen/engine/extract"
)

// ApplyFiles applies an entire change set atomically, returning base on failure.
func ApplyFiles(base map[string]string, out extract.Output, mode string) (map[string]string, error) {
	files, failed, err := ApplyFilesPartial(base, out, mode)
	if err != nil {
		return base, err
	}
	if len(failed) > 0 {
		return base, failed[0]
	}
	return files, nil
}

// ApplyFilesPartial applies each file's hunks atomically. A rejected file keeps
// its original bytes. Invalid change-set operations are returned as errors.
func ApplyFilesPartial(base map[string]string, out extract.Output, mode string) (map[string]string, []EditFailure, error) {
	result := make(map[string]string, len(base)+len(out.Files))
	switch mode {
	case "full":
		if len(out.Edits)+len(out.Deletes) > 0 {
			return base, nil, errors.New("整写模式只能输出 atoms-file")
		}
	case "patch":
		maps.Copy(result, base)
	default:
		return base, nil, fmt.Errorf("不支持的工程师模式 %q", mode)
	}
	kinds := make(map[string]string)
	check := func(path, kind string) error {
		if err := extract.ValidatePath(path); err != nil {
			return err
		}
		if previous := kinds[path]; previous != "" && (kind != "edit" || previous != "edit") {
			return fmt.Errorf("文件 %s 有冲突或重复的操作", path)
		}
		kinds[path] = kind
		return nil
	}
	for _, file := range out.Files {
		if err := check(file.Path, "file"); err != nil {
			return base, nil, err
		}
		if original, exists := result[file.Path]; !exists || original != file.Content {
			result[file.Path] = normalizeFile(file.Content)
		}
	}
	for _, path := range out.Deletes {
		if err := check(path, "delete"); err != nil {
			return base, nil, err
		}
		if path == "src/main.tsx" || path == "src/App.tsx" {
			return base, nil, fmt.Errorf("不能删除入口文件 %s", path)
		}
		if _, exists := base[path]; !exists {
			return base, nil, fmt.Errorf("文件 %s 不存在", path)
		}
		delete(result, path)
	}
	type editGroup struct {
		edits   []extract.Edit
		indices []int
	}
	grouped := make(map[string]*editGroup)
	var order []string
	var failed []EditFailure
	for i, edit := range out.Edits {
		if err := check(edit.Path, "edit"); err != nil {
			return base, nil, err
		}
		if grouped[edit.Path] == nil {
			grouped[edit.Path] = &editGroup{}
			order = append(order, edit.Path)
		}
		group := grouped[edit.Path]
		group.edits = append(group.edits, edit)
		group.indices = append(group.indices, i)
	}
	for _, path := range order {
		group := grouped[path]
		source, exists := base[path]
		if !exists {
			for _, i := range group.indices {
				failed = append(failed, EditFailure{Path: path, Index: i, Reason: "文件不存在"})
			}
			continue
		}
		updated, failures := apply(source, group.edits, group.indices, lines(source) > 60)
		failed = append(failed, failures...)
		if updated != source {
			result[path] = normalizeFile(updated)
		}
	}
	return result, failed, nil
}

func normalizeFile(content string) string {
	content = strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\r", "\n")
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return content
}
