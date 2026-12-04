package pickup

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/a508729728-maker/trace-local-ai/internal/extract"
	"github.com/a508729728-maker/trace-local-ai/internal/plugin/doctypes"
)

// ==================== 笔记导入：文本 + 办公文档 + 文件夹 ====================
// 既有导入只支持 md/txt；这里统一为「单文件导入」一处实现，供文件导入与文件夹分块导入复用。
// 办公文档复用 vector/extract 的纯 Go 解析（pdf/docx/xlsx/pptx/doc/xls/ppt/rtf/wps/odt 等）。

// notesImportMaxOfficeBytes 办公文档单文件体积上限：超过直接拒绝，避免解析超大文件长时间占用。
// 变量便于单测下调（生产恒为 64MB）。
var notesImportMaxOfficeBytes int64 = 64 << 20

// notesImportFolderMaxFiles 文件夹单次扫描上限（变量便于单测下调）。
var notesImportFolderMaxFiles = 500

// notesImportTextExts 走编码识别/存档链路的纯文本扩展名。
var notesImportTextExts = map[string]bool{".md": true, ".markdown": true, ".txt": true}

// notesImportSkipDirs 文件夹导入时整体跳过的噪声目录（小写比较）。
var notesImportSkipDirs = map[string]bool{
	"node_modules": true, ".git": true, "__pycache__": true,
	".venv": true, "venv": true, "dist": true, "vendor": true,
}

// importFileResult 单文件导入结果，供汇总成前端返回体。
type importFileResult struct {
	ID        string
	Title     string
	Filename  string
	Encoding  string
	Confident bool
	Backup    string
}

// isImportableExt 是否属于可导入格式：文本集合 ∪ 办公文档注册表。
func isImportableExt(ext string) bool {
	ext = strings.ToLower(ext)
	return notesImportTextExts[ext] || doctypes.SupportsExtract(ext)
}

// importOneFileSafely 单文件导入，recover 兜底：某篇文档解析 panic 只记为该文件失败，不中断整批。
func (s *HostService) importOneFileSafely(st *NotesStore, p string) (res importFileResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("解析异常：%v", r)
		}
	}()
	return s.importOneFile(st, p)
}

// importOneFile 按扩展名分派：文本走编码识别 + 存档；办公文档走 extract 提取正文。
func (s *HostService) importOneFile(st *NotesStore, p string) (importFileResult, error) {
	name := filepath.Base(p)
	ext := strings.ToLower(filepath.Ext(p))
	switch {
	case notesImportTextExts[ext]:
		return s.importTextFile(st, p, name)
	case doctypes.SupportsExtract(ext):
		return s.importOfficeFile(st, p, name)
	default:
		return importFileResult{}, fmt.Errorf("不支持的导入格式：%s", ext)
	}
}

// importTextFile 文本导入：保留原有备份 / 转码 / 乱码逆转 / 原始字节存档链路。
func (s *HostService) importTextFile(st *NotesStore, p, name string) (importFileResult, error) {
	data, err := os.ReadFile(p)
	if err != nil {
		return importFileResult{}, fmt.Errorf("读取失败：%w", err)
	}
	// 先备份、再导入：超大文件在 notes/backups/ 留一份原样副本，
	// 即使解析/入库中途失败，原始文件也不会丢
	backup := ""
	if len(data) >= notesBackupMinBytes {
		if bp, berr := st.BackupImport(name, data); berr == nil {
			backup = bp
		} else if s.rt.Logger != nil {
			s.rt.Logger.Warnf("[Notes] backup import original failed: %s: %v", name, berr)
		}
	}
	// GBK/GB18030/Big5/UTF-16 等非 UTF-8 文件先按识别结果转码，避免整篇乱码
	content, enc, confident := DecodeTextFileEx(data)
	// 混编码文件（GBK 里粘进了 UTF-8 段落）任何单一编码都解不对，导入后再做一次片段逆转
	if fixed, n := DemojibakeText(content); n > 0 {
		content = fixed
		if s.rt.Logger != nil {
			s.rt.Logger.Infof("[Notes] demojibake %s: %d segments", name, n)
		}
	}
	title := importTitle(content, name)
	item, err := st.Create(title, content, "")
	if err != nil {
		return importFileResult{}, fmt.Errorf("写入笔记失败：%w", err)
	}
	// 原始字节存档：识别错了也能在软件内换编码重转，用户不必重新导入
	if err := st.ArchiveImport(item.ID, data, name, enc, confident); err != nil && s.rt.Logger != nil {
		s.rt.Logger.Warnf("[Notes] archive import original failed: %s: %v", name, err)
	}
	return importFileResult{ID: item.ID, Title: title, Filename: name, Encoding: enc, Confident: confident, Backup: backup}, nil
}

// importOfficeFile 办公文档导入：体积闸 → extract 提取正文 → 建笔记。
// 办公文档不做编码存档/备份（重转码对二进制文档无意义）。
func (s *HostService) importOfficeFile(st *NotesStore, p, name string) (importFileResult, error) {
	info, err := os.Stat(p)
	if err != nil {
		return importFileResult{}, fmt.Errorf("读取失败：%w", err)
	}
	if info.Size() > notesImportMaxOfficeBytes {
		return importFileResult{}, fmt.Errorf("文件过大（%.1f MB，上限 %d MB）",
			float64(info.Size())/(1<<20), notesImportMaxOfficeBytes>>20)
	}
	content, err := extract.ExtractDocumentText(p)
	if err != nil {
		return importFileResult{}, fmt.Errorf("文档解析失败：%w", err)
	}
	content = strings.TrimSpace(content)
	if content == "" {
		return importFileResult{}, fmt.Errorf("文档无可提取文本")
	}
	title := importTitle(content, name)
	item, err := st.Create(title, content, "")
	if err != nil {
		return importFileResult{}, fmt.Errorf("写入笔记失败：%w", err)
	}
	return importFileResult{ID: item.ID, Title: title, Filename: name, Encoding: "utf-8", Confident: true}, nil
}

// scanImportFolder 递归扫描文件夹，返回可导入文件清单（已排序）。
// 跳过隐藏目录与噪声目录、符号链接/非普通文件、不支持的扩展名；达到上限即截断并置 truncated。
func scanImportFolder(dir string) (files []string, skipped int, truncated bool, err error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, 0, false, err
	}
	if !info.IsDir() {
		return nil, 0, false, fmt.Errorf("不是文件夹：%s", dir)
	}
	files = make([]string, 0, notesImportFolderMaxFiles)
	walkErr := filepath.WalkDir(dir, func(path string, d os.DirEntry, werr error) error {
		if werr != nil {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			skipped++
			return nil
		}
		if path == dir {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if strings.HasPrefix(name, ".") || notesImportSkipDirs[strings.ToLower(name)] {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() { // 跳过符号链接、设备文件等
			skipped++
			return nil
		}
		if !isImportableExt(filepath.Ext(path)) {
			skipped++
			return nil
		}
		if len(files) >= notesImportFolderMaxFiles {
			truncated = true
			return filepath.SkipAll
		}
		files = append(files, path)
		return nil
	})
	if walkErr != nil {
		return nil, skipped, truncated, walkErr
	}
	sort.Strings(files)
	return files, skipped, truncated, nil
}

// NotesPickImportFolder 选择文件夹并扫描出可导入文件清单，供前端分块调用 NotesImportPaths。
// 只扫描不导入：避免一次 RPC 处理上千文件导致前端长时间等待。
func (s *HostService) NotesPickImportFolder() (map[string]interface{}, error) {
	ctx := s.rt.WailsCtx()
	if ctx == nil {
		return nil, fmt.Errorf("窗口上下文未就绪")
	}
	dir, err := runtime.OpenDirectoryDialog(ctx, runtime.OpenDialogOptions{Title: "选择要导入的文件夹"})
	if err != nil {
		return nil, err
	}
	empty := map[string]interface{}{"dir": "", "files": []string{}, "total": 0, "skipped": 0, "truncated": false}
	if strings.TrimSpace(dir) == "" {
		return empty, nil
	}
	files, skipped, truncated, err := scanImportFolder(dir)
	if err != nil {
		return nil, err
	}
	if s.rt.Logger != nil {
		s.rt.Logger.Infof("[Notes] scan import folder: %d files, %d skipped, truncated=%v", len(files), skipped, truncated)
	}
	return map[string]interface{}{
		"dir": dir, "files": files, "total": len(files), "skipped": skipped, "truncated": truncated,
	}, nil
}

// NotesImportPaths 批量导入指定文件（文本 + 办公文档），逐篇失败进入 failed 而非静默跳过。
// 前端按 10 个/块调用，每块短小，界面保持可交互。
func (s *HostService) NotesImportPaths(paths []string) (map[string]interface{}, error) {
	st, err := s.notesStore()
	if err != nil {
		return nil, err
	}
	count := 0
	uncertain := make([]string, 0)
	items := make([]map[string]interface{}, 0, len(paths))
	failed := make([]map[string]string, 0)
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		name := filepath.Base(p)
		if info, statErr := os.Stat(p); statErr != nil || info.IsDir() {
			failed = append(failed, map[string]string{"filename": name, "error": "文件不存在或不可读"})
			continue
		}
		if !isImportableExt(filepath.Ext(p)) {
			failed = append(failed, map[string]string{"filename": name, "error": "不支持的格式"})
			continue
		}
		res, ierr := s.importOneFileSafely(st, p)
		if ierr != nil {
			failed = append(failed, map[string]string{"filename": name, "error": ierr.Error()})
			if s.rt.Logger != nil {
				s.rt.Logger.Warnf("[Notes] import failed: %s: %v", name, ierr)
			}
			continue
		}
		count++
		if !res.Confident {
			uncertain = append(uncertain, res.Filename)
		}
		items = append(items, map[string]interface{}{
			"id": res.ID, "title": res.Title, "filename": res.Filename,
			"encoding": res.Encoding, "confident": res.Confident, "backup": res.Backup,
		})
	}
	if s.rt.Logger != nil {
		s.rt.Logger.Infof("[Notes] Imported %d files (%d uncertain, %d failed)", count, len(uncertain), len(failed))
	}
	return map[string]interface{}{
		"count": count, "uncertain": uncertain, "items": items, "failed": failed,
	}, nil
}
