package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"appkitchen/store/sqlitestore"
)

const (
	adminMinPasswordRunes = 8
	adminMaxPasswordBytes = 128
	adminMaxNameRunes     = 40
)

func runAdminCLI(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("用法: appkitchen-server admin <create|promote> [flags]")
	}
	switch args[0] {
	case "create":
		return runAdminCreate(args[1:], stdin, stdout)
	case "promote":
		return runAdminPromote(args[1:], stdout)
	case "-h", "--help", "help":
		_, _ = fmt.Fprintln(stdout, "用法:")
		_, _ = fmt.Fprintln(stdout, "  appkitchen-server admin create --data ./data/appkitchen.db --email <email> --name <name> [--password-stdin|--password <pwd>]")
		_, _ = fmt.Fprintln(stdout, "  appkitchen-server admin promote --data ./data/appkitchen.db --email <email>")
		return nil
	default:
		return fmt.Errorf("未知的 admin 子命令 %q（支持 create、promote）", args[0])
	}
}

func runAdminCreate(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("admin create", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	data := fs.String("data", "./data/appkitchen.db", "SQLite 数据文件")
	emailFlag := fs.String("email", "", "管理员邮箱")
	nameFlag := fs.String("name", "", "管理员昵称")
	passwordFlag := fs.String("password", "", "管理员密码（脚本/测试用）")
	passwordStdin := fs.Bool("password-stdin", false, "从标准输入读取密码")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("admin create 不接受位置参数")
	}

	email := strings.ToLower(strings.TrimSpace(*emailFlag))
	if !validAdminEmail(email) {
		return errors.New("请输入有效的管理员邮箱地址")
	}
	name := strings.TrimSpace(*nameFlag)
	if name == "" {
		local, _, _ := strings.Cut(email, "@")
		name = truncateAdminRunes(local, adminMaxNameRunes)
	} else if utf8.RuneCountInString(name) > adminMaxNameRunes {
		return fmt.Errorf("昵称不能超过 %d 个字符", adminMaxNameRunes)
	}

	if *passwordStdin && *passwordFlag != "" {
		return errors.New("--password 与 --password-stdin 不能同时使用")
	}
	password := *passwordFlag
	if *passwordStdin || password == "" {
		if stdin == nil {
			return errors.New("缺少密码输入（请使用 --password-stdin 或 --password）")
		}
		line, err := readPasswordLine(stdin)
		if err != nil {
			return fmt.Errorf("读取密码失败: %w", err)
		}
		password = line
	}
	if utf8.RuneCountInString(password) < adminMinPasswordRunes {
		return fmt.Errorf("密码至少需要 %d 位字符", adminMinPasswordRunes)
	}
	if len(password) > adminMaxPasswordBytes {
		return fmt.Errorf("密码长度不能超过 %d 字节", adminMaxPasswordBytes)
	}

	if *data != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(*data), 0700); err != nil {
			return err
		}
	}
	db, err := sqlitestore.Open(*data)
	if err != nil {
		return fmt.Errorf("打开 SQLite: %w", err)
	}
	defer db.Close()

	hash, err := sqlitestore.HashPassword(password)
	if err != nil {
		return fmt.Errorf("密码哈希失败: %w", err)
	}
	user, err := db.CreateAdminUser(email, name, hash)
	if err != nil {
		return err
	}
	if stdout != nil {
		_, _ = fmt.Fprintf(stdout, "已创建管理员账号: id=%s email=%s name=%s role=%s\n", user.ID, user.Email, user.Name, user.Role)
	}
	return nil
}

func runAdminPromote(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("admin promote", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	data := fs.String("data", "./data/appkitchen.db", "SQLite 数据文件")
	emailFlag := fs.String("email", "", "要提升为管理员的用户邮箱")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("admin promote 不接受位置参数")
	}
	email := strings.ToLower(strings.TrimSpace(*emailFlag))
	if !validAdminEmail(email) {
		return errors.New("请输入有效的用户邮箱地址")
	}
	db, err := sqlitestore.Open(*data)
	if err != nil {
		return fmt.Errorf("打开 SQLite: %w", err)
	}
	defer db.Close()

	user, err := db.PromoteUserToAdmin(email)
	if err != nil {
		return err
	}
	if stdout != nil {
		_, _ = fmt.Fprintf(stdout, "已提升为管理员: id=%s email=%s role=%s\n", user.ID, user.Email, user.Role)
	}
	return nil
}

func readPasswordLine(r io.Reader) (string, error) {
	reader := bufio.NewReader(r)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func validAdminEmail(email string) bool {
	if len(email) < 3 || len(email) > 254 || strings.ContainsAny(email, " \t\r\n") {
		return false
	}
	local, domain, ok := strings.Cut(email, "@")
	if !ok || local == "" || len(local) > 64 || domain == "" || strings.Contains(domain, "@") {
		return false
	}
	dot := strings.IndexByte(domain, '.')
	if dot <= 0 || dot >= len(domain)-1 || strings.Contains(domain, "..") {
		return false
	}
	addr, err := mail.ParseAddress(email)
	return err == nil && strings.EqualFold(addr.Address, email)
}

func truncateAdminRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	n := 0
	for i := range s {
		if n == maxRunes {
			return s[:i]
		}
		n++
	}
	return s
}
