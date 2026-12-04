/* 剪贴板插件前端逻辑（拾趣拆分）：历史记录/搜索/筛选/缩略图/悬浮预览/键盘导航/OCR/设置 */
(function () {
  'use strict';

  const API = window.go.pickup.HostService;
  const rt = window.runtime;
  const $ = (id) => document.getElementById(id);

  const state = {
    filter: 'all',   // all | text | image
    items: [],       // 当前渲染条目
    sel: -1,         // 键盘选中索引
    hoverTimer: 0,
    hidden: false,   // 窗口隐藏（常驻托盘）时不渲染列表，避免后台反复解码图片
    reloadTimer: 0,  // clipboard:recorded 抖动合并计时器
    maxKeep: 50,     // 记录保留档位（50/200/500），列表按该上限拉取
  };

  let loadSeq = 0;   // 刷新代次：丢弃隐藏/新刷新期间返回的过期结果
  let hoverSeq = 0;  // 悬浮预览代次：鼠标移出后作废在途请求

  // ==================== 通用 ====================

  function fmtTime(ts) {
    if (!ts) return '';
    const d = new Date(ts);
    const pad = (n) => String(n).padStart(2, '0');
    return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
  }

  function fmtSize(n) {
    if (!n || n <= 0) return '';
    if (n < 1024) return n + ' B';
    if (n < 1024 * 1024) return (n / 1024).toFixed(1) + ' KB';
    return (n / 1024 / 1024).toFixed(1) + ' MB';
  }

  function setStatus(msg) { $('footerStatus').textContent = msg; }

  function toast(msg) { setStatus(msg); }

  async function confirmDialog(text) {
    return new Promise((resolve) => {
      $('confirmText').textContent = text;
      $('confirmModal').classList.remove('hidden');
      const done = (val) => {
        $('confirmModal').classList.add('hidden');
        $('confirmOk').onclick = null;
        $('confirmCancel').onclick = null;
        resolve(val);
      };
      $('confirmOk').onclick = () => done(true);
      $('confirmCancel').onclick = () => done(false);
    });
  }

  function escapeHtml(s) {
    return String(s == null ? '' : s).replace(/[&<>"']/g, (c) => ({
      '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;'
    }[c]));
  }

  function clampInt(v, min, max, def) {
    const n = parseInt(v, 10);
    if (isNaN(n)) return def;
    return Math.min(max, Math.max(min, n));
  }

  // ==================== 剪贴板历史 ====================

  function initClipboard() {
    $('clipSearch').addEventListener('input', () => loadClipboard());
    $('clipTabs').addEventListener('click', (e) => {
      const tab = e.target.closest('.tab');
      if (!tab) return;
      state.filter = tab.dataset.filter;
      document.querySelectorAll('#clipTabs .tab').forEach((t) => t.classList.toggle('active', t === tab));
      loadClipboard();
    });
    $('clipPause').addEventListener('click', async () => {
      const paused = await API.ClipboardIsPaused();
      await API.ClipboardSetPaused(!paused);
      setPauseBtn(!paused);
      toast(paused ? '已暂停记录' : '已恢复记录');
    });
    $('clipClear').addEventListener('click', async () => {
      if (await confirmDialog('确认清空全部剪贴板历史？（置顶条目不受影响）')) {
        await API.HistoryClear('text');
        await API.HistoryClear('image');
        loadClipboard();
        toast('已清空');
      }
    });
    $('clipSettings').addEventListener('click', openSettings);
    // 剪贴板事件做 150ms 抖动合并：连续复制时只刷新一次，避免每次复制都整页重建列表
    rt.EventsOn('clipboard:recorded', () => {
      if (state.hidden) return; // 隐藏态不渲染，等窗口显示时统一刷新
      scheduleReload();
    });
    // 常驻托盘隐藏：释放列表 DOM 与图片引用（隐藏窗口仍保留已解码位图是常驻内存大头）
    rt.EventsOn('pickup:window-hidden', () => {
      state.hidden = true;
      releaseList();
    });
    rt.EventsOn('pickup:window-shown', () => {
      state.hidden = false;
      loadClipboard();
    });
    document.addEventListener('keydown', onKeydown);
    bootstrap();
    refreshPauseBtn();
  }

  // bootstrap 初始化：先取保留档位与窗口可见性，再决定是否渲染列表
  async function bootstrap() {
    try {
      const st = await API.ClipboardSettingsGet();
      if (st && st.max_keep > 0) state.maxKeep = st.max_keep;
    } catch (e) { /* 读取失败按默认 50 */ }
    try { state.hidden = !!(await API.WindowIsHidden()); } catch (e) { state.hidden = false; }
    if (!state.hidden) loadClipboard();
  }

  function scheduleReload() {
    clearTimeout(state.reloadTimer);
    state.reloadTimer = setTimeout(loadClipboard, 150);
  }

  // releaseList 清空列表 DOM 与预览大图引用，让 WebView 释放已解码的图片位图
  function releaseList() {
    loadSeq++;
    clearTimeout(state.reloadTimer);
    state.items = [];
    state.sel = -1;
    $('clipList').innerHTML = '';
    $('hoverPreviewImg').removeAttribute('src');
    $('modalImage').removeAttribute('src');
    $('hoverPreview').classList.add('hidden');
    $('imageModal').classList.add('hidden');
  }

  function setPauseBtn(paused) {
    $('clipPause').textContent = paused ? '恢复记录' : '暂停记录';
  }

  async function refreshPauseBtn() {
    try { setPauseBtn(await API.ClipboardIsPaused()); } catch (e) { /* 忽略 */ }
  }

  async function refreshStats() {
    try {
      const st = (await API.HistoryStats()) || {};
      $('footerStats').textContent = `文本 ${st.text || 0} 条 · 图片 ${st.image || 0} 张`;
    } catch (e) { /* 忽略 */ }
  }

  async function loadClipboard() {
    if (state.hidden) return; // 隐藏态不刷新，避免常驻后台反复解码缩略图
    const seq = ++loadSeq;
    hideHoverPreview();
    const kw = $('clipSearch').value.trim();
    const wantText = state.filter !== 'image';
    const wantImage = state.filter !== 'text';
    // 列表条数与保留档位一致：选 500 档时仍能看到全部历史
    const [texts, images] = await Promise.all([
      wantText ? API.HistoryList('text', kw, state.maxKeep) : Promise.resolve([]),
      wantImage ? API.HistoryList('image', kw, state.maxKeep) : Promise.resolve([]),
    ]);
    if (seq !== loadSeq || state.hidden) return; // 期间被隐藏或有更新的刷新，丢弃本次结果
    // 合并两个列表后按「置顶优先 + 最后使用时间倒序 + id 兜底」重排。
    // 不能按 id 倒序：文本/图片去重命中只刷新 created_at 而不改 id，
    // 按 id 排会让刚重新复制的旧条目停留在原位，用户误以为没有记录。
    const ts = (x) => {
      const t = Date.parse(x.created_at || '');
      return Number.isNaN(t) ? 0 : t;
    };
    const all = [...(texts || []), ...(images || [])].sort((a, b) =>
      (b.pinned ? 1 : 0) - (a.pinned ? 1 : 0) || ts(b) - ts(a) || b.id - a.id);
    state.items = all;
    state.sel = -1;
    const list = $('clipList');
    list.innerHTML = '';
    $('clipEmpty').classList.toggle('hidden', all.length > 0);
    all.forEach((it, idx) => list.appendChild(buildItem(it, idx)));
    refreshStats();
  }

  function buildItem(it, idx) {
    const div = document.createElement('div');
    // 类型色块区分：kind-text=蓝条 / kind-image=绿条（样式见 styles.css）
    div.className = 'item kind-' + (it.kind === 'image' ? 'image' : 'text') + (it.pinned ? ' pinned' : '');
    div.dataset.idx = idx;
    const meta = it.meta || {};

    if (it.kind === 'image') {
      const w = +meta.w > 0 ? meta.w : '';
      const h = +meta.h > 0 ? meta.h : '';
      const dim = w && h ? `${w}×${h}` : '';
      const size = meta.size ? fmtSize(+meta.size) : '';
      const ocr = (meta.ocr_text || '').trim();
      const title = ocr ? ocr.replace(/\s+/g, ' ').slice(0, 80) : '图片';
      div.innerHTML = `
        <img class="item-cover" alt="" />
        <div class="item-body">
          <div class="item-title">${escapeHtml(title)}</div>
          <div class="item-sub"><span class="kind-chip kind-image-chip">图片</span>${escapeHtml([dim, size].filter(Boolean).join(' · '))}${ocr ? ' · 含文字' : ''}</div>
        </div>
        <div class="item-foot">
          <span class="item-time">${fmtTime(it.created_at)}</span>
          <div class="item-actions">
            <button class="icon-btn" title="预览" data-act="preview">👁</button>
            <button class="icon-btn" title="复制" data-act="copy">📋</button>
            <button class="icon-btn" title="推荐到知识库" data-act="kb">📚</button>
            <button class="icon-btn" title="置顶" data-act="pin">${it.pinned ? '⭐' : '☆'}</button>
            <button class="icon-btn" title="删除" data-act="del">🗑</button>
          </div>
        </div>`;
      // 封面异步加载（后端缩放 + 内存缓存）
      const img = div.querySelector('.item-cover');
      API.ThumbnailDataURL(it.content, 320).then((url) => {
        if (img.isConnected) img.src = url; // 列表已释放/重建时不再挂图，避免保留过期 dataURL
      }).catch(() => { /* 加载失败保持占位 */ });
      // 悬浮预览大图（延迟 300ms 触发）
      div.addEventListener('mouseenter', (e) => scheduleHoverPreview(it, e));
      div.addEventListener('mousemove', moveHoverPreview);
      div.addEventListener('mouseleave', hideHoverPreview);
    } else {
      div.innerHTML = `
        <div class="item-body">
          <div class="item-title">${escapeHtml(it.content || '')}</div>
          <div class="item-sub"><span class="kind-chip kind-text-chip">文本</span>${it.content ? it.content.length : 0} 字</div>
        </div>
        <div class="item-foot">
          <span class="item-time">${fmtTime(it.created_at)}</span>
          <div class="item-actions">
            <button class="icon-btn" title="复制" data-act="copy">📋</button>
            <button class="icon-btn" title="推荐到知识库" data-act="kb">📚</button>
            <button class="icon-btn" title="置顶" data-act="pin">${it.pinned ? '⭐' : '☆'}</button>
            <button class="icon-btn" title="删除" data-act="del">🗑</button>
          </div>
        </div>`;
    }

    div.addEventListener('click', async (e) => {
      const act = e.target.closest('button')?.dataset.act;
      if (act === 'copy') { await copyItem(it); }
      else if (act === 'pin') { await API.HistoryPin(it.id, !it.pinned); loadClipboard(); }
      else if (act === 'del') { await API.HistoryDelete(it.id); loadClipboard(); }
      else if (act === 'preview') { hideHoverPreview(); showImage(it.content); }
      else if (act === 'kb') { await recommendToKB(it); }
      else if (it.kind === 'text') { await copyItem(it); }
    });
    return div;
  }

  async function copyItem(it) {
    if (it.kind === 'image') { await API.ClipboardCopyImageFromPath(it.content); }
    else { await API.ClipboardCopyText(it.content); }
    toast('已复制到剪贴板');
  }

  // ==================== 推荐到知识库 ====================

  // 从文本提取文档标题（取首个非空行，超长截断）
  function deriveTitle(text, fallback) {
    const line = String(text || '').split(/\r?\n/).find((s) => s.trim());
    const t = (line || '').trim();
    if (!t) return fallback;
    return t.length > 40 ? t.slice(0, 40) + '…' : t;
  }

  // 打开知识库选择弹窗，返回选中的知识库 id（取消返回 null）
  function pickKnowledgeBase(kbs) {
    return new Promise((resolve) => {
      const sel = $('kbSelect');
      sel.innerHTML = '';
      kbs.forEach((kb) => {
        const opt = document.createElement('option');
        opt.value = kb.id;
        opt.textContent = `${kb.name}（${kb.doc_count || 0} 篇）`;
        sel.appendChild(opt);
      });
      $('kbModal').classList.remove('hidden');
      const done = (val) => {
        $('kbModal').classList.add('hidden');
        $('kbOk').onclick = null;
        $('kbCancel').onclick = null;
        resolve(val);
      };
      $('kbOk').onclick = () => done(sel.value || null);
      $('kbCancel').onclick = () => done(null);
    });
  }

  // 条目「推荐到知识库」主流程：无库则引导创建，有库则让用户选择目标库
  async function recommendToKB(it) {
    // 1) 组装推送内容（图片以其 OCR 文字为内容；无 OCR 则无法推荐）
    let title = '';
    let content = '';
    if (it.kind === 'image') {
      const ocr = ((it.meta || {}).ocr_text || '').trim();
      if (!ocr) { toast('该图片没有可用的文字（OCR）内容，无法推荐'); return; }
      title = '剪贴板图片 · ' + fmtTime(it.created_at);
      content = ocr;
    } else {
      content = String(it.content || '').trim();
      if (!content) { toast('内容为空，无法推荐'); return; }
      title = deriveTitle(content, '剪贴板文本 · ' + fmtTime(it.created_at));
    }

    // 2) 检查知识库可用性（未启用智能工坊 → 提示；已启用但无库 → 引导创建）
    let check;
    try { check = await API.KBPushCheck(); }
    catch (err) { toast('知识库功能不可用：' + err); return; }
    if (!check || !check.available) {
      toast(check && check.message ? check.message : '知识库功能不可用');
      return;
    }
    if (check.reason === 'no_kb' || !(check.kbs || []).length) {
      if (await confirmDialog('尚未创建知识库。是否现在前往创建？')) {
        try { await API.KBOpenCreatePage(); toast('已切换到知识库创建界面'); }
        catch (err) { toast('打开创建界面失败：' + err); }
      }
      return;
    }

    // 3) 选择目标知识库并推送
    const kbID = await pickKnowledgeBase(check.kbs || []);
    if (!kbID) return;
    setStatus('正在推荐到知识库…');
    try {
      await API.KBPushDocument(kbID, title, content);
      toast('已推荐到知识库');
    } catch (err) { toast('推荐失败：' + err); }
  }

  // ==================== 悬浮预览 ====================

  function scheduleHoverPreview(it, e) {
    clearTimeout(state.hoverTimer);
    const seq = ++hoverSeq;
    state.hoverTimer = setTimeout(async () => {
      try {
        // 悬浮框最大 320×240，用 512px 缩略图足够清晰；原图 dataURL 动辄数 MB，
        // 每次悬浮都传输/解码原图会让 WebView 常驻内存持续抬高
        const url = await API.ThumbnailDataURL(it.content, 512);
        if (seq !== hoverSeq) return; // 鼠标已移出/切换条目，丢弃在途结果
        $('hoverPreviewImg').src = url;
        $('hoverPreview').classList.remove('hidden');
        moveHoverPreview(e);
      } catch (err) { /* 静默失败 */ }
    }, 300);
  }

  function moveHoverPreview(e) {
    const box = $('hoverPreview');
    if (box.classList.contains('hidden')) return;
    const pad = 16;
    const w = box.offsetWidth || 320;
    const h = box.offsetHeight || 240;
    let x = e.clientX + pad, y = e.clientY + pad;
    if (x + w > window.innerWidth - 8) x = e.clientX - w - pad;
    if (y + h > window.innerHeight - 8) y = Math.max(8, window.innerHeight - h - 8);
    box.style.left = x + 'px';
    box.style.top = y + 'px';
  }

  function hideHoverPreview() {
    clearTimeout(state.hoverTimer);
    hoverSeq++; // 作废在途的预览请求
    $('hoverPreview').classList.add('hidden');
    $('hoverPreviewImg').removeAttribute('src'); // 释放已解码位图
  }

  // ==================== 键盘导航 ====================

  function onKeydown(e) {
    // 设置弹窗内：Esc 关闭，其余保持默认输入
    if (!$('settingsModal').classList.contains('hidden')) {
      if (e.key === 'Escape') { closeSettings(); e.preventDefault(); }
      return;
    }
    if (!$('imageModal').classList.contains('hidden') || !$('confirmModal').classList.contains('hidden')) {
      return; // 预览/确认弹窗保持默认
    }
    if (!$('kbModal').classList.contains('hidden')) {
      if (e.key === 'Escape') { $('kbCancel').click(); e.preventDefault(); }
      return; // 知识库选择弹窗打开时不做列表导航
    }
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      const n = state.items.length;
      if (!n) return;
      if (state.sel < 0) state.sel = e.key === 'ArrowDown' ? 0 : n - 1;
      else state.sel = Math.min(n - 1, Math.max(0, state.sel + (e.key === 'ArrowDown' ? 1 : -1)));
      updateSelection();
    } else if (e.key === 'Enter') {
      if (state.sel >= 0 && state.sel < state.items.length) {
        e.preventDefault();
        copyItem(state.items[state.sel]);
      }
    } else if (e.key === 'Escape') {
      if (document.activeElement === $('clipSearch') && $('clipSearch').value) {
        $('clipSearch').value = '';
        loadClipboard();
      } else if (state.sel >= 0) {
        state.sel = -1;
        updateSelection();
      } else if (document.activeElement === $('clipSearch')) {
        document.activeElement.blur();
      }
    } else if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'f') {
      e.preventDefault();
      $('clipSearch').focus();
      $('clipSearch').select();
    }
  }

  function updateSelection() {
    document.querySelectorAll('#clipList .item').forEach((el) => {
      el.classList.toggle('selected', +el.dataset.idx === state.sel);
    });
    const el = document.querySelector(`#clipList .item[data-idx="${state.sel}"]`);
    if (el) el.scrollIntoView({ block: 'nearest' });
  }

  // ==================== 图片预览弹窗 ====================

  async function showImage(path) {
    try {
      const url = await API.ImageToDataURL(path);
      if (state.hidden) return; // 等待期间窗口已隐藏，不再挂载大图
      $('modalImage').src = url;
      $('imageModal').classList.remove('hidden');
      $('modalCopy').onclick = async () => { await API.ClipboardCopyImageFromPath(path); toast('已复制到剪贴板'); };
      $('modalClose').onclick = () => {
        $('imageModal').classList.add('hidden');
        $('modalImage').removeAttribute('src'); // 关闭即释放原图解码位图
      };
    } catch (err) { toast('预览失败：' + err); }
  }

  // ==================== 设置弹窗 ====================

  async function openSettings() {
    try {
      const st = await API.ClipboardSettingsGet();
      $('setMaxKeep').value = String(st.max_keep); // 三档选择（50/200/500）
      $('setCleanDays').value = st.clean_days;
      $('setOCR').checked = !!st.ocr_search;
      $('settingsModal').classList.remove('hidden');
    } catch (err) { toast('读取设置失败：' + err); }
  }

  function closeSettings() { $('settingsModal').classList.add('hidden'); }

  function initSettings() {
    $('setSave').addEventListener('click', async () => {
      const st = {
        max_keep: clampInt($('setMaxKeep').value, 50, 500, 50),
        clean_days: clampInt($('setCleanDays').value, 0, 365, 0),
        ocr_search: $('setOCR').checked,
      };
      try {
        await API.ClipboardSettingsSave(st);
        state.maxKeep = st.max_keep; // 立即按新档位拉取列表
        closeSettings();
        toast(st.max_keep > 50 ? '设置已保存（条数越多，内存与磁盘占用越高）' : '设置已保存');
        loadClipboard();
      } catch (err) { toast('保存失败：' + err); }
    });
    $('setCancel').addEventListener('click', closeSettings);
  }

  // ==================== 启动 ====================

  window.addEventListener('DOMContentLoaded', () => {
    initClipboard();
    initSettings();
  });
})();
