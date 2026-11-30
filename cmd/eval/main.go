package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"appkitchen/checker/chromecheck"
	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/artifact"
	"appkitchen/engine/bundle"
	"appkitchen/engine/llm"
	"appkitchen/httpapi"
	"appkitchen/store/memstore"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := runCLI(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runCLI(ctx context.Context, args []string) error {
	if len(args) < 1 {
		return errors.New("用法: eval validate [-dir eval/cases] | eval run [-cases c01,c03] [-repeat 1] [-out PATH] [-fake] [-engine vanilla|react]")
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	dir := flags.String("dir", "eval/cases", "评测用例目录")
	switch args[0] {
	case "validate":
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 {
			return errors.New("validate 不接受位置参数")
		}
		cases, err := loadCases(*dir, false, "")
		if err != nil {
			return err
		}
		fmt.Printf("校验通过，%d 个用例\n", len(cases))
		return nil
	case "run":
		selection := flags.String("cases", "", "逗号分隔的用例 ID 或编号")
		repeat := flags.Int("repeat", 1, "顺序运行完整用例集的次数")
		out := flags.String("out", filepath.Join("results", time.Now().Format("20060102-150405")), "输出目录")
		projectEngine := flags.String("engine", engine.EngineVanilla, "项目构建引擎 (vanilla 或 react)")
		fake := flags.Bool("fake", false, "使用内置脚本回复，不调用真实模型")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || *repeat < 1 {
			return errors.New("run 要求 repeat 大于零且不接受位置参数")
		}
		explicitDir := false
		flags.Visit(func(f *flag.Flag) {
			if f.Name == "dir" {
				explicitDir = true
			}
		})
		if !engine.ValidEngine(*projectEngine) {
			return engine.ErrInvalidEngine
		}
		var cases []evalCase
		var err error
		if *fake && !explicitDir && *projectEngine == engine.EngineReact {
			cases, err = filterCases([]evalCase{reactSmokeCase()}, *selection)
		} else {
			cases, err = loadCases(*dir, *fake && !explicitDir, *selection)
		}
		if err != nil {
			return err
		}
		var client llm.Client
		if !*fake {
			client, _, err = llm.FromEnv()
			if err != nil {
				return err
			}
		}
		return evaluate(ctx, cases, *repeat, *out, *fake, client, *projectEngine)
	default:
		return fmt.Errorf("未知命令 %s", args[0])
	}
}

func evaluate(ctx context.Context, cases []evalCase, repeats int, out string, fake bool, client llm.Client, projectEngine string) (err error) {
	var compiler bundle.Builder
	if projectEngine == engine.EngineReact {
		c, setupErr := bundle.NewCompiler("")
		if setupErr != nil {
			return setupErr
		}
		compiler = c
		defer func() { err = errors.Join(err, c.Close()) }()
	}
	if err := os.MkdirAll(out, 0755); err != nil {
		return err
	}
	prompts := agents.DefaultPrompts()
	registry := artifact.NewRegistry(compiler, prompts)
	db := memstore.NewDB()
	server := httptest.NewServer(httpapi.New(httpapi.Deps{DB: db}))
	defer server.Close()
	checker := chromecheck.New(server.URL, db, 1)
	defer checker.Close()
	var report strings.Builder
	fmt.Fprintf(&report, "# AppKitchen 评测\n\n构建引擎为 `%s`。\n\n", projectEngine)
	if fake {
		report.WriteString("使用预设回复与真实 Chrome 执行。\n\n")
	}
	report.WriteString("| 轮次 | 用例 | 第一轮金标 | 第二轮金标 | 二轮无回退 | 首版毫秒 | 路由符合预期 |\n")
	report.WriteString("| --- | --- | --- | --- | --- | ---: | --- |\n")
	allQualified := repeats >= 2 && len(cases) == 10 && !fake
	type batchStat struct{ firstPass, pass, regress, median int }
	batches := make([]batchStat, 0, repeats)
	var runErr error
	for i := 1; i <= repeats; i++ {
		var firstTimes []int
		t1, t2, regress := 0, 0, 0
		for _, c := range cases {
			if err := ctx.Err(); err != nil {
				return errors.Join(runErr, err)
			}
			caseDir := out
			if repeats > 1 {
				caseDir = filepath.Join(out, fmt.Sprintf("repeat-%d", i))
			}
			caseDir = filepath.Join(caseDir, c.ID)
			activeClient := client
			if fake {
				if projectEngine == engine.EngineReact {
					activeClient = fakeReactScript(c)
				} else {
					activeClient = fakeScript(c)
				}
			}
			s, err := evaluateCase(ctx, c, caseDir, checker, activeClient, prompts, registry, projectEngine)
			if err != nil {
				err = fmt.Errorf("repeat %d %s: %w", i, c.ID, err)
				fmt.Fprintln(os.Stderr, err)
				runErr = errors.Join(runErr, err)
			}
			if s.T1Pass {
				t1++
			}
			if s.T2GoldenPass {
				t2++
			}
			if s.NoRegress {
				regress++
			}
			if s.FirstVersionMS != nil {
				firstTimes = append(firstTimes, *s.FirstVersionMS)
			}
			first := "—"
			if s.FirstVersionMS != nil {
				first = fmt.Sprint(*s.FirstVersionMS)
			}
			fmt.Fprintf(&report, "| %d | %s | %t | %t | %t | %s | %t |\n", i, c.ID, s.T1Pass, s.T2GoldenPass, s.NoRegress, first, s.routesMatch())
		}
		sort.Ints(firstTimes)
		median := -1
		if len(firstTimes) > 0 {
			median = (firstTimes[(len(firstTimes)-1)/2] + firstTimes[len(firstTimes)/2]) / 2
		}
		batches = append(batches, batchStat{t1, t2, regress, median})
		allQualified = allQualified && t2 >= 8 && regress >= 8 && len(firstTimes) == len(cases) && median <= 90000
	}
	report.WriteString("\n")
	for i, b := range batches {
		fmt.Fprintf(&report, "- 第 %d 次完整用例集运行，第二轮金标 %d/%d，二轮无回退 %d/%d，首版耗时中位数 %d ms。\n",
			i+1, b.pass, len(cases), b.regress, len(cases), b.median)
	}
	switch {
	case fake:
		report.WriteString("\n本次为冒烟评测。\n")
		if projectEngine == engine.EngineReact {
			for i, b := range batches {
				if b.firstPass != len(cases) || b.pass != len(cases) || b.regress != len(cases) {
					runErr = errors.Join(runErr, fmt.Errorf("第 %d 次 React 冒烟评测未通过", i+1))
				}
			}
		}
	case repeats < 2 || len(cases) != 10:
		report.WriteString("\n达标判定需要 10 题的两次完整真实模型运行。\n")
	case allQualified:
		report.WriteString("\n达标。\n")
	default:
		report.WriteString("\n未达标。\n")
	}
	path := filepath.Join(out, "report.md")
	if err := os.WriteFile(path, []byte(report.String()), 0644); err != nil {
		return errors.Join(runErr, err)
	}
	fmt.Println(path)
	return runErr
}
