package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"appkitchen/store/sqlitestore"
)

func runShowcaseCLI(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("用法: appkitchen-server showcase <export|import> [flags]")
	}
	switch args[0] {
	case "export":
		return runShowcaseExport(args[1:], stdout)
	case "import":
		return runShowcaseImport(args[1:], stdout)
	case "-h", "--help", "help":
		if stdout != nil {
			_, _ = fmt.Fprintln(stdout, "用法:")
			_, _ = fmt.Fprintln(stdout, "  appkitchen-server showcase export --data ./data/appkitchen.db --slug <slug> --out <dir>")
			_, _ = fmt.Fprintln(stdout, "  appkitchen-server showcase import --data ./data/appkitchen.db --from <dir>")
		}
		return nil
	default:
		return fmt.Errorf("未知的 showcase 子命令 %q（支持 export、import）", args[0])
	}
}

func runShowcaseExport(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("showcase export", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	data := fs.String("data", "./data/appkitchen.db", "SQLite 数据文件")
	slugFlag := fs.String("slug", "", "要导出的已发布应用 slug")
	outDir := fs.String("out", "", "导出目录路径")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("showcase export 不接受位置参数")
	}
	slug := strings.TrimSpace(*slugFlag)
	if slug == "" {
		return errors.New("缺少 --slug 参数")
	}
	if err := sqlitestore.ValidateSlug(slug); err != nil {
		return fmt.Errorf("无效的 --slug %q: %w", slug, err)
	}
	out := strings.TrimSpace(*outDir)
	if out == "" {
		return errors.New("缺少 --out 参数")
	}

	db, err := sqlitestore.Open(*data)
	if err != nil {
		return fmt.Errorf("打开 SQLite: %w", err)
	}
	defer db.Close()

	bundle, err := db.ExportShowcaseBundle(slug)
	if err != nil {
		return fmt.Errorf("导出精选应用 %q 失败: %w", slug, err)
	}
	if filepath.Base(bundle.Slug) != bundle.Slug || strings.ContainsAny(bundle.Slug, `/\`) {
		return fmt.Errorf("非法导出 slug %q", bundle.Slug)
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return fmt.Errorf("创建导出目录失败: %w", err)
	}
	encoded, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化导出数据失败: %w", err)
	}
	encoded = append(encoded, '\n')
	dest := filepath.Join(out, bundle.Slug+".json")
	if err := os.WriteFile(dest, encoded, 0o644); err != nil {
		return fmt.Errorf("写入导出文件失败: %w", err)
	}
	if stdout != nil {
		_, _ = fmt.Fprintf(stdout, "已导出精选应用: slug=%s engine=%s -> %s\n", bundle.Slug, bundle.Engine, dest)
	}
	return nil
}

func decodeFlexibleJSONField(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return "", err
		}
		return s, nil
	}
	if !json.Valid(trimmed) {
		return "", errors.New("非法 JSON 字段")
	}
	return string(trimmed), nil
}

func parseShowcaseBundleFile(raw []byte) (sqlitestore.ShowcaseBundle, error) {
	var wire struct {
		Slug          string          `json:"slug"`
		Name          string          `json:"name"`
		PublishedName string          `json:"published_name"`
		Engine        string          `json:"engine"`
		SpecJSON      json.RawMessage `json:"spec_json"`
		Code          string          `json:"code"`
		FilesJSON     json.RawMessage `json:"files_json"`
		SeedJSON      json.RawMessage `json:"seed_json"`
		ScreenshotB64 string          `json:"screenshot_png_base64"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return sqlitestore.ShowcaseBundle{}, err
	}
	specJSON, err := decodeFlexibleJSONField(wire.SpecJSON)
	if err != nil {
		return sqlitestore.ShowcaseBundle{}, fmt.Errorf("spec_json 无效: %w", err)
	}
	filesJSON, err := decodeFlexibleJSONField(wire.FilesJSON)
	if err != nil {
		return sqlitestore.ShowcaseBundle{}, fmt.Errorf("files_json 无效: %w", err)
	}
	seedJSON, err := decodeFlexibleJSONField(wire.SeedJSON)
	if err != nil {
		return sqlitestore.ShowcaseBundle{}, fmt.Errorf("seed_json 无效: %w", err)
	}
	return sqlitestore.ShowcaseBundle{
		Slug:          wire.Slug,
		Name:          wire.Name,
		PublishedName: wire.PublishedName,
		Engine:        wire.Engine,
		SpecJSON:      specJSON,
		Code:          wire.Code,
		FilesJSON:     filesJSON,
		SeedJSON:      seedJSON,
		ScreenshotB64: wire.ScreenshotB64,
	}, nil
}

func runShowcaseImport(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("showcase import", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	data := fs.String("data", "./data/appkitchen.db", "SQLite 数据文件")
	fromDir := fs.String("from", "", "包含 *.json 导出文件的目录路径")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("showcase import 不接受位置参数")
	}
	from := strings.TrimSpace(*fromDir)
	if from == "" {
		return errors.New("缺少 --from 参数")
	}

	entries, err := os.ReadDir(from)
	if err != nil {
		return fmt.Errorf("读取目录 %s 失败: %w", from, err)
	}
	var files []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if strings.HasSuffix(strings.ToLower(entry.Name()), ".json") {
			files = append(files, entry.Name())
		}
	}
	sort.Strings(files)
	if len(files) == 0 {
		return fmt.Errorf("目录 %s 中未找到任何 .json 文件", from)
	}

	if *data != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(*data), 0o700); err != nil {
			return err
		}
	}
	db, err := sqlitestore.Open(*data)
	if err != nil {
		return fmt.Errorf("打开 SQLite: %w", err)
	}
	defer db.Close()

	for i, name := range files {
		fullPath := filepath.Join(from, name)
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			return fmt.Errorf("读取 %s 失败: %w", fullPath, err)
		}
		bundle, err := parseShowcaseBundleFile(raw)
		if err != nil {
			return fmt.Errorf("解析 %s 失败: %w", fullPath, err)
		}
		rank := i + 1
		projectID, versionN, seeded, err := db.ImportShowcaseBundle(bundle, rank)
		if err != nil {
			return fmt.Errorf("导入 %s (slug=%s) 失败: %w", name, bundle.Slug, err)
		}
		if stdout != nil {
			_, _ = fmt.Fprintf(stdout, "已导入精选应用: file=%s slug=%s project_id=%s version=v%d rank=%d seeded=%d\n",
				name, bundle.Slug, projectID, versionN, rank, seeded)
		}
	}
	return nil
}
