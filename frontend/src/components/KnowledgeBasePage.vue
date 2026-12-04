<template>
  <div class="kb-page content-width">
    <div class="kb-header">
      <h2>{{ $t('knowledge.title') }}</h2>
      <div class="kb-header-actions">
        <button class="btn btn-primary" @click="openCreateDialog">+ {{ $t('knowledge.createNew') }}</button>
        <button class="btn btn-secondary" @click="loadKBs">{{ $t('common.refresh') }}</button>
      </div>
    </div>

    <div v-if="toastMsg" class="toast" :class="toastType">{{ toastMsg }}</div>

    <div v-if="loading" class="loading">{{ $t('common.loading') }}</div>

    <div v-else-if="kbs.length === 0" class="empty">
      <p>{{ $t('knowledge.emptyTitle') }}</p>
      <p class="empty-hint">{{ $t('knowledge.emptyHint') }}</p>
    </div>

    <div v-else class="kb-list">
      <div v-for="kb in kbs" :key="kb.id" class="kb-card">
        <div class="kb-card-header">
          <span class="kb-icon">📚</span>
          <span class="kb-name">{{ kb.name }}</span>
          <span class="kb-mode">{{ modeLabel(kb.embed_mode) }}</span>
        </div>
        <p v-if="kb.description" class="kb-desc">{{ kb.description }}</p>
        <div v-if="kb.tags" class="kb-tags">
          <span v-for="tag in splitTags(kb.tags)" :key="tag" class="kb-tag">{{ tag }}</span>
        </div>
        <div class="kb-stats">
          <span>{{ $t('knowledge.docCount', { count: kb.doc_count }) }}</span>
          <span>{{ $t('knowledge.chunkCount', { count: kb.chunk_count }) }}</span>
          <span>{{ formatDate(kb.updated_at) }}</span>
        </div>
        <div class="kb-actions">
          <button class="btn-small" @click="openEditDialog(kb)">✏️ {{ $t('common.edit') }}</button>
          <button class="btn-small" @click="openDocManager(kb)">📋 {{ $t('knowledge.manageDocs') }}</button>
          <button class="btn-small btn-danger" @click="deleteKB(kb)">{{ $t('common.delete') }}</button>
        </div>
      </div>
    </div>

    <div class="kb-sidebar-hint">
      <span>💡 {{ $t('knowledge.sidebarHint') }}</span>
    </div>

    <!-- ==================== 创建知识库弹窗 ==================== -->
    <div v-if="showCreateDialog" class="dialog-overlay" @click.self="showCreateDialog = false">
      <div class="dialog">
        <div class="dialog-header">
          <h3>📚 {{ $t('knowledge.dialogCreateTitle') }}</h3>
          <button class="dialog-close" @click="showCreateDialog = false; createError = ''">&times;</button>
        </div>
        <div class="dialog-body">
          <div class="form-group">
            <label>{{ $t('knowledge.fieldName') }} <span class="required">*</span></label>
            <input v-model="newKB.name" :placeholder="$t('knowledge.namePlaceholder')" @keydown.enter="createKB" ref="createNameInput" />
          </div>
          <div class="form-group">
            <label>{{ $t('knowledge.fieldDescription') }}</label>
            <textarea v-model="newKB.description" :placeholder="$t('knowledge.descriptionPlaceholder')" rows="2"></textarea>
          </div>
          <div class="form-group">
            <label>{{ $t('knowledge.fieldTags') }}</label>
            <input v-model="newKB.tags" :placeholder="$t('knowledge.tagsPlaceholder')" />
          </div>
          <div class="form-row">
            <div class="form-group">
              <label>{{ $t('knowledge.fieldChunkSize') }}</label>
              <input v-model.number="newKB.chunk_size" type="number" min="100" max="2000" />
              <p class="field-hint">{{ $t('knowledge.chunkSizeHint') }}</p>
            </div>
            <div class="form-group">
              <label>{{ $t('knowledge.fieldChunkOverlap') }}</label>
              <input v-model.number="newKB.chunk_overlap" type="number" min="0" max="500" />
              <p class="field-hint">{{ $t('knowledge.chunkOverlapHint') }}</p>
            </div>
          </div>
          <div v-if="createError" class="form-error">{{ createError }}</div>
        </div>
        <div class="dialog-footer">
          <button class="btn btn-secondary" @click="showCreateDialog = false; createError = ''">{{ $t('common.cancel') }}</button>
          <button class="btn btn-primary" @click="createKB" :disabled="creating">
            {{ creating ? $t('knowledge.creating') : $t('knowledge.confirmCreate') }}
          </button>
        </div>
      </div>
    </div>

    <!-- ==================== 编辑知识库弹窗 ==================== -->
    <div v-if="showEditDialog" class="dialog-overlay" @click.self="closeEditDialog">
      <div class="dialog">
        <div class="dialog-header">
          <h3>✏️ {{ $t('knowledge.dialogEditTitle') }}</h3>
          <button class="dialog-close" @click="closeEditDialog">&times;</button>
        </div>
        <div class="dialog-body">
          <div class="form-group">
            <label>{{ $t('knowledge.fieldName') }} <span class="required">*</span></label>
            <input v-model="editKB.name" :placeholder="$t('knowledge.namePlaceholder')" />
          </div>
          <div class="form-group">
            <label>{{ $t('knowledge.fieldDescription') }}</label>
            <textarea v-model="editKB.description" :placeholder="$t('knowledge.descriptionPlaceholder')" rows="2"></textarea>
          </div>
          <div class="form-group">
            <label>{{ $t('knowledge.fieldTags') }}</label>
            <input v-model="editKB.tags" :placeholder="$t('knowledge.tagsPlaceholder')" />
          </div>
          <div class="form-row">
            <div class="form-group">
              <label>{{ $t('knowledge.fieldChunkSize') }}</label>
              <input v-model.number="editKB.chunk_size" type="number" min="100" max="2000" />
              <p class="field-hint">{{ $t('knowledge.chunkSizeHint') }}</p>
            </div>
            <div class="form-group">
              <label>{{ $t('knowledge.fieldChunkOverlap') }}</label>
              <input v-model.number="editKB.chunk_overlap" type="number" min="0" max="500" />
              <p class="field-hint">{{ $t('knowledge.chunkOverlapHint') }}</p>
            </div>
          </div>
          <div class="param-notice">💡 {{ $t('knowledge.paramNotice') }}</div>
          <div v-if="editError" class="form-error">{{ editError }}</div>
        </div>
        <div class="dialog-footer">
          <button class="btn btn-secondary" @click="closeEditDialog">{{ $t('common.cancel') }}</button>
          <button class="btn btn-primary" @click="saveEditKB" :disabled="editingKB">
            {{ editingKB ? $t('knowledge.saving') : $t('knowledge.saveChanges') }}
          </button>
        </div>
      </div>
    </div>

    <!-- ==================== 管理文档弹窗（独立弹窗） ==================== -->
    <div v-if="showDocManager" class="dialog-overlay" @click.self="showDocManager = false">
      <div class="dialog dialog-wide doc-manager-dialog">
        <div class="dialog-header">
          <h3>📋 {{ docManagerKB ? docManagerKB.name : '' }} - {{ $t('knowledge.docManagerTitle') }}</h3>
          <button class="dialog-close" @click="showDocManager = false">&times;</button>
        </div>
        <div class="dialog-body doc-manager-body">
          <div class="doc-toolbar">
            <div class="add-doc-row">
              <button class="btn-small btn-file" @click="selectFiles">📂 {{ $t('knowledge.selectFiles') }}</button>
              <button class="btn-small btn-file" @click="selectFolder">📁 {{ $t('knowledge.selectFolder') }}</button>
              <input v-model="addDocPath" :placeholder="$t('knowledge.pathPlaceholder')" class="add-doc-input" @keydown.enter="addDocuments" />
              <button class="btn-small btn-primary-sm" @click="addDocuments">{{ $t('common.add') }}</button>
            </div>
            <div class="doc-actions-row">
              <button class="btn-small" @click="openWriteDialog">✏️ {{ $t('knowledge.writeDoc') }}</button>
              <button class="btn-small" @click="rebuildIndex">🔄 {{ $t('knowledge.rebuildIndex') }}</button>
            </div>
          </div>

          <div v-if="importProgress.show" class="import-progress">
            <div class="import-progress-bar">
              <div class="import-progress-fill" :style="{ width: importProgress.percent + '%' }"></div>
            </div>
            <span class="import-progress-text">{{ importProgress.message }}</span>
          </div>

          <div v-if="documents.length === 0" class="empty">
            <p>{{ $t('knowledge.noDocuments') }}</p>
            <p class="empty-hint">{{ $t('knowledge.noDocumentsHint') }}</p>
          </div>
          <div v-else class="doc-list">
            <div v-for="doc in documents" :key="doc.id" class="doc-item">
              <span class="doc-name">{{ doc.file_name }}</span>
              <span class="doc-type">{{ doc.file_type }}</span>
              <span class="doc-status" :class="doc.status">{{ statusText(doc.status) }}</span>
              <span class="doc-chunks">{{ $t('knowledge.chunkCountShort', { count: doc.chunk_count }) }}</span>
              <span v-if="doc.error_msg" class="doc-error-msg" :title="doc.error_msg">{{ doc.error_msg }}</span>
              <button class="btn-tiny" @click="viewDocument(doc)">{{ $t('knowledge.view') }}</button>
              <button class="btn-tiny" @click="editDocument(doc)">{{ $t('common.edit') }}</button>
              <button class="btn-tiny btn-danger" @click="removeDocument(doc)">{{ $t('common.delete') }}</button>
            </div>
          </div>
        </div>
        <div class="dialog-footer">
          <button class="btn btn-secondary" @click="showDocManager = false">{{ $t('common.close') }}</button>
        </div>
      </div>
    </div>

    <!-- ==================== 撰写/编辑文档弹窗 ==================== -->
    <div v-if="showWriteDialog" class="dialog-overlay" @click.self="showWriteDialog = false">
      <div class="dialog dialog-wide">
        <div class="dialog-header">
          <h3>✏️ {{ editingDoc ? $t('knowledge.editDocTitle') : $t('knowledge.writeDocTitle') }}</h3>
          <button class="dialog-close" @click="showWriteDialog = false; editingDoc = null; writeError = ''">&times;</button>
        </div>
        <div class="dialog-body">
          <div class="form-group">
            <label>{{ $t('knowledge.fieldTitle') }} <span class="required">*</span></label>
            <input v-model="writeDoc.title" :placeholder="$t('knowledge.docTitlePlaceholder')" />
          </div>
          <div class="form-group">
            <label>{{ $t('knowledge.fieldContent') }}<span class="required">*</span></label>
            <textarea v-model="writeDoc.content" class="editor-textarea" :placeholder="$t('knowledge.contentPlaceholder')" rows="16"></textarea>
          </div>
          <div class="form-group ai-assist-row">
            <label>{{ $t('knowledge.aiAssist') }}</label>
            <div class="ai-assist-inputs">
              <input v-model="aiAssistPrompt" :placeholder="$t('knowledge.aiPromptPlaceholder')" class="ai-assist-input" @keydown.enter="aiExpand" />
              <button class="btn-small btn-ai" @click="aiExpand" :disabled="aiExpanding">
                {{ aiExpanding ? $t('knowledge.expanding') : $t('knowledge.aiExpand') }}
              </button>
              <button class="btn-small" @click="aiPolish" :disabled="aiExpanding">
                {{ aiExpanding ? $t('knowledge.polishing') : $t('knowledge.aiPolish') }}
              </button>
            </div>
          </div>
          <div v-if="writeError" class="form-error">{{ writeError }}</div>
        </div>
        <div class="dialog-footer">
          <button class="btn btn-secondary" @click="showWriteDialog = false; editingDoc = null; writeError = ''">{{ $t('common.cancel') }}</button>
          <button class="btn btn-primary" @click="saveDocument" :disabled="savingDoc">
            {{ savingDoc ? $t('knowledge.saving') : (editingDoc ? $t('knowledge.update') : $t('common.save')) }}
          </button>
        </div>
      </div>
    </div>

    <!-- ==================== 查看文档弹窗 ==================== -->
    <div v-if="showViewDialog && viewingDoc" class="dialog-overlay" @click.self="showViewDialog = false">
      <div class="dialog dialog-wide">
        <div class="dialog-header">
          <h3>📄 {{ viewingDoc.file_name }}</h3>
          <button class="dialog-close" @click="showViewDialog = false">&times;</button>
        </div>
        <div class="dialog-body">
          <div class="view-doc-meta">
            <span>{{ $t('knowledge.metaType') }} {{ viewingDoc.file_type }}</span>
            <span>{{ $t('knowledge.metaStatus') }} {{ statusText(viewingDoc.status) }}</span>
            <span>{{ $t('knowledge.metaChunks') }} {{ viewingDoc.chunk_count }}</span>
          </div>
          <div v-if="viewingContent" class="view-doc-content markdown-body" v-html="renderedViewContent"></div>
          <div v-else class="view-doc-loading">{{ $t('common.loading') }}</div>
        </div>
        <div class="dialog-footer">
          <button class="btn btn-secondary" @click="showViewDialog = false">{{ $t('common.close') }}</button>
          <button class="btn-small" @click="editCurrentDoc">{{ $t('common.edit') }}</button>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup>
import { ref, computed, onMounted, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import { formatDate } from './search/format'
import { useToast } from '../composables/useToast'
import { SelectMultipleFiles, SelectFolderForImport } from '../../wailsjs/go/app/PluginService'
import { ensureNotesMediaDir } from '../utils/mediaUrl'
import { renderMarkdownHtml } from '../utils/markdownRender'
import {
  listKnowledgeBases,
  createKnowledgeBase,
  updateKnowledgeBase,
  deleteKnowledgeBase,
  getDocuments,
  addDocuments as addDocsAPI,
  createDocument,
  removeDocuments,
  rebuildIndex as rebuildIndexAPI,
  getDocumentContent,
  aiExpand as aiExpandAPI,
  aiPolish as aiPolishAPI
} from '../services/knowledgeBaseService'
import { getShortErrorMessage } from '../composables/useErrorHandler'

const { t } = useI18n()

const kbs = ref([])
const loading = ref(false)
const documents = ref([])
const showCreateDialog = ref(false)
const creating = ref(false)
const createError = ref('')
const createNameInput = ref(null)

const showEditDialog = ref(false)
const editingKB = ref(false)
const editError = ref('')
const editKB = ref({ id: '', name: '', description: '', tags: '', chunk_size: 500, chunk_overlap: 50 })

const showDocManager = ref(false)
const docManagerKB = ref(null)

const showWriteDialog = ref(false)
const showViewDialog = ref(false)
const editingDoc = ref(null)
const viewingDoc = ref(null)
const viewingContent = ref('')
const savingDoc = ref(false)
const writeError = ref('')
const importProgress = ref({ show: false, percent: 0, message: '' })

const writeDoc = ref({
  title: '',
  content: ''
})

const aiAssistPrompt = ref('')
const aiExpanding = ref(false)

const { toastMsg, toastType, showToast } = useToast()

const newKB = ref({
  name: '',
  description: '',
  tags: '',
  chunk_size: 500,
  chunk_overlap: 50
})

async function loadKBs() {
  loading.value = true
  try {
    kbs.value = await listKnowledgeBases()
  } catch (e) {
    showToast(t('knowledge.loadListFailed', { message: e instanceof Error ? e.message : String(e) }), 'error')
  }
  loading.value = false
}

async function openCreateDialog() {
  newKB.value = { name: '', description: '', tags: '', chunk_size: 500, chunk_overlap: 50 }
  createError.value = ''
  showCreateDialog.value = true
  await nextTick()
  if (createNameInput.value) {
    createNameInput.value.focus()
  }
}

async function createKB() {
  if (!newKB.value.name.trim()) {
    createError.value = t('knowledge.nameRequired')
    return
  }
  createError.value = ''
  creating.value = true
  try {
    const result = await createKnowledgeBase(newKB.value)
    if (result && result.status === 'ok') {
      showCreateDialog.value = false
      showToast(t('knowledge.createSuccess'))
      await loadKBs()
    } else {
      createError.value = t('knowledge.createFailed')
    }
  } catch (e) {
    createError.value = e instanceof Error ? e.message : String(e)
  } finally {
    creating.value = false
  }
}

async function deleteKB(kb) {
  if (!confirm(t('knowledge.deleteConfirm', { name: kb.name }))) return
  try {
    await deleteKnowledgeBase(kb.id)
    if (docManagerKB.value && docManagerKB.value.id === kb.id) {
      showDocManager.value = false
      docManagerKB.value = null
      documents.value = []
    }
    showToast(t('knowledge.deleteSuccess'))
    await loadKBs()
  } catch (e) {
    showToast(t('knowledge.deleteFailed', { message: e instanceof Error ? e.message : String(e) }), 'error')
  }
}

function splitTags(tags) {
  return (tags || '').split(',').map(t => t.trim()).filter(t => t)
}

function openEditDialog(kb) {
  editKB.value = {
    id: kb.id,
    name: kb.name || '',
    description: kb.description || '',
    tags: kb.tags || '',
    chunk_size: kb.chunk_size || 500,
    chunk_overlap: kb.chunk_overlap || 50
  }
  editError.value = ''
  showEditDialog.value = true
}

function closeEditDialog() {
  showEditDialog.value = false
  editError.value = ''
}

async function saveEditKB() {
  if (!editKB.value.name.trim()) {
    editError.value = t('knowledge.nameRequired')
    return
  }
  editError.value = ''
  editingKB.value = true
  try {
    const result = await updateKnowledgeBase(editKB.value.id, {
      name: editKB.value.name.trim(),
      description: editKB.value.description,
      tags: editKB.value.tags,
      chunk_size: editKB.value.chunk_size,
      chunk_overlap: editKB.value.chunk_overlap
    })
    if (result && result.status === 'ok') {
      showEditDialog.value = false
      showToast(t('knowledge.updateSuccess'))
      await loadKBs()
      // 若正在管理该知识库，同步刷新弹窗标题
      if (docManagerKB.value && docManagerKB.value.id === editKB.value.id) {
        docManagerKB.value.name = editKB.value.name.trim()
      }
    } else {
      editError.value = t('knowledge.saveFailed')
    }
  } catch (e) {
    editError.value = e instanceof Error ? e.message : String(e)
  } finally {
    editingKB.value = false
  }
}

async function openDocManager(kb) {
  docManagerKB.value = kb
  showDocManager.value = true
  await loadDocuments(kb)
}

async function loadDocuments(kb) {
  try {
    documents.value = await getDocuments(kb.id)
  } catch (e) {
    console.error('加载文档列表失败:', e)
  }
}

const addDocPath = ref('')

async function selectFiles() {
  try {
    const paths = await SelectMultipleFiles(t('knowledge.selectFilesDialog'))
    if (paths && paths.length > 0) {
      addDocPath.value = paths.join('\n')
    }
  } catch (e) {
    console.error('选择文件失败:', e)
  }
}

async function selectFolder() {
  try {
    const path = await SelectFolderForImport(t('knowledge.selectFolderDialog'))
    if (path) {
      addDocPath.value = addDocPath.value ? addDocPath.value + '\n' + path : path
    }
  } catch (e) {
    console.error('选择文件夹失败:', e)
  }
}

async function addDocuments() {
  if (!docManagerKB.value) return
  const path = addDocPath.value.trim()
  if (!path) {
    showToast(t('knowledge.selectPathRequired'), 'error')
    return
  }
  const paths = path.split('\n').map(p => p.trim()).filter(p => p)
  if (paths.length === 0) return

  addDocPath.value = ''
  importProgress.value = { show: true, percent: 0, message: t('knowledge.importing', { count: paths.length }) }

  try {
    const result = await addDocsAPI(docManagerKB.value.id, paths)
    const added = result?.added !== undefined ? result.added : paths.length
    const failed = result?.failed !== undefined ? result.failed : 0
    showToast(failed > 0
      ? t('knowledge.importSuccessPartial', { added, failed })
      : t('knowledge.importSuccess', { added }))
  } catch (e) {
    showToast(t('knowledge.importFailed', { message: e instanceof Error ? e.message : String(e) }), 'error')
  } finally {
    importProgress.value = { show: false, percent: 0, message: '' }
  }
  setTimeout(() => loadDocuments(docManagerKB.value), 2000)
}

async function openWriteDialog() {
  editingDoc.value = null
  writeDoc.value = { title: '', content: '' }
  writeError.value = ''
  showWriteDialog.value = true
}

async function saveDocument() {
  if (!docManagerKB.value) return
  if (!writeDoc.value.title.trim()) {
    writeError.value = t('knowledge.docTitleRequired')
    return
  }
  if (!writeDoc.value.content.trim()) {
    writeError.value = t('knowledge.docContentRequired')
    return
  }
  writeError.value = ''
  savingDoc.value = true

  try {
    await Promise.race([
      createDocument(
        docManagerKB.value.id,
        writeDoc.value.title,
        writeDoc.value.content,
        editingDoc.value ? editingDoc.value.id : undefined
      ),
      new Promise((_, reject) => setTimeout(() => reject(new Error(t('knowledge.saveTimeout'))), 30000))
    ])

    showWriteDialog.value = false
    editingDoc.value = null
    writeDoc.value = { title: '', content: '' }
    showToast(t('knowledge.docSaved'))
    setTimeout(() => loadDocuments(docManagerKB.value), 1000)
  } catch (e) {
    writeError.value = getShortErrorMessage(e, t('common.save'))
    console.error('Save document error:', e)
  } finally {
    savingDoc.value = false
  }
}

async function removeDocument(doc) {
  if (!docManagerKB.value) return
  try {
    await removeDocuments(docManagerKB.value.id, [doc.id])
    showToast(t('knowledge.docDeleted'))
    await loadDocuments(docManagerKB.value)
    await loadKBs()
  } catch (e) {
    showToast(t('knowledge.deleteDocFailed', { message: e instanceof Error ? e.message : String(e) }), 'error')
  }
}

async function rebuildIndex() {
  if (!docManagerKB.value) return
  try {
    await rebuildIndexAPI(docManagerKB.value.id)
    showToast(t('knowledge.rebuildStarted'))
  } catch (e) {
    showToast(t('knowledge.rebuildFailed', { message: e instanceof Error ? e.message : String(e) }), 'error')
  }
}

/** 外部（如「沉淀为 Wiki」跳转）要求刷新：重新拉知识库列表，并刷新当前展开的文档列表 */
async function refresh() {
  await loadKBs()
  if (docManagerKB.value) await loadDocuments(docManagerKB.value)
}

/** 普通搜索命中知识库文档后跳转进入：定位文档并直接打开查看弹窗 */
async function openDocument(kbId, docId) {
  if (!kbId || !docId) return
  try {
    if (kbs.value.length === 0) await loadKBs()
    const kb = kbs.value.find(k => k.id === kbId) || { id: kbId, name: '' }
    const docs = await getDocuments(kbId)
    const doc = docs.find(d => String(d.id) === String(docId))
    if (!doc) {
      console.error('知识库文档不存在:', kbId, docId)
      return
    }
    docManagerKB.value = kb
    documents.value = docs
    showDocManager.value = true
    await viewDocument(doc)
  } catch (e) {
    console.error('打开知识库文档失败:', e)
  }
}

async function viewDocument(doc) {
  viewingDoc.value = doc
  viewingContent.value = ''
  showViewDialog.value = true
  try {
    // 笔记推送文档以 media/<file> 相对引用媒体，先确保媒体目录已下发再解析
    await ensureNotesMediaDir()
    viewingContent.value = await getDocumentContent(doc.kb_id, doc.id)
  } catch (e) {
    console.error('获取文档内容失败:', e)
  }
}

function editCurrentDoc() {
  if (!viewingDoc.value) return
  editingDoc.value = viewingDoc.value
  writeDoc.value = {
    title: viewingDoc.value.file_name || '',
    content: viewingContent.value || ''
  }
  showViewDialog.value = false
  showWriteDialog.value = true
}

function editDocument(doc) {
  editingDoc.value = doc
  writeDoc.value = {
    title: doc.file_name || '',
    content: ''
  }
  showWriteDialog.value = true
  getDocumentContent(doc.kb_id, doc.id).then(content => {
    writeDoc.value.content = content
  }).catch(e => {
    console.error('获取文档内容失败:', e)
  })
}

async function aiExpand() {
  if (!aiAssistPrompt.value.trim()) return
  aiExpanding.value = true
  try {
    const text = await aiExpandAPI(aiAssistPrompt.value, writeDoc.value.content)
    if (text) {
      writeDoc.value.content = writeDoc.value.content
        ? writeDoc.value.content + '\n\n' + text
        : text
      aiAssistPrompt.value = ''
      showToast(t('knowledge.expandDone'))
    }
  } catch (e) {
    writeError.value = t('knowledge.expandFailed', { message: e instanceof Error ? e.message : String(e) })
  } finally {
    aiExpanding.value = false
  }
}

async function aiPolish() {
  if (!writeDoc.value.content.trim()) {
    writeError.value = t('knowledge.polishContentRequired')
    return
  }
  aiExpanding.value = true
  try {
    const text = await aiPolishAPI(writeDoc.value.content)
    if (text) {
      writeDoc.value.content = text
      showToast(t('knowledge.polishDone'))
    }
  } catch (e) {
    writeError.value = t('knowledge.polishFailed', { message: e instanceof Error ? e.message : String(e) })
  } finally {
    aiExpanding.value = false
  }
}

function statusText(status) {
  const map = {
    pending: t('knowledge.statusPending'),
    indexing: t('knowledge.statusIndexing'),
    ready: t('knowledge.statusReady'),
    error: t('knowledge.statusError')
  }
  return map[status] || status
}

function modeLabel(mode) {
  const map = {
    light: t('knowledge.modeLight'),
    local: t('knowledge.modeLocal'),
    online: t('knowledge.modeOnline'),
    custom: t('knowledge.modeCustom')
  }
  return map[mode] || mode
}

// ==================== 查看弹窗 Markdown 渲染（含图片/音频/视频内嵌） ====================
// 渲染实现与统一预览共用（utils/markdownRender）：marked → 媒体归一化 → 净化，
// 保证「搜索进来看」与「知识库页进来看」完全一致。

// 媒体相对引用基准：md 导入文档基于源文件目录；manual 推送文档基于 origin_path
// （推送时携带的真实来源路径，如笔记 md 镜像）；笔记的 media/ 引用由 mediaUrl 内部解析，不依赖基准目录
const mediaBaseDir = computed(() => {
  const doc = viewingDoc.value
  const p = doc?.source_path || ''
  if (!p) return ''
  let base = p
  if (doc?.file_type === 'manual') {
    // manual 文档的 source_path 指向 KB 自身 docs/<id>.txt，无媒体基准意义；
    // 仅当推送时携带了真实来源路径（origin_path）才有解析基准
    base = doc?.origin_path || ''
    if (!base) return ''
  }
  const i = Math.max(base.lastIndexOf('\\'), base.lastIndexOf('/'))
  return i > 0 ? base.slice(0, i) : ''
})

const renderedViewContent = computed(() =>
  renderMarkdownHtml(viewingContent.value, mediaBaseDir.value)
)

onMounted(loadKBs)

// 供父组件（App.vue）在插件请求「跳转到知识库创建界面」时调用
defineExpose({ openCreateDialog, openDocument, refresh })
</script>

<style scoped>
.kb-page { padding: 20px 0; } /* 宽度由全局 .content-width 统一约束；水平 padding 归零保证内容精确等宽 */
.kb-header { display: flex; justify-content: space-between; align-items: center; margin-bottom: 20px; }
.kb-header h2 { margin: 0; font-size: 20px; }
.kb-header-actions { display: flex; gap: 8px; align-items: center; }
/* btn-primary / btn-secondary 已由全局 ui-kit.css 基件统一提供（token 化），此处不再私写 */
.btn-small { background: #f5f5f5; border: 1px solid #ddd; padding: 4px 10px; border-radius: 4px; cursor: pointer; font-size: 12px; }
.btn-small:hover { background: #e8e8e8; }
.btn-small:disabled { opacity: 0.5; cursor: not-allowed; }
.btn-danger { color: #e74c3c; }
.btn-danger:hover { background: #fde8e8; }
.btn-tiny { background: none; border: 1px solid #ddd; padding: 2px 6px; border-radius: 3px; cursor: pointer; font-size: 11px; }
.btn-ai { background: #e8f4fd; color: #4a90d9; border-color: #b8d8f8; }
.btn-ai:hover { background: #d0e8fa; }
.btn-file { background: #e8f8e8; color: #27ae60; border-color: #b7e4b7; }
.btn-file:hover { background: #d0f0d0; }
.btn-primary-sm { background: #4a90d9; color: white; border: 1px solid #4a90d9; }
.btn-primary-sm:hover { background: #3a7bc8; }
.loading, .empty { text-align: center; padding: 40px; color: #999; }
.empty-hint { font-size: 13px; color: #bbb; margin-top: 8px; }
.kb-list { display: flex; flex-direction: column; gap: 12px; }
.kb-card { background: #fff; border: 1px solid #e8e8e8; border-radius: 8px; padding: 16px; transition: box-shadow 0.2s; }
.kb-card:hover { box-shadow: 0 2px 8px rgba(0,0,0,0.08); }
.kb-card-header { display: flex; align-items: center; gap: 8px; margin-bottom: 8px; }
.kb-icon { font-size: 20px; }
.kb-name { font-size: 16px; font-weight: 600; flex: 1; }
.kb-mode { background: #e8f4fd; color: #4a90d9; padding: 2px 8px; border-radius: 10px; font-size: 11px; }
.kb-desc { color: #666; font-size: 13px; margin: 4px 0 8px; }
.kb-tags { display: flex; flex-wrap: wrap; gap: 6px; margin-bottom: 8px; }
.kb-tag { background: #f0f0f0; color: #666; padding: 2px 8px; border-radius: 10px; font-size: 11px; }
.kb-stats { display: flex; gap: 16px; color: #999; font-size: 12px; margin-bottom: 10px; }
.kb-actions { display: flex; gap: 8px; }

.kb-sidebar-hint { margin-top: 20px; padding: 12px 16px; background: #f0f7ff; border: 1px solid #d0e3f7; border-radius: 8px; font-size: 13px; color: #4a90d9; text-align: center; }

.dialog-overlay { position: fixed; top: 0; left: 0; right: 0; bottom: 0; background: rgba(0,0,0,0.4); display: flex; align-items: center; justify-content: center; z-index: 1000; }
.dialog { background: #fff; border-radius: 12px; width: 460px; max-width: 90vw; max-height: 85vh; display: flex; flex-direction: column; box-shadow: 0 8px 32px rgba(0,0,0,0.15); }
.dialog-wide { width: 640px; }
.doc-manager-dialog { width: 700px; max-height: 80vh; }
.dialog-header { display: flex; justify-content: space-between; align-items: center; padding: 20px 24px 16px; border-bottom: 1px solid #f0f0f0; flex-shrink: 0; }
.dialog-header h3 { margin: 0; font-size: 17px; }
.dialog-close { background: none; border: none; font-size: 22px; cursor: pointer; color: #999; padding: 0; line-height: 1; }
.dialog-close:hover { color: #333; }
.dialog-body { padding: 20px 24px; overflow-y: auto; flex: 1; }
.doc-manager-body { padding: 16px 24px; }
.dialog-footer { display: flex; justify-content: flex-end; gap: 8px; padding: 16px 24px; border-top: 1px solid #f0f0f0; flex-shrink: 0; }

.form-group { margin-bottom: 14px; }
.form-group label { display: block; font-size: 13px; color: #666; margin-bottom: 4px; font-weight: 500; }
.form-group .required { color: #e74c3c; }
.form-group input, .form-group textarea, .form-group select { width: 100%; padding: 8px 10px; border: 1px solid #ddd; border-radius: 6px; font-size: 14px; box-sizing: border-box; font-family: inherit; }
.form-group input:focus, .form-group textarea:focus, .form-group select:focus { outline: none; border-color: #4a90d9; box-shadow: 0 0 0 2px rgba(74,144,217,0.15); }
.form-row { display: flex; gap: 12px; }
.form-row .form-group { flex: 1; }
.form-error { color: #e74c3c; font-size: 13px; margin-bottom: 12px; padding: 8px 12px; background: #fde8e8; border-radius: 4px; }
.field-hint { font-size: 11px; color: #999; margin-top: 4px; line-height: 1.5; }
.param-notice { font-size: 12px; color: #8a6d3b; background: #fcf8e3; border: 1px solid #faebcc; padding: 8px 12px; border-radius: 4px; margin-bottom: 12px; line-height: 1.6; }

.doc-toolbar { display: flex; flex-direction: column; gap: 8px; margin-bottom: 16px; }
.add-doc-row { display: flex; gap: 6px; align-items: center; }
.doc-actions-row { display: flex; gap: 6px; }
.add-doc-input { flex: 1; padding: 4px 8px; border: 1px solid #ddd; border-radius: 4px; font-size: 12px; }
.add-doc-input:focus { outline: none; border-color: #4a90d9; }

.import-progress { display: flex; align-items: center; gap: 10px; margin-bottom: 12px; padding: 8px 12px; background: #f8f9fb; border-radius: 6px; }
.import-progress-bar { flex: 1; height: 6px; background: #e0e0e0; border-radius: 3px; overflow: hidden; }
.import-progress-fill { height: 100%; background: #4a90d9; border-radius: 3px; transition: width 0.5s ease; }
.import-progress-text { font-size: 12px; color: #666; white-space: nowrap; }

.doc-list { display: flex; flex-direction: column; gap: 6px; }
.doc-item { display: flex; align-items: center; gap: 10px; padding: 8px; background: #fff; border: 1px solid #eee; border-radius: 4px; }
.doc-name { flex: 1; font-size: 13px; font-weight: 500; }
.doc-type { font-size: 11px; color: #999; background: #f5f5f5; padding: 1px 6px; border-radius: 3px; }
.doc-status { font-size: 11px; padding: 2px 6px; border-radius: 3px; }
.doc-status.ready { background: #e8f8e8; color: #27ae60; }
.doc-status.indexing { background: #fff3e0; color: #f39c12; }
.doc-status.error { background: #fde8e8; color: #e74c3c; }
.doc-status.pending { background: #f0f0f0; color: #999; }
.doc-error-msg { font-size: 11px; color: #e74c3c; max-width: 200px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.doc-chunks { color: #999; font-size: 11px; }

.toast { position: fixed; top: 20px; right: 20px; padding: 12px 20px; border-radius: 8px; font-size: 14px; z-index: 2000; animation: toast-in 0.3s ease; box-shadow: 0 4px 12px rgba(0,0,0,0.15); }
.toast.success { background: #e8f8e8; color: #27ae60; border: 1px solid #b7e4b7; }
.toast.error { background: #fde8e8; color: #e74c3c; border: 1px solid #f5c6c6; }
@keyframes toast-in { from { opacity: 0; transform: translateY(-10px); } to { opacity: 1; transform: translateY(0); } }

.editor-textarea { font-family: 'Consolas', 'Monaco', 'Courier New', monospace; font-size: 13px; line-height: 1.6; resize: vertical; }

.ai-assist-row { background: #f8f9fb; padding: 10px; border-radius: 6px; border: 1px solid #eef0f2; }
.ai-assist-inputs { display: flex; gap: 6px; }
.ai-assist-input { flex: 1; padding: 6px 10px; border: 1px solid #ddd; border-radius: 4px; font-size: 13px; }

.view-doc-meta { display: flex; gap: 16px; margin-bottom: 12px; font-size: 12px; color: #888; }
.view-doc-content { background: #f8f9fb; border: 1px solid #eee; border-radius: 6px; padding: 16px; max-height: 50vh; overflow-y: auto; font-size: 14px; line-height: 1.8; word-break: break-word; }
/* markdown 渲染基础样式（查看弹窗内联媒体：图片限宽、音视频自适应播放器） */
.view-doc-content.markdown-body h1, .view-doc-content.markdown-body h2, .view-doc-content.markdown-body h3,
.view-doc-content.markdown-body h4, .view-doc-content.markdown-body h5, .view-doc-content.markdown-body h6 { margin: 14px 0 8px; line-height: 1.4; }
.view-doc-content.markdown-body p { margin: 8px 0; }
.view-doc-content.markdown-body ul, .view-doc-content.markdown-body ol { margin: 8px 0; padding-left: 22px; }
.view-doc-content.markdown-body blockquote { margin: 8px 0; padding: 4px 12px; border-left: 3px solid #d0d7de; color: #666; background: #fff; border-radius: 0 4px 4px 0; }
.view-doc-content.markdown-body code { background: #eef0f4; padding: 1px 5px; border-radius: 3px; font-size: 13px; }
.view-doc-content.markdown-body pre { background: #282c34; color: #abb2bf; padding: 12px; border-radius: 6px; overflow-x: auto; }
.view-doc-content.markdown-body pre code { background: none; padding: 0; color: inherit; }
.view-doc-content.markdown-body table { border-collapse: collapse; margin: 8px 0; }
.view-doc-content.markdown-body th, .view-doc-content.markdown-body td { border: 1px solid #ddd; padding: 5px 10px; }
.view-doc-content.markdown-body a { color: #2563eb; }
.view-doc-content.markdown-body img { max-width: 100%; height: auto; border-radius: 6px; margin: 6px 0; }
.view-doc-content.markdown-body video, .view-doc-content.markdown-body audio { max-width: 100%; width: 100%; margin: 6px 0; border-radius: 6px; }
.view-doc-loading { text-align: center; padding: 40px; color: #999; }
</style>