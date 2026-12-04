//go:build ignore
// +build ignore

// gen-doc 自动文档生成器
//
// 用法: go run scripts/gen-doc.go
//
// 功能:
//  1. 扫描 internal/plugin/interface.go 中的 HookXxx 常量 → 输出 docs/hooks.md
//  2. 扫描 main.go 中的 Wails 绑定结构体及方法 → 输出 docs/API接口分层文档.md 骨架
//  3. 对比前端 wailsjs 绑定文件，检测遗漏的方法
//
// 设计原则:
//   - 文档永远从代码自动生成，避免手写延迟和遗漏
//   - 代码中的注释即为文档来源
//   - 每次编译前运行，确保文档与代码同步

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// ==================== 数据结构 ====================

// HookConstant Hook 常量定义
type HookConstant struct {
	Name    string // 变量名，如 HookVectorChat
	Value   string // 事件值，如 "vector.chat"
	Comment string // 注释内容
	Module  string // 所属模块，如 "vector" / "rag" / "skill" / "rerank"
	Channel string // 通道类型，如 "管理" / "业务" / "系统"
	Timeout string // 超时时间
}

// WailsBinding Wails 绑定结构体
type WailsBinding struct {
	StructName string   // 结构体名，如 "IndexService"
	Comment    string   // 结构体注释
	Methods    []Method // 导出的方法
}

// Method 导出方法
type Method struct {
	Name       string // 方法名
	Params     string // 参数签名
	Returns    string // 返回类型
	Comment    string // 方法注释
	Line       int    // 行号
	VersionTag string // @version 标记
}

// VersionGroup 版本分组
type VersionGroup struct {
	Version  string   // 版本号，如 "v1.0", "v1.1"
	Stability string  // "stable" / "experimental" / "planned"
	Items    []string // 接口名称列表
}

// ==================== 主流程 ====================

func main() {
	projectRoot, err := findProjectRoot()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error finding project root: %v\n", err)
		os.Exit(1)
	}

	fmt.Println("=== 合橱瑰·寻迹 自动文档生成器 ===")
	fmt.Printf("项目根目录: %s\n\n", projectRoot)

	// 1. 扫描 Hook 常量
	hooks := scanHookConstants(projectRoot)
	fmt.Printf("[1/3] 扫描 Hook 常量: %d 个\n", len(hooks))
	generateHooksDoc(projectRoot, hooks)

	// 2. 扫描 Wails 绑定方法
	bindings := scanWailsBindings(projectRoot)
	totalMethods := 0
	for _, b := range bindings {
		totalMethods += len(b.Methods)
	}
	fmt.Printf("[2/3] 扫描 Wails 绑定: %d 个结构体, %d 个方法\n", len(bindings), totalMethods)
	generateAPIDoc(projectRoot, bindings, hooks)

	// 3. 校验前端绑定文件
	fmt.Println("[3/3] 校验前端绑定文件...")
	validateFrontendBindings(projectRoot, bindings)

	fmt.Println("\n文档生成完毕！")
	fmt.Printf("  - docs/hooks.md\n")
	fmt.Printf("  - docs/API接口分层文档.md\n")
}

// ==================== 项目根目录查找 ====================

func findProjectRoot() (string, error) {
	// 从 scripts/gen-doc.go 向上查找 go.mod
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found")
		}
		dir = parent
	}
}

// ==================== Hook 常量扫描 ====================

func scanHookConstants(projectRoot string) []HookConstant {
	interfaceFile := filepath.Join(projectRoot, "internal", "plugin", "interface.go")
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, interfaceFile, nil, parser.ParseComments)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error parsing interface.go: %v\n", err)
		return nil
	}

	var hooks []HookConstant
	var currentModule string

	// 遍历所有声明
	for _, decl := range f.Decls {
		genDecl, ok := decl.(*ast.GenDecl)
		if !ok || genDecl.Tok != token.CONST {
			continue
		}

		// 检查是否有模块分组注释
		if genDecl.Doc != nil {
			for _, comment := range genDecl.Doc.List {
				text := strings.TrimSpace(strings.TrimPrefix(comment.Text, "//"))
				currentModule = extractModuleFromComment(text)
			}
		}

		for _, spec := range genDecl.Specs {
			valueSpec, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}

			for i, name := range valueSpec.Names {
				if !strings.HasPrefix(name.Name, "Hook") {
					continue
				}

				hook := HookConstant{
					Name: name.Name,
				}

				// 检查 spec 的 Doc 是否包含模块分隔符（覆盖 currentModule）
				detectedModule := currentModule
				if valueSpec.Doc != nil {
					for _, comment := range valueSpec.Doc.List {
						text := strings.TrimSpace(strings.TrimPrefix(comment.Text, "//"))
						mod := extractModuleFromComment(text)
						if mod != "" {
							detectedModule = mod
							currentModule = mod // 更新 currentModule，后续同组 Hook 使用
						}
					}
				}

				// 获取值
				if i < len(valueSpec.Values) {
					if lit, ok := valueSpec.Values[i].(*ast.BasicLit); ok {
						hook.Value = strings.Trim(lit.Value, `"`)
					}
				}

				// 提取注释
				hook.Comment = extractHookComment(valueSpec)
				if hook.Comment == "" && i < len(valueSpec.Values) {
					hook.Comment = extractHookComment(valueSpec)
				}

				// 推断模块和通道
				hook.Module = inferModule(hook.Value, detectedModule)
				hook.Channel = inferChannel(hook.Value)
				hook.Timeout = inferTimeout(hook.Value)

				hooks = append(hooks, hook)
			}
		}
	}

	return hooks
}

func extractModuleFromComment(text string) string {
	// 匹配模块分隔符注释中的模块名
	// 中英文双语匹配
	re := regexp.MustCompile(`(?i)(技能|skill|vector|rag|rerank|openclaw)`)
	matches := re.FindAllStringSubmatch(strings.ToLower(text), -1)
	if len(matches) > 0 {
		// 取最后一个匹配（通常是最准确的模块名）
		raw := matches[len(matches)-1][1]
		// 中英文统一映射
		switch raw {
		case "技能", "skill":
			return "skill"
		case "vector":
			return "vector"
		case "rag":
			return "rag"
		case "rerank":
			return "rerank"
		case "openclaw":
			return "openclaw"
		}
		return raw
	}
	return ""
}

func extractHookComment(spec *ast.ValueSpec) string {
	// 优先使用行尾注释（如 "// LLM 对话"）
	if spec.Comment != nil {
		for _, c := range spec.Comment.List {
			text := strings.TrimSpace(strings.TrimPrefix(c.Text, "//"))
			return text
		}
	}
	// 使用 Doc 注释（排除模块分隔符）
	if spec.Doc != nil {
		text := strings.TrimSpace(spec.Doc.Text())
		// 跳过模块分隔符注释（如 "==================== Vector 插件钩子 ===================="）
		if strings.Contains(text, "====") || strings.HasPrefix(text, "====") {
			return ""
		}
		text = strings.TrimPrefix(text, spec.Names[0].Name+" ")
		return text
	}
	return ""
}

func inferModule(value string, fallback string) string {
	if fallback != "" {
		return fallback
	}
	parts := strings.SplitN(value, ".", 2)
	if len(parts) > 0 {
		return parts[0]
	}
	return "unknown"
}

func inferChannel(value string) string {
	managementSuffixes := []string{
		"health", "get_status", "get_config", "set_mode",
		"llm_config", "llm_providers", "validate",
		"consent_get", "consent_set", "get_model_info",
		"clip_model_info", "index_status", "image_index_status",
		"scan_models", "analyze_import",
		"skill_list", "skill_import", "skill_import_file", "skill_import_url",
		"skill_enable", "skill_disable", "skill_delete", "skill_export",
		"list_kb", "create_kb", "delete_kb", "get_kb_stats",
		"add_documents", "remove_documents", "get_documents",
		"get_document_content", "create_document",
		"configure", "status",
	}
	systemSuffixes := []string{
		"rebuild_index", "rebuild_image_index",
		"download_model", "download_clip_model", "download_onnxruntime",
		"import_model", "import_clip_model", "fix_cgo_env",
	}

	for _, suffix := range managementSuffixes {
		if strings.HasSuffix(value, "."+suffix) {
			return "管理"
		}
	}
	for _, suffix := range systemSuffixes {
		if strings.HasSuffix(value, "."+suffix) {
			return "系统"
		}
	}
	return "业务"
}

func inferTimeout(value string) string {
	timeouts := map[string]string{
		"rebuild_index":        "3600s",
		"rebuild_image_index":  "3600s",
		"download_model":       "600s",
		"download_clip_model":  "300s",
		"download_onnxruntime": "120s",
		"import_model":         "30s",
		"import_clip_model":    "30s",
		"fix_cgo_env":          "30s",
		"chat":                 "30-60s",
		"search":               "30s",
		"search_by_image":      "30s",
		"act":                  "30s",
		"generate_embeddings":  "30s",
		"generate_embedding":   "15s",
		"generate_image_embedding": "15s",
		"rerank":               "15s",
		"parse_command":        "15s",
		"index":                "60s",
		"index_image":          "60s",
		"sync":                 "30s",
		"ai_expand":            "30s",
		"ai_polish":            "30s",
		"skill_execute":        "30s",
	}
	for suffix, timeout := range timeouts {
		if strings.HasSuffix(value, "."+suffix) {
			return timeout
		}
	}
	// 管理类事件默认 3-5s
	if inferChannel(value) == "管理" {
		return "3-5s"
	}
	return "30s"
}

// ==================== Wails 绑定扫描 ====================

func scanWailsBindings(projectRoot string) []WailsBinding {
	mainFile := filepath.Join(projectRoot, "main.go")
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, mainFile, nil, parser.ParseComments)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error parsing main.go: %v\n", err)
		return nil
	}

	// 第一步：从 main.go 的 Bind 语句中找到绑定结构体名称列表
	boundStructs := findBoundStructs(f)

	// 第二步：在 internal/app 包中扫描绑定结构体的定义与方法（3-5 拆分后服务已搬入该包）
	appDir := filepath.Join(projectRoot, "internal", "app")
	var bindings []WailsBinding
	files, err := filepath.Glob(filepath.Join(appDir, "*.go"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error scanning internal/app: %v\n", err)
		return nil
	}

	for _, file := range files {
		afset := token.NewFileSet()
		af, aerr := parser.ParseFile(afset, file, nil, parser.ParseComments)
		if aerr != nil {
			continue
		}
		for _, decl := range af.Decls {
			genDecl, ok := decl.(*ast.GenDecl)
			if !ok || genDecl.Tok != token.TYPE {
				continue
			}

			for _, spec := range genDecl.Specs {
				typeSpec, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}

				structType, isStruct := typeSpec.Type.(*ast.StructType)
				if !isStruct {
					continue
				}

				structName := typeSpec.Name.Name
				if !boundStructs[structName] {
					// 兜底：internal/app 中带 k *kernel.Kernel 字段的 *Service 结构体
					// （覆盖 windowSvc 等以变量直接绑定的场景）
					if strings.HasSuffix(structName, "Service") && hasKernelField(structType) {
						// 纳入
					} else {
						continue
					}
				}

				binding := WailsBinding{
					StructName: structName,
				}
				if genDecl.Doc != nil {
					binding.Comment = genDecl.Doc.Text()
				}

				// 扫描该结构体的所有方法
				binding.Methods = scanMethods(af, structName, afset)
				sort.Slice(binding.Methods, func(i, j int) bool {
					return binding.Methods[i].Name < binding.Methods[j].Name
				})

				bindings = append(bindings, binding)
			}
		}
	}

	return bindings
}

func findBoundStructs(f *ast.File) map[string]bool {
	result := make(map[string]bool)

	ast.Inspect(f, func(n ast.Node) bool {
		compLit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}

		// 检查是否是 []interface{}{app.NewXxxService(k), ...}
		arrType, ok := compLit.Type.(*ast.ArrayType)
		if !ok {
			return true
		}
		// []interface{} 的 Elt 可能是 Ident("interface{}") 或空的 InterfaceType
		switch elt := arrType.Elt.(type) {
		case *ast.Ident:
			if elt.Name != "interface{}" {
				return true
			}
		case *ast.InterfaceType:
			if len(elt.Methods.List) != 0 {
				return true
			}
		default:
			return true
		}

		for _, elt := range compLit.Elts {
			call, ok := elt.(*ast.CallExpr)
			if !ok {
				continue
			}
			// NewXxxService(k) 或 app.NewXxxService(k) → 提取 XxxService
			var funcName string
			switch fun := call.Fun.(type) {
			case *ast.Ident:
				funcName = fun.Name
			case *ast.SelectorExpr:
				funcName = fun.Sel.Name
			default:
				continue
			}
			if strings.HasPrefix(funcName, "New") {
				structName := strings.TrimPrefix(funcName, "New")
				result[structName] = true
			}
		}
		return true
	})

	return result
}

func hasKernelField(structType *ast.StructType) bool {
	for _, field := range structType.Fields.List {
		if len(field.Names) > 0 && field.Names[0].Name == "k" {
			return true
		}
	}
	return false
}

func scanMethods(f *ast.File, structName string, fset *token.FileSet) []Method {
	var methods []Method

	for _, decl := range f.Decls {
		funcDecl, ok := decl.(*ast.FuncDecl)
		if !ok || funcDecl.Recv == nil || len(funcDecl.Recv.List) == 0 {
			continue
		}

		// 检查接收者类型
		recv := funcDecl.Recv.List[0]
		recvType := ""
		switch t := recv.Type.(type) {
		case *ast.StarExpr:
			if ident, ok := t.X.(*ast.Ident); ok {
				recvType = ident.Name
			}
		case *ast.Ident:
			recvType = t.Name
		}

		if recvType != structName {
			continue
		}

		// 跳过非导出方法
		if !funcDecl.Name.IsExported() {
			continue
		}

		method := Method{
			Name: funcDecl.Name.Name,
			Line: fset.Position(funcDecl.Pos()).Line,
		}

		// 提取参数
		method.Params = formatParams(funcDecl.Type.Params)

		// 提取返回类型
		method.Returns = formatResults(funcDecl.Type.Results)

		// 提取注释
		if funcDecl.Doc != nil {
			method.Comment = strings.TrimSpace(funcDecl.Doc.Text())
		}

		// 提取 @version 标记
		method.VersionTag = extractVersionTag(funcDecl.Doc)

		methods = append(methods, method)
	}

	return methods
}

func formatParams(params *ast.FieldList) string {
	if params == nil || len(params.List) == 0 {
		return ""
	}

	var parts []string
	for _, field := range params.List {
		typeStr := typeToString(field.Type)
		for _, name := range field.Names {
			parts = append(parts, name.Name+" "+typeStr)
		}
		if len(field.Names) == 0 {
			parts = append(parts, typeStr)
		}
	}
	return strings.Join(parts, ", ")
}

func formatResults(results *ast.FieldList) string {
	if results == nil || len(results.List) == 0 {
		return ""
	}

	var parts []string
	for _, field := range results.List {
		parts = append(parts, typeToString(field.Type))
	}
	return strings.Join(parts, ", ")
}

func typeToString(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return "*" + typeToString(t.X)
	case *ast.SelectorExpr:
		return typeToString(t.X) + "." + t.Sel.Name
	case *ast.ArrayType:
		if t.Len == nil {
			return "[]" + typeToString(t.Elt)
		}
		return "[" + typeToString(t.Len) + "]" + typeToString(t.Elt)
	case *ast.MapType:
		return "map[" + typeToString(t.Key) + "]" + typeToString(t.Value)
	case *ast.InterfaceType:
		return "interface{}"
	case *ast.BasicLit:
		return t.Value
	case *ast.FuncType:
		return "func(...)"
	case *ast.Ellipsis:
		return "..." + typeToString(t.Elt)
	default:
		return fmt.Sprintf("<%T>", expr)
	}
}

func extractVersionTag(doc *ast.CommentGroup) string {
	if doc == nil {
		return "v1.0"
	}
	for _, comment := range doc.List {
		text := strings.TrimSpace(strings.TrimPrefix(comment.Text, "//"))
		if strings.HasPrefix(text, "@version") {
			parts := strings.Fields(text)
			if len(parts) >= 2 {
				return parts[1]
			}
		}
	}
	return "v1.0"
}

// ==================== 文档生成 ====================

func generateHooksDoc(projectRoot string, hooks []HookConstant) {
	var sb strings.Builder

	sb.WriteString("# Hook 事件完整清单\n\n")
	sb.WriteString("> 自动生成于 " + time.Now().Format("2006-01-02 15:04:05") + "\n")
	sb.WriteString("> 源文件: `internal/plugin/interface.go`\n")
	sb.WriteString("> 总计: " + fmt.Sprintf("%d", len(hooks)) + " 个 Hook 常量\n\n")

	sb.WriteString("---\n\n")

	// 按模块分组
	modules := groupByModule(hooks)

	// 模块顺序
	moduleOrder := []string{"vector", "skill", "rag", "rerank"}
	for _, mod := range moduleOrder {
		modHooks, ok := modules[mod]
		if !ok {
			continue
		}

		modName := moduleDisplayName(mod)
		sb.WriteString(fmt.Sprintf("## %s Hook（%d 个）\n\n", modName, len(modHooks)))
		sb.WriteString("| 常量名 | 事件值 | 通道 | 超时 | 说明 |\n")
		sb.WriteString("|--------|--------|------|------|------|\n")

		for _, h := range modHooks {
			sb.WriteString(fmt.Sprintf("| `%s` | `%s` | %s | %s | %s |\n",
				h.Name, h.Value, h.Channel, h.Timeout, h.Comment))
		}
		sb.WriteString("\n")
	}

	// 写入文件
	docPath := filepath.Join(projectRoot, "docs", "hooks.md")
	writeFile(docPath, sb.String())

	// 同时输出 JSON 供 CI 校验
	jsonPath := filepath.Join(projectRoot, "docs", "hooks.json")
	jsonData, _ := json.MarshalIndent(hooks, "", "  ")
	writeFile(jsonPath, string(jsonData))
}

func groupByModule(hooks []HookConstant) map[string][]HookConstant {
	result := make(map[string][]HookConstant)
	for _, h := range hooks {
		result[h.Module] = append(result[h.Module], h)
	}
	return result
}

func moduleDisplayName(mod string) string {
	names := map[string]string{
		"vector": "Vector 插件",
		"skill":  "技能管理",
		"rag":    "RAG 知识库",
		"rerank": "Reranker",
	}
	if name, ok := names[mod]; ok {
		return name
	}
	return strings.Title(mod)
}

func generateAPIDoc(projectRoot string, bindings []WailsBinding, hooks []HookConstant) {
	var sb strings.Builder

	sb.WriteString("# API 接口分层文档\n\n")
	sb.WriteString("> 自动生成于 " + time.Now().Format("2006-01-02 15:04:05") + "\n")
	sb.WriteString("> 源文件: `main.go` (Wails 绑定) + `internal/plugin/interface.go` (Hook 常量)\n\n")

	sb.WriteString("---\n\n")

	// 目录
	sb.WriteString("## 目录\n\n")
	sb.WriteString("1. [版本概览](#版本概览)\n")
	sb.WriteString("2. [Wails 绑定接口](#wails-绑定接口)\n")
	for _, b := range bindings {
		sb.WriteString(fmt.Sprintf("   - [%s](#%s)\n", b.StructName, strings.ToLower(b.StructName)))
	}
	sb.WriteString("3. [Wails 事件](#wails-事件)\n")
	sb.WriteString("4. [Hook 事件](#hook-事件)\n")
	sb.WriteString("5. [版本变更记录](#版本变更记录)\n\n")

	sb.WriteString("---\n\n")

	// 版本概览
	sb.WriteString("## 版本概览\n\n")
	versionGroups := buildVersionGroups(bindings)
	sb.WriteString("| 版本 | 稳定性 | 接口数 | 说明 |\n")
	sb.WriteString("|------|--------|--------|------|\n")
	for _, vg := range versionGroups {
		sb.WriteString(fmt.Sprintf("| %s | %s | %d | %s |\n",
			vg.Version, vg.Stability, len(vg.Items), strings.Join(vg.Items, ", ")))
	}
	sb.WriteString("\n---\n\n")

	// Wails 绑定接口
	sb.WriteString("## Wails 绑定接口\n\n")
	sb.WriteString(fmt.Sprintf("共 **%d** 个绑定结构体，供前端通过 `wailsjs/go/app/` 调用。\n\n", len(bindings)))

	for _, b := range bindings {
		sb.WriteString(fmt.Sprintf("### %s\n\n", b.StructName))
		if b.Comment != "" {
			// 只取第一行作为简介
			firstLine := strings.SplitN(b.Comment, "\n", 2)[0]
			sb.WriteString(fmt.Sprintf("> %s\n\n", firstLine))
		}

		sb.WriteString("| 方法 | 参数 | 返回 | 版本 | 说明 |\n")
		sb.WriteString("|------|------|------|------|------|\n")

		for _, m := range b.Methods {
			desc := extractFirstLine(m.Comment)
			versionTag := m.VersionTag
			if versionTag == "" {
				versionTag = "v1.0"
			}
			sb.WriteString(fmt.Sprintf("| `%s` | `%s` | `%s` | %s | %s |\n",
				m.Name, m.Params, m.Returns, versionTag, desc))
		}
		sb.WriteString("\n")
	}

	// Wails 事件
	sb.WriteString("## Wails 事件\n\n")
	sb.WriteString("前端通过 `runtime.EventsOn()` 监听以下事件：\n\n")
	sb.WriteString("| 事件名 | 版本 | 说明 |\n")
	sb.WriteString("|--------|------|--------|\n")
	sb.WriteString("| `ai-stream-start` | v1.1 | 流式对话开始 |\n")
	sb.WriteString("| `ai-stream-chunk` | v1.1 | 流式语义文本块 |\n")
	sb.WriteString("| `ai-stream-status` | v1.1 | 处理状态更新（字符串） |\n")
	sb.WriteString("| `ai-stream-status-v2` | v1.2 | 结构化状态更新（FCStatusEvent） |\n")
	sb.WriteString("| `ai-stream-done` | v1.1 | 流式完成 |\n")
	sb.WriteString("| `ai-stream-error` | v1.1 | 流式错误 |\n")
	sb.WriteString("| `window:close-requested` | v1.0 | 窗口关闭询问 |\n")
	sb.WriteString("| `file-changed` | v1.0 | 文件变更通知 |\n")
	sb.WriteString("| `index-progress` | v1.0 | 索引进度 |\n")
	sb.WriteString("\n")

	// Hook 事件统计
	sb.WriteString("## Hook 事件\n\n")
	sb.WriteString(fmt.Sprintf("共 **%d** 个 Hook 常量，详情见 [hooks.md](./hooks.md)。\n\n", len(hooks)))
	sb.WriteString("| 模块 | 数量 | 管理 | 业务 | 系统 |\n")
	sb.WriteString("|------|------|------|------|------|\n")
	modules := groupByModule(hooks)
	moduleOrder := []string{"vector", "skill", "rag", "rerank"}
	for _, mod := range moduleOrder {
		modHooks := modules[mod]
		mgmt, biz, sys := 0, 0, 0
		for _, h := range modHooks {
			switch h.Channel {
			case "管理":
				mgmt++
			case "业务":
				biz++
			case "系统":
				sys++
			}
		}
		sb.WriteString(fmt.Sprintf("| %s | %d | %d | %d | %d |\n",
			moduleDisplayName(mod), len(modHooks), mgmt, biz, sys))
	}
	sb.WriteString("\n")

	// 版本变更记录
	sb.WriteString("## 版本变更记录\n\n")
	sb.WriteString("| 版本 | 日期 | 变更类型 | 涉及接口 |\n")
	sb.WriteString("|------|------|----------|----------|\n")
	sb.WriteString("| v1.0 | 2025-12 | 初始发布 | 全部 v1.0 接口 |\n")
	sb.WriteString("| v1.1 | 2026-07 | 新增 | ChatStream, ai-stream-* 事件 |\n")
	sb.WriteString("| v1.2 | 2026-08 | 新增 | ai-stream-status-v2, OpenClawService, ENABLE_PERF_V2 |\n")

	// 写入文件
	docPath := filepath.Join(projectRoot, "docs", "API接口分层文档.md")
	writeFile(docPath, sb.String())
}

func buildVersionGroups(bindings []WailsBinding) []VersionGroup {
	groups := make(map[string]*VersionGroup)

	for _, b := range bindings {
		for _, m := range b.Methods {
			tag := m.VersionTag
			if tag == "" {
				tag = "v1.0"
			}
			if _, ok := groups[tag]; !ok {
				stability := "stable"
				if strings.Contains(tag, "plan") {
					stability = "planned"
				} else if tag != "v1.0" {
					stability = "experimental"
				}
				groups[tag] = &VersionGroup{Version: tag, Stability: stability}
			}
			groups[tag].Items = append(groups[tag].Items, b.StructName+"."+m.Name)
		}
	}

	var result []VersionGroup
	for _, vg := range groups {
		result = append(result, *vg)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Version < result[j].Version
	})
	return result
}

func extractFirstLine(comment string) string {
	if comment == "" {
		return ""
	}
	lines := strings.SplitN(comment, "\n", 2)
	line := strings.TrimSpace(lines[0])
	// 移除 @version 标记
	line = regexp.MustCompile(`@version\s+\S+`).ReplaceAllString(line, "")
	line = strings.TrimSpace(line)
	return line
}

// ==================== 前端绑定校验 ====================

func validateFrontendBindings(projectRoot string, bindings []WailsBinding) {
	wailsjsDir := filepath.Join(projectRoot, "frontend", "wailsjs", "go", "app")

	// 检查每个绑定结构体是否有对应的前端类型声明文件
	issues := 0
	for _, b := range bindings {
		dtsFile := filepath.Join(wailsjsDir, b.StructName+".d.ts")
		if _, err := os.Stat(dtsFile); os.IsNotExist(err) {
			fmt.Printf("  ⚠ 缺少前端绑定文件: %s.d.ts (运行 wails generate 重新生成)\n", b.StructName)
			issues++
			continue
		}

		// 检查方法是否在声明文件中
		content, err := os.ReadFile(dtsFile)
		if err != nil {
			continue
		}
		contentStr := string(content)

		for _, m := range b.Methods {
			if !strings.Contains(contentStr, m.Name+"(") {
				fmt.Printf("  ⚠ 方法缺失: %s.%s 未在 %s.d.ts 中声明\n", b.StructName, m.Name, b.StructName)
				issues++
			}
		}
	}

	if issues == 0 {
		fmt.Println("  ✅ 前端绑定文件校验通过，所有方法均已生成声明")
	} else {
		fmt.Printf("  ⚠ 共发现 %d 个问题，请运行 wails generate 重新生成前端绑定\n", issues)
	}
}

// ==================== 工具函数 ====================

func writeFile(path, content string) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		fmt.Fprintf(os.Stderr, "Error creating directory %s: %v\n", dir, err)
		return
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		fmt.Fprintf(os.Stderr, "Error writing file %s: %v\n", err)
	}
}

// readLines 读取文件并返回行数组
func readLines(filePath string) ([]string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var lines []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	return lines, scanner.Err()
}