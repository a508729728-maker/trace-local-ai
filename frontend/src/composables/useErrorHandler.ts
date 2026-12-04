/**
 * 统一错误处理工具
 * 
 * 提供从后端错误码到用户友好提示的映射，支持反馈引导
 * 
 * 错误码真源：internal/errors/codes.go → 由 cmd/tools/errorsgen 生成到 generated/errorCodes.ts。
 * 本文件禁止手抄码值；新增/变更码请改 codes.go 后执行 go generate ./internal/errors/...
 */
import { ErrorCodeValues, ErrorCodeMessages, RetryableCodes } from '../generated/errorCodes'
import { i18n, t } from '../i18n'

// 错误类型分类
export type ErrorCategory = 
  | 'index'           // 索引相关
  | 'database'        // 数据库相关
  | 'plugin'          // 插件相关
  | 'network'         // 网络相关
  | 'permission'      // 权限相关
  | 'ai'              // AI 服务相关
  | 'config'          // 配置相关
  | 'unknown'         // 未知错误

// 错误提示配置
export interface ErrorHint {
  title: string           // 简短错误标题
  message: string         // 用户友好的错误描述
  category: ErrorCategory // 错误分类
  solutions: string[]     // 可能的解决方案
  canRetry: boolean       // 是否可以重试
}

// 错误码到提示的元数据（文案真源在 i18n 的 errors.code.<码值>，此处只保留分类/重试/解决方案条数）
interface ErrorHintMeta {
  category: ErrorCategory
  canRetry: boolean
  solutionCount: number
}

// 按 i18n key 前缀组装错误提示，键结构：<prefix>.title / <prefix>.message / <prefix>.solutions.<i>
function buildHint(prefix: string, category: ErrorCategory, canRetry: boolean, solutionCount: number): ErrorHint {
  const solutions: string[] = []
  for (let i = 0; i < solutionCount; i++) {
    solutions.push(t(`${prefix}.solutions.${i}`))
  }
  return {
    title: t(`${prefix}.title`),
    message: t(`${prefix}.message`),
    category,
    solutions,
    canRetry
  }
}

const errorHintMeta: Record<number, ErrorHintMeta> = {
  [ErrorCodeValues.CodeSuccess]: { category: 'unknown', canRetry: false, solutionCount: 0 },
  [ErrorCodeValues.CodeIndexInProgress]: { category: 'index', canRetry: true, solutionCount: 3 },
  [ErrorCodeValues.CodeInvalidParam]: { category: 'config', canRetry: true, solutionCount: 2 },
  [ErrorCodeValues.CodeIndexNotReady]: { category: 'index', canRetry: true, solutionCount: 3 },
  [ErrorCodeValues.CodeDatabaseError]: { category: 'database', canRetry: true, solutionCount: 3 },
  [ErrorCodeValues.CodeFileNotFound]: { category: 'unknown', canRetry: false, solutionCount: 3 },
  [ErrorCodeValues.CodePermissionDenied]: { category: 'permission', canRetry: true, solutionCount: 3 },
  [ErrorCodeValues.CodeUnknownError]: { category: 'unknown', canRetry: true, solutionCount: 3 },
  // ErrVectorStoreUnavailable：向量存储服务不可用（Qdrant 停止/报错）。语义是"业务挂起等待用户决策"，
  // 不是静默降级——解决方案引导用户重试或显式切换存储
  [ErrorCodeValues.ErrVectorStoreUnavailable]: { category: 'plugin', canRetry: true, solutionCount: 3 },
  // ErrModelNotActivated：模型服务未开通（服务商账号侧问题，非软件故障）。
  // 专属引导：指引用户到服务商控制台开通模型，或改用已开通模型/接入点 ID
  [ErrorCodeValues.ErrModelNotActivated]: { category: 'ai', canRetry: true, solutionCount: 3 },
  // ErrModelNotFound：模型 ID 不存在或无访问权限（与 20707 的区别：20707 是"模型存在但
  // 服务未开通"，20708 是"模型名不存在或账号无权访问"）。专属引导：核对模型拼写/开通状态/接入点绑定
  [ErrorCodeValues.ErrModelNotFound]: { category: 'ai', canRetry: true, solutionCount: 3 }
}

// 读取 i18n 中登记的后端错误码消息；未登记返回 undefined（保证不向用户暴露裸 key）
function getI18nCodeMessage(code: number): string | undefined {
  const key = `errors.codes.${code}`
  try {
    return i18n.global.te(key) ? t(key) : undefined
  } catch {
    return undefined
  }
}

// 根据错误码获取提示
export function getErrorHint(code: number): ErrorHint {
  const meta = errorHintMeta[code]
  if (meta) return buildHint(`errors.code.${code}`, meta.category, meta.canRetry, meta.solutionCount)
  // 无前端专属引导时，回落到 i18n 登记的后端错误码消息（errors.codes.<码值>）；
  // 若该码未在 i18n 登记，再回退生成文件的中文原文（文案由 codes.go 生成，前端不重复维护）
  const backendMessage = getI18nCodeMessage(code) ?? ErrorCodeMessages[code]
  if (backendMessage) {
    return {
      title: t('errors.operationFailed'),
      message: backendMessage,
      category: 'unknown',
      solutions: [],
      canRetry: RetryableCodes.includes(code)
    }
  }
  const unknownMeta = errorHintMeta[ErrorCodeValues.CodeUnknownError]
  return buildHint(`errors.code.${ErrorCodeValues.CodeUnknownError}`, unknownMeta.category, unknownMeta.canRetry, unknownMeta.solutionCount)
}

// 从 Response 对象提取错误信息
export interface BackendResponse {
  code?: number
  msg?: string
  error?: string
  message?: string
}

// 解析后端响应错误
export function parseBackendError(response: BackendResponse): ErrorHint {
  // 优先使用 code
  if (response.code !== undefined && response.code !== ErrorCodeValues.CodeSuccess) {
    return getErrorHint(response.code)
  }

  // 其次使用 msg 或 error 或 message
  const msg = response.msg || response.error || response.message || ''
  
  // 根据错误消息关键词匹配
  if (msg.includes('index') || msg.includes('索引')) {
    if (msg.includes('not ready') || msg.includes('未就绪')) {
      return getErrorHint(ErrorCodeValues.CodeIndexNotReady)
    }
    if (msg.includes('in progress') || msg.includes('进行中')) {
      return getErrorHint(ErrorCodeValues.CodeIndexInProgress)
    }
  }
  
  if (msg.includes('database') || msg.includes('数据库')) {
    return getErrorHint(ErrorCodeValues.CodeDatabaseError)
  }
  
  if (msg.includes('permission') || msg.includes('权限') || msg.includes('access')) {
    return getErrorHint(ErrorCodeValues.CodePermissionDenied)
  }
  
  if (msg.includes('not found') || msg.includes('未找到')) {
    return getErrorHint(ErrorCodeValues.CodeFileNotFound)
  }
  
  if (msg.includes('AI 助手暂不可用') || msg.includes('AI 助手暂时不可用') || msg.includes('component unavailable')) {
    return buildHint('errors.parse.aiUnavailable', 'plugin', true, 3)
  }

  return getErrorHint(ErrorCodeValues.CodeUnknownError)
}

// 反馈链接
export const FEEDBACK_URL = 'https://kcnqu832kfsc.feishu.cn/wiki/QyHxw3cc5iEZLbkD4pDcsjgxndd'

// 获取简短错误消息（用于 showToast 等简短提示场景）
// opts.aiContext=false：声明本次操作与 AI 无关（如清理失效记录等纯插件内 SQL），
// 此时插件 RPC 失败不得映射到「AI 助手暂不可用/大模型配置」类文案——
// 实测点「清理失效记录」因插件忙碌报出大模型异常，纯属文案串味。
export function getShortErrorMessage(error: unknown, operation: string, opts?: { aiContext?: boolean }): string {
  const aiContext = opts?.aiContext !== false
  if (!error) {
    return t('errors.short.noError', { operation })
  }

  // 与 handleAIError 一致：Wails Promise 拒绝载荷可能是携带 message|error 字段的普通对象
  // （非 Error 实例），直接 String() 会得到 "[object Object]"，导致用户看到"保存失败：[object Object]"
  // 且下方所有关键词分支失配。提取字段后再走匹配逻辑。
  let message: string
  if (error instanceof Error) {
    message = error.message
  } else if (error && typeof error === 'object') {
    const obj = error as Record<string, unknown>
    if (typeof obj.message === 'string' && obj.message) {
      message = obj.message
    } else if (typeof obj.error === 'string' && obj.error) {
      message = obj.error
    } else {
      try {
        message = JSON.stringify(error)
      } catch {
        message = String(error)
      }
    }
  } else {
    message = String(error)
  }

  // 技术性错误（RPC EOF、进程堆栈、panic 等）绝不直接暴露给用户：只记录到控制台，给出通用提示。
  // 必须放在中文直出之前：后端 panic 兜底文案形如「AI 处理异常: runtime error: ...」，
  // 首字符是中文，旧顺序会把它原样透传给用户，掩盖真实原因。
  if (isTechnicalErrorMessage(message)) {
    console.error(`[${operation}] technical error detail:`, message)
    return t('errors.short.technical', { operation })
  }

  // 后端已返回完整可读的中文错误消息时直接展示（避免"安装失败：插件安装失败"式重复前缀；
  // 必须放在关键词匹配之前，否则"已登录/已存在"等含"已"字的可读消息会被下方分支误翻译成"已在目标状态"）
  if (/^[\u4e00-\u9fa5]/.test(message.trim())) {
    return message
  }

  // 根据错误关键词给出具体提示
  if (message.includes('plugin not found') || message.includes('plugin not') || message.includes('not loaded') || message.includes('未正确加载')) {
    return t('errors.short.pluginNotLoaded', { operation })
  }
  if (message.includes('timeout') || message.includes('超时')) {
    return t('errors.short.timeout', { operation })
  }
  if (message.includes('permission') || message.includes('权限') || message.includes('access denied')) {
    return t('errors.short.permission', { operation })
  }
  if (message.includes('not found') || message.includes('未找到') || message.includes('不存在')) {
    return t('errors.short.notFound', { operation })
  }
  if (message.includes('already') || message.includes('running')) {
    return t('errors.short.alreadyInState', { operation })
  }
  if (message.includes('config') || message.includes('配置')) {
    return t('errors.short.configIncomplete', { operation })
  }
  if (message.includes('circuit') || message.includes('熔断') || message.includes('cooldown')) {
    return t('errors.short.circuit', { operation })
  }
  if (message.includes('process') || message.includes('进程') || message.includes('kill')) {
    return t('errors.short.processError', { operation })
  }
  if (message.includes('hook') || message.includes('Hook')) {
    return t('errors.short.hookError', { operation })
  }
  if (message.includes('轮数') || message.includes('max rounds')) {
    return t('errors.short.maxRounds')
  }
  if (message.includes('AI 助手暂不可用') || message.includes('AI 助手暂时不可用') || message.includes('component unavailable')) {
    // 非 AI 操作（清理/维护类）命中插件不可用时，指向插件本身而非大模型配置
    return aiContext ? t('errors.short.aiUnavailable') : t('errors.short.hookError', { operation })
  }
  // 当插件正忙（索引中）且调用超时时，给出友好提示
  if (message.includes('context deadline exceeded') || message.includes('i/o timeout')) {
    return aiContext ? t('errors.short.aiContextTimeout') : t('errors.short.timeout', { operation })
  }

  // 技术性错误（RPC EOF、进程堆栈等）绝不直接暴露给用户：只记录到控制台，给出通用提示
  if (isTechnicalErrorMessage(message)) {
    console.error(`[${operation}] technical error detail:`, message)
    return t('errors.short.technical', { operation })
  }

  // 有具体错误消息时直接使用
  if (message && message.length > 0 && message !== 'undefined' && message !== 'null') {
    return t('errors.short.withMessage', { operation, message })
  }

  // 兜底：给出通用建议
  return t('errors.short.fallback', { operation })
}

// 技术错误特征：命中即视为开发者信息，前端只展示通用提示
function isTechnicalErrorMessage(message: string): boolean {
  // 多行堆栈 / 换行分隔的技术详情
  if (/[\r\n]/.test(message)) return true
  const m = message.toLowerCase()
  const technicalPatterns = [
    'rpc error', 'standalone failed', 'init remote', 'read response',
    'builtin factory', 'goroutine', 'nil pointer', 'panic', 'stack trace',
    'exit status', 'eof', 'broken pipe', 'connection reset',
    'not registered', 'plugin_host', 'os.exec',
  ]
  return technicalPatterns.some(p => m.includes(p))
}

// 生成带反馈链接的错误消息 HTML
export function formatErrorWithFeedback(hint: ErrorHint): string {
  const solutionsHtml = hint.solutions.length > 0
    ? `<div class="error-solutions">
        <div class="error-solutions-title">${t('errors.feedback.solutionsTitle')}</div>
        <ul class="error-solutions-list">
          ${hint.solutions.map(s => `<li>${s}</li>`).join('')}
        </ul>
      </div>`
    : ''

  const feedbackLink = `<a href="${FEEDBACK_URL}" target="_blank" class="error-feedback-link">${t('errors.feedback.linkText')}</a>`

  return `<div class="error-hint">
    <div class="error-hint-title">${hint.title}</div>
    <div class="error-hint-message">${hint.message}</div>
    ${solutionsHtml}
    <div class="error-feedback">
      ${t('errors.feedback.cta', { link: feedbackLink })}
    </div>
  </div>`
}

// 通用错误处理函数
export function handleError(error: unknown, fallbackMessage?: string): ErrorHint {
  // 如果是后端响应对象
  if (error && typeof error === 'object' && 'code' in error) {
    return parseBackendError(error as BackendResponse)
  }
  
  // 如果是 Error 对象
  if (error instanceof Error) {
    const message = error.message
    
    // 根据错误消息关键词判断
    if (message.includes('index not ready') || message.includes('索引未就绪')) {
      return getErrorHint(ErrorCodeValues.CodeIndexNotReady)
    }
    if (message.includes('indexing in progress') || message.includes('索引进行中')) {
      return getErrorHint(ErrorCodeValues.CodeIndexInProgress)
    }
    if (message.includes('database') || message.includes('数据库')) {
      return getErrorHint(ErrorCodeValues.CodeDatabaseError)
    }
    if (message.includes('permission') || message.includes('权限') || message.includes('access denied')) {
      return getErrorHint(ErrorCodeValues.CodePermissionDenied)
    }
    if (message.includes('not found') || message.includes('未找到')) {
      return getErrorHint(ErrorCodeValues.CodeFileNotFound)
    }
    if (message.includes('circuit broken') || message.includes('熔断')) {
      return buildHint('errors.handle.circuit', 'ai', true, 3)
    }
    if (message.includes('timeout') || message.includes('超时')) {
      return buildHint('errors.handle.timeout', 'network', true, 3)
    }
  }

  // 默认返回未知错误或指定的兜底消息
  if (fallbackMessage) {
    return {
      title: t('errors.operationFailed'),
      message: fallbackMessage,
      category: 'unknown',
      solutions: [t('errors.handle.fallback.solutions.0'), t('errors.handle.fallback.solutions.1')],
      canRetry: true
    }
  }

  return getErrorHint(ErrorCodeValues.CodeUnknownError)
}

// AI 相关错误处理（更详细的上下文）
export function handleAIError(error: unknown): ErrorHint {
  // 兼容三类输入：Error 实例 / 携带 message|error 字段的对象（Wails 事件与 Promise 拒绝载荷）/ 纯字符串。
  // 此前对普通对象直接 String() 会得到 "[object Object]"，导致所有错误分支失配、永远落入通用兜底卡。
  let message: string
  if (error instanceof Error) {
    message = error.message
  } else if (error && typeof error === 'object') {
    const obj = error as Record<string, unknown>
    if (typeof obj.message === 'string' && obj.message) {
      message = obj.message
    } else if (typeof obj.error === 'string' && obj.error) {
      message = obj.error
    } else {
      message = JSON.stringify(error)
    }
  } else {
    message = String(error ?? '')
  }

  // 0. 工具调用轮数超限（LLM 多轮检索未能在上限内完成，属暂时性问题，与 API Key/插件启动无关）
  if (message.includes('轮数') || message.includes('max rounds')) {
    return buildHint('errors.ai.rounds', 'ai', true, 3)
  }

  // 1. 技术性错误（panic / 堆栈 / nil pointer 等运行时异常）：原文只进控制台，
  // 界面统一展示可读提示，避免把 Go 运行时错误当成用户可理解的原因。
  if (isTechnicalErrorMessage(message)) {
    console.error('[handleAIError] technical error detail:', message)
    return aiUnavailableHint()
  }

  // 2. AI 上游服务连接失败（LLM 经插件直连上游 API）
  if (message.includes('refused') || message.includes('connectex')) {
    return buildHint('errors.ai.upstream', 'ai', true, 2)
  }
  
  // 3. 插件聊天超时
  if (message.includes('timeout') || message.includes('超时')) {
    return buildHint('errors.ai.timeout', 'network', true, 2)
  }
  
  // 4. 余额不足（先于 Key 判断：上游余额报错通常也含 "api" 字样，先匹配才不会被吞）
  if (message.includes('balance') || message.includes('余额') || message.includes('insufficient')) {
    return buildHint('errors.ai.balance', 'ai', false, 2)
  }

  // 5. API Key 未配置或失效（精确匹配：任何含 "api" 字样的上游错误都不应被误判为「未配置」）
  if (
    message.includes('未配置') ||
    message.includes('已失效') ||
    message.includes('not configured') ||
    /api[\s_-]?key/i.test(message) ||
    /invalid[\s_-]?(api[\s_-]?key|token)/i.test(message) ||
    /unauthorized|\b401\b/.test(message)
  ) {
    return buildHint('errors.ai.apiKey', 'config', true, 2)
  }
  
  // 6. 流式响应错误
  if (message.includes('stream') || message.includes('流式')) {
    return buildHint('errors.ai.stream', 'ai', true, 2)
  }
  
  // 7. 模型未就绪 / 加载中
  if (message.includes('loading') || message.includes('加载') || message.includes('未就绪') || message.includes('not ready') || message.includes('model')) {
    return buildHint('errors.ai.modelLoading', 'ai', true, 1)
  }

  // 8. 通用兜底：诚实告知 AI 不可用，强调搜索不受影响
  return aiUnavailableHint()
}

// AI 不可用通用兜底（技术性错误与未知错误共用；不透出原始 message）
function aiUnavailableHint(): ErrorHint {
  return {
    title: t('errors.ai.fallback.title'),
    message: t('errors.ai.fallback.message'),
    category: 'plugin',
    solutions: [
      t('errors.ai.fallback.solutions.0'),
      t('errors.ai.fallback.solutions.1'),
      t('errors.ai.fallback.solutions.2')
    ],
    canRetry: true
  }
}
