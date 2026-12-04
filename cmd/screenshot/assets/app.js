/* 截图插件前端逻辑（拾趣拆分）：主界面 + 同页 HTML 全屏遮罩框选（微信式） */
(function () {
  'use strict';

  const API = window.go.pickup.HostService;
  const rt = window.runtime;
  const $ = (id) => document.getElementById(id);

  // ==================== 通用 ====================

  function setStatus(msg) { $('footerStatus').textContent = msg; }

  let toastTimer = null;
  function toast(msg) {
    setStatus(msg);
    const el = $('toast');
    el.textContent = msg;
    el.classList.remove('hidden');
    if (toastTimer) clearTimeout(toastTimer);
    toastTimer = setTimeout(() => el.classList.add('hidden'), 2200);
  }

  function fmtTime(ts) {
    if (!ts) return '';
    const d = new Date(ts);
    const pad = (n) => String(n).padStart(2, '0');
    return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
  }

  function escapeHtml(s) {
    return String(s == null ? '' : s).replace(/[&<>"']/g, (c) => ({
      '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'
    }[c]));
  }

  function clamp(v, lo, hi) { return Math.max(lo, Math.min(hi, v)); }

  // 通用确认弹窗：返回 Promise<boolean>（true=确定 / false=取消）
  let confirmResolve = null;
  function confirmDialog(title, msg) {
    return new Promise((resolve) => {
      confirmResolve = resolve;
      $('confirmTitle').textContent = title;
      $('confirmMsg').textContent = msg;
      $('confirmModal').classList.remove('hidden');
      $('confirmOk').focus();
    });
  }
  function closeConfirm(result) {
    $('confirmModal').classList.add('hidden');
    if (confirmResolve) { const r = confirmResolve; confirmResolve = null; r(result); }
  }

  async function init() {
    bindMain();
    bindShot();
    bindHotkey();
    rt.EventsOn('ocr:model-download', onOCRDownloadEvent);
    // 全局快捷键触发截图（插件常驻时窗口可能处于隐藏态，webview 事件仍然可达）
    rt.EventsOn('shot:trigger', () => { if (!shotActive && !shotBusy) startShot(); });
    refreshOCRStatus();
    loadScreenshotHistory();
    setStatus('就绪');
  }

  // ==================== 主界面：OCR 模型 ====================

  function bindMain() {
    $('shotTake').addEventListener('click', startShot);

    // 确认弹窗按钮
    $('confirmOk').addEventListener('click', () => closeConfirm(true));
    $('confirmCancel').addEventListener('click', () => closeConfirm(false));
    $('confirmModal').addEventListener('click', (e) => { if (e.target === $('confirmModal')) closeConfirm(false); });

    $('ocrDownload').addEventListener('click', async () => {
      // 模型已就绪：二次确认，避免误触覆盖（保留重新下载的修复入口）
      const st = await API.OCRStatus();
      if (st.ready) {
        const ok = await confirmDialog('模型已存在', `检测到 OCR 模型已就绪（${st.size_mb.toFixed(1)}MB），是否重新下载并覆盖？`);
        if (!ok) return;
      }
      $('ocrDownload').disabled = true;
      $('ocrModelStatus').textContent = '下载中…请稍候';
      try {
        await API.OCRDownloadModel();
        toast('模型下载完成');
      } catch (err) {
        toast('下载失败：' + err);
      }
      $('ocrDownload').disabled = false;
      refreshOCRStatus();
    });

    $('ocrImport').addEventListener('click', async () => {
      try {
        const dir = await API.OCRPickModelDir();
        if (!dir) return;
        await API.OCRImportModel(dir);
        toast('模型导入完成');
        refreshOCRStatus();
      } catch (err) { toast('导入失败：' + err); }
    });

    // OCR 引擎切换（本地轻量 / 本地高精度 / 云端），后端持久化记住选择
    $('ocrEngine').addEventListener('change', async () => {
      const v = $('ocrEngine').value;
      try {
        await API.OCREngineSet(v);
        toast('OCR 引擎已切换');
      } catch (err) {
        toast('切换失败：' + err);
      }
      refreshOCRStatus();
    });
  }

  // ==================== 主界面：全局快捷键 ====================

  let capturingHotkey = false;
  const HOTKEY_MODIFIER_FREE = /^F([1-9]|1[0-2])$|^PrintScreen$/;

  function bindHotkey() {
    // 页脚「退出」：绕过驻留拦截，彻底关闭插件进程（快捷键随之失效）
    $('appQuit').addEventListener('click', async () => { await API.CloseWindow(); });

    $('hotkeyEnabled').addEventListener('change', (e) => {
      const enabled = e.target.checked;
      const accel = $('hotkeyInput').value.trim();
      if (enabled && !accel) {
        e.target.checked = false;
        toast('请先点击输入框录制快捷键');
        return;
      }
      saveHotkey(enabled, accel);
    });

    $('hotkeyInput').addEventListener('click', () => {
      if (capturingHotkey) return;
      capturingHotkey = true;
      $('hotkeyInput').value = '按下组合键…（ESC 取消）';
      $('hotkeyInput').classList.add('capturing');
    });

    $('hotkeyInput').addEventListener('blur', () => {
      if (capturingHotkey) endHotkeyCapture(false, null, null);
    });

    // 录制阶段用捕获阶段拦截按键：防止 ESC 冒泡触发 abortShot 等既有快捷行为
    document.addEventListener('keydown', onHotkeyCaptureKeydown, true);

    $('hotkeyClear').addEventListener('click', async () => {
      $('hotkeyEnabled').checked = false;
      $('hotkeyInput').value = '';
      await saveHotkey(false, '');
    });

    refreshHotkey();
  }

  function onHotkeyCaptureKeydown(e) {
    if (!capturingHotkey) return;
    e.preventDefault();
    e.stopPropagation();
    if (e.key === 'Escape') { endHotkeyCapture(false, null, null); return; }

    const mods = [];
    if (e.ctrlKey) mods.push('Ctrl');
    if (e.shiftKey) mods.push('Shift');
    if (e.altKey) mods.push('Alt');
    if (e.metaKey) mods.push('Win');
    const key = hotkeyKeyDisplayName(e);

    if (!key) {
      // 仅修饰键 → 显示进行态；其他不支持的按键 → 提示可选范围
      $('hotkeyInput').value = mods.length
        ? mods.join('+') + '+…'
        : '不支持该按键（可用 A-Z / 0-9 / F1-F12 / Space / PrintScreen）';
      return;
    }
    // F1-F12 与 PrintScreen 可单独使用，其余必须带修饰键（与后端规则一致）
    if (!mods.length && !HOTKEY_MODIFIER_FREE.test(key)) {
      $('hotkeyInput').value = `${key}（需搭配 Ctrl/Shift/Alt/Win，或直接用 F1-F12 / PrintScreen）`;
      return;
    }
    endHotkeyCapture(true, mods, key);
  }

  // 按键名规范化（与后端 ParseHotkeyCombo 对齐）；返回空串表示不支持
  function hotkeyKeyDisplayName(e) {
    if (['Control', 'Shift', 'Alt', 'Meta'].includes(e.key)) return '';
    if (e.key === ' ') return 'Space';
    if (/^printscreen$/i.test(e.key.replace(/\s/g, ''))) return 'PrintScreen';
    if (/^[a-z]$/i.test(e.key)) return e.key.toUpperCase();
    if (/^[0-9]$/.test(e.key)) return e.key;
    if (/^F([1-9]|1[0-2])$/.test(e.key)) return e.key;
    return '';
  }

  function endHotkeyCapture(ok, mods, key) {
    capturingHotkey = false;
    $('hotkeyInput').classList.remove('capturing');
    if (!ok) { refreshHotkey(); return; }
    const combo = mods.concat(key).join('+');
    $('hotkeyInput').value = combo;
    // 直接沿用开关当前状态：开着就立即生效，关着仅保存组合键
    saveHotkey($('hotkeyEnabled').checked, combo);
  }

  async function saveHotkey(enabled, accel) {
    try {
      await API.HotkeySetConfig(enabled, accel);
      toast(enabled && accel ? `已启用全局快捷键：${accel}` : '已关闭全局快捷键');
    } catch (err) {
      toast('保存失败：' + String(err));
    }
    refreshHotkey();
  }

  async function refreshHotkey() {
    try {
      const cfg = await API.HotkeyGetConfig();
      $('hotkeyEnabled').checked = !!cfg.enabled;
      // 启用时回显生效中的组合键；未启用时回显已保存的组合键（便于再次开启）
      const accel = cfg.enabled ? (cfg.accelerator || '') : (cfg.saved || '');
      if (!capturingHotkey) $('hotkeyInput').value = accel;
      $('hotkeyHint').textContent = cfg.enabled
        ? `已启用 ${cfg.accelerator}：任意界面按下即进入截图。插件常驻后台，点 ✕ 仅隐藏窗口`
        : '未启用。启用后插件常驻后台：点 ✕ 仅隐藏窗口，页脚「退出」彻底关闭';
    } catch (err) {
      $('hotkeyHint').textContent = '读取快捷键配置失败：' + err;
    }
  }

  // 后台自动下载进度事件（宿主启动时模型缺失即触发自动下载）
  function onOCRDownloadEvent(e) {
    const el = $('ocrModelStatus');
    if (e.stage === 'start') {
      el.textContent = '自动下载模型中…';
      el.className = 'model-state';
    } else if (e.stage === 'file') {
      el.textContent = `下载 ${e.file}（${e.index}/${e.total}）…`;
    } else if (e.stage === 'done') {
      el.textContent = '模型就绪';
      el.className = 'model-state model-ready';
      toast('OCR 模型已就绪');
      refreshOCRStatus();
    } else if (e.stage === 'failed') {
      el.textContent = '自动下载失败，请点「下载模型」重试';
      el.className = 'model-state model-missing';
      toast('OCR 模型下载失败');
    }
  }

  // 各引擎提示文案
  const OCR_ENGINE_HINTS = {
    mobile: '提取文字使用本地轻量 OCR 引擎（PP-OCRv4），首次使用需下载约 13MB 模型',
    server: '本地高精度引擎（PP-OCRv4 server，约 190MB），识别更准但速度较慢，需单独下载模型',
    cloud:  '云端识别使用主程序「设置 → 大模型 → OCR 模型」的配置，识别失败自动回退本地模型',
  };

  async function refreshOCRStatus() {
    const st = await API.OCRStatus();
    const engine = st.engine || 'mobile';
    const sel = $('ocrEngine');
    if (sel.value !== engine) sel.value = engine;
    $('ocrEngineHint').textContent = OCR_ENGINE_HINTS[engine] || '';

    const el = $('ocrModelStatus');
    if (engine === 'cloud') {
      // 云端档：主显云端配置状态，副显本地保底模型状态
      const cloudPart = st.cloud_ready
        ? `云端就绪（${st.cloud_model}）`
        : '云端未配置（主程序 设置 → 大模型 → OCR 模型）';
      el.textContent = st.ready
        ? `${cloudPart} · 本地保底就绪（${st.size_mb.toFixed(1)}MB）`
        : `${cloudPart} · 本地保底未就绪`;
      el.className = 'model-state ' + (st.cloud_ready ? 'model-ready' : 'model-missing');
      return;
    }
    if (st.ready) {
      el.textContent = `模型就绪（${st.size_mb.toFixed(1)}MB）`;
      el.className = 'model-state model-ready';
    } else {
      const missing = [];
      if (!st.det_ready) missing.push('检测');
      if (!st.rec_ready) missing.push('识别');
      if (!st.dict_ready) missing.push('字典');
      el.textContent = `模型未就绪（缺少：${missing.join('、')}），请下载或导入`;
      el.className = 'model-state model-missing';
    }
  }

  // ==================== 主界面：截图历史 ====================

  async function loadScreenshotHistory() {
    const items = await API.HistoryList('screenshot', '', 60);
    const grid = $('shotHistory');
    grid.innerHTML = '';
    $('shotEmpty').classList.toggle('hidden', !items || items.length === 0);
    for (const it of items || []) {
      const url = await API.ImageToDataURL(it.content);
      const cell = document.createElement('div');
      cell.className = 'thumb';
      cell.innerHTML = `
        <img src="${url}" alt="截图" />
        <div class="thumb-meta">${fmtTime(it.created_at)}</div>
        <div class="thumb-actions">
          <button class="icon-btn" title="预览" data-act="preview">👁</button>
          <button class="icon-btn" title="复制" data-act="copy">📋</button>
          <button class="icon-btn" title="删除" data-act="del">🗑</button>
        </div>`;
      cell.addEventListener('click', async (e) => {
        const act = e.target.closest('button')?.dataset.act;
        if (act === 'copy') { await API.ClipboardCopyImageFromPath(it.content); toast('已复制到剪贴板'); }
        else if (act === 'del') { await API.HistoryDelete(it.id); loadScreenshotHistory(); }
        else { showImage(it.content); }
      });
      grid.appendChild(cell);
    }
  }

  async function showImage(path) {
    try {
      const url = await API.ImageToDataURL(path);
      $('modalImage').src = url;
      $('imageModal').classList.remove('hidden');
      $('modalCopy').onclick = async () => { await API.ClipboardCopyImageFromPath(path); toast('已复制到剪贴板'); };
      $('modalClose').onclick = () => $('imageModal').classList.add('hidden');
    } catch (err) { toast('预览失败：' + err); }
  }

  // ==================== 截图遮罩层 ====================

  let shotBusy = false;    // 防重入（与 pickup 的 shotBusy 同模式）
  let submitting = false;  // 提交中（保存/提取文字）防重复点击
  let shotActive = false;  // 遮罩是否处于激活状态
  let imgReady = false;    // 全屏截图是否已加载完成（加载完成前不允许框选）
  let dragging = false;
  let hasSel = false;
  let startX = 0, startY = 0;
  let sel = { x: 0, y: 0, w: 0, h: 0 }; // 选区（CSS 像素）

  function bindShot() {
    const layer = $('shotLayer');
    layer.addEventListener('mousedown', onShotMouseDown);
    document.addEventListener('mousemove', onShotMouseMove);
    document.addEventListener('mouseup', onShotMouseUp);
    // 右键 → 取消
    layer.addEventListener('contextmenu', (e) => { e.preventDefault(); abortShot(); });
    // ESC → 取消
    document.addEventListener('keydown', (e) => {
      if (e.key === 'Escape' && shotActive) { e.preventDefault(); abortShot(); }
    });
    // 图片加载完成：标记就绪，隐藏加载提示
    $('shotImg').addEventListener('load', () => {
      if ($('shotImg').naturalWidth > 0) {
        imgReady = true;
        $('shotHint').classList.add('hidden');
        setStatus('拖拽框选区域 · 右键 / ESC 取消');
      }
    });
    // 工具栏按钮不参与框选拖拽
    $('shotTools').addEventListener('mousedown', (e) => e.stopPropagation());
    $('shotSave').addEventListener('click', confirmShot);
    $('shotOcr').addEventListener('click', ocrShot);
    $('shotCancel').addEventListener('click', abortShot);
  }

  async function startShot() {
    if (shotBusy) return;
    shotBusy = true;
    // 先铺一层暗色遮罩并隐藏主界面：窗口全屏显示的瞬间不会闪出主界面
    enterShotMode();
    try {
      const info = await API.ShotBegin();
      loadShotImage(info.dataURL);
    } catch (err) {
      exitShotMode();
      toast('启动截图失败：' + err);
    }
  }

  // 进入遮罩层（加载态：仅暗色 + 提示，等待 ShotBegin 返回 dataURL）
  function enterShotMode() {
    shotActive = true;
    imgReady = false;
    dragging = false;
    hasSel = false;
    document.body.classList.add('shot-mode');
    $('shotLayer').classList.remove('hidden');
    $('shotMask').style.display = 'block';
    $('shotSel').classList.add('hidden');
    $('shotTools').classList.add('hidden');
    $('shotHint').classList.remove('hidden');
    $('shotHint').textContent = '正在截取屏幕…';
    resetSel();
    setStatus('正在截取屏幕…');
  }

  // 加载全屏截图（dataURL 相同时也保证能置为就绪）
  function loadShotImage(src) {
    const img = $('shotImg');
    imgReady = false;
    img.onload = () => {
      if (img.naturalWidth > 0) {
        imgReady = true;
        $('shotHint').classList.add('hidden');
        setStatus('拖拽框选区域 · 右键 / ESC 取消');
      }
    };
    img.src = src;
    if (img.complete && img.naturalWidth > 0) {
      imgReady = true;
      $('shotHint').classList.add('hidden');
      setStatus('拖拽框选区域 · 右键 / ESC 取消');
    }
  }

  function exitShotMode() {
    shotActive = false;
    imgReady = false;
    dragging = false;
    hasSel = false;
    submitting = false;
    shotBusy = false;
    document.body.classList.remove('shot-mode');
    $('shotLayer').classList.add('hidden');
    $('shotTools').classList.add('hidden');
    $('shotSel').classList.add('hidden');
  }

  function resetSel() {
    hasSel = false;
    sel = { x: 0, y: 0, w: 0, h: 0 };
    $('shotSel').classList.add('hidden');
    $('shotTools').classList.add('hidden');
    $('shotMask').style.display = 'block'; // 无选区时整体暗化
  }

  function onShotMouseDown(e) {
    if (!shotActive || !imgReady) return;
    if (e.button !== 0) return; // 仅左键框选
    dragging = true;
    hasSel = false;
    startX = clamp(e.clientX, 0, window.innerWidth);
    startY = clamp(e.clientY, 0, window.innerHeight);
    sel = { x: startX, y: startY, w: 0, h: 0 };
    // 隐藏整体暗色层，改用选区 box-shadow 挖洞暗化
    $('shotMask').style.display = 'none';
    $('shotSel').classList.remove('hidden');
    $('shotTools').classList.add('hidden');
    renderSel();
    e.preventDefault();
  }

  function onShotMouseMove(e) {
    if (!dragging) return;
    const x = clamp(e.clientX, 0, window.innerWidth);
    const y = clamp(e.clientY, 0, window.innerHeight);
    sel = {
      x: Math.min(startX, x),
      y: Math.min(startY, y),
      w: Math.abs(x - startX),
      h: Math.abs(y - startY),
    };
    renderSel();
  }

  function onShotMouseUp() {
    if (!dragging) return;
    dragging = false;
    if (sel.w >= 2 && sel.h >= 2) {
      hasSel = true;
      positionTools();
    } else {
      resetSel();
    }
  }

  // 绘制选区边框 + 尺寸标注
  function renderSel() {
    const s = $('shotSel');
    s.style.left = sel.x + 'px';
    s.style.top = sel.y + 'px';
    s.style.width = sel.w + 'px';
    s.style.height = sel.h + 'px';

    const label = $('shotSize');
    const rect = s.getBoundingClientRect();
    label.textContent = `${Math.round(rect.width)} × ${Math.round(rect.height)}`;
    // 标注默认在选区上方；上方空间不足时移到选区内部
    label.style.top = sel.y < 26 ? '2px' : '-22px';
  }

  // 工具栏位置：优先贴在选区下方，空间不足则移到上方
  function positionTools() {
    const t = $('shotTools');
    t.classList.remove('hidden');
    const tw = t.offsetWidth || 280;
    const th = t.offsetHeight || 40;
    let left = sel.x;
    let top = sel.y + sel.h + 10;
    if (top + th > window.innerHeight) top = sel.y - th - 10;
    if (top < 0) top = sel.y + sel.h + 10;
    if (left + tw > window.innerWidth) left = window.innerWidth - tw - 8;
    if (left < 8) left = 8;
    t.style.left = left + 'px';
    t.style.top = top + 'px';
  }

  // 按图像原始分辨率换算并裁剪出 PNG dataURL
  function cropToDataURL() {
    const img = $('shotImg');
    if (!img.naturalWidth || !img.clientWidth || !img.clientHeight) return '';
    const scaleX = img.naturalWidth / img.clientWidth;
    const scaleY = img.naturalHeight / img.clientHeight;

    let sx = Math.round(sel.x * scaleX);
    let sy = Math.round(sel.y * scaleY);
    let sw = Math.round(sel.w * scaleX);
    let sh = Math.round(sel.h * scaleY);

    if (sx < 0) sx = 0;
    if (sy < 0) sy = 0;
    if (sx + sw > img.naturalWidth) sw = img.naturalWidth - sx;
    if (sy + sh > img.naturalHeight) sh = img.naturalHeight - sy;
    if (sw < 1 || sh < 1) return '';

    const canvas = document.createElement('canvas');
    canvas.width = sw;
    canvas.height = sh;
    const ctx = canvas.getContext('2d');
    if (!ctx) throw new Error('无法创建图像画布（选区可能过大）');
    ctx.drawImage(img, sx, sy, sw, sh, 0, 0, sw, sh);
    return canvas.toDataURL('image/png');
  }

  // 保存选区
  async function confirmShot() {
    if (submitting || !hasSel || !imgReady) return;
    submitting = true;
    try {
      const dataURL = cropToDataURL();
      if (!dataURL) { toast('截图区域无效，请重新框选'); return; }
      const res = await API.ShotSave(dataURL);
      exitShotMode();
      toast(`已保存并复制到剪贴板（${res.w}×${res.h}）`);
      loadScreenshotHistory();
    } catch (err) {
      toast('保存失败：' + err);
      try { await API.ShotAbort(); } catch (_) { /* 忽略 */ }
      exitShotMode();
    } finally {
      submitting = false;
    }
  }

  // 提取选区文字
  async function ocrShot() {
    if (submitting || !hasSel || !imgReady) return;
    submitting = true;
    try {
      // 引擎不可用：提示并退出截图模式（遮罩下无法下载模型/配置云端）
      const st = await API.OCRStatus();
      const cloudUsable = st.engine === 'cloud' && st.cloud_ready;
      if (!st.ready && !cloudUsable) {
        try { await API.ShotAbort(); } catch (_) { /* 忽略 */ }
        exitShotMode();
        toast(st.engine === 'cloud'
          ? '云端 OCR 未配置，请到主程序「设置 → 大模型」填写；本地模型也未就绪'
          : 'OCR 模型未就绪，请先在主界面下载或导入模型');
        return;
      }
      const dataURL = cropToDataURL();
      if (!dataURL) { toast('截图区域无效，请重新框选'); return; }
      setStatus('识别中…');
      const res = await API.ShotOCR(dataURL);
      exitShotMode();
      showOCRResult(res.text);
      toast('已提取文字并复制到剪贴板');
    } catch (err) {
      toast('提取文字失败：' + err);
      try { await API.ShotAbort(); } catch (_) { /* 忽略 */ }
      exitShotMode();
    } finally {
      submitting = false;
    }
  }

  // 取消截图
  async function abortShot() {
    // 加载中不响应（避免与 ShotBegin 的窗口显示竞态）；加载完成后才允许取消
    if (!shotActive || !imgReady) return;
    try { await API.ShotAbort(); } catch (_) { /* 忽略 */ }
    exitShotMode();
    toast('已取消截图');
  }

  // OCR 结果面板（文本已复制到剪贴板）
  function showOCRResult(text) {
    $('ocrText').value = text || '未识别到文字';
    $('ocrPanel').classList.remove('hidden');
    $('ocrCopy').onclick = async () => { await API.ClipboardCopyText(text || ''); toast('已复制'); };
    $('ocrClose').onclick = () => $('ocrPanel').classList.add('hidden');
  }

  // ==================== 启动 ====================

  window.addEventListener('DOMContentLoaded', init);
})();
