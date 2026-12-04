/**
 * usePreview 单测：统一预览控制器的四类目标、错误降级与"目标切换后旧响应作废"。
 */
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { usePreview } from './usePreview'
import { searchGateway } from '../services/searchGateway'

vi.mock('../services/searchGateway', () => ({
  searchGateway: {
    getPreviewData: vi.fn(),
    getKnowledgePreview: vi.fn(),
    getNotePreview: vi.fn(),
  },
}))

const gw = searchGateway as unknown as Record<string, ReturnType<typeof vi.fn>>

const markdownData = (content: string, name: string) => ({
  can_preview: true,
  category: 'markdown',
  mime_type: 'text/markdown;charset=utf-8',
  content,
  name,
  size: content.length,
})

describe('usePreview', () => {
  const preview = usePreview()

  beforeEach(() => {
    vi.resetAllMocks()
    preview.close()
  })

  it('文本目标：本地构造 Markdown 预览（含媒体基准目录）', async () => {
    await preview.openText('# 标题', '说明', 'D:\\notes')

    expect(preview.visible.value).toBe(true)
    expect(preview.loading.value).toBe(false)
    expect(preview.title.value).toBe('说明')
    expect(preview.data.value?.category).toBe('markdown')
    expect(preview.data.value?.media_base_dir).toBe('D:\\notes')
    expect(preview.filePath.value).toBe('')
  })

  it('知识库目标：后端返回不可预览时给出错误且不渲染内容', async () => {
    gw.getKnowledgePreview.mockResolvedValue({ can_preview: false, error: '智能工坊未运行' })

    await preview.openKnowledge('kb1', 'doc1', '文档')

    expect(gw.getKnowledgePreview).toHaveBeenCalledWith('kb1', 'doc1')
    expect(preview.data.value).toBeNull()
    expect(preview.error.value).toBe('智能工坊未运行')
    // 标题保留业务名称，错误页仍可读
    expect(preview.title.value).toBe('文档')
  })

  it('文件目标：接口抛错时降级为错误提示', async () => {
    gw.getPreviewData.mockRejectedValue(new Error('连接失败'))

    await preview.openFile('C:\\a.txt', 'a.txt')

    expect(preview.error.value).toBe('连接失败')
    expect(preview.data.value).toBeNull()
    expect(preview.loading.value).toBe(false)
  })

  it('关闭后旧请求响应作废（不串台）', async () => {
    let resolveOld: (v: unknown) => void = () => {}
    gw.getPreviewData.mockReturnValue(new Promise((resolve) => {
      resolveOld = resolve
    }))

    const pending = preview.openFile('C:\\old.txt')
    preview.close()
    resolveOld(markdownData('旧内容', 'old.txt'))
    await pending

    expect(preview.visible.value).toBe(false)
    expect(preview.data.value).toBeNull()

    // 新目标正常渲染
    gw.getNotePreview.mockResolvedValue(markdownData('- 待办', '笔记'))
    await preview.openNote('note-1')
    expect(preview.visible.value).toBe(true)
    expect(preview.data.value?.content).toBe('- 待办')
  })
})
