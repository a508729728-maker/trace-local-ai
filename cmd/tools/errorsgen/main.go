// errorsgen 从 internal/errors/codes.go（错误码单一真源）生成前端 TS 码表，
// 避免前端手工抄写码值造成漂移。
//
// 用法（在模块根目录执行，即 github.com/a508729728-maker/trace-local-ai/）：
//
//	go run ./cmd/tools/errorsgen           # 生成/更新 frontend/src/generated/errorCodes.ts
//	go run ./cmd/tools/errorsgen -check    # 仅校验生成物是否为最新（打包前置检查，过期则退出码 1）
//
// 也可通过 go generate 触发：go generate ./internal/errors/...
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/a508729728-maker/trace-local-ai/internal/errors/codegen"
)

func main() {
	in := flag.String("in", "internal/errors/codes.go", "错误码真源文件路径（相对模块根目录）")
	out := flag.String("out", "frontend/src/generated/errorCodes.ts", "生成的 TS 码表输出路径（相对模块根目录）")
	check := flag.Bool("check", false, "仅校验生成物是否为最新，不写文件（过期则退出码 1）")
	flag.Parse()

	spec, err := codegen.Parse(*in)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[errorsgen] "+err.Error())
		os.Exit(1)
	}
	if spec.Version == "" {
		fmt.Fprintf(os.Stderr, "[errorsgen] 真源文件 %s 中未找到 %s 常量\n", *in, codegen.VersionConstName)
		os.Exit(1)
	}

	if *check {
		current, err := os.ReadFile(*out)
		if err != nil {
			fmt.Fprintf(os.Stderr, "[errorsgen] 读取生成物 %s 失败: %v\n请先执行：go run ./cmd/tools/errorsgen\n", *out, err)
			os.Exit(1)
		}
		if string(current) != codegen.RenderTS(spec) {
			fmt.Fprintf(os.Stderr, "[errorsgen] 码表已过期：%s 与真源 %s 不一致\n请先执行：go run ./cmd/tools/errorsgen\n", *out, *in)
			os.Exit(1)
		}
		fmt.Printf("[errorsgen] 码表校验通过（契约版本 %s，共 %d 个码）\n", spec.Version, len(spec.Codes))
		return
	}

	changed, err := codegen.Write(spec, *out)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[errorsgen] "+err.Error())
		os.Exit(1)
	}
	if changed {
		fmt.Printf("[errorsgen] 已生成 %s（契约版本 %s，共 %d 个码）\n", *out, spec.Version, len(spec.Codes))
	} else {
		fmt.Printf("[errorsgen] %s 已是最新（契约版本 %s，共 %d 个码）\n", *out, spec.Version, len(spec.Codes))
	}
}
