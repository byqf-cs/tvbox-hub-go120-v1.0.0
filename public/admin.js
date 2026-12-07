/* 后台管理 —— 增删改 + 导入导出（若服务端启用 ADMIN_PASS 则需登录） */
const state = {
  items: [],
  status: new Map(),
  keyword: '',
  filter: 'all',
  pubFilter: 'all',    // all | on | off（是否已发布到前台）
  sort: 'none',        // none | asc | desc（按检测延时）
  fav: new Set(),      // 后台自己的收藏（config id）
  selected: new Set(), // 勾选的条目 id
  editingId: null,
  loginResolver: null,
};

const $ = (s) => document.querySelector(s);
const tbody = $('#tbody');

function toast(msg, ms = 1800) {
  const el = $('#toast');
  el.textContent = msg;
  el.hidden = false;
  clearTimeout(el._t);
  el._t = setTimeout(() => (el.hidden = true), ms);
}

/* ---------- 登录 / 账号 ---------- */
// 记录当前登录身份：kind = 'system'（系统用户/后台管理员）| 'admin'（子管理员）| null
let authInfo = { authed: false, kind: null, perms: null };

/** 子管理员能否审核主页投稿（系统用户恒可；子管理员看 review 权限） */
function canReview() {
  if (!authInfo.authed) return false;
  if (authInfo.kind === 'system') return true;
  return !!(authInfo.perms && authInfo.perms.review);
}
/** 仅系统用户可见留言；子管理员一律无权 */
function canViewMessages() {
  return authInfo.authed && authInfo.kind === 'system';
}

function setAuthUi(authed, info = {}) {
  const kind = info.kind || (authInfo.kind) || 'system';
  authInfo = { authed, kind, perms: info.perms || authInfo.perms || null };
  $('#btn-logout').hidden = !authed;
  // 子管理员看不到「功能设置」和「用户管理」（这两项只有系统用户能用）
  const isAdmin = kind === 'admin';
  $('#btn-settings').hidden = !authed || isAdmin;
  $('#btn-overview').hidden = !authed || isAdmin;
  $('#btn-users').hidden = !authed || isAdmin;
  $('#default-pass-banner').hidden = !(authed && !isAdmin && info.defaultPassword);
}

/* 按身份决定是否加载待审核 / 留言（避免越权请求） */
async function maybeLoadPending() {
  if (canReview()) await loadPending(true);
  else $('#pending-card').hidden = true;
}
async function maybeLoadMessages() {
  if (canViewMessages()) await loadMessages(true);
  else $('#message-card').hidden = true;
}

function askLogin() {
  $('#modal-login').hidden = false;
  if (!$('#f-user').value) $('#f-user').value = 'admin';
  $('#f-pass').value = '';
  setTimeout(() => $('#f-pass').focus(), 50);
  return new Promise((resolve) => { state.loginResolver = resolve; });
}

$('#login-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const username = $('#f-user').value.trim();
  const password = $('#f-pass').value;
  try {
    const res = await fetch('/api/login', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ username, password }),
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || '登录失败');
    $('#modal-login').hidden = true;
    $('#f-pass').value = '';
    setAuthUi(true, data);
    state.loginResolver?.(true);
    state.loginResolver = null;
    toast(`登录成功，欢迎 ${data.username}（${data.kind === 'system' ? '系统用户' : '管理员'}）`);
    await loadAdminFav();
    await load();
    await maybeLoadPending();
    await maybeLoadMessages();
  } catch (err) {
    toast(err.message);
  }
});

$('#btn-logout').addEventListener('click', async () => {
  if (!(await confirmDialog({ title: '退出登录', message: '确定退出登录？', okText: '退出' }))) return;
  try {
    await fetch('/api/logout', { method: 'POST' });
  } catch { /* 忽略 */ }
  location.href = '/';
});

function setUsersTab(tab) {
  document.querySelectorAll('#users-tabs .tab').forEach((t) => t.classList.toggle('on', t.dataset.utab === tab));
  $('#users-tab-registered').hidden = tab !== 'registered';
  $('#users-tab-admins').hidden = tab !== 'admins';
  $('#users-tab-system').hidden = tab !== 'system';
}

function openAccount() {
  setUsersTab('system');
  fetch('/api/auth/status')
    .then((r) => r.json())
    .then((st) => { $('#f-new-user').value = st.username || 'admin'; })
    .catch(() => { $('#f-new-user').value = 'admin'; });
  $('#f-old-pass').value = '';
  $('#f-new-pass').value = '';
  $('#f-new-pass2').value = '';
  openModal('#modal-users');
  setTimeout(() => $('#f-old-pass').focus(), 50);
}

$('#btn-change-pass').addEventListener('click', openAccount);

document.querySelectorAll('#users-tabs .tab').forEach((t) => {
  t.addEventListener('click', () => setUsersTab(t.dataset.utab));
});

$('#account-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const oldPassword = $('#f-old-pass').value;
  const username = $('#f-new-user').value.trim();
  const password = $('#f-new-pass').value;
  const password2 = $('#f-new-pass2').value;
  if (password.length < 4) return toast('新密码至少 4 位');
  if (password !== password2) return toast('两次输入的新密码不一致');
  try {
    const r = await api('/api/auth/password', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ oldPassword, username, password }),
    });
    closeModal('#modal-users');
    setAuthUi(true, { defaultPassword: false });
    toast(`已更新，新账号：${r.username}`, 2600);
  } catch (err) {
    toast(err.message);
  }
});

async function api(url, opts) {
  const res = await fetch(url, opts);
  if (res.status === 401) {
    const ok = await askLogin();
    if (ok) return api(url, opts); // 登录成功后 Cookie 会自动带上
    throw new Error('需要登录');
  }
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    // 把服务端返回的附加信息（如 duplicate 重复条目）挂到错误上，方便上层弹窗展示细节
    const e = new Error(data.error || `请求失败 (${res.status})`);
    e.data = data || {};
    e.status = res.status;
    throw e;
  }
  return data;
}

async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
  } catch {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    document.execCommand('copy');
    ta.remove();
  }
}

function escapeHtml(s) {
  return String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
}

/* 按「字」截断（中文/emoji 都算 1 个字），超出部分用省略号收尾 */
function clipText(s, max) {
  const arr = Array.from(String(s ?? ''));
  return arr.length > max ? arr.slice(0, max).join('') + '…' : arr.join('');
}

/* ---------- 通用确认框（替代原生 confirm，样式统一） ---------- */
let confirmResolver = null;

function confirmDialog(opts) {
  const o = typeof opts === 'string' ? { message: opts } : (opts || {});
  $('#confirm-title').textContent = o.title || '确认操作';
  $('#confirm-msg').innerHTML = escapeHtml(o.message || '').replace(/\n/g, '<br>');
  $('#confirm-ok').textContent = o.okText || '确定';
  // cancelText 传空字符串 = 只有一个按钮（纯告知型弹窗）
  const cancelBtn = $('#confirm-cancel');
  cancelBtn.hidden = o.cancelText === '';
  cancelBtn.textContent = o.cancelText || '取消';
  $('#modal-confirm').hidden = false;
  setTimeout(() => $('#confirm-ok').focus(), 50);
  return new Promise((res) => { confirmResolver = res; });
}

function closeConfirm(val) {
  $('#modal-confirm').hidden = true;
  const r = confirmResolver;
  confirmResolver = null;
  if (r) r(val);
}

$('#confirm-ok').addEventListener('click', () => closeConfirm(true));
$('#confirm-cancel').addEventListener('click', () => closeConfirm(false));

/* ---------- 渲染 ---------- */
/** 取某项的检测延时；未检测 / 失败返回 Infinity（排序时永远排最后） */
function latencyOf(it) {
  const s = state.status.get(it.id);
  return s && s.state === 'ok' && s.ms > 0 ? s.ms : Infinity;
}

function visibleItems() {
  const kw = state.keyword.trim().toLowerCase();
  const list = state.items.filter((it) => {
    if (kw && !(`${it.name} ${it.url} ${it.note || ''}`.toLowerCase().includes(kw))) return false;
    if (state.pubFilter === 'on' && !it.published) return false;
    if (state.pubFilter === 'off' && it.published) return false;
    const st = state.status.get(it.id)?.state || 'unknown';
    if (state.filter === 'all') return true;
    if (state.filter === 'ok') return st === 'ok';
    if (state.filter === 'bad') return st === 'bad';
    if (state.filter === 'unknown') return st === 'unknown' || st === 'loading';
    return true;
  });

  // 收藏永远靠前；同组内按当前排序（未开排序则保持原顺序）
  return [...list].sort((a, b) => {
    const fa = state.fav.has(a.id) ? 0 : 1;
    const fb = state.fav.has(b.id) ? 0 : 1;
    if (fa !== fb) return fa - fb;
    if (state.sort === 'none') return 0;
    const ma = latencyOf(a);
    const mb = latencyOf(b);
    if (ma === mb) return 0;
    if (ma === Infinity) return 1;
    if (mb === Infinity) return -1;
    return state.sort === 'asc' ? ma - mb : mb - ma;
  });
}

function renderSortIndicator() {
  const th = $('#th-status');
  if (!th) return;
  const ind = state.sort === 'asc' ? ' ▲' : state.sort === 'desc' ? ' ▼' : '';
  th.innerHTML = `状态<span class="sort-ind">${ind}</span>`;
  th.classList.toggle('sorted', state.sort !== 'none');
  th.title = state.sort === 'none'
    ? '点击按检测延时排序'
    : state.sort === 'asc'
      ? '当前：延时从快到慢，再次点击切换为从慢到快'
      : '当前：延时从慢到快，再次点击取消排序';
}

function statusPill(it) {
  const s = state.status.get(it.id) || { state: 'unknown' };
  if (s.state === 'loading') return `<span class="pill loading"><span class="dot"></span>检测中…</span>`;
  if (s.state === 'ok') return `<span class="pill ok"><span class="dot"></span>${s.status} 在线 <span class="ms">${s.ms}ms</span></span>`;
  if (s.state === 'bad') {
    const label = s.status ? `${s.status} 异常` : '不可达';
    const title = s.error ? ` title="${escapeHtml(s.error)}"` : '';
    return `<span class="pill bad"${title}><span class="dot"></span>${escapeHtml(label)}</span>`;
  }
  return `<span class="dash">—</span>`;
}

function render() {
  const list = visibleItems();
  tbody.innerHTML = list.map((it, i) => `
    <tr data-id="${it.id}">
      <td class="c-check"><input type="checkbox" class="row-check" data-id="${it.id}"${state.selected.has(it.id) ? ' checked' : ''} /></td>
      <td class="c-idx">${i + 1}</td>
      <td class="c-name">
        <div class="name-cell" title="${escapeHtml(it.name)}${it.note ? ' — ' + escapeHtml(it.note) : ''}">${escapeHtml(clipText(it.name, 10))}${it.note ? `<span class="note" title="${escapeHtml(it.note)}">${escapeHtml(clipText(it.note, 10))}</span>` : ''}${it.published ? '' : '<span class="tag-dup" title="只在后台可见，尚未发布到前台主页">未发布</span>'}</div>
      </td>
      <td class="c-url url-cell"><a href="${escapeHtml(it.url)}" target="_blank" rel="noopener">${escapeHtml(it.url)}</a></td>
      <td class="c-status" data-role="status">${statusPill(it)}</td>
      <td class="c-ops wide-ops cfg-ops">
        <div class="ops">
          <button class="btn btn-sm${it.published ? ' on' : ''}" data-act="publish" title="${it.published ? '已在前台主页显示，点击取消发布' : '发布到前台主页（游客和注册用户可见）'}">${it.published ? '已发布' : '发布'}</button>
          <button class="btn btn-sm btn-fav${state.fav.has(it.id) ? ' on' : ''}" data-act="fav" title="${state.fav.has(it.id) ? '取消收藏' : '收藏'}">${state.fav.has(it.id) ? '★' : '☆'}</button>
          <button class="btn btn-sm${it.recommend ? ' on' : ''}" data-act="recommend" ${it.hidden ? 'disabled title="已隐藏，请先取消隐藏再推荐"' : `title="${it.recommend ? '取消推荐（恢复普通排序）' : '设为推荐（主页靠前显示，但在用户收藏之后）'}"`}>${it.recommend ? '已推荐' : '推荐'}</button>
          <button class="btn btn-sm${it.hidden ? ' on' : ''}" data-act="hide" ${it.recommend ? 'disabled title="已推荐，请先取消推荐再隐藏"' : `title="${it.hidden ? '取消隐藏（恢复在主页显示）' : '隐藏（主页不再显示该项）'}"`}>${it.hidden ? '已隐藏' : '隐藏'}</button>
          <button class="btn btn-sm" data-act="check">检测</button>
          <button class="btn btn-sm" data-act="copy">复制</button>
          <button class="btn btn-sm btn-ghost" data-act="edit">编辑</button>
          <button class="btn btn-sm btn-ghost btn-danger" data-act="del">删除</button>
        </div>
      </td>
    </tr>`).join('');

  const noData = state.items.length === 0;
  $('#empty').hidden = !noData;
  if (list.length === 0 && !noData) {
    tbody.innerHTML = `<tr><td colspan="6" class="no-match">没有匹配的条目</td></tr>`;
  }
  updateStats();
  syncSelectUi();
  renderSortIndicator();
}

/** 同步"已选 / 全选 / 批量删除"的状态（以 DOM 勾选框为准） */
function syncSelectUi() {
  const boxes = [...tbody.querySelectorAll('.row-check')];
  const sel = boxes.filter((b) => b.checked).length;
  $('#btn-batch-del').disabled = sel === 0;
  $('#btn-batch-pub').disabled = sel === 0;
  $('#btn-batch-unpub').disabled = sel === 0;
  $('#sel-count').textContent = sel ? `已选 ${sel} 条` : '';
  $('#check-all').checked = boxes.length > 0 && sel === boxes.length;
  $('#check-all').disabled = boxes.length === 0;

  const badCount = state.items.filter((it) => state.status.get(it.id)?.state === 'bad').length;
  $('#btn-clear-bad').disabled = badCount === 0;
  $('#btn-clear-bad').textContent = badCount ? `清除失效 (${badCount})` : '清除失效';
}

function updateStats() {
  let ok = 0, bad = 0, unknown = 0;
  for (const it of state.items) {
    const st = state.status.get(it.id)?.state || 'unknown';
    if (st === 'ok') ok++;
    else if (st === 'bad') bad++;
    else unknown++;
  }
  $('#stat-total').textContent = state.items.length;
  $('#stat-ok').textContent = ok;
  $('#stat-bad').textContent = bad;
  $('#stat-unknown').textContent = unknown;

  const pubN = state.items.filter((it) => it.published).length;
  const pc = $('#pub-count');
  if (pc) pc.textContent = pubN;
  const ct = $('#cfg-total');
  if (ct) ct.textContent = state.items.length;
}

function renderRow(id) {
  const tr = tbody.querySelector(`tr[data-id="${id}"]`);
  if (!tr) return;
  const it = state.items.find((x) => x.id === id);
  tr.querySelector('[data-role="status"]').innerHTML = statusPill(it);
  updateStats();
}

/* ---------- 检测 ---------- */
async function checkItem(id) {
  const it = state.items.find((x) => x.id === id);
  if (!it) return;
  state.status.set(id, { state: 'loading' });
  renderRow(id);
  try {
    const r = await api('/api/check?url=' + encodeURIComponent(it.url));
    state.status.set(id, { state: r.ok ? 'ok' : 'bad', status: r.status, ms: r.ms, error: r.error });
  } catch (err) {
    state.status.set(id, { state: 'bad', status: 0, ms: 0, error: err.message });
  }
  renderRow(id);
}

async function checkAll() {
  const ids = visibleItems().map((i) => i.id);
  if (!ids.length) return toast('没有可检测的条目');
  const btn = $('#btn-check-all');
  btn.disabled = true;
  const origin = btn.textContent;

  const applyResults = (job) => {
    const r = job && job.results;
    if (!r) return;
    for (const id of Object.keys(r)) {
      const v = r[id];
      state.status.set(id, { state: v.ok ? 'ok' : 'bad', status: v.status, ms: v.ms, error: v.error });
      renderRow(id);
    }
  };

  try {
    // 后台用户走同一个服务端任务入口：不限次数、不限条数
    const job = await api('/api/check-all', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ids }),
    });
    let cur = job;
    applyResults(cur);
    while (cur.state === 'queued' || cur.state === 'running') {
      btn.textContent = `检测中 ${cur.done}/${cur.total}`;
      await new Promise((r) => setTimeout(r, 800));
      cur = await api('/api/check-all/' + job.id);
      applyResults(cur);
    }
    if (cur.state === 'error') toast(cur.error || '检测失败，请稍后再试', 3600);
    else toast(`检测完成：${cur.ok} 在线 / ${cur.bad} 异常`, 3000);
  } catch (err) {
    toast(err.message, 3600);
  } finally {
    btn.disabled = false;
    btn.textContent = origin;
    if (state.sort !== 'none') render(); // 有排序时，检测完重新排一次
  }
}

async function load() {
  const { items } = await api('/api/configs');
  state.items = items;
  state.status.clear();
  state.selected.clear();
  await hydrateFromServer(); // 从服务端恢复上次检测状态（刷新/删除后不丢）
  state.fav = new Set([...state.fav].filter((id) => items.some((x) => x.id === id)));
  render();
}

/* ---------- 待审核投稿 ---------- */
let pendingItems = [];
const pendingStatus = new Map(); // pid -> {state, status, ms, error}

function pendingPill(id) {
  const s = pendingStatus.get(id);
  if (!s) return '<span class="dash">—</span>';
  if (s.state === 'loading') return '<span class="pill loading"><span class="dot"></span>检测中…</span>';
  if (s.state === 'ok') return `<span class="pill ok"><span class="dot"></span>${s.status} 在线 <span class="ms">${s.ms}ms</span></span>`;
  const label = s.status ? `${s.status} 异常` : '不可达';
  return `<span class="pill bad" title="${escapeHtml(s.error || '')}"><span class="dot"></span>${label}</span>`;
}

function updatePendingRow(id) {
  const tr = tbodyPending().querySelector(`tr[data-pid="${id}"]`);
  if (!tr) return;
  const cell = tr.querySelector('[data-pstatus]');
  if (cell) cell.innerHTML = pendingPill(id);
}

function tbodyPending() {
  return document.querySelector('#pending-body');
}

function fmtTime(iso) {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '—';
  const p = (n) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

async function loadPending(silent = true) {
  try {
    const res = await fetch('/api/pending');
    if (res.status === 401) {
      $('#pending-card').hidden = true;
      return;
    }
    const data = await res.json().catch(() => ({}));
    pendingItems = Array.isArray(data.items) ? data.items : [];
    renderPending();
  } catch {
    if (!silent) toast('待审核列表加载失败');
  }
}

function renderPending() {
  const card = $('#pending-card');
  card.hidden = pendingItems.length === 0;
  $('#pending-count').textContent = pendingItems.length;
  $('#pending-body').innerHTML = pendingItems.map((it) => `
    <tr data-pid="${it.id}">
      <td class="c-name"><div class="name-cell">${escapeHtml(it.name)}</div></td>
      <td class="c-url url-cell"><a href="${escapeHtml(it.url)}" target="_blank" rel="noopener">${escapeHtml(it.url)}</a></td>
      <td class="c-status" data-pstatus>${pendingPill(it.id)}</td>
      <td class="c-time muted small">${fmtTime(it.createdAt)}</td>
      <td class="c-ops wide-ops">
        <div class="ops">
          <button class="btn btn-sm" data-pact="check">检测</button>
          <button class="btn btn-sm btn-ghost" data-pact="edit">编辑</button>
          <button class="btn btn-sm btn-success" data-pact="approve">通过</button>
          <button class="btn btn-sm btn-ghost btn-danger" data-pact="reject">拒绝</button>
        </div>
      </td>
    </tr>`).join('');
}

/* 检测某条投稿 */
async function checkPending(id) {
  const item = pendingItems.find((x) => x.id === id);
  if (!item) return;
  pendingStatus.set(id, { state: 'loading' });
  updatePendingRow(id);
  try {
    const r = await api('/api/check?url=' + encodeURIComponent(item.url));
    pendingStatus.set(id, { state: r.ok ? 'ok' : 'bad', status: r.status, ms: r.ms, error: r.error });
  } catch (err) {
    pendingStatus.set(id, { state: 'bad', status: 0, error: err.message });
  }
  updatePendingRow(id);
}

/* 编辑投稿 */
let editingPendingId = null;
function openPendingEdit(item) {
  editingPendingId = item.id;
  $('#p-name').value = item.name || '';
  $('#p-url').value = item.url || '';
  $('#p-contact').value = item.contact || '';
  $('#p-note').value = item.note || '';
  openModal('#modal-pending');
  setTimeout(() => $('#p-url').focus(), 50);
}

$('#pending-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  if (!editingPendingId) return;
  try {
    const r = await api(`/api/pending/${editingPendingId}`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        name: $('#p-name').value,
        url: $('#p-url').value,
        contact: $('#p-contact') ? $('#p-contact').value : undefined,
        note: $('#p-note') ? $('#p-note').value : undefined,
      }),
    });
    closeModal('#modal-pending');
    pendingStatus.delete(editingPendingId);
    toast(`已保存「${r.item.name}」`);
    await loadPending(false);
  } catch (err) {
    toast(err.message);
  }
});

$('#pending-body').addEventListener('click', async (e) => {
  const btn = e.target.closest('button[data-pact]');
  if (!btn) return;
  const id = btn.closest('tr').dataset.pid;
  const item = pendingItems.find((x) => x.id === id);
  const act = btn.dataset.pact;

  if (act === 'check') { await checkPending(id); return; }
  if (act === 'edit') { if (item) openPendingEdit(item); return; }

  btn.disabled = true;
  try {
    if (act === 'approve') {
      const r = await api(`/api/pending/${id}/approve`, { method: 'POST' });
      toast(`已通过「${r.item?.name || item?.name || ''}」`);
      await load();
    } else {
      const okReject = await confirmDialog({
        title: '拒绝投稿',
        message: `拒绝并删除「${item?.name || ''}」这条投稿？`,
        okText: '拒绝并删除',
      });
      if (!okReject) {
        btn.disabled = false;
        return;
      }
      await api(`/api/pending/${id}`, { method: 'DELETE' });
      toast('已拒绝');
    }
    await loadPending(false);
  } catch (err) {
    toast(err.message);
    btn.disabled = false;
    await loadPending(false);
  }
});

$('#btn-pending-refresh').addEventListener('click', () => loadPending(false));

/* ---------- 访客留言（后台查看 / 编辑 / 删除） ---------- */
let messageItems = [];
let editingMessageId = null;

async function loadMessages(silent = true) {
  try {
    const res = await fetch('/api/messages');
    if (res.status === 401) {
      $('#message-card').hidden = true;
      return;
    }
    const data = await res.json().catch(() => ({}));
    messageItems = Array.isArray(data.items) ? data.items : [];
    renderMessages();
  } catch {
    if (!silent) toast('留言列表加载失败');
  }
}

function renderMessages() {
  const card = $('#message-card');
  if (!card) return;
  card.hidden = messageItems.length === 0;
  $('#message-count').textContent = messageItems.length;
  $('#message-body').innerHTML = messageItems.map((it) => `
    <tr data-mid="${it.id}">
      <td class="c-name">
        <div class="name-cell">${escapeHtml(it.content)}</div>
        ${it.updatedAt ? '<div class="muted small">（已由后台编辑）</div>' : ''}
      </td>
      <td class="c-url url-cell">${it.contact ? escapeHtml(it.contact) : '<span class="muted small">未留</span>'}</td>
      <td class="c-status muted small">${escapeHtml(it.ip || '—')}</td>
      <td class="c-time muted small">${fmtTime(it.createdAt)}</td>
      <td class="c-ops wide-ops">
        <div class="ops">
          <button class="btn btn-sm btn-ghost" data-mact="edit">查看 / 编辑</button>
          <button class="btn btn-sm btn-ghost btn-danger" data-mact="del">删除</button>
        </div>
      </td>
    </tr>`).join('');
}

function openMessageEdit(it) {
  editingMessageId = it.id;
  $('#mg-content').value = it.content || '';
  $('#mg-contact').value = it.contact || '';
  $('#mg-meta').textContent = `留言者 IP：${it.ip || '—'}　留言时间：${fmtTime(it.createdAt)}`;
  openModal('#modal-message-edit');
  setTimeout(() => $('#mg-content').focus(), 50);
}

$('#message-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  if (!editingMessageId) return;
  try {
    await api(`/api/messages/${editingMessageId}`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ content: $('#mg-content').value, contact: $('#mg-contact').value }),
    });
    closeModal('#modal-message-edit');
    editingMessageId = null;
    toast('留言已保存');
    await loadMessages(false);
  } catch (err) {
    toast(err.message);
  }
});

$('#message-body').addEventListener('click', async (e) => {
  const btn = e.target.closest('button[data-mact]');
  if (!btn) return;
  const id = btn.closest('tr').dataset.mid;
  const item = messageItems.find((x) => x.id === id);
  const act = btn.dataset.mact;

  if (act === 'edit') { if (item) openMessageEdit(item); return; }
  if (act === 'del') {
    const ok = await confirmDialog({
      title: '删除留言',
      message: `删除这条留言（含留言者 IP 与联系方式）？\n「${(item?.content || '').slice(0, 40)}」`,
      okText: '删除',
    });
    if (!ok) return;
    try {
      await api(`/api/messages/${id}`, { method: 'DELETE' });
      toast('已删除');
      await loadMessages(false);
    } catch (err) {
      toast(err.message);
    }
  }
});

$('#btn-message-refresh').addEventListener('click', () => loadMessages(false));

/* ---------- 事件 ---------- */
tbody.addEventListener('click', async (e) => {
  const btn = e.target.closest('button[data-act]');
  if (!btn) return;
  const id = btn.closest('tr').dataset.id;
  const it = state.items.find((x) => x.id === id);
  if (!it) return;

  switch (btn.dataset.act) {
    case 'check':
      await checkItem(id);
      break;
    case 'copy':
      await copyText(it.url);
      toast('链接已复制');
      break;
    case 'fav':
      await toggleAdminFav(it);
      break;
    case 'publish': {
      const next = !it.published;
      try {
        await api(`/api/configs/${id}/publish`, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ value: next }),
        });
        it.published = next;
        if (!next) it.recommend = false;
        render();
        toast(next ? '已发布到前台主页' : '已从前台主页撤下（后台仍保留）', 2400);
      } catch (err) {
        toast(err.message, 3000);
      }
      break;
    }
    case 'recommend':
      if (it.hidden) { toast('该接口已隐藏，请先取消隐藏再推荐'); break; }
      await toggleFlag(it, 'recommend', 'recommend');
      break;
    case 'hide':
      if (it.recommend) { toast('该接口已推荐，请先取消推荐再隐藏'); break; }
      await toggleFlag(it, 'hidden', 'hide');
      break;
    case 'edit':
      openEdit(it);
      break;
    case 'del': {
      const okDel = await confirmDialog({
        title: '删除接口',
        message: `确定删除「${it.name}」？\n${state.fav.has(id) ? '⚠️ 这是收藏的节点，删除后收藏也会消失。\n' : ''}删除后不可恢复。`,
        okText: '删除',
      });
      if (!okDel) return;
      try {
        await api(`/api/configs/${id}`, { method: 'DELETE' });
        state.items = state.items.filter((x) => x.id !== id);
        state.fav.delete(id);
        render();
        toast('已删除');
      } catch (err) {
        toast(err.message);
      }
      break;
    }
  }
});

$('#search').addEventListener('input', (e) => { state.keyword = e.target.value; render(); });
$('#filter').addEventListener('change', (e) => { state.filter = e.target.value; render(); });
$('#pub-filter').addEventListener('change', (e) => { state.pubFilter = e.target.value; render(); });
$('#btn-check-all').addEventListener('click', checkAll);

/* 批量发布 / 取消发布到前台 */
async function batchPublish(value) {
  const ids = [...tbody.querySelectorAll('.row-check')]
    .filter((b) => b.checked)
    .map((b) => b.dataset.id);
  if (!ids.length) return toast('请先勾选要操作的条目');
  try {
    const r = await api('/api/configs/publish', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ids, value }),
    });
    const skipped = ids.length - r.changed;
    await load();
    toast(
      `${value ? '已发布' : '已取消发布'} ${r.changed} 条${skipped ? `，${skipped} 条无变化或已隐藏被跳过` : ''}；前台现在共 ${r.published} 条`,
      3200,
    );
  } catch (err) {
    toast(err.message, 3200);
  }
}
$('#btn-batch-pub').addEventListener('click', () => batchPublish(true));
$('#btn-batch-unpub').addEventListener('click', () => batchPublish(false));

/* 勾选与批量删除 */
tbody.addEventListener('change', (e) => {
  if (!e.target.matches('.row-check')) return;
  const id = e.target.dataset.id;
  if (e.target.checked) state.selected.add(id);
  else state.selected.delete(id);
  syncSelectUi();
});

$('#check-all').addEventListener('change', (e) => {
  const on = e.target.checked;
  tbody.querySelectorAll('.row-check').forEach((b) => {
    b.checked = on;
    if (on) state.selected.add(b.dataset.id);
    else state.selected.delete(b.dataset.id);
  });
  syncSelectUi();
});

/* 点击「状态」表头：无 → 快→慢 → 慢→快 → 无 */
$('#th-status').addEventListener('click', () => {
  state.sort = state.sort === 'none' ? 'asc' : state.sort === 'asc' ? 'desc' : 'none';
  render();
  if (state.sort !== 'none') {
    const checkedCount = [...state.items].filter((it) => state.status.get(it.id)?.state === 'ok').length;
    if (!checkedCount) toast('还没有检测结果，点「检测」后即可按延时排序', 2600);
  }
});

$('#btn-batch-del').addEventListener('click', async () => {
  const ids = [...tbody.querySelectorAll('.row-check')]
    .filter((b) => b.checked)
    .map((b) => b.dataset.id);
  if (!ids.length) return toast('请先勾选要删除的条目');
  const favInSel = ids.filter((id) => state.fav.has(id)).length;
  const okBatch = await confirmDialog({
    title: '批量删除接口',
    message: `确定删除选中的 ${ids.length} 条接口？\n${favInSel ? `其中 ${favInSel} 条是收藏的节点。\n` : ''}删除后不可恢复。`,
    okText: `删除 ${ids.length} 条`,
  });
  if (!okBatch) return;
  try {
    const r = await api('/api/configs/batch-delete', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ids }),
    });
    await load();
    toast(`已删除 ${r.deleted} 条，剩余 ${r.total} 条`);
  } catch (err) {
    toast(err.message);
  }
});

/* 弹窗 */
function openModal(sel) { $(sel).hidden = false; }
function closeModal(sel) { $(sel).hidden = true; }

/* 每个子画面右上角自动加一个统一关闭按钮，省得每个弹窗里手写一遍 */
function mountModalCloseButtons() {
  document.querySelectorAll('.modal-box').forEach((box) => {
    // 登录框故意不给关闭入口（没登录时不能关掉）
    if (box.closest('#modal-login')) return;
    if (box.querySelector(':scope > .modal-x')) return;
    const b = document.createElement('button');
    b.type = 'button';
    b.className = 'modal-x';
    b.setAttribute('data-close', '');
    b.setAttribute('aria-label', '关闭');
    b.title = '关闭（Esc）';
    b.textContent = '×';
    box.appendChild(b);
  });
}
mountModalCloseButtons();

/* 统一关闭：确认框要点「取消」，否则它的 Promise 永远不落地 */
function closeByOverlay(el) {
  const m = el.closest('.modal');
  if (!m) return;
  if (m.id === 'modal-confirm') {
    const cancel = $('#confirm-cancel');
    if (cancel && !cancel.hidden) cancel.click();
    else $('#confirm-ok').click();
    return;
  }
  m.hidden = true;
}
document.addEventListener('click', (e) => {
  const el = e.target.closest('[data-close]');
  if (el) closeByOverlay(el);
});
/* 折叠标题栏里的按钮/输入框：只执行自己的动作，不顺带把卡片展开或收起 */
document.addEventListener('click', (e) => {
  const head = e.target.closest('summary.fold-head');
  if (head && e.target.closest('button, a, input, select, textarea, label')) e.preventDefault();
});
document.addEventListener('keydown', (e) => {
  if (e.key !== 'Escape') return;
  if (!$('#modal-confirm').hidden) { closeConfirm(false); return; }
  document.querySelectorAll('.modal:not(#modal-login)').forEach((m) => (m.hidden = true));
});

let editingSrcId = null; // 正在用「添加 / 编辑」弹窗改的抓取源 id

function openEdit(it) {
  editingSrcId = null;
  state.editingId = it ? it.id : null;
  $('#edit-title').textContent = it ? '编辑配置源' : '添加配置源';
  $('#f-name').value = it ? it.name : '';
  $('#f-url').value = it ? it.url : '';
  $('#f-note').value = it ? (it.note || '') : '';
  $('#f-publish').checked = it ? !!it.published : false;
  $('#f-publish-row').style.display = '';
  openModal('#modal-edit');
  setTimeout(() => $('#f-url').focus(), 50);
}

$('#btn-add').addEventListener('click', () => openEdit(null));

$('#edit-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const payload = { name: $('#f-name').value, url: $('#f-url').value.trim(), note: $('#f-note').value };
  if (!editingSrcId) payload.published = $('#f-publish').checked;
  if (!payload.url) return toast('请填写链接');
  try {
    if (editingSrcId) {
      const { item } = await api(`/api/sources/${editingSrcId}`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      });
      const i = srcItems.findIndex((x) => x.id === item.id);
      if (i > -1) srcItems[i] = { ...srcItems[i], ...item };
      srcStatus.delete(item.id);
      editingSrcId = null;
      $('#edit-title').textContent = '添加配置源';
      closeModal('#modal-edit');
      renderSources();
      toast('已保存抓取源');
      return;
    }
    if (state.editingId) {
      const { item } = await api(`/api/configs/${state.editingId}`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      });
      const i = state.items.findIndex((x) => x.id === item.id);
      state.items[i] = item;
      state.status.delete(item.id);
      toast('已保存');
    } else {
      const r = await api('/api/configs', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload),
      });
      const item = r.item;
      state.items.unshift(item);
      // 触发了「最多保留 N 条 / 失效清理」时提示一下，免得用户以为添加失败
      if (r && (r.trimmed || r.cleanedBad)) {
        const ps = [];
        if (r.trimmed) ps.push(`超出上限自动移除了 ${r.trimmed} 条最旧的`);
        if (r.cleanedBad) ps.push(`连续失效自动清理了 ${r.cleanedBad} 条`);
        toast(`已添加（${ps.join('，')}）`, 3200);
      } else {
        toast('已添加');
      }
    }
    closeModal('#modal-edit');
    render();
  } catch (err) {
    // 后台「添加」撞上重复地址：弹对话框说明是哪一条已存在，别默默失败
    const dup = err && err.data && err.data.duplicate;
    if (dup) {
      if (typeof showDuplicateDialog === 'function') showDuplicateDialog(dup);
      else toast(err.message);
      return;
    }
    toast(err.message);
  }
});

/** 添加 / 导入撞上重复地址时，弹窗告诉用户「已存在的那一条」具体是什么 */
async function showDuplicateDialog(dup) {
  const when = dup.createdAt ? fmtTime(dup.createdAt) : '未知';
  const name = (dup.name || '').trim() || '（未命名）';
  await confirmDialog({
    title: '这个接口地址已经存在了',
    message: `链接：${dup.url}\n已存在为：${name}${dup.note ? `（备注：${dup.note}）` : ''}\n存入时间：${when}\n\n没有重复添加，列表里保持一条即可。`,
    okText: '我知道了',
    cancelText: '',
  });
  // 顺手把已存在那一条高亮一下，方便核对
  const row = document.querySelector(`#list tr[data-id="${dup.id}"]`);
  if (row) {
    row.scrollIntoView({ block: 'center', behavior: 'smooth' });
    row.classList.add('flash-row');
    setTimeout(() => row.classList.remove('flash-row'), 1800);
  }
}

/* ---------- 候选列表通用（导入 / 抓取共用） ---------- */
function normKey(u) {
  return String(u || '').trim().replace(/\/+$/, '').toLowerCase();
}

function candStatusHtml(it) {
  if (it._c === 'loading') return '<span class="pill loading"><span class="dot"></span>检测中…</span>';
  if (it._c === 'ok') return `<span class="pill ok"><span class="dot"></span>可用 <span class="ms">${it._ms}ms</span></span>`;
  if (it._c === 'bad') return `<span class="pill bad" title="${escapeHtml(it._err || '')}"><span class="dot"></span>失效</span>`;
  return '<span class="dash">—</span>';
}

function renderCandidateList(sel, items, existing) {
  const wrap = $(sel);
  if (!items.length) {
    wrap.innerHTML = '<div class="fetch-empty muted small">没有可导入的条目</div>';
    return;
  }
  wrap.innerHTML = items.map((it, i) => {
    const dup = existing.has(normKey(it.url));
    // 后端抓取预览时会带上格式初判：bad = 明显不是配置源；unknown = 导入时才实测
    const bad = it.fmt === 'bad';
    const unk = it.fmt === 'unknown';
    const fmtTag = bad
      ? `<span class="tag-dup" title="${escapeHtml(it.fmtReason || '不是配置源')}">格式不符</span>`
      : unk
        ? `<span class="tag-dup" title="${escapeHtml(it.fmtReason || '导入时自动实测')}">待实测</span>`
        : '';
    return `<label class="fetch-item${dup ? ' dup' : ''}" data-i="${i}">
      <input type="checkbox" data-i="${i}"${dup ? ' disabled' : ''} />
      <span class="fi-name">${escapeHtml(it.name || '—')}</span>
      <span class="fi-url">${escapeHtml(it.url)}</span>
      <span class="fi-state">${candStatusHtml(it)}</span>
      ${dup ? '<span class="tag-dup">已存在</span>' : ''}
      ${fmtTag}
    </label>`;
  }).join('');
}

function updateCandidateRow(sel, index, it) {
  const row = $(`${sel} [data-i="${index}"]`);
  const span = row && row.querySelector('.fi-state');
  if (span) span.innerHTML = candStatusHtml(it);
}

async function mapLimitClient(arr, limit, fn) {
  const queue = [...arr];
  const workers = Array.from({ length: Math.min(limit, queue.length) }, async () => {
    while (queue.length) {
      const item = queue.shift();
      await fn(item);
    }
  });
  await Promise.all(workers);
}

/** 检测候选列表（只测还没测过的） */
async function checkCandidateList(sel, items, btn) {
  const targets = items.filter((it) => it._c !== 'ok' && it._c !== 'bad');
  if (!items.length) return toast('没有可检测的条目');
  if (!targets.length) return toast('这些条目都已检测过');
  const origin = btn.textContent;
  btn.disabled = true;
  let done = 0;
  await mapLimitClient(targets, 5, async (it) => {
    it._c = 'loading';
    updateCandidateRow(sel, items.indexOf(it), it);
    try {
      const r = await api('/api/check?url=' + encodeURIComponent(it.url));
      it._c = r.ok ? 'ok' : 'bad';
      it._ms = r.ms;
      it._err = r.error;
    } catch (err) {
      it._c = 'bad';
      it._err = err.message;
    }
    done++;
    btn.textContent = `检测中 ${done}/${targets.length}`;
    updateCandidateRow(sel, items.indexOf(it), it);
  });
  btn.disabled = false;
  btn.textContent = origin;
  const ok = items.filter((it) => it._c === 'ok').length;
  const bad = items.filter((it) => it._c === 'bad').length;
  toast(`检测完成：${ok} 可用 / ${bad} 失效`, 2400);
}

/** 只勾选检测结果为可用的条目 */
function selectOnlyOk(sel, items, sync) {
  if (!items.some((it) => it._c === 'ok' || it._c === 'bad')) {
    toast('请先点「检测全部」');
    return;
  }
  let n = 0;
  items.forEach((it, i) => {
    const row = $(`${sel} [data-i="${i}"]`);
    const box = row && row.querySelector('input');
    if (!box || box.disabled) return;
    box.checked = it._c === 'ok';
    if (box.checked) n++;
  });
  sync();
  toast(n ? `已选中 ${n} 条可用接口` : '没有可用接口');
}

/* 从网页抓取 */
let fetchResults = [];
let srcItems = []; // 已保存的抓取源

function updateSrcSel() {
  const boxes = [...document.querySelectorAll('#src-list input[type="checkbox"]')];
  const n = boxes.filter((b) => b.checked).length;
  $('#btn-fetch-selected').disabled = n === 0;
  $('#btn-src-del').disabled = n === 0;
  $('#src-sel').textContent = n ? `已选 ${n} 个` : '';
  $('#src-all').checked = boxes.length > 0 && n === boxes.length;
  $('#src-all').disabled = boxes.length === 0;
}

const srcStatus = new Map(); // 抓取源检测结果：id -> { state, ms, status, error }
let srcSort = { key: 'none', dir: 0 }; // key: none | status | time | note；dir: 1 正序 / -1 倒序
let srcBulkChecking = false;           // 批量检测中：先不逐条重排，跑完再统一排

// 备注的固定排序顺序（自定义备注排在最后）
const SRC_NOTE_ORDER = ['内置源', '网络检索获得', '手动填入'];

function srcStatusHtml(s) {
  const r = srcStatus.get(s.id);
  if (!r) return '<span class="dash">—</span>';
  if (r.state === 'loading') return '<span class="pill loading"><span class="dot"></span>检测中…</span>';
  if (r.state === 'ok') return `<span class="pill ok"><span class="dot"></span>可用 <span class="ms">${r.ms}ms</span></span>`;
  const label = r.status ? `${r.status} 异常` : '失效';
  const title = r.error ? ` title="${escapeHtml(r.error)}"` : '';
  return `<span class="pill bad"${title}><span class="dot"></span>${escapeHtml(label)}</span>`;
}

/** 取出某一种排序依据的可比较值 */
function srcSortValue(s, key) {
  if (key === 'status') {
    const st = srcStatus.get(s.id)?.state;
    return st === 'ok' ? 0 : st === 'bad' ? 1 : 2;
  }
  if (key === 'time') {
    return Date.parse(s.addedAt || s.createdAt || '') || 0;
  }
  const i = SRC_NOTE_ORDER.indexOf(s.note || '手动填入');
  return i === -1 ? 9 : i;
}

/** 列表顺序：收藏永远置顶，其余按当前表头的排序档位排 */
function srcSortedItems() {
  const key = srcSort.key;
  const dir = srcSort.dir;
  const lat = (s) => (srcStatus.get(s.id)?.state === 'ok' ? (srcStatus.get(s.id).ms || 0) : Infinity);
  return srcItems
    .map((s, i) => ({ s, i }))
    .sort((A, B) => {
      const fa = A.s.fav ? 0 : 1;
      const fb = B.s.fav ? 0 : 1;
      if (fa !== fb) return fa - fb;              // 收藏置顶，不受排序影响
      if (key === 'none') return A.i - B.i;       // 不排序时保持原顺序（新加的在最上）
      const va = srcSortValue(A.s, key);
      const vb = srcSortValue(B.s, key);
      if (va !== vb) {
        // 时间：dir=1 表示最新在前，所以取反
        if (key === 'time') return dir === 1 ? vb - va : va - vb;
        return dir === 1 ? va - vb : vb - va;
      }
      if (key === 'status') {
        const la = lat(A.s);
        const lb = lat(B.s);
        if (la !== lb) return la - lb;            // 同为可用时按延时快→慢
      }
      return A.i - B.i;
    })
    .map((x) => x.s);
}

/** 点表头切换排序：正序 → 倒序 → 取消；一次只有一列在排序 */
function cycleSrcSort(key) {
  if (srcSort.key !== key) srcSort = { key, dir: 1 };
  else if (srcSort.dir === 1) srcSort = { key, dir: -1 };
  else srcSort = { key: 'none', dir: 0 };
  renderSources();
}

function renderSrcSortIndicator() {
  const cols = [
    {
      el: $('#src-th-status'), label: '状态', key: 'status',
      t0: '点击按检测状态排序（收藏始终置顶）',
      t1: '可用在前（点击切换为失效在前）',
      t2: '失效在前（点击取消排序）',
    },
    {
      el: $('#src-th-time'), label: '存入时间', key: 'time',
      t0: '点击按存入时间排序（收藏始终置顶）',
      t1: '最新存入在前（点击切换为最早在前）',
      t2: '最早存入在前（点击取消排序）',
    },
    {
      el: $('#src-th-note'), label: '备注', key: 'note',
      t0: '点击按备注排序（收藏始终置顶）',
      t1: '内置源 → 网络检索获得 → 手动填入（点击反向）',
      t2: '手动填入 → 网络检索获得 → 内置源（点击取消排序）',
    },
  ];
  for (const c of cols) {
    if (!c.el) continue;
    const on = srcSort.key === c.key && srcSort.dir !== 0;
    c.el.innerHTML = `${c.label}<span class="sort-ind">${on ? (srcSort.dir === 1 ? ' ▲' : ' ▼') : ''}</span>`;
    c.el.classList.toggle('sorted', on);
    c.el.title = !on ? c.t0 : srcSort.dir === 1 ? c.t1 : c.t2;
  }
}

function noteClass(note) {
  if (note === '内置源') return 'n-builtin';
  if (note === '网络检索获得') return 'n-web';
  return 'n-manual';
}

function srcUrlCell(s) {
  return `<a href="${escapeHtml(s.url)}" target="_blank" rel="noopener">${escapeHtml(s.url)}</a>`;
}

function renderSources() {
  const el = $('#src-list');
  // 重绘前记住勾选状态，避免改名 / 收藏后选择被清掉
  const checked = new Set([...document.querySelectorAll('#src-list input[data-src]')]
    .filter((b) => b.checked).map((b) => b.dataset.src));
  $('#src-count').textContent = srcItems.length ? `共 ${srcItems.length} 个` : '';
  if (!srcItems.length) {
    el.innerHTML = '<tr><td colspan="8" class="src-empty muted small">还没有保存的抓取源。在下面输入网址后点「保存为源」，以后就能直接勾选。</td></tr>';
    updateSrcSel();
    renderSrcSortIndicator();
    return;
  }
  el.innerHTML = srcSortedItems().map((s, i) => {
    const fav = !!s.fav;
    const note = s.note || '手动填入';
    return `
    <tr class="src-item" data-id="${s.id}">
      <td class="c-idx"><input type="checkbox" data-src="${s.id}"${checked.has(s.id) ? ' checked' : ''} /><span class="idx-n">${i + 1}</span></td>
      <td class="c-name"><div class="name-cell">${fav ? '<span class="fav-mark">★</span>' : ''}${escapeHtml(s.name)}</div></td>
      <td class="c-url url-cell" data-role="url">${srcUrlCell(s)}</td>
      <td class="c-status" data-role="status">${srcStatusHtml(s)}</td>
      <td class="c-fav"><button type="button" class="btn btn-sm btn-fav${fav ? ' on' : ''}" data-sact="fav" title="${fav ? '取消收藏' : '收藏'}">${fav ? '★' : '☆'}</button></td>
      <td class="c-time">${fmtTime(s.addedAt)}</td>
      <td class="c-note"><span class="note-tag ${noteClass(note)}">${escapeHtml(note)}</span></td>
      <td class="c-ops"><div class="ops">
        <button type="button" class="btn btn-sm" data-sact="check">检测</button>
        <button type="button" class="btn btn-sm btn-copy" data-sact="copy">复制</button>
        <button type="button" class="btn btn-sm" data-sact="edit">编辑</button>
        <button type="button" class="btn btn-sm btn-ghost btn-danger" data-sact="del">删除</button>
      </div></td>
    </tr>`;
  }).join('');
  updateSrcSel();
  renderSrcSortIndicator();
}

/** 只刷新某一行的检测状态，不动勾选 */
/**
 * 只刷新某一行的检测状态，不动勾选、也不整表重排。
 * 单条「检测」时若立刻重排，刚点的那一行会跳走，体验很差 → 默认不重排。
 */
function renderSrcRow(id, reorder = false) {
  const s = srcItems.find((x) => x.id === id);
  const tr = document.querySelector(`#src-list tr[data-id="${id}"]`);
  if (!s || !tr) return;
  const cell = tr.querySelector('[data-role="status"]');
  if (cell) cell.innerHTML = srcStatusHtml(s);
  // 只有「批量检测全部」跑完才会统一重排一次（由调用方显式传 reorder=true）
  if (reorder && srcSort.key === 'status' && !srcBulkChecking) renderSources();
}

async function checkSrc(id) {
  const s = srcItems.find((x) => x.id === id);
  if (!s) return;
  srcStatus.set(id, { state: 'loading' });
  renderSrcRow(id, false);
  try {
    const r = await api('/api/check?url=' + encodeURIComponent(s.url));
    srcStatus.set(id, { state: r.ok ? 'ok' : 'bad', status: r.status, ms: r.ms, error: r.error });
  } catch (err) {
    srcStatus.set(id, { state: 'bad', status: 0, ms: 0, error: err.message });
  }
  renderSrcRow(id);
}

/** 检测全部抓取源（和主页「检测全部」同款：5 并发 + 进度显示） */
async function checkAllSrc() {
  if (!srcItems.length) return toast('还没有保存的抓取源');
  const ids = srcItems.map((s) => s.id);
  const btn = $('#btn-src-check-all');
  btn.disabled = true;
  const origin = btn.textContent;
  let done = 0;
  const queue = [...ids];
  srcBulkChecking = true;
  const workers = Array.from({ length: 5 }, async () => {
    while (queue.length) {
      const id = queue.shift();
      await checkSrc(id);
      done++;
      btn.textContent = `检测中 ${done}/${ids.length}`;
    }
  });
  try {
    await Promise.all(workers);
    srcBulkChecking = false;
    if (srcSort.key === 'status') renderSources();
    const okCount = ids.filter((id) => srcStatus.get(id)?.state === 'ok').length;
    toast(`检测完成：${okCount} 可用 / ${ids.length - okCount} 异常`, 2600);
  } finally {
    srcBulkChecking = false;
    btn.disabled = false;
    btn.textContent = origin;
  }
}

async function loadSources() {
  try {
    const r = await api('/api/sources');
    srcItems = (r.items || []).map((s) => ({ ...s, note: s.note || '手动填入' }));
  } catch {
    srcItems = [];
  }
  renderSources();
}

/** 保存一个抓取源（自动带备注；已存在就静默跳过） */
async function saveSrcUrl(url, note = '手动填入') {
  try {
    const r = await api('/api/sources', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ url, note }),
    });
    srcItems.unshift(r.item);
    renderSources();
    return r.item;
  } catch (err) {
    return null; // 已存在 / 地址不合法就不打扰用户
  }
}

$('#src-list').addEventListener('change', updateSrcSel);

$('#src-all').addEventListener('change', (e) => {
  document.querySelectorAll('#src-list input[type="checkbox"]').forEach((b) => { b.checked = e.target.checked; });
  updateSrcSel();
});

$('#btn-src-check-all').addEventListener('click', checkAllSrc);

/* 点表头切换排序（收藏始终置顶，不受影响）：正序 → 倒序 → 取消 */
$('#src-th-status').addEventListener('click', () => {
  cycleSrcSort('status');
  if (srcSort.key === 'status' && !srcItems.some((s) => srcStatus.get(s.id)?.state === 'ok')) {
    toast('先点「检测全部」，拿到检测状态后排序才有效果', 2600);
  }
});
$('#src-th-time').addEventListener('click', () => cycleSrcSort('time'));
$('#src-th-note').addEventListener('click', () => cycleSrcSort('note'));

$('#btn-src-del').addEventListener('click', async () => {
  const ids = [...document.querySelectorAll('#src-list input[type="checkbox"]')]
    .filter((b) => b.checked)
    .map((b) => b.dataset.src);
  if (!ids.length) return toast('请先勾选抓取源');
  const okSrcBatch = await confirmDialog({
    title: '批量删除抓取源',
    message: `确定删除选中的 ${ids.length} 个抓取源？\n（只删这些网址，不影响已入库的接口）`,
    okText: `删除 ${ids.length} 个`,
  });
  if (!okSrcBatch) return;
  // 选中里含内置配置源 → 先验证管理员密码
  let password = '';
  const picked = srcItems.filter((s) => ids.includes(s.id));
  const builtins = picked.filter((s) => s.note === '内置源');
  if (builtins.length) {
    password = (await promptPassword({
      title: '验证管理员密码',
      message: `选中的 ${builtins.length} 个是内置配置源（${builtins.map((b) => b.name).slice(0, 3).join('、')}${builtins.length > 3 ? ' 等' : ''}），删除需要验证管理员密码`,
    })) || '';
    if (!password) return;
  }
  try {
    const r = await api('/api/sources/batch-delete', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ids, ...(password ? { password } : {}) }),
    });
    await loadSources();
    toast(`已删除 ${r.deleted} 个抓取源`);
  } catch (err) {
    if (err && err.status === 401 && err.data && err.data.needPassword) {
      const again = (await promptPassword({ title: '密码不正确', message: err.message })) || '';
      if (!again) return;
      try {
        const r = await api('/api/sources/batch-delete', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ ids, password: again }),
        });
        await loadSources();
        toast(`已删除 ${r.deleted} 个抓取源`);
      } catch (err2) {
        toast(err2.message);
      }
      return;
    }
    toast(err.message);
  }
});

$('#src-list').addEventListener('click', async (e) => {
  const row = e.target.closest('.src-item');
  if (!row) return;
  const id = row.dataset.id;
  const s = srcItems.find((x) => x.id === id);
  if (!s) return;

  const btn = e.target.closest('button[data-sact]');
  // 点「序号」那一格（不是复选框本身）也能勾选
  if (!btn) {
    if (e.target.closest('td.c-idx') && !e.target.matches('input')) {
      const box = row.querySelector('input[data-src]');
      if (box) {
        box.checked = !box.checked;
        updateSrcSel();
      }
    }
    return;
  }

  const act = btn.dataset.sact;
  if (act === 'check') {
    await checkSrc(id);
    return;
  }
  if (act === 'copy') {
    await copyText(s.url);
    flashCopied(btn);
    toast('链接已复制', 1500);
    return;
  }
  if (act === 'edit') {
    openEditSrc(s);
    return;
  }
  if (act === 'fav') {
    try {
      const r = await api(`/api/sources/${id}`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ fav: !s.fav }),
      });
      Object.assign(s, r.item);
      renderSources();
      toast(s.fav ? '已收藏' : '已取消收藏', 1400);
    } catch (err) {
      toast(err.message);
    }
    return;
  }
  if (act === 'del') {
    const isBuiltin = s.note === '内置源';
    const okDelSrc = await confirmDialog({
      title: isBuiltin ? '删除内置配置源' : '删除抓取源',
      message: isBuiltin
        ? `「${s.name}」是程序自带的配置源，删掉后需要点「功能设置 → 恢复内置配置源」才能找回。\n确定要删除吗？\n\n${s.url}`
        : `删除抓取源「${s.name}」？\n（只删这个网址，不影响已入库的接口）`,
      okText: '删除',
    });
    if (!okDelSrc) return;
    // 内置源：删除前必须再验证一次管理员密码
    let password = '';
    if (isBuiltin) {
      password = (await promptPassword({
        title: '验证管理员密码',
        message: `删除内置配置源「${s.name}」需要验证管理员密码`,
      })) || '';
      if (!password) return;
    }
    try {
      await api(`/api/sources/${id}`, {
        method: 'DELETE',
        headers: password ? { 'Content-Type': 'application/json' } : undefined,
        body: password ? JSON.stringify({ password }) : undefined,
      });
      srcItems = srcItems.filter((x) => x.id !== id);
      srcStatus.delete(id);
      renderSources();
      toast('已删除');
    } catch (err) {
      // 密码不对：再给一次机会
      if (err && err.status === 401 && err.data && err.data.needPassword) {
        const again = (await promptPassword({
          title: '密码不正确',
          message: err.message || '管理员密码不正确，请重新输入',
        })) || '';
        if (!again) return;
        try {
          await api(`/api/sources/${id}`, {
            method: 'DELETE',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ password: again }),
          });
          srcItems = srcItems.filter((x) => x.id !== id);
          srcStatus.delete(id);
          renderSources();
          toast('已删除');
        } catch (err2) {
          toast(err2.message);
        }
        return;
      }
      toast(err.message);
    }
  }
});

/** 弹一个输入密码的小框（返回 null = 取消） */
function promptPassword({ title = '验证管理员密码', message = '' } = {}) {
  return new Promise((resolve) => {
    $('#confirm-title').textContent = title;
    $('#confirm-msg').innerHTML = escapeHtml(message || '请输入管理员密码')
      + '<div style="margin-top:10px"><input type="password" id="confirm-pwd" autocomplete="current-password" placeholder="管理员密码" style="width:100%" /></div>';
    $('#confirm-ok').textContent = '确定';
    const cancelBtn = $('#confirm-cancel');
    cancelBtn.hidden = false;
    cancelBtn.textContent = '取消';
    $('#modal-confirm').hidden = false;
    const input = $('#confirm-pwd');
    setTimeout(() => input.focus(), 50);
    const done = (v) => {
      cleanup();
      resolve(v);
    };
    const onOk = () => done(input.value.trim() || null);
    const onCancel = () => done(null);
    const onKey = (e) => { if (e.key === 'Enter') onOk(); };
    const okBtn = $('#confirm-ok');
    const cleanup = () => {
      okBtn.removeEventListener('click', onOk);
      cancelBtn.removeEventListener('click', onCancel);
      input.removeEventListener('keydown', onKey);
      const old = document.getElementById('confirm-pwd');
      if (old) old.remove();
    };
    okBtn.addEventListener('click', onOk);
    cancelBtn.addEventListener('click', onCancel);
    input.addEventListener('keydown', onKey);
  });
}

/** 编辑抓取源：复用「添加 / 编辑」弹窗 */
function openEditSrc(s) {
  editingSrcId = s.id;
  state.editingId = null;
  $('#edit-title').textContent = '编辑抓取源';
  $('#f-name').value = s.name || '';
  $('#f-url').value = s.url || '';
  $('#f-note').value = s.note || '';
  $('#f-publish-row').style.display = 'none'; // 抓取源不涉及发布
  openModal('#modal-edit');
  setTimeout(() => $('#f-url').focus(), 50);
}

/** 纯提示用：判断是不是本机 / 内网地址（真正拦截在服务端出站总闸门，这里只是提前提醒） */
function looksPrivateUrl(u) {
  try {
    const h = new URL(/^https?:\/\//i.test(u) ? u : `http://${u}`).hostname.toLowerCase();
    if (h === 'localhost' || h === '::1' || h === '169.254.169.254') return true;
    const m = h.match(/^(\d+)\.(\d+)\./);
    if (!m) return false;
    const a = Number(m[1]); const b = Number(m[2]);
    return a === 10 || a === 127 || a === 0 || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168);
  } catch { return false; }
}

$('#btn-save-src').addEventListener('click', async () => {
  const url = $('#f-page-url').value.trim();
  if (!url) return toast('请先填写网址');
  if (looksPrivateUrl(url)) {
    toast('提示：这是本机 / 内网地址，服务器不会去抓它（会被安全策略拦下）', 3200);
  }
  const before = srcItems.length;
  const item = await saveSrcUrl(url, '手动填入');
  if (item) {
    toast(`已保存为抓取源：${item.name}`, 2000);
  } else if (srcItems.length === before) {
    toast('这个抓取源已经保存过了', 2200);
  }
  $('#f-page-url').value = '';
});

/* 勾选多个源，一次抓完 */
$('#btn-fetch-selected').addEventListener('click', async () => {
  const ids = [...document.querySelectorAll('#src-list input[type="checkbox"]')]
    .filter((b) => b.checked)
    .map((b) => b.dataset.src);
  const urls = ids.map((id) => srcItems.find((x) => x.id === id)?.url).filter(Boolean);
  if (!urls.length) return toast('请先勾选抓取源');

  const btn = $('#btn-fetch-selected');
  btn.disabled = true;
  const origin = btn.textContent;
  btn.textContent = '抓取中…';
  $('#fetch-status').textContent = `正在抓取 ${urls.length} 个源…`;
  try {
    const r = await api('/api/fetch-many', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ urls }),
    });
    fetchResults = r.items || [];
    const failed = (r.reports || []).filter((x) => x.error);
    const mirrored = (r.reports || []).filter((x) => x.mirror && !x.mirror.startsWith('直连'));
    let text = `抓取 ${urls.length} 个源，共 ${r.count} 条链接`;
    if (mirrored.length) text += `；${mirrored.length} 个源走了镜像（${[...new Set(mirrored.map((m) => m.mirror))].join('、')}）`;
    if (failed.length) text += `；${failed.length} 个源失败：${failed.map((f) => hostOfUrl(f.url)).join('、')}`;
    $('#fetch-status').textContent = text;
    renderFetchList();
    if ($('#fetch-autosave').checked && fetchResults.length) await saveFetched(fetchResults);
  } catch (err) {
    $('#fetch-status').textContent = '';
    fetchResults = [];
    renderFetchList();
    toast(err.message, 3200);
  } finally {
    btn.disabled = false;
    btn.textContent = origin;
    updateSrcSel();
  }
});

function hostOfUrl(u) {
  try { return new URL(u).host; } catch { return u; }
}

/** 抓取结果里说明用了哪条线路（GitHub 镜像加速） */
function mirrorNote(r) {
  if (!r || !r.mirror) return '';
  if (r.mirror.startsWith('直连')) return '　·　直连';
  return `　·　已通过 ${r.mirror} 镜像加速`;
}

function updateFetchCount() {
  const boxes = [...document.querySelectorAll('#fetch-list input[type="checkbox"]')];
  const sel = boxes.filter((b) => b.checked).length;
  $('#fetch-count').textContent = boxes.length ? `已选 ${sel} / ${boxes.length}` : '';
  $('#btn-fetch-import').disabled = sel === 0;
  $('#btn-fetch-copy').disabled = fetchResults.length === 0;
  $('#btn-fetch-check').disabled = fetchResults.length === 0;
  $('#btn-fetch-onlyok').disabled = fetchResults.length === 0;
  const all = boxes.length > 0 && boxes.every((b) => b.checked || b.disabled);
  $('#fetch-all').checked = all;
}

/** 把抓取结果批量写入列表（自动保存 / 导入选中 共用） */
async function saveFetched(items) {
  if (!items.length) return toast('没有可保存的条目');
  const r = await api('/api/configs/batch', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ items: items.map((x) => ({ name: x.name, url: x.url })) }),
  });
  await load();
  renderFetchList(); // 重新渲染，已入库的会被标成"已存在"
  const dropped = r.dropped || 0;
  const dup = Math.max(0, items.length - r.added - dropped);
  toast(
    `已保存 ${r.added} 条${dup > 0 ? `，跳过 ${dup} 条重复` : ''}${dropped > 0 ? `，丢弃 ${dropped} 条格式不符` : ''}`,
    3000,
  );
  return r;
}

/* ---- 自动发现 TVbox / 影视仓接口（独立弹窗，从顶栏「自动发现接口」进入） ---- */
/** 切换弹窗内的标签页 */
function setTvboxTab(tab) {
  document.querySelectorAll('#tvbox-tabs .tab').forEach((t) => t.classList.toggle('on', t.dataset.tvtab === tab));
  $('#tvbox-tab-auto').hidden = tab !== 'auto';
  const m = $('#tvbox-tab-manual');
  if (m) m.hidden = tab !== 'manual';
}

document.querySelectorAll('#tvbox-tabs .tab').forEach((t) => {
  t.addEventListener('click', () => {
    setTvboxTab(t.dataset.tvtab);
    // 切到「自动运行 / 手动运行」时同步一次后端状态
    if (t.dataset.tvtab === 'auto' || t.dataset.tvtab === 'manual') loadDisc();
  });
});

// 顶栏「自动发现接口」→ 打开自动发现弹窗的「自动运行」页
$('#btn-tvbox-discover-open').addEventListener('click', async () => {
  setTvboxTab('auto');
  openModal('#modal-tvbox');
  await loadDisc();
});

/* ---- 自动发现 v2：自动运行 / 手动运行（同一条流水线，三态按钮） ---- */
let discView = null;
let discDeviceTimer = null;

const discEl = (id) => document.getElementById(id);

function discSetText(id, text) {
  const el = discEl(id);
  if (el) el.textContent = text == null ? '' : String(text);
}

/** 读后端状态并重画两个页面 */
async function loadDisc() {
  try {
    discView = await api('/api/discover');
    renderDisc();
    return discView;
  } catch (err) {
    console.error(err);
    return null;
  }
}

function renderDisc() {
  if (!discView) return;
  renderDiscForm();
  renderDiscButtons();
  renderDiscStatus();
  renderDiscNotice();
  renderDiscGh();
  renderDiscLog();
  renderDiscResult();
}

/** 运行中的醒目提示：自动页 + 手动页各一条，直到这一轮完全停下才消失 */
const DISC_STEP_NO = { 准备: 1, 组词: 1, 检索: 2, 候选池: 3, 网页体检: 4, 接口体检: 5, 落库: 6 };
const DISC_STEP_ALL = 6;

function discNoticeHtml(title, tail, s, p) {
  const step = String(p.step || '准备');
  const no = DISC_STEP_NO[step] || 1;
  const bits = [`<b>${escapeHtml(title)}</b> · 第 ${no}/${DISC_STEP_ALL} 步「${escapeHtml(step)}」`];
  if (p.text) bits.push(`<span class="disc-notice-text">${escapeHtml(p.text)}</span>`);
  if (p.total) bits.push(`<span class="disc-notice-num">${p.done || 0}/${p.total}</span>`);
  return `${bits.join(' ')}<div class="disc-notice-sub">${escapeHtml(tail)}</div>`;
}

function paintNotice(el, html) {
  if (!el) return;
  if (!html) {
    if (!el.hidden || el.innerHTML) { el.hidden = true; el.innerHTML = ''; }
    return;
  }
  if (el.innerHTML !== html) el.innerHTML = html;
  el.hidden = false;
}

function renderDiscNotice() {
  const s = (discView && discView.state) || {};
  const p = s.progress || {};
  const busy = s.phase === 'running' || s.phase === 'stopping';
  // 用 trigger 判断是谁在跑：点停止后 mode 已变 off，但 phase 还是 stopping，提示必须留着
  const autoBusy = busy && s.trigger === 'auto';
  const tailStopping = '正在收尾：等当前这几个网络请求结束就完全停下。';

  paintNotice(discEl('disc-auto-notice'), autoBusy
    ? discNoticeHtml('自动运行正在进行', s.phase === 'stopping'
      ? tailStopping
      : '这一轮跑完会按「每天开始 + 间隔」自动排下一轮；想立刻停下点上面的绿色按钮。', s, p)
    : '');

  paintNotice(discEl('disc-manual-notice'), autoBusy
    ? discNoticeHtml('自动运行正在进行', s.phase === 'stopping'
      ? tailStopping
      : '手动运行暂时用不了：要么等这一轮跑完，要么去「自动运行」页点绿色按钮停下，再点「启动手动运行」。', s, p)
    : '');

  const tab = document.querySelector('#tvbox-tabs .tab[data-tvtab="manual"]');
  if (tab) tab.classList.toggle('busy', !!autoBusy);
}

/** 词组数 +（可选）两两组合数 */
function discQueryCount(list, combine) {
  const n = Array.isArray(list) ? list.length : 0;
  return combine === 'pair' ? n + (n * (n - 1)) / 2 : n;
}

function renderDiscForm() {
  const c = discView.config || {};
  const kw = (Array.isArray(c.keywords) ? c.keywords : []).join('\n');
  const set = (id, val) => {
    const el = discEl(id);
    if (!el || document.activeElement === el) return;
    el.value = val;
  };
  set('disc-keywords', kw);
  set('disc-keywords-m', kw);
  set('disc-combine', c.combine || 'single');
  set('disc-combine-m', c.combine || 'single');
  set('disc-daily', c.dailyAt || '03:00');
  set('disc-interval', String(c.intervalMin == null ? 360 : c.intervalMin));
  set('disc-interval-m', String(c.intervalMin == null ? 360 : c.intervalMin));
  set('disc-max-queries', String(c.maxQueries == null ? 8 : c.maxQueries));
  set('disc-max-pages', String(c.maxPages == null ? 40 : c.maxPages));
  set('disc-max-apis', String(c.maxApis == null ? 120 : c.maxApis));
  set('disc-timeout', String(c.timeoutMin == null ? 8 : c.timeoutMin));
  set('disc-skip-days', String(c.skipDays == null ? 7 : c.skipDays));
  set('disc-extra-block', c.extraBlock || '');
  set('disc-client-id', c.ghClientId || '');
  const chk = (id, on) => { const el = discEl(id); if (el) el.checked = !!on; };
  chk('disc-save-pages', c.savePages !== false);
  chk('disc-auto-import', c.autoImport !== false);
  chk('disc-web-search', c.useWebSearch !== false);
  const all = discQueryCount(c.keywords || [], c.combine);
  const cap = Number(c.maxQueries) || 8;
  discSetText('disc-queries-preview', `预计 ${all} 个查询串，本轮最多用 ${Math.min(all, cap)} 个`);
}

function paintDiscState(btn, on, phase, offText, onText, runningText) {
  if (!btn) return;
  btn.classList.remove('state-off', 'state-on', 'state-stopping');
  btn.disabled = false;
  if (phase === 'stopping') {
    btn.classList.add('state-stopping');
    btn.textContent = '正在收尾，稍等…';
    btn.disabled = true;
    return;
  }
  if (on) {
    btn.classList.add('state-on');
    btn.textContent = phase === 'running' ? runningText : onText;
    return;
  }
  btn.classList.add('state-off');
  btn.textContent = offText;
}

function renderDiscButtons() {
  const s = discView.state || {};
  paintDiscState(discEl('btn-disc-auto'), s.mode === 'auto', s.phase,
    '启动自动运行', '自动已开启（点击停止）', '自动运行中（点击停止）');
  paintDiscState(discEl('btn-disc-manual'), s.mode === 'manual', s.phase,
    '启动手动运行', '手动运行中（点击停止）', '手动运行中（点击停止）');
  // 自动那一轮正在跑（含收尾）时，手动按钮点了也切不过去，直接灰掉并说明原因
  const mb = discEl('btn-disc-manual');
  if (mb) {
    const autoBusy = (s.phase === 'running' || s.phase === 'stopping') && s.trigger === 'auto';
    mb.disabled = !!autoBusy;
    mb.title = autoBusy ? '自动运行正在进行，等这一轮跑完或先停止自动运行' : '';
  }
}

function renderDiscStatus() {
  const s = discView.state || {};
  const p = s.progress || {};
  const bits = [];
  if (s.mode === 'auto') bits.push('<b>自动运行</b>');
  else if (s.mode === 'manual') bits.push('<b>手动运行</b>');
  else bits.push('已停止');
  if (s.mode === 'auto' && s.nextRunAt && s.phase !== 'running' && s.phase !== 'stopping') bits.push(`下次：${fmtTime(s.nextRunAt)}`);
  if (s.lastRoundAt) bits.push(`上一轮：${fmtTime(s.lastRoundAt)}`);
  const lr = s.lastRound;
  if (lr && !lr.error) {
    bits.push(`网页 ${lr.pagesOk || 0}/${lr.pages || 0} · 接口 ${lr.apisOk || 0}/${lr.apis || 0} · 新增 ${lr.added || 0}`);
  }
  if (s.pausedAuto) bits.push('<span style="color:var(--warn)">自动运行已因手动运行暂停，需手动重新开启</span>');
  if (s.lastError) bits.push(`<span style="color:var(--bad)">${escapeHtml(s.lastError)}</span>`);
  let html = bits.join(' · ');
  if (s.phase === 'running' || s.phase === 'stopping') {
    const pct = p.total ? Math.round((p.done / p.total) * 100) : 0;
    html += `<div style="margin-top:6px"><b>${escapeHtml(p.step || '准备')}</b> ${escapeHtml(p.text || '')}${p.total ? ` <span>${p.done}/${p.total}</span>` : ''}</div>`;
    html += `<div class="disc-bar"><i style="width:${pct}%"></i></div>`;
  }
  if (s.phase === 'awaiting') {
    html += '<div style="margin-top:6px;color:var(--brand)">这一轮跑完了，请在下面勾选，然后点「保存勾选项」</div>';
  } else if (s.mode !== 'auto' && discView.result && !discView.result.running) {
    html += '<div style="margin-top:6px">上一轮结果保留在下面，下次手动运行开始时才清空</div>';
  }
  const a = discEl('disc-auto-status');
  const m = discEl('disc-manual-status');
  if (a) a.innerHTML = html;
  if (m) m.innerHTML = html;
  discSetText('disc-auto-hint', s.mode === 'auto' ? '运行中，随时可停' : (s.pausedAuto ? '已暂停' : ''));
  discSetText('disc-manual-hint', s.mode === 'manual'
    ? (s.phase === 'awaiting' ? '等你勾选确认' : '运行中')
    : '');
}

function fmtQuotaPart(o) {
  if (!o || o.remaining == null) return '—';
  const reset = o.reset ? `（${fmtTime(new Date(o.reset * 1000).toISOString())} 重置）` : '';
  return `${o.remaining}/${o.limit}${reset}`;
}

function renderDiscGh() {
  const g = discView.gh || {};
  const sel = discEl('disc-gh-mode');
  if (sel) sel.value = g.mode === 'token' ? 'token' : 'anon';
  const q = g.quota || {};
  const coreLimit = q.core && q.core.limit != null ? Number(q.core.limit) : 0;
  // 令牌在、配额却还是匿名档（<1000）→ 令牌其实没生效
  const lowQuota = g.mode === 'token' && coreLimit > 0 && coreLimit < 1000;
  const state = g.mode === 'token'
    ? `已授权${g.login ? ` @${g.login}` : ''}（${g.mask || ''}）`
    : '匿名（每小时 60 次）';
  discSetText('disc-gh-state', state);
  discSetText('disc-gh-brief', g.mode === 'token' ? ` · 已授权${g.login ? ` @${g.login}` : ''}` : ' · 匿名');
  const parts = [`普通接口 ${fmtQuotaPart(q.core)}`, `搜索 ${fmtQuotaPart(q.search)}`];
  if (q.at) parts.push(`读取于 ${fmtTime(new Date(q.at).toISOString())}`);
  discSetText('disc-gh-quota', parts.join(' · '));

  // 「已授权（5,000 次/小时）」不能写死：读到多少就显示多少
  const optTok = sel && sel.querySelector ? sel.querySelector('option[value="token"]') : null;
  if (optTok) optTok.textContent = coreLimit ? `已授权（实测 ${coreLimit} 次/小时）` : '已授权（正常 5,000 次/小时）';

  const alertEl = discEl('disc-gh-alert');
  if (alertEl) {
    let msg = '';
    if (lowQuota) {
      msg = `⚠ 令牌已保存，但实测配额只有 <b>${coreLimit} 次/小时</b>（正常应为 5,000）——`
        + '这个账号被 GitHub 限制了，带着它反而会让搜索接口报 422。建议把上面切成「匿名」，或换一个正常账号的令牌。';
    } else if (g.flagged) {
      msg = '⚠ 这个账号已被 GitHub 标记为 spam（flagged as spammy），搜索接口会被直接拒绝，已自动改回匿名模式。'
        + '可到 <a href="https://support.github.com/" target="_blank" rel="noopener">support.github.com</a> 申诉解除，'
        + '或换一个正常使用的账号生成令牌。';
    }
    alertEl.hidden = !msg;
    if (msg) { alertEl.className = 'disc-notice bad'; alertEl.innerHTML = msg; }
  }

  const box = discEl('disc-device-box');
  if (box && !g.pending) box.hidden = true;
}

function renderDiscLog() {
  const el = discEl('disc-log');
  if (!el) return;
  const log = Array.isArray(discView.log) ? discView.log : [];
  const total = Number(discView.logTotal) || log.length;
  const keep = (discView.logLimits && discView.logLimits.keep) || 20;
  discSetText('disc-log-stat', log.length ? `共 ${total} 条（最多保留 ${keep}），页面显示最近 ${log.length} 条` : '');
  discSetText('disc-log-brief', total ? `（共 ${total} 条）` : '');
  const allBox = discEl('disc-log-all');
  if (allBox) allBox.checked = false;
  if (!log.length) {
    el.innerHTML = '<div class="disc-empty">还没有运行记录</div>';
    return;
  }
  const keyOf = (x) => String(x.id || x.startedAt || x.at || '');
  const row = (x, line, extra) => `<div class="disc-log-row">
      <input type="checkbox" class="disc-log-pick" data-id="${escapeHtml(keyOf(x))}" />
      <div class="disc-log-body">
        <div class="disc-log-line">${line}</div>
        ${extra || ''}
      </div>
    </div>`;

  el.innerHTML = log.map((x) => {
    if (x.type === 'error') {
      return row(x, `${fmtTime(x.at)} · <span style="color:var(--bad)">失败：${escapeHtml(x.error || '')}</span>`);
    }
    if (x.type === 'gh-auth') {
      return row(x, `${fmtTime(x.at)} · GitHub 授权成功 ${escapeHtml(x.login || '')}`);
    }
    const warn = (x.warnings && x.warnings.length)
      ? ` · <span style="color:var(--warn)">${escapeHtml(String(x.warnings[0]).slice(0, 40))}</span>`
      : '';
    const dur = x.ms ? ` · ${Math.max(1, Math.round(x.ms / 1000))}s` : '';
    const pages = Array.isArray(x.savedPages) ? x.savedPages : [];
    const apis = Array.isArray(x.savedApis) ? x.savedApis : [];
    const line = `${fmtTime(x.startedAt || x.at)} · ${x.trigger === 'manual' ? '手动' : '自动'} · 查询 ${x.queries || 0} · 网页 ${x.pagesOk || 0}/${x.pages || 0} · 接口 ${x.apisOk || 0}/${x.apis || 0} · 新增 ${x.added || 0}${dur}${warn}`;

    if (!pages.length && !apis.length) {
      const tip = x.pendingConfirm
        ? '<div class="disc-log-sub">这一轮在等你勾选保存，还没写入任何内容</div>'
        : '<div class="disc-log-sub">这一轮没有新增：没有网页进抓取源，也没有接口进列表</div>';
      return row(x, line, tip);
    }
    const sum = [];
    if (pages.length) sum.push(`入源 ${pages.length} 个网页`);
    if (apis.length) sum.push(`入库 ${apis.length} 个接口`);
    const detail = `<details class="disc-log-detail">
        <summary>${sum.join(' · ')}</summary>
        <div class="disc-log-items">
          ${pages.length ? `<div class="disc-log-item-head">进了「已保存的抓取源」</div>` : ''}
          ${pages.map((p) => `<div class="disc-log-item">
              <span class="disc-log-item-name" title="${escapeHtml(p.title || '')}">${escapeHtml(p.title || hostOfUrl(p.url) || '—')}</span>
              <span class="disc-log-item-url" title="${escapeHtml(p.url || '')}">${escapeHtml(p.url || '')}</span>
            </div>`).join('')}
          ${apis.length ? `<div class="disc-log-item-head">进了接口列表</div>` : ''}
          ${apis.map((a) => `<div class="disc-log-item">
              <span class="disc-log-item-name" title="${escapeHtml(a.name || '')}">${escapeHtml(a.name || hostOfUrl(a.url) || '—')}</span>
              <span class="disc-log-item-url" title="${escapeHtml(a.url || '')}">${escapeHtml(a.url || '')}</span>
            </div>`).join('')}
        </div>
      </details>`;
    return row(x, line, detail);
  }).join('');
}

/* 运行摘要：全选 / 删除选中 / 按时间段删除 */
if (discEl('disc-log-all')) {
  discEl('disc-log-all').addEventListener('change', (e) => {
    document.querySelectorAll('.disc-log-pick').forEach((b) => { b.checked = e.target.checked; });
  });
}

async function discLogDelete(body, okText) {
  try {
    const r = await api('/api/discover/log/delete', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    });
    discView = r.view;
    renderDisc();
    toast(`${okText}（${r.removed || 0} 条）`, 2600);
  } catch (err) {
    toast(err.message);
  }
}

if (discEl('btn-disc-log-del')) {
  discEl('btn-disc-log-del').addEventListener('click', async () => {
    const ids = [...document.querySelectorAll('.disc-log-pick:checked')].map((b) => b.dataset.id).filter(Boolean);
    if (!ids.length) return toast('请先勾选要删除的记录');
    if (!confirm(`确定删除选中的 ${ids.length} 条运行摘要？删掉就找不回来了。`)) return;
    await discLogDelete({ ids }, '已删除选中记录');
  });
}

if (discEl('btn-disc-log-del-range')) {
  discEl('btn-disc-log-del-range').addEventListener('click', async () => {
    const fromV = (discEl('disc-log-from') || {}).value || '';
    const toV = (discEl('disc-log-to') || {}).value || '';
    if (!fromV && !toV) return toast('请至少选开始或结束时间');
    const from = fromV ? new Date(fromV).toISOString() : null;
    // 「至」按含该分钟处理：加 59.999 秒
    const to = toV ? new Date(new Date(toV).getTime() + 59999).toISOString() : null;
    const when = `${fromV ? fmtTime(from) : '最早'} ~ ${toV ? fmtTime(to) : '现在'}`;
    if (!confirm(`确定删除 ${when} 之间的运行摘要？删掉就找不回来了。`)) return;
    await discLogDelete({ from, to }, '已删除该时间段');
  });
}

let discResultSig = '';

function renderDiscResult() {
  const wrap = discEl('disc-result');
  if (!wrap) return;
  const r = discView.result;
  if (!r || !Array.isArray(r.pages)) {
    wrap.hidden = true;
    discResultSig = '';
    return;
  }
  wrap.hidden = false;
  const running = !!r.running;
  const pages = r.pages;
  // 内容没变化就不重画：轮询每 1.5 秒来一次，重画会把用户勾掉的勾又勾回去
  const sig = JSON.stringify({
    running, stopped: !!r.stopped,
    p: pages.map((p) => [p.url, p.ok, p.error, p.pending, p.inSources, p.saved, p.okCount, p.newCount, p.skipped,
      (p.apis || []).map((a) => [a.url, a.ok, a.isNew, a.ms])]),
  });
  if (sig === discResultSig) return;
  discResultSig = sig;
  const pageEl = discEl('disc-pages');
  const apiEl = discEl('disc-apis');

  if (pageEl) {
    pageEl.innerHTML = pages.length ? pages.map((p) => {
      const can = !running && p.usableNew > 0 && !p.inSources;
      const tags = [];
      if (p.pending) {
        tags.push('<span class="disc-tag dup">待测接口</span>');
      } else if (p.okCount) {
        tags.push(`<span class="disc-tag ok">${p.okCount} 可用</span>`);
        tags.push(p.newCount ? `<span class="disc-tag new">${p.newCount} 个新的</span>` : '<span class="disc-tag dup">都已有</span>');
      } else if (p.error) {
        tags.push('<span class="disc-tag bad">无可用</span>');
      } else {
        tags.push('<span class="disc-tag dup">未测完</span>');
      }
      if (p.skipped) tags.push(`<span class="disc-tag dup">+${p.skipped} 未测</span>`);
      if (p.inSources) tags.push('<span class="disc-tag dup">已在源表</span>');
      if (p.error && !p.pending) tags.push(`<span class="disc-tag bad" title="${escapeHtml(p.error)}">未通过</span>`);
      return `<label class="disc-row${can ? '' : ' disc-off'}">
        <input type="checkbox" class="disc-pick-page" data-url="${escapeHtml(p.url)}" ${can ? 'checked' : 'disabled'} />
        <span class="disc-url" title="${escapeHtml(p.url)}">${escapeHtml(p.url)}</span>
        ${tags.join('')}
      </label>`;
    }).join('') : `<div class="disc-empty">${running ? '正在检索，一有结果就会一行行出现在这里…' : '这一轮没有拿到可用网页'}</div>`;
  }

  const rows = [];
  pages.forEach((p) => {
    (p.apis || []).forEach((a) => {
      const can = !running && a.ok && a.isNew;
      rows.push(`<label class="disc-row${can ? '' : ' disc-off'}">
        <input type="checkbox" class="disc-pick-api" data-url="${escapeHtml(a.url)}" ${can ? 'checked' : 'disabled'} />
        <span class="disc-name" title="${escapeHtml(a.name || '')}">${escapeHtml(a.name || '—')}</span>
        <span class="disc-url" title="${escapeHtml(a.url)}">${escapeHtml(a.url)}</span>
        ${a.ok ? `<span class="disc-tag ok">${a.ms || 0}ms</span>` : `<span class="disc-tag bad">${escapeHtml(String(a.error || '不可用').slice(0, 12))}</span>`}
        ${a.isNew ? '<span class="disc-tag new">新</span>' : '<span class="disc-tag dup">已有</span>'}
      </label>`);
    });
  });
  if (apiEl) apiEl.innerHTML = rows.length ? rows.join('') : `<div class="disc-empty">${running ? '接口体检开始后，测完一个就显示一个…' : '没有检测到接口'}</div>`;

  const commitBtn = discEl('btn-disc-commit');
  const skipBtn = discEl('btn-disc-skip');
  if (commitBtn) commitBtn.disabled = running;
  if (skipBtn) skipBtn.disabled = running;

  const canPages = pages.filter((p) => p.usableNew > 0 && !p.inSources).length;
  const canApis = pages.reduce((n, p) => n + (p.apis || []).filter((a) => a.ok && a.isNew).length, 0);
  const tail = running ? ' · 运行中，边跑边出' : (r.stopped ? ' · 已停止，数据保留' : '');
  discSetText('disc-result-stat', `共 ${pages.length} 个网页、${rows.length} 个接口；可入源 ${canPages} 个、可入库 ${canApis} 个${tail}`);
}

/** 从某个页面的表单收集配置 */
function discCfgPayload(which) {
  const kwEl = discEl(which === 'm' ? 'disc-keywords-m' : 'disc-keywords');
  const kwRaw = kwEl ? kwEl.value : '';
  const body = {
    keywords: kwRaw.split(/\n|[,;，；]/).map((s) => s.trim()).filter(Boolean),
    combine: (discEl(which === 'm' ? 'disc-combine-m' : 'disc-combine') || {}).value || 'single',
    intervalMin: Number((discEl(which === 'm' ? 'disc-interval-m' : 'disc-interval') || {}).value) || 0,
  };
  if (which !== 'm') {
    body.dailyAt = (discEl('disc-daily') || {}).value || '03:00';
    body.savePages = !!(discEl('disc-save-pages') || {}).checked;
    body.autoImport = !!(discEl('disc-auto-import') || {}).checked;
    body.useWebSearch = !!(discEl('disc-web-search') || {}).checked;
    body.maxQueries = Number((discEl('disc-max-queries') || {}).value) || 8;
    body.maxPages = Number((discEl('disc-max-pages') || {}).value) || 40;
    body.maxApis = Number((discEl('disc-max-apis') || {}).value) || 120;
    body.timeoutMin = Number((discEl('disc-timeout') || {}).value) || 8;
    body.skipDays = Number((discEl('disc-skip-days') || {}).value);
    body.extraBlock = (discEl('disc-extra-block') || {}).value || '';
    body.ghClientId = (discEl('disc-client-id') || {}).value || '';
  }
  return body;
}

async function discSaveCfg(which) {
  const body = discCfgPayload(which);
  if (!body.keywords.length) {
    toast('关键词不能为空');
    return false;
  }
  try {
    discView = await api('/api/discover/config', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    });
    renderDisc();
    return true;
  } catch (err) {
    toast(err.message);
    return false;
  }
}

/* 启动 / 停止：启动一定「先存设置、存不上就不启动」 */
let discToggling = false;

async function discToggleMode(mode, which) {
  if (discToggling) return;
  const cur = (discView && discView.state) ? discView.state.mode : 'off';
  if (cur === mode) {
    discToggling = true;
    try {
      const r = await api('/api/discover/stop', { method: 'POST' });
      discView = r.view;
      renderDisc();
      toast('已停止');
    } catch (err) {
      toast(err.message);
    } finally {
      discToggling = false;
    }
    return;
  }

  // 第一步必须是保存设置：关键词为空或保存失败就停在这里，绝不带着旧参数启动
  discToggling = true;
  const btn = discEl(which === 'm' ? 'btn-disc-manual' : 'btn-disc-auto');
  if (btn) btn.disabled = true;
  try {
    if (!(await discSaveCfg(which))) return;   // 失败原因 discSaveCfg 里已经提示
    const r = await api('/api/discover/start', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ mode }),
    });
    discView = r.view;
    renderDisc();
    toast(mode === 'manual' ? '设置已保存，手动运行已启动（自动运行已暂停）' : '设置已保存，自动运行已开启', 3000);
  } catch (err) {
    toast(err.message);
  } finally {
    discToggling = false;
    if (btn) btn.disabled = false;
    renderDiscButtons();
  }
}

if (discEl('btn-disc-auto')) discEl('btn-disc-auto').addEventListener('click', () => discToggleMode('auto', 'a'));
if (discEl('btn-disc-manual')) discEl('btn-disc-manual').addEventListener('click', () => discToggleMode('manual', 'm'));
if (discEl('btn-disc-save')) discEl('btn-disc-save').addEventListener('click', async () => { if (await discSaveCfg('a')) toast('设置已保存'); });
if (discEl('btn-disc-manual-save')) discEl('btn-disc-manual-save').addEventListener('click', async () => { if (await discSaveCfg('m')) toast('设置已保存'); });

if (discEl('btn-disc-commit')) {
  discEl('btn-disc-commit').addEventListener('click', async () => {
    const pages = [...document.querySelectorAll('.disc-pick-page:checked')].map((b) => b.dataset.url);
    const apis = [...document.querySelectorAll('.disc-pick-api:checked')].map((b) => b.dataset.url);
    if (!pages.length && !apis.length) return toast('请先勾选要保存的条目');
    try {
      const r = await api('/api/discover/commit', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ pages, apis }),
      });
      discView = r.view;
      renderDisc();
      toast(`已保存：网页 ${r.pagesSaved || 0} 个，接口 ${r.added || 0} 个`, 3200);
      await load();        // 刷新接口列表
      await loadSources(); // 刷新抓取源
      if (typeof renderSrcList === 'function') renderSrcList();
    } catch (err) {
      toast(err.message);
    }
  });
}

if (discEl('btn-disc-skip')) {
  discEl('btn-disc-skip').addEventListener('click', async () => {
    try {
      const r = await api('/api/discover/skip', { method: 'POST' });
      discView = r.view;
      renderDisc();
      toast('已跳过本轮', 2000);
    } catch (err) {
      toast(err.message);
    }
  });
}

if (discEl('disc-all-pages')) {
  discEl('disc-all-pages').addEventListener('change', (e) => {
    document.querySelectorAll('.disc-pick-page:not(:disabled)').forEach((b) => { b.checked = e.target.checked; });
  });
}
if (discEl('disc-all-apis')) {
  discEl('disc-all-apis').addEventListener('change', (e) => {
    document.querySelectorAll('.disc-pick-api:not(:disabled)').forEach((b) => { b.checked = e.target.checked; });
  });
}

/* ---- GitHub 授权 ---- */
if (discEl('disc-gh-mode')) {
  discEl('disc-gh-mode').addEventListener('change', async (e) => {
    if (e.target.value === 'token') {
      toast('请点下面的「一键授权」，或在下面填 Client ID 后授权', 3200);
      return;
    }
    try {
      const g = await api('/api/discover/gh', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ mode: 'anon' }),
      });
      discView.gh = g;
      renderDiscGh();
      toast('已切回匿名模式', 2200);
    } catch (err) {
      toast(err.message);
    }
  });
}

if (discEl('btn-disc-auth')) {
  discEl('btn-disc-auth').addEventListener('click', async () => {
    const cid = (discEl('disc-client-id') || {}).value || '';
    try {
      await api('/api/discover/config', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ ghClientId: cid }),
      });
    } catch (err) {
      return toast(err.message);
    }
    try {
      const r = await api('/api/discover/gh/device', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ action: 'start' }),
      });
      const box = discEl('disc-device-box');
      if (box) box.hidden = false;
      discSetText('disc-user-code', r.userCode || '— — —');
      discSetText('disc-device-hint', '正在等你确认…（这个弹窗别关）');
      startDiscDevicePoll();
    } catch (err) {
      toast(err.message, 5000);
    }
  });
}

function startDiscDevicePoll() {
  if (discDeviceTimer) clearInterval(discDeviceTimer);
  const tick = async () => {
    try {
      const r = await api('/api/discover/gh/device', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ action: 'poll' }),
      });
      if (r.ok) {
        clearInterval(discDeviceTimer);
        discDeviceTimer = null;
        const box = discEl('disc-device-box');
        if (box) box.hidden = true;
        discView = r.view;
        renderDisc();
        toast(`授权成功${r.login ? `：@${r.login}` : ''}`, 3400);
      }
    } catch (err) {
      const d = err.data || {};
      if (d.pending) {
        discSetText('disc-device-hint', d.slowDown ? '节奏太快，稍等一下…' : '还在等你确认…');
        return;
      }
      clearInterval(discDeviceTimer);
      discDeviceTimer = null;
      discSetText('disc-device-hint', err.message || '授权失败');
    }
  };
  discDeviceTimer = setInterval(tick, 5000);
  setTimeout(tick, 1200);
}

if (discEl('btn-disc-logout')) {
  discEl('btn-disc-logout').addEventListener('click', async () => {
    if (!confirm('断开后只能用匿名配额（每小时 60 次）。确定？')) return;
    try {
      const g = await api('/api/discover/gh', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ mode: 'anon' }),
      });
      discView.gh = g;
      renderDiscGh();
      toast('已断开（本地令牌已删除）', 2600);
    } catch (err) {
      toast(err.message);
    }
  });
}

if (discEl('btn-disc-gh-token-save')) {
  discEl('btn-disc-gh-token-save').addEventListener('click', async () => {
    const inp = discEl('disc-gh-token');
    const token = ((inp && inp.value) || '').trim();
    if (!token) return toast('请先粘贴 GitHub 令牌（ghp_ 开头）', 3000);
    const btn = discEl('btn-disc-gh-token-save');
    if (btn) { btn.disabled = true; btn.textContent = '校验中…'; }
    try {
      const g = await api('/api/discover/gh', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ mode: 'token', token }),
      });
      discView.gh = g;
      if (inp) inp.value = '';
      try {
        const r = await api('/api/discover/gh/rate');
        if (discView && r && r.quota) discView.gh.quota = r.quota;
      } catch { /* 配额读不到不影响授权结果 */ }
      renderDiscGh();
      const lim = discView.gh && discView.gh.quota && discView.gh.quota.core
        ? Number(discView.gh.quota.core.limit) || 0
        : 0;
      toast(`已授权${g.login ? ` @${g.login}` : ''}${lim ? `，实测配额 ${lim} 次/小时` : ''}`, 4000);
    } catch (err) {
      toast(err.message, 7000);
    } finally {
      if (btn) { btn.disabled = false; btn.textContent = '保存令牌'; }
    }
  });
}

if (discEl('btn-disc-gh-rate')) {
  discEl('btn-disc-gh-rate').addEventListener('click', async () => {
    try {
      const r = await api('/api/discover/gh/rate');
      if (discView) {
        discView.gh.quota = r.quota;
        renderDiscGh();
      }
      const lim = r.quota && r.quota.core ? Number(r.quota.core.limit) || 0 : 0;
      const low = discView && discView.gh && discView.gh.mode === 'token' && lim > 0 && lim < 1000;
      toast(r.ok ? (low ? `实测仍是 ${lim} 次/小时：令牌没生效` : '配额已刷新') : (r.error || '读取失败'), 2600);
    } catch (err) {
      toast(err.message);
    }
  });
}

/* 弹窗开着时轮询同步状态：运行中 1.5 秒一次（表格边跑边出），待确认时慢一点 */
setInterval(() => {
  const modal = document.getElementById('modal-tvbox');
  if (!modal || modal.hidden) return;
  const st = (discView && discView.state) || {};
  const notice = document.getElementById('disc-manual-notice');
  const noticeOn = !!(notice && !notice.hidden);
  // 运行中 / 待确认 / 手动页还挂着「自动正在跑」的提示 → 继续同步
  if (!st.running && st.phase !== 'awaiting' && !noticeOn) return;
  loadDisc();
}, 1500);

/* ---- 联网搜索页已移除（后端 /api/web-search、/api/tvbox-search-sources 保留，仅不再有页面入口） ---- */

/** 按钮闪一下「已复制」 */
function flashCopied(btn, text = '已复制', ms = 1400) {
  if (!btn) return;
  const origin = btn.textContent;
  btn.textContent = text;
  btn.classList.add('copied');
  setTimeout(() => {
    btn.textContent = origin;
    btn.classList.remove('copied');
  }, ms);
}

function renderFetchList() {
  if (!fetchResults.length) {
    $('#fetch-list').innerHTML = '<div class="fetch-empty muted small">没有抓到链接，换个页面或检查地址试试</div>';
    updateFetchCount();
    return;
  }
  const existing = new Set(state.items.map((i) => normKey(i.url)));
  renderCandidateList('#fetch-list', fetchResults, existing);
  updateFetchCount();
}

$('#btn-fetch').addEventListener('click', () => {
  fetchResults = [];
  $('#fetch-status').textContent = '';
  $('#fetch-list').innerHTML = '';
  $('#f-page-url').value = '';
  updateFetchCount();
  openModal('#modal-fetch');
  loadSources(); // 拉取已保存的抓取源
  setTimeout(() => $('#f-page-url').focus(), 50);
});

$('#btn-fetch-go').addEventListener('click', async () => {
  const url = $('#f-page-url').value.trim();
  if (!url) return toast('请填写网页地址');
  const btn = $('#btn-fetch-go');
  btn.disabled = true;
  const origin = btn.textContent;
  btn.textContent = '抓取中…';
  $('#fetch-status').textContent = '正在抓取并解析…';
  try {
    const r = await api('/api/fetch-page', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ url }),
    });
    fetchResults = r.items || [];
    $('#fetch-status').textContent = `《${r.title}》 共抓到 ${r.count} 条${mirrorNote(r)}`;
    renderFetchList();
    // 勾了「抓取后自动保存」就直接全部入库
    if ($('#fetch-autosave').checked && fetchResults.length) {
      await saveFetched(fetchResults);
      await saveSrcUrl(url, '手动填入'); // 顺手把这个页面也存成抓取源
    }
  } catch (err) {
    $('#fetch-status').textContent = '';
    fetchResults = [];
    renderFetchList();
    toast(err.message, 3200);
  } finally {
    btn.disabled = false;
    btn.textContent = origin;
  }
});

$('#fetch-list').addEventListener('change', updateFetchCount);

$('#fetch-all').addEventListener('change', (e) => {
  const on = e.target.checked;
  document.querySelectorAll('#fetch-list input[type="checkbox"]:not([disabled])').forEach((b) => {
    b.checked = on;
  });
  updateFetchCount();
});

$('#btn-fetch-import').addEventListener('click', async () => {
  const picked = [...document.querySelectorAll('#fetch-list input[type="checkbox"]')]
    .filter((b) => b.checked && !b.disabled)
    .map((b) => fetchResults[Number(b.dataset.i)])
    .filter(Boolean);
  if (!picked.length) return toast('请先勾选要导入的条目');
  try {
    await saveFetched(picked);
  } catch (err) {
    toast(err.message);
  }
});

$('#btn-fetch-copy').addEventListener('click', async () => {
  if (!fetchResults.length) return;
  await copyText(fetchResults.map((x) => x.url).join('\n'));
  toast(`已复制 ${fetchResults.length} 条链接`);
});

/* 导入（先解析预览 → 可检测 → 只导入可用的） */
let importItems = [];
let importTimer = null;

function parseImportTextClient(text) {
  const out = [];
  const seen = new Set();
  const push = (name, url) => {
    const u = String(url || '').trim();
    if (!/^https?:\/\//i.test(u)) return;
    const k = normKey(u);
    if (seen.has(k)) return;
    seen.add(k);
    out.push({ name: String(name || '').trim(), url: u });
  };

  const t = String(text || '').trim();
  if (t.startsWith('{') || t.startsWith('[')) {
    try {
      const d = JSON.parse(t);
      const arr = Array.isArray(d) ? d : Array.isArray(d.urls) ? d.urls : Array.isArray(d.sites) ? d.sites : [];
      for (const row of arr) {
        if (!row) continue;
        if (typeof row === 'string') { push('', row); continue; }
        const u = row.url || row.link || row.api || '';
        if (u) push(row.name || row.title || '', u);
      }
      if (out.length) return out;
    } catch { /* 不是 JSON，按行解析 */ }
  }

  for (const line of String(text || '').split(/\r?\n/)) {
    const s = line.trim();
    if (!s || !/https?:\/\//i.test(s)) continue;
    const m = s.match(/^(.*?)[\s,，|\t=]+(https?:\/\/\S+)$/i);
    if (m) push(m[1].replace(/^[#\-*\d.、]+/, '').trim(), m[2]);
    else push('', s);
  }
  return out;
}

function updateImportCount() {
  const boxes = [...document.querySelectorAll('#import-list input[type="checkbox"]')];
  const sel = boxes.filter((b) => b.checked).length;
  const okN = importItems.filter((it) => it._c === 'ok').length;
  $('#import-count').textContent = boxes.length
    ? `已选 ${sel} / ${boxes.length}${okN ? `，可用 ${okN}` : ''}`
    : '';
  $('#btn-import-go').disabled = sel === 0;
  $('#import-all').checked = boxes.length > 0 && sel === boxes.length;
}

function renderImportList() {
  const existing = new Set(state.items.map((i) => normKey(i.url)));
  renderCandidateList('#import-list', importItems, existing);
  updateImportCount();
}

function scheduleParse() {
  clearTimeout(importTimer);
  importTimer = setTimeout(() => {
    const text = $('#import-text').value;
    importItems = parseImportTextClient(text);
    const existSet = new Set(state.items.map((i) => normKey(i.url)));
    const dup = importItems.filter((it) => existSet.has(normKey(it.url))).length;
    $('#import-status').textContent = text.trim()
      ? `解析出 ${importItems.length} 条${dup ? `（其中 ${dup} 条已在列表中，会自动跳过）` : ''}`
      : '';
    renderImportList();
  }, 250);
}

function setIoTab(tab) {
  document.querySelectorAll('#io-tabs .tab').forEach((t) => t.classList.toggle('on', t.dataset.iotab === tab));
  $('#io-tab-import').hidden = tab !== 'import';
  $('#io-tab-export').hidden = tab !== 'export';
  if (tab === 'export') $('#io-count').textContent = `当前共 ${state.items.length} 条接口。`;
}

document.querySelectorAll('#io-tabs .tab').forEach((t) => {
  t.addEventListener('click', () => setIoTab(t.dataset.iotab));
});

$('#btn-io').addEventListener('click', () => {
  $('#import-text').value = '';
  $('#import-hint').textContent = '';
  $('#import-status').textContent = '';
  importItems = [];
  renderImportList();
  setIoTab('import');
  openModal('#modal-import');
  setTimeout(() => $('#import-text').focus(), 50);
});

$('#import-text').addEventListener('input', scheduleParse);

$('#import-file').addEventListener('change', async (e) => {
  const file = e.target.files[0];
  if (!file) return;
  const text = await file.text();
  $('#import-text').value = text;
  $('#import-hint').textContent = `已读取 ${file.name}（${(file.size / 1024).toFixed(1)} KB）`;
  scheduleParse();
});

$('#import-list').addEventListener('change', updateImportCount);

$('#import-all').addEventListener('change', (e) => {
  document.querySelectorAll('#import-list input[type="checkbox"]:not([disabled])').forEach((b) => {
    b.checked = e.target.checked;
  });
  updateImportCount();
});

$('#btn-import-check').addEventListener('click', () => {
  if (!importItems.length) return toast('先粘贴或选择文件');
  checkCandidateList('#import-list', importItems, $('#btn-import-check'));
});

$('#btn-import-onlyok').addEventListener('click', () => {
  selectOnlyOk('#import-list', importItems, updateImportCount);
});

$('#btn-import-go').addEventListener('click', async () => {
  const picked = [...document.querySelectorAll('#import-list input[type="checkbox"]')]
    .filter((b) => b.checked && !b.disabled)
    .map((b) => importItems[Number(b.dataset.i)])
    .filter(Boolean);
  if (!picked.length) return toast('请先勾选要导入的条目');
  try {
    const r = await api('/api/configs/batch', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ items: picked.map((x) => ({ name: x.name, url: x.url })) }),
    });
    closeModal('#modal-import');
    await load();
    const dropped = r.dropped || 0;
    const dupN = Math.max(0, picked.length - r.added - dropped);
    toast(
      `导入完成：新增 ${r.added} 条${dupN > 0 ? `，跳过 ${dupN} 条重复` : ''}${dropped > 0 ? `，丢弃 ${dropped} 条格式不符` : ''}`,
      3200,
    );
  } catch (err) {
    toast(err.message);
  }
});

/* 抓取结果：检测 / 只选可用 */
$('#btn-fetch-check').addEventListener('click', () => {
  checkCandidateList('#fetch-list', fetchResults, $('#btn-fetch-check'));
});

$('#btn-fetch-onlyok').addEventListener('click', () => {
  selectOnlyOk('#fetch-list', fetchResults, updateFetchCount);
});

/* 导出（与导入同在一个弹窗） */
$('#btn-export-json').addEventListener('click', () => {
  if (!state.items.length) return toast('列表是空的');
  window.location = '/api/export?format=json';
});

$('#btn-export-txt').addEventListener('click', () => {
  if (!state.items.length) return toast('列表是空的');
  window.location = '/api/export?format=txt';
});

$('#btn-export-copy').addEventListener('click', async () => {
  if (!state.items.length) return toast('列表是空的');
  await copyText(state.items.map((x) => x.url).join('\n'));
  toast(`已复制 ${state.items.length} 条链接`);
});

/* ---------- 格式体检（批量找出不符合导入格式的条目） ---------- */
let auditRows = [];
let auditRunning = false;
let auditToken = 0;

function auditCheckedIds() {
  return [...document.querySelectorAll('#audit-list input[type="checkbox"]')]
    .filter((b) => b.checked)
    .map((b) => auditRows[Number(b.dataset.i)]?.id)
    .filter(Boolean);
}

function updateAuditCount() {
  const boxes = [...document.querySelectorAll('#audit-list input[type="checkbox"]')];
  const sel = boxes.filter((b) => b.checked).length;
  $('#audit-count').textContent = boxes.length ? `勾选 ${sel} / ${boxes.length} 条` : '';
  $('#btn-audit-clean').disabled = sel === 0;
  $('#audit-all').checked = boxes.length > 0 && sel === boxes.length;
}

function renderAuditList() {
  if (!auditRows.length) {
    $('#audit-list').innerHTML = auditRunning
      ? '<div class="fetch-empty muted small">正在检查，发现的问题会陆续出现在这里…</div>'
      : '<div class="fetch-empty muted small">没有发现不符合格式的条目 👍</div>';
    updateAuditCount();
    return;
  }
  $('#audit-list').innerHTML = auditRows
    .map((it, i) => `
    <label class="fetch-item" data-i="${i}">
      <input type="checkbox" data-i="${i}"${it._checked ? ' checked' : ''} />
      <span class="fi-name">${escapeHtml(it.name || '—')}</span>
      <span class="fi-url">${escapeHtml(it.url)}</span>
      <span class="fi-state" title="${escapeHtml(it.reason || '')}">
        <span class="pill ${it.level === 'bad' ? 'bad' : 'loading'}">${it.level === 'bad' ? '违规' : '待确认'}</span>
      </span>
    </label>`)
    .join('');
  updateAuditCount();
}

// 条目多的时候整表一次检查会跑很久，被网关/浏览器掐断（表现为 Failed to fetch）。
// 所以按批请求：每批只查几十条，前端累加结果并实时显示进度。
// 实测模式下单条最多卡 12 秒，所以批次更小一点（40 条 / 12 并发 ≈ 4 轮）。
const AUDIT_CHUNK = 60;
const AUDIT_CHUNK_PROBE = 40;

async function runAudit(probe) {
  const chunk = probe ? AUDIT_CHUNK_PROBE : AUDIT_CHUNK;
  const token = ++auditToken; // 切换「同时实测」时丢弃上一轮的结果
  const btn = $('#btn-audit-rerun');
  const origin = btn ? btn.textContent : '';
  if (btn) { btn.disabled = true; btn.textContent = probe ? '实测中…' : '检查中…'; }
  auditRunning = true;
  auditRows = [];
  renderAuditList();
  $('#audit-summary').textContent = probe
    ? '正在分批实测「无法按后缀判断」的条目，进度实时更新…'
    : '正在按当前格式规则检查…';

  let offset = 0;
  let total = 0;
  let okSum = 0;
  const badAll = [];
  const susAll = [];
  let failed = null;

  try {
    for (let guard = 0; guard < 2000; guard++) {
      const ac = new AbortController();
      const timer = setTimeout(() => ac.abort(), 150000);
      let r;
      try {
        r = await api('/api/configs/audit', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ probe: !!probe, offset, limit: chunk }),
          signal: ac.signal,
        });
      } finally {
        clearTimeout(timer);
      }
      if (token !== auditToken) return; // 已被新一轮检查取代
      total = Number(r.total) || 0;
      okSum += Number(r.ok) || 0;
      badAll.push(...(r.bad || []));
      susAll.push(...(r.suspect || []));
      auditRows = [
        ...badAll.map((x) => ({ ...x, _checked: true })),
        ...susAll.map((x) => ({ ...x, _checked: false })),
      ];
      renderAuditList();
      const next = Number(r.next) || 0;
      $('#audit-summary').textContent = `已检查 ${next} / ${total} 条，发现违规 ${badAll.length} 条…`;
      if (!r.hasMore || next <= offset) break;
      offset = next;
    }
  } catch (err) {
    failed = err;
  } finally {
    if (token === auditToken) {
      auditRunning = false;
      if (btn) { btn.disabled = false; btn.textContent = origin; }
    }
  }
  if (token !== auditToken) return;

  if (failed) {
    const msg = failed.name === 'AbortError'
      ? '单批检查超时，请关掉「同时实测」再试一次'
      : /Failed to fetch|NetworkError|load failed/i.test(failed.message || '')
        ? '连接中断（通常是单次请求太久被反向代理掐断），请关掉「同时实测」重试'
        : (failed.message || '检查失败');
    if (auditRows.length) {
      renderAuditList();
      $('#audit-summary').textContent = `已检查 ${offset} / ${total || '?'} 条，中途中断：${msg}`;
    } else {
      $('#audit-summary').textContent = '';
      $('#audit-list').innerHTML = `<div class="fetch-empty muted small">${escapeHtml(msg)}</div>`;
    }
    toast(msg, 3600);
    return;
  }

  renderAuditList();
  const s = `共 ${total} 条：符合格式 ${okSum} 条，确定违规 ${badAll.length} 条`
    + (susAll.length ? `，待确认 ${susAll.length} 条（${probe ? '实测后仍无法确认，可能只是暂时打不开' : '扩展名不在清单里，可勾选上方「同时实测」再判一次'}）` : '');
  $('#audit-summary').textContent = s;
}

$('#btn-audit').addEventListener('click', async () => {
  auditRows = [];
  $('#audit-list').innerHTML = '';
  $('#audit-probe').checked = false;
  openModal('#modal-audit');
  await runAudit(false);
});
$('#btn-audit-rerun').addEventListener('click', () => runAudit($('#audit-probe').checked));
$('#audit-probe').addEventListener('change', () => runAudit($('#audit-probe').checked));
$('#audit-list').addEventListener('change', updateAuditCount);
$('#audit-all').addEventListener('change', (e) => {
  const on = e.target.checked;
  document.querySelectorAll('#audit-list input[type="checkbox"]').forEach((b) => { b.checked = on; });
  updateAuditCount();
});
$('#btn-audit-clean').addEventListener('click', async () => {
  const ids = auditCheckedIds();
  if (!ids.length) return toast('请先勾选要清理的条目');
  const okClean = await confirmDialog({
    title: '清理不符合格式的条目',
    message: `确定从后台列表删除选中的 ${ids.length} 条？\n删除后不可恢复；被「收藏」的条目会自动保留。`,
    okText: `删除 ${ids.length} 条`,
  });
  if (!okClean) return;
  try {
    const r = await api('/api/configs/audit-clean', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ids, skipFavorites: true }),
    });
    await load();
    toast(`已清理 ${r.deleted} 条${r.skipped ? `，保留收藏 ${r.skipped} 条` : ''}`, 3000);
    await runAudit($('#audit-probe').checked);
  } catch (err) {
    toast(err.message, 3200);
  }
});

/* 一键清除所有失效接口 */
$('#btn-clear-bad').addEventListener('click', async () => {
  const badIds = state.items
    .filter((it) => state.status.get(it.id)?.state === 'bad')
    .map((it) => it.id);
  if (!badIds.length) return toast('当前没有标记为失效的接口');
  const favBad = badIds.filter((id) => state.fav.has(id)).length;
  const okClear = await confirmDialog({
    title: '清除失效接口',
    message: `确定删除 ${badIds.length} 条检测为失效的接口？\n${favBad ? `其中 ${favBad} 条是「收藏」的节点，会自动保留不删。\n` : ''}删除后不可恢复，其他条目不受影响。`,
    okText: '清除失效',
  });
  if (!okClear) return;
  try {
    const r = await api('/api/configs/batch-delete', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ids: badIds, skipFavorites: true }),
    });
    await load();
    await loadAdminFav();
    render();
    const extra = r.skipped ? `，跳过 ${r.skipped} 条收藏的节点` : '';
    toast(`已删除 ${r.deleted} 条失效接口${extra}，剩余 ${r.total} 条`, 3000);
  } catch (err) {
    toast(err.message);
  }
});

/* ---------- 后台收藏 ---------- */
async function loadAdminFav() {
  try {
    const r = await api('/api/admin-favorites');
    state.fav = new Set(r.ids || []);
  } catch {
    state.fav = new Set();
  }
}

async function toggleAdminFav(it) {
  try {
    const r = await api('/api/admin-favorites', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ id: it.id }),
    });
    state.fav = new Set(r.ids || []);
    render();
    toast(r.favorited ? '已收藏 ★（自动排到最前）' : '已取消收藏');
  } catch (err) {
    toast(err.message);
  }
}

/** 后台标记：推荐 / 隐藏（主页靠前 / 不显示） */
async function toggleFlag(it, field, path) {
  try {
    const r = await api(`/api/configs/${it.id}/${path}`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ value: !it[field] }),
    });
    it[field] = r[field];
    render();
    if (field === 'recommend') toast(r.recommend ? '已设为推荐：主页靠前显示（在用户收藏之后）' : '已取消推荐');
    else toast(r.hidden ? '已隐藏：主页不再显示该项' : '已取消隐藏：恢复在主页显示');
  } catch (err) {
    toast(err.message);
  }
}

/* ---------- 自动检测设置 ---------- */
async function hydrateFromServer() {
  try {
    const r = await api('/api/checks');
    const map = r.items || {};
    for (const [id, v] of Object.entries(map)) {
      state.status.set(id, { state: v.ok ? 'ok' : 'bad', status: v.status, ms: v.ms, error: v.error });
    }
  } catch { /* 忽略 */ }
}

/**
 * 渲染「定时自动导入」的抓取源勾选列表。
 * 已勾选但源已被删掉的，用红色显示名字和网址，并在下方提示「选中有 N 个已不存在」。
 */
async function renderImportSources(selected, meta) {
  const el = $('#import-src-list');
  const hint = $('#import-src-missing');
  let list = [];
  try {
    const r = await api('/api/sources');
    list = r.items || [];
  } catch { list = []; }
  const sel = new Set(selected || []);
  const alive = new Set(list.map((s) => s.id));
  // 已勾选但列表里已经没有的：从快照里拿回名字和网址，标红
  const missing = [...sel].filter((id) => !alive.has(id)).map((id) => {
    const m = (meta || {})[id] || {};
    return { id, name: m.name || '（已删除的抓取源）', url: m.url || '' };
  });
  if (!list.length && !missing.length) {
    el.innerHTML = '<span class="muted small">还没有保存的抓取源，先去「手动抓取」里添加</span>';
    if (hint) hint.hidden = true;
    return;
  }
  const rowHtml = (s, dead) => `
    <label class="src-pick-row${dead ? ' dead' : ''}">
      <input type="checkbox" data-srcid="${s.id}"${sel.has(s.id) ? ' checked' : ''} />
      <span class="sp-name">${escapeHtml(s.name)}</span>
      <span class="sp-url">${escapeHtml(s.url)}</span>
      ${dead ? '<span class="sp-dead-tag">已不存在</span>' : ''}
    </label>`;
  el.innerHTML = list.map((s) => rowHtml(s, false)).join('') + missing.map((s) => rowHtml(s, true)).join('');
  if (hint) {
    if (missing.length) {
      hint.hidden = false;
      hint.innerHTML = `<span class="warn-red">选中的源里有 ${missing.length} 个已不存在</span>（红色显示的就是，已被删除，自动导入时会跳过；取消勾选即可清掉）`;
    } else {
      hint.hidden = true;
    }
  }
}

/* ---- GitHub 镜像代理列表（功能设置内编辑：测试 / 修改 / 保存 / 删除） ---- */
let ghMirrorDraft = [];

const GH_DEFAULT_MIRRORS = [
  { id: 'ghfast', label: 'ghfast.top', tpl: 'https://ghfast.top/{url}', builtin: true, enabled: true },
  { id: 'gh-proxy', label: 'gh-proxy.com', tpl: 'https://gh-proxy.com/{url}', builtin: true, enabled: true },
  { id: 'jsdelivr', label: 'jsDelivr', tpl: 'jsdelivr', builtin: true, enabled: true },
  { id: 'ghproxy-net', label: 'ghproxy.net', tpl: 'https://ghproxy.net/{url}', builtin: true, enabled: true },
];

function renderGhMirrors() {
  const el = $('#gh-mirror-list');
  if (!ghMirrorDraft.length) {
    el.innerHTML = '<div class="gh-mirror-empty">镜像列表为空，可点上方「添加」或「恢复默认」</div>';
    return;
  }
  el.innerHTML = ghMirrorDraft.map((m, i) => `
    <div class="gh-mirror-row${m.enabled === false ? ' off' : ''}" data-id="${escapeHtml(m.id)}">
      <input type="checkbox" class="gm-en" title="启用 / 停用"${m.enabled === false ? '' : ' checked'} />
      <input type="text" class="gm-label" value="${escapeHtml(m.label)}" placeholder="名称" title="名称" />
      <input type="text" class="gm-tpl" value="${escapeHtml(m.tpl)}" placeholder="https://代理地址/{url}" title="${m.id === 'jsdelivr' && m.tpl === 'jsdelivr' ? 'jsDelivr 内置自动转换（也可直接改写成别的代理地址）' : '代理地址'}" />
      <span class="gm-ops">
        <button type="button" class="btn btn-sm gm-btn" data-act="up" title="上移" ${i === 0 ? 'disabled' : ''}>↑</button>
        <button type="button" class="btn btn-sm gm-btn" data-act="down" title="下移" ${i === ghMirrorDraft.length - 1 ? 'disabled' : ''}>↓</button>
        <button type="button" class="btn btn-sm gm-btn" data-act="test">测试</button>
        <button type="button" class="btn btn-sm gm-btn gm-save" data-act="save">保存</button>
        <button type="button" class="btn btn-sm gm-btn gm-del" data-act="del">删除</button>
      </span>
    </div>`).join('');
}

/* 行内输入同步到草稿 */
$('#gh-mirror-list').addEventListener('input', (e) => {
  const row = e.target.closest('.gh-mirror-row');
  if (!row) return;
  const m = ghMirrorDraft.find((x) => x.id === row.dataset.id);
  if (!m) return;
  if (e.target.classList.contains('gm-label')) m.label = e.target.value;
  else if (e.target.classList.contains('gm-tpl')) m.tpl = e.target.value;
});

/* 勾选 / 取消勾选 = 停用 / 启用 */
$('#gh-mirror-list').addEventListener('change', (e) => {
  if (!e.target.classList.contains('gm-en')) return;
  const row = e.target.closest('.gh-mirror-row');
  const m = ghMirrorDraft.find((x) => x.id === row?.dataset.id);
  if (m) {
    m.enabled = e.target.checked;
    row.classList.toggle('off', !m.enabled);
  }
});

/** 校验草稿：名称与地址 */
function validateGhDraft() {
  for (const m of ghMirrorDraft) {
    m.label = (m.label || '').trim() || m.id;
    m.tpl = (m.tpl || '').trim();
    if (m.id === 'jsdelivr' && m.tpl === 'jsdelivr') continue; // 内置特殊转换写法
    if (!/^https?:\/\//i.test(m.tpl)) {
      toast(`「${m.label}」的代理地址无效，要以 http:// 或 https:// 开头`, 3200);
      return false;
    }
  }
  return true;
}

/** 立即把镜像列表保存到服务器（连同设置表单里的其它项一起提交） */
async function persistGhMirrors(msg) {
  if (!validateGhDraft()) return false;
  try {
    await api('/api/settings', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ...collectSettings(), githubMirrors: ghMirrorDraft }),
    });
    toast(msg || '镜像列表已保存', 2400);
    return true;
  } catch (err) {
    toast(err.message, 3000);
    return false;
  }
}

$('#gh-mirror-list').addEventListener('click', async (e) => {
  const btn = e.target.closest('button[data-act]');
  if (!btn) return;
  const row = btn.closest('.gh-mirror-row');
  const id = row?.dataset.id;
  const idx = ghMirrorDraft.findIndex((m) => m.id === id);
  if (idx < 0) return;
  const act = btn.dataset.act;

  if (act === 'up' || act === 'down') {
    const j = act === 'up' ? idx - 1 : idx + 1;
    [ghMirrorDraft[idx], ghMirrorDraft[j]] = [ghMirrorDraft[j], ghMirrorDraft[idx]];
    renderGhMirrors();
    return;
  }

  if (act === 'save') {
    const m = ghMirrorDraft[idx];
    // 先把行内输入同步进草稿
    m.label = row.querySelector('.gm-label').value.trim() || m.id;
    m.tpl = row.querySelector('.gm-tpl').value.trim();
    if (await persistGhMirrors(`已保存：${m.label}`)) renderGhMirrors();
    return;
  }

  if (act === 'del') {
    const name = ghMirrorDraft[idx].label;
    if (!confirm(`确定删除镜像「${name}」？删除后可在「恢复默认」或「添加」里找回。`)) return;
    ghMirrorDraft.splice(idx, 1);
    renderGhMirrors();
    await persistGhMirrors(`已删除：${name}`);
    return;
  }

  if (act === 'test') {
    const m = ghMirrorDraft[idx];
    const tpl = row.querySelector('.gm-tpl').value.trim() || m.tpl;
    if (!/^https?:\/\//i.test(tpl)) return toast('代理地址要以 http:// 或 https:// 开头', 2800);
    btn.disabled = true;
    const old = btn.textContent;
    btn.textContent = '…';
    try {
      const r = await api('/api/gh-mirror-test', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ tpl }),
      });
      toast(r.ok ? `✔ ${m.label} 可用（${r.ms} ms）` : `✘ ${m.label}：${r.error}`, 3200);
    } catch (err) {
      toast(`✘ ${m.label}：${err.message}`, 3200);
    }
    btn.disabled = false;
    btn.textContent = old;
  }
});

$('#btn-gh-mirror-add').addEventListener('click', () => {
  const label = $('#gh-new-label').value.trim();
  const tpl = $('#gh-new-tpl').value.trim();
  if (!tpl) return toast('请填写代理地址');
  if (!/^https?:\/\//i.test(tpl)) return toast('代理地址要以 http:// 或 https:// 开头');
  ghMirrorDraft.push({
    id: `custom-${Date.now().toString(36)}`,
    label: label || tpl.replace(/^https?:\/\//i, '').split('/')[0],
    tpl,
    builtin: false,
    enabled: true,
  });
  if (ghMirrorDraft.length > 30) ghMirrorDraft.length = 30;
  $('#gh-new-label').value = '';
  $('#gh-new-tpl').value = '';
  renderGhMirrors();
});

$('#btn-gh-mirror-reset').addEventListener('click', async () => {
  if (!confirm('恢复为内置默认镜像列表？当前自定义项会全部丢失。')) return;
  ghMirrorDraft = GH_DEFAULT_MIRRORS.map((m) => ({ ...m }));
  renderGhMirrors();
  await persistGhMirrors('已恢复默认镜像列表');
});

/* 检测全部镜像，并按实测延时从快到慢重新排序 */
$('#btn-gh-mirror-sort').addEventListener('click', async () => {
  const btn = $('#btn-gh-mirror-sort');
  btn.disabled = true;
  btn.textContent = '检测中…';
  try {
    const r = await api('/api/gh-mirror-sort', { method: 'POST' });
    if (r.githubMirrors) {
      ghMirrorDraft = (r.githubMirrors || []).map((x) => ({ ...x }));
      renderGhMirrors();
    }
    const bad = (r.results || []).filter((x) => !x.ok).length;
    toast(`已检测 ${r.tested} 个镜像，可用 ${r.ok} 个，已按延时从快到慢重新排序${bad ? `，${bad} 个不可用排到最后` : ''}`, 3600);
  } catch (err) {
    toast(err.message, 3200);
  } finally {
    btn.disabled = false;
    btn.textContent = '检测全部并重新排序';
  }
});

/* ---- 自动发现可用镜像代理 ---- */
let ghDiscoverResults = [];

function renderGhDiscover() {
  const el = $('#gh-discover-result');
  const ops = $('#gh-discover-ops');
  if (!ghDiscoverResults.length) {
    el.innerHTML = '';
    ops.hidden = true;
    return;
  }
  ops.hidden = false;
  el.innerHTML = ghDiscoverResults.map((r, i) => `
    <label class="gh-disc-row${r.ok ? '' : ' bad'}">
      <input type="checkbox" class="gd-pick" data-i="${i}"${r.ok ? ' checked' : ''} />
      <span class="gd-name" title="${escapeHtml(r.label)}">${escapeHtml(r.label)}</span>
      <span class="gd-url" title="${escapeHtml(r.tpl)}">${escapeHtml(r.tpl)}</span>
      <span class="gd-state">${r.ok ? `✔ 可用 ${r.ms}ms` : `✘ ${escapeHtml(String(r.error || '不可用').slice(0, 40))}`}</span>
    </label>`).join('');
  const ok = ghDiscoverResults.filter((r) => r.ok).length;
  $('#gh-discover-stat').textContent = `共 ${ghDiscoverResults.length} 个候选，可用 ${ok} 个（默认勾选可用项）`;
}

$('#btn-gh-discover').addEventListener('click', async () => {
  const btn = $('#btn-gh-discover');
  btn.disabled = true;
  btn.textContent = '正在抓取并实测…';
  $('#gh-discover-result').innerHTML = '<div class="gh-mirror-empty">正在抓取候选地址并逐个实测（每个约 8 秒超时，全部跑完可能要一会儿）…</div>';
  try {
    const r = await api('/api/gh-mirror-discover', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        sources: $('#gh-discover-src').value,
        includeBuiltin: $('#gh-discover-builtin').checked,
        autoAdd: $('#gh-discover-autoadd').checked,
      }),
    });
    ghDiscoverResults = r.results || [];
    renderGhDiscover();
    const ok = ghDiscoverResults.filter((x) => x.ok).length;
    // 实测通过的代理已由服务端写入镜像列表，这里同步刷新
    if (r.githubMirrors) {
      ghMirrorDraft = (r.githubMirrors || []).map((x) => ({ ...x }));
      renderGhMirrors();
    }
    const addedTxt = r.added ? `，${r.added} 个已自动加入镜像列表` : '';
    toast(`检测完成：${ok}/${ghDiscoverResults.length} 个代理可用${addedTxt}`, 3600);
  } catch (err) {
    toast(err.message, 3200);
    $('#gh-discover-result').innerHTML = '';
  } finally {
    btn.disabled = false;
    btn.textContent = '自动获取并测试';
  }
});

$('#btn-gh-discover-add').addEventListener('click', async () => {
  const picked = [...document.querySelectorAll('#gh-discover-result .gd-pick:checked')].map((b) => ghDiscoverResults[Number(b.dataset.i)]);
  if (!picked.length) return toast('请先勾选要添加的代理');
  let added = 0;
  for (const p of picked) {
    if (ghMirrorDraft.some((m) => m.tpl === p.tpl)) continue;
    ghMirrorDraft.push({
      id: `custom-${Date.now().toString(36)}-${added}`,
      label: p.label,
      tpl: p.tpl,
      builtin: false,
      enabled: true,
    });
    added++;
  }
  renderGhMirrors();
  if (!added) return toast('选中的代理都已在列表里了');
  await persistGhMirrors(`已添加 ${added} 个代理`);
});

async function openSettings() {
  try {
    const s = await api('/api/settings');
    $('#set-autostart').checked = !!s.autoCheckOnStart;
    $('#set-delstart').checked = !!s.autoDeleteOnStart;
    $('#set-timer').checked = (s.autoCheckIntervalMin || 0) > 0;
    $('#set-deltimer').checked = !!s.autoDeleteOnInterval;
    $('#set-interval').value = s.autoCheckIntervalMin > 0 ? s.autoCheckIntervalMin : 60;
    $('#set-interval').disabled = !$('#set-timer').checked;

    $('#set-autoimport').checked = (s.autoImportMin || 0) > 0;
    $('#set-import-interval').value = s.autoImportMin > 0 ? s.autoImportMin : 60;
    $('#set-import-interval').disabled = !$('#set-autoimport').checked;
    $('#set-import-mode').value = ['smart', 'deep', 'off'].includes(s.importVerifyMode) ? s.importVerifyMode : 'smart';
    const exts = Array.isArray(s.importAllowedExts) ? s.importAllowedExts : ['json', 'txt', 'm3u', 'm3u8'];
    $('#set-import-exts').value = exts.join(',');
    syncExtChips();

    // 安全
    $('#set-check-only-known').checked = !!s.checkOnlyKnown;
    $('#set-cookie-secure').checked = !!s.cookieSecure;
    $('#set-insecure-tls').checked = s.insecureTls === true;

    // 公开站防护
    $('#set-guest-known-only').checked = s.guestCheckKnownOnly !== false;
    $('#set-trust-proxy').checked = s.trustProxy === true;
    $('#set-proxy-hops').value = Number(s.proxyHops) || 1;
    $('#set-proxy-hops').disabled = !$('#set-trust-proxy').checked;
    $('#set-egress-per-min').value = Number.isFinite(Number(s.egressPerMin)) ? Number(s.egressPerMin) : 60;
    $('#set-register-captcha').checked = !!s.registerCaptcha;
    $('#set-list-cache').value = Number.isFinite(Number(s.listCacheSec)) ? Number(s.listCacheSec) : 5;
    $('#set-abuse-keep').value = Number.isFinite(Number(s.abuseLogKeep)) ? Number(s.abuseLogKeep) : 500;

    // 前台检测全部
    $('#set-ca-batch').value = Number(s.checkAllBatch) || 30;
    $('#set-ca-interval').value = Number.isFinite(Number(s.checkAllIntervalSec)) ? Number(s.checkAllIntervalSec) : 1;
    $('#set-ca-window').value = Number(s.checkAllWindowMin) || 5;
    $('#set-ca-times').value = Number(s.checkAllTimes) || 1;
    $('#set-ca-max').value = Number.isFinite(Number(s.checkAllMaxItems)) ? Number(s.checkAllMaxItems) : 200;
    $('#set-ca-conc').value = Number(s.checkAllMaxConcurrent) || 6;
    $('#set-ca-stale').checked = s.checkAllStaleFirst !== false;
    updateCaEstimate();

    // 主页时间口径
    $('#set-home-time-mode').value = ['content', 'check', 'both'].includes(s.homeTimeMode) ? s.homeTimeMode : 'content';
    $('#set-home-time-info').textContent = s.homeTimeMode === 'check'
      ? `状态检测于：${s.dataCheckedAt ? fmtTime(s.dataCheckedAt) : '（还没有检测记录）'}`
      : `内容更新：${s.dataUpdatedAt ? fmtTime(s.dataUpdatedAt) : '（还没有记录）'}${s.homeTimeMode === 'both' ? `　状态检测：${s.dataCheckedAt ? fmtTime(s.dataCheckedAt) : '（无）'}` : ''}`;

    // 列表容量与自动清理
    $('#set-max-configs').value = Number(s.maxConfigs) || 0;
    const cleanOn = (Number(s.autoCleanBadDays) || 0) > 0 && (Number(s.autoCleanBadTimes) || 0) > 0;
    $('#set-clean-bad-on').checked = cleanOn;
    $('#set-clean-bad-days').value = Number(s.autoCleanBadDays) || 7;
    $('#set-clean-bad-times').value = Number(s.autoCleanBadTimes) || 3;
    $('#set-clean-bad-days').disabled = !cleanOn;
    $('#set-clean-bad-times').disabled = !cleanOn;
    $('#set-check-keep-days').value = Number.isFinite(Number(s.checkKeepDays)) ? Number(s.checkKeepDays) : 30;
    $('#set-disc-log-keep').value = Number(s.discLogKeep) || 20;
    $('#set-disc-log-show').value = Number(s.discLogShow) || 10;


    $('#set-gh-mirror').checked = s.githubMirror !== false;
    $('#set-gh-autodiscover').checked = !!s.githubAutoDiscover;
    $('#set-gh-autodiscover-min').value = s.githubAutoDiscoverMin > 0 ? s.githubAutoDiscoverMin : 60;
    $('#set-gh-autodiscover-min').disabled = !s.githubAutoDiscover;
    $('#set-gh-autodiscover-info').textContent = s.githubAutoDiscoverAt
      ? `上次自动获取：${fmtTime(s.githubAutoDiscoverAt)}（实测通过的代理会自动加入下方列表，实测失败的自动停用）`
      : '还没有执行过自动获取；打开开关后系统会定期实测候选代理并更新下方列表。';
    ghMirrorDraft = (s.githubMirrors || []).map((x) => ({ ...x }));
    renderGhMirrors();
    $('#set-email-verify').checked = !!s.emailVerify;
    $('#set-welcome-mail').checked = s.welcomeMail !== false;
    $('#set-smtp-host').value = s.smtpHost || '';
    $('#set-smtp-port').value = s.smtpPort || 465;
    $('#set-smtp-secure').value = s.smtpSecure === false ? '0' : '1';
    $('#set-smtp-user').value = s.smtpUser || '';
    $('#set-smtp-pass').value = s.smtpPass || '';
    $('#set-smtp-from').value = s.smtpFrom || '';
    $('#smtp-test-to').value = s.smtpUser || '';
    await renderImportSources(s.autoImportSourceIds || [], s.autoImportSourceMeta || {});

    if (s.lastRun) {
      const why = s.lastRun.reason === 'startup' ? '启动时' : s.lastRun.reason === 'interval' ? '定时' : '手动';
      $('#set-lastrun').textContent = `上次检测：${fmtTime(s.lastRun.at)}（${why}）共 ${s.lastRun.total} 条，可用 ${s.lastRun.ok}，失效 ${s.lastRun.bad}，删除 ${s.lastRun.deleted}${s.lastRun.protected ? `，跳过收藏 ${s.lastRun.protected}` : ''}`;
    } else {
      $('#set-lastrun').textContent = '还没有执行过自动检测';
    }
    if (s.lastImport) {
      const why2 = s.lastImport.reason === 'interval' ? '定时' : '手动';
      $('#set-lastimport').textContent = `上次自动导入：${fmtTime(s.lastImport.at)}（${why2}）来源 ${s.lastImport.sources} 个，扫描 ${s.lastImport.scanned} 条，新增 ${s.lastImport.added} 条${s.lastImport.dropped ? `，丢弃无效 ${s.lastImport.dropped} 条` : ''}`;
    } else {
      $('#set-lastimport').textContent = '还没有执行过自动导入';
    }
    openModal('#modal-settings');
    await loadBanList();
  } catch (err) {
    toast(err.message);
  }
}

$('#btn-settings').addEventListener('click', openSettings);
$('#set-timer').addEventListener('change', (e) => { $('#set-interval').disabled = !e.target.checked; });
$('#set-clean-bad-on').addEventListener('change', (e) => {
  $('#set-clean-bad-days').disabled = !e.target.checked;
  $('#set-clean-bad-times').disabled = !e.target.checked;
});
$('#btn-restore-builtin-src').addEventListener('click', async () => {
  try {
    const r = await api('/api/sources/restore-builtin', { method: 'POST' });
    toast(r.added ? `已恢复 ${r.added} 个内置配置源` : '内置配置源都在，无需恢复', 2600);
    await loadSources();              // 刷新「手动抓取」里的抓取源列表
    await renderImportSources([...document.querySelectorAll('#import-src-list input[type="checkbox"]:checked')].map((b) => b.dataset.srcid));
  } catch (err) {
    toast(err.message);
  }
});
$('#set-autoimport').addEventListener('change', (e) => { $('#set-import-interval').disabled = !e.target.checked; });

/* 「允许的格式」快捷标签：点一下加入 / 移出输入框 */
function parseExtInput(v) {
  return String(v || '')
    .split(/[,，\s]+/)
    .map((x) => x.trim().replace(/^\./, '').toLowerCase())
    .filter(Boolean);
}
function syncExtChips() {
  const set = new Set(parseExtInput($('#set-import-exts').value));
  document.querySelectorAll('#import-ext-chips button[data-ext]').forEach((b) => {
    b.classList.toggle('on', set.has(b.dataset.ext));
  });
}
document.querySelectorAll('#import-ext-chips button[data-ext]').forEach((b) => {
  b.addEventListener('click', () => {
    const ext = b.dataset.ext;
    let arr = parseExtInput($('#set-import-exts').value);
    if (arr.includes(ext)) arr = arr.filter((x) => x !== ext);
    else arr.push(ext);
    $('#set-import-exts').value = arr.join(',');
    syncExtChips();
  });
});
$('#set-import-exts').addEventListener('input', syncExtChips);
$('#set-gh-autodiscover').addEventListener('change', (e) => { $('#set-gh-autodiscover-min').disabled = !e.target.checked; });

/** 收集设置表单里的全部字段（整体保存与行内保存共用） */
function collectSettings() {
  const timerOn = $('#set-timer').checked;
  const importOn = $('#set-autoimport').checked;
  const cleanOn = $('#set-clean-bad-on').checked;
  return {
    autoCheckOnStart: $('#set-autostart').checked,
    autoDeleteOnStart: $('#set-delstart').checked,
    autoCheckIntervalMin: timerOn ? Math.max(1, Math.min(1440, Number($('#set-interval').value) || 60)) : 0,
    autoDeleteOnInterval: $('#set-deltimer').checked,
    autoImportMin: importOn ? Math.max(1, Math.min(1440, Number($('#set-import-interval').value) || 60)) : 0,
    autoImportSourceIds: [...document.querySelectorAll('#import-src-list input[type="checkbox"]:checked')].map((b) => b.dataset.srcid),
    importVerifyMode: $('#set-import-mode').value,
    importAllowedExts: $('#set-import-exts').value
      .split(/[,，\s]+/)
      .map((x) => x.trim().replace(/^\./, '').toLowerCase())
      .filter(Boolean),
    // 安全
    checkOnlyKnown: $('#set-check-only-known').checked,
    cookieSecure: $('#set-cookie-secure').checked,
    insecureTls: $('#set-insecure-tls').checked,
    // 公开站防护
    guestCheckKnownOnly: $('#set-guest-known-only').checked,
    trustProxy: $('#set-trust-proxy').checked,
    proxyHops: Math.max(1, Math.min(10, Number($('#set-proxy-hops').value) || 1)),
    egressPerMin: Math.max(0, Math.min(10000, Number($('#set-egress-per-min').value) || 0)),
    registerCaptcha: $('#set-register-captcha').checked,
    listCacheSec: Math.max(0, Math.min(600, Number($('#set-list-cache').value) || 0)),
    abuseLogKeep: Math.max(0, Math.min(10000, Number($('#set-abuse-keep').value) || 0)),
    // 前台检测全部
    checkAllBatch: Math.max(1, Math.min(200, Number($('#set-ca-batch').value) || 30)),
    checkAllIntervalSec: Math.max(0, Math.min(60, Number($('#set-ca-interval').value) || 0)),
    checkAllWindowMin: Math.max(1, Math.min(1440, Number($('#set-ca-window').value) || 5)),
    checkAllTimes: Math.max(1, Math.min(100, Number($('#set-ca-times').value) || 1)),
    checkAllMaxItems: Math.max(0, Math.min(5000, Number($('#set-ca-max').value) || 0)),
    checkAllMaxConcurrent: Math.max(1, Math.min(32, Number($('#set-ca-conc').value) || 6)),
    checkAllStaleFirst: $('#set-ca-stale').checked,
    // 主页时间口径
    homeTimeMode: $('#set-home-time-mode').value,
    // 容量与清理
    maxConfigs: Math.max(0, Math.min(100000, Number($('#set-max-configs').value) || 0)),
    autoCleanBadDays: cleanOn ? Math.max(1, Math.min(365, Number($('#set-clean-bad-days').value) || 7)) : 0,
    autoCleanBadTimes: cleanOn ? Math.max(1, Math.min(99, Number($('#set-clean-bad-times').value) || 3)) : 0,
    checkKeepDays: Math.max(0, Math.min(3650, Number($('#set-check-keep-days').value) || 0)),
    discLogKeep: Math.max(5, Math.min(500, Number($('#set-disc-log-keep').value) || 20)),
    discLogShow: Math.max(1, Math.min(200, Number($('#set-disc-log-show').value) || 10)),
    githubMirror: $('#set-gh-mirror').checked,
    githubAutoDiscover: $('#set-gh-autodiscover').checked,
    githubAutoDiscoverMin: $('#set-gh-autodiscover').checked
      ? Math.max(0, Math.min(1440, Number($('#set-gh-autodiscover-min').value) || 60))
      : 0,
    emailVerify: $('#set-email-verify').checked,
    welcomeMail: $('#set-welcome-mail').checked,
    smtpHost: $('#set-smtp-host').value.trim(),
    smtpPort: Number($('#set-smtp-port').value) || 465,
    smtpSecure: $('#set-smtp-secure').value === '1',
    smtpUser: $('#set-smtp-user').value.trim(),
    smtpPass: $('#set-smtp-pass').value,
    smtpFrom: $('#set-smtp-from').value.trim(),
  };
}

/* ---------------- 前台「检测全部」参数：实时估算耗时 ---------------- */
function updateCaEstimate() {
  const el = $('#set-ca-estimate');
  if (!el) return;
  const batch = Math.max(1, Number($('#set-ca-batch').value) || 30);
  const interval = Math.max(0, Number($('#set-ca-interval').value) || 0);
  const max = Math.max(0, Number($('#set-ca-max').value) || 0);
  const conc = Math.max(1, Number($('#set-ca-conc').value) || 6);
  const n = max > 0 ? max : Math.max(batch, (state.items || []).length || 0);
  const batches = Math.max(1, Math.ceil(n / batch));
  const perBatch = Math.max(1, Math.ceil(batch / conc)) * 2 + interval;
  const sec = batches * perBatch;
  const human = sec >= 60 ? `${Math.round(sec / 60)} 分钟` : `${sec} 秒`;
  const windowMin = Math.max(1, Number($('#set-ca-window').value) || 5);
  const over = sec > windowMin * 60 ? '　⚠️ 已超过限流窗口时长，游客可能测到一半被下一轮拦住' : '';
  el.textContent = `按每条约 2 秒估算：一次最多 ${n} 条 → ${batches} 批 → 预计耗时 ${human}${over}`;
}

['#set-ca-batch', '#set-ca-interval', '#set-ca-max', '#set-ca-conc', '#set-ca-window'].forEach((sel) => {
  const el = $(sel);
  if (el) el.addEventListener('input', updateCaEstimate);
});
const trustProxyEl = $('#set-trust-proxy');
if (trustProxyEl) {
  trustProxyEl.addEventListener('change', () => {
    const hops = $('#set-proxy-hops');
    if (hops) hops.disabled = !trustProxyEl.checked;
  });
}

/* ---------------- 数据概览（只读） ---------------- */
function fmtBytes(n) {
  const v = Number(n) || 0;
  if (v < 1024) return `${v} B`;
  if (v < 1024 * 1024) return `${(v / 1024).toFixed(1)} KB`;
  return `${(v / 1024 / 1024).toFixed(2)} MB`;
}

async function refreshOverview() {
  try {
    const d = await api('/api/data-overview');
    $('#ov-dir').textContent = `数据目录：${d.dataDir}　合计 ${fmtBytes(d.totalBytes)}　已运行 ${Math.max(1, Math.round(d.runtime.uptimeSec / 60))} 分钟`;
    $('#ov-files').innerHTML = (d.files || []).map((f) => `<tr>
      <td><code>${escapeHtml(f.name)}</code></td>
      <td>${escapeHtml(f.label)}</td>
      <td>${f.exists ? (f.count === null ? '—' : f.count) : '<span class="muted">—</span>'}</td>
      <td>${f.exists ? fmtBytes(f.size) : '<span class="muted">未生成</span>'}</td>
      <td>${f.mtime ? fmtTime(f.mtime) : '<span class="muted">—</span>'}</td>
    </tr>`).join('');
    const r = d.runtime || {};
    $('#ov-runtime').innerHTML = `
      <div class="set-row">本站本轮已发出检测 <strong>${r.egressUsedThisMin || 0}</strong> 次（上限 ${r.egressPerMin || 0} 次/分钟）</div>
      <div class="set-row">限流桶 ${r.rateBuckets || 0} 个　检测配额记录 ${r.checkAllQuotaKeys || 0} 个　进行中的检测任务 ${r.runningJobs || 0} 个</div>
      <div class="set-row">IP 封禁名单 ${r.bansTotal || 0} 条，其中生效 <strong>${r.bansActive || 0}</strong> 条${r.banDisabled ? '　<span class="ban-tag off">已用 BAN_DISABLE=1 停用</span>' : ''}</div>`;

    const [a, banData] = await Promise.all([
      api('/api/abuse?limit=200'),
      api('/api/bans').catch(() => ({ items: [] })),
    ]);
    const bannedIps = new Set((banData.items || []).filter((b) => b.active).map((b) => b.ip));
    const top = a.top || [];
    $('#ov-abuse').innerHTML = top.length
      ? `<div class="table-scroll"><table class="tbl"><thead><tr><th>IP</th><th>次数</th><th>最近</th><th>原因</th><th>操作</th></tr></thead><tbody>${
        top.map((t) => `<tr><td><code>${escapeHtml(t.ip)}</code></td><td>${t.count}</td><td>${fmtTime(t.lastAt)}</td><td>${escapeHtml(Object.entries(t.kinds).map(([k, v]) => `${k}×${v}`).join('，'))}</td><td>${
          bannedIps.has(t.ip)
            ? '<span class="ban-tag on">已封禁</span>'
            : `<button type="button" class="btn btn-sm" data-ban="${escapeHtml(t.ip)}">封禁</button>`
        }</td></tr>`).join('')
      }</tbody></table></div><p class="muted small">共 ${a.total} 条记录（保留上限见「功能设置 → 公开站防护」）；点「封禁」会直接拦住该 IP，日志本身不动。</p>`
      : '<p class="muted small">还没有滥用记录。</p>';
  } catch (err) {
    toast(err.message, 3000);
  }
}

/* ---------- IP 封禁（黑名单） ---------- */
/** 把「到期时间」翻成人话 */
function banDurationText(b) {
  if (!b.until) return '永久，需手动解除';
  const t = Date.parse(b.until);
  if (!Number.isFinite(t)) return '永久，需手动解除';
  const left = t - Date.now();
  if (left <= 0) return `已于 ${fmtTime(b.until)} 过期`;
  const m = Math.round(left / 60000);
  const txt = m < 60 ? `${m} 分钟` : m < 1440 ? `${Math.round(m / 60)} 小时` : `${Math.round(m / 1440)} 天`;
  return `${fmtTime(b.until)} 到期（还剩 ${txt}）`;
}

function renderBanItems(items) {
  const active = items.filter((b) => b.active).length;
  const head = `<div class="ban-item" style="border-top:0">
    <span class="muted small">共 ${items.length} 条，生效 ${active} 条</span>
    <span class="spacer"></span>
    <button type="button" class="btn btn-sm" data-ban-clear>全部解除</button>
  </div>`;
  const rows = items.map((b) => `<div class="ban-item">
    <span class="ban-target">${escapeHtml(b.ip)}</span>
    <span class="ban-tag ${b.active ? 'on' : 'off'}">${b.active ? '生效中' : '已过期'}</span>
    <span class="muted small">${escapeHtml(banDurationText(b))}</span>
    ${b.hits ? `<span class="muted small">本次运行已拦 ${b.hits} 次</span>` : ''}
    ${b.note ? `<span class="muted small">备注：${escapeHtml(b.note)}</span>` : ''}
    <span class="spacer"></span>
    <button type="button" class="btn btn-sm" data-unban="${escapeHtml(b.ip)}">解除</button>
  </div>`).join('');
  return head + rows;
}

async function loadBanList() {
  const box = $('#ban-list');
  if (!box) return;
  try {
    const d = await api('/api/bans');
    const items = d.items || [];
    const tip = d.disabled
      ? '<p class="muted small" style="margin:6px 0">⚠️ 当前以 <code>BAN_DISABLE=1</code> 启动，名单<strong>保留但不生效</strong>；去掉该环境变量重启即恢复拦截。</p>'
      : '';
    box.innerHTML = tip + (items.length ? renderBanItems(items) : '<p class="muted small" style="margin:6px 0">还没有封禁任何 IP。</p>');
  } catch (err) {
    box.textContent = err.message;
  }
}

async function submitBan(ip, minutes, note) {
  return api('/api/bans', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ ip, minutes: Number(minutes) || 0, note: note || '' }),
  });
}

/** 打开「封禁」小弹窗（从滥用表或设置页的输入框都会走到这里） */
function openBanDialog(ip = '', note = '') {
  $('#ban-dlg-ip').value = ip || '';
  $('#ban-dlg-note').value = note || '';
  $('#ban-dlg-hint').textContent = ip
    ? `即将封禁 ${ip}：它将打不开本站任何页面和接口（返回 403）。`
    : '被封的地址将打不开本站任何页面和接口（返回 403）。';
  openModal('#modal-ban');
  setTimeout(() => { if (!ip) $('#ban-dlg-ip').focus(); }, 50);
}

$('#ban-dlg-ok').addEventListener('click', async () => {
  const ip = $('#ban-dlg-ip').value.trim();
  if (!ip) return toast('请填写要封禁的 IP / 网段');
  const minutes = Number($('#ban-dlg-minutes').value) || 0;
  const btn = $('#ban-dlg-ok');
  btn.disabled = true;
  try {
    const r = await submitBan(ip, minutes, $('#ban-dlg-note').value.trim());
    closeModal('#modal-ban');
    toast(`已封禁 ${r.ip}（${minutes ? '到期自动解除' : '永久，需手动解除'}）`, 2600);
    if (!$('#modal-settings').hidden) await loadBanList();
    if (!$('#modal-overview').hidden) await refreshOverview();
  } catch (err) {
    toast(err.message, 3200);
  } finally {
    btn.disabled = false;
  }
});

$('#btn-ban-add').addEventListener('click', async () => {
  const ip = $('#ban-ip').value.trim();
  if (!ip) return toast('请先填写要封禁的 IP / 网段');
  const btn = $('#btn-ban-add');
  btn.disabled = true;
  try {
    const minutes = Number($('#ban-minutes').value) || 0;
    const r = await submitBan(ip, minutes, $('#ban-note').value.trim());
    toast(`已封禁 ${r.ip}`);
    $('#ban-ip').value = '';
    $('#ban-note').value = '';
    await loadBanList();
  } catch (err) {
    toast(err.message, 3200);
  } finally {
    btn.disabled = false;
  }
});
$('#ban-ip').addEventListener('keydown', (e) => { if (e.key === 'Enter') $('#btn-ban-add').click(); });
$('#ban-note').addEventListener('keydown', (e) => { if (e.key === 'Enter') $('#btn-ban-add').click(); });

/* 滥用表里的「封禁」/ 名单里的「解除」「全部解除」都走事件委托（内容随时重绘） */
document.addEventListener('click', async (e) => {
  const banBtn = e.target.closest('[data-ban]');
  if (banBtn) return openBanDialog(banBtn.dataset.ban);

  const unbanBtn = e.target.closest('[data-unban]');
  if (unbanBtn) {
    const ip = unbanBtn.dataset.unban;
    const ok = await confirmDialog({ title: '解除封禁', message: `确定解除对 ${ip} 的封禁？解除后该地址立刻可以正常访问。`, okText: '解除' });
    if (!ok) return;
    try {
      await api('/api/bans/remove', {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ip }),
      });
      toast(`已解除 ${ip}`);
      await loadBanList();
      if (!$('#modal-overview').hidden) await refreshOverview();
    } catch (err) {
      toast(err.message, 3200);
    }
    return;
  }

  const clearBtn = e.target.closest('[data-ban-clear]');
  if (clearBtn) {
    const ok = await confirmDialog({ title: '解除全部封禁', message: '确定把封禁名单全部清空？所有被拦的 IP 会立刻恢复访问。', okText: '全部解除' });
    if (!ok) return;
    try {
      await api('/api/bans/clear', { method: 'POST' });
      toast('封禁名单已清空');
      await loadBanList();
      if (!$('#modal-overview').hidden) await refreshOverview();
    } catch (err) {
      toast(err.message, 3200);
    }
  }
});

const overviewBtn = $('#btn-overview');
if (overviewBtn) {
  overviewBtn.addEventListener('click', () => {
    openModal('#modal-overview');
    refreshOverview();
  });
}
const overviewRefresh = $('#ov-refresh');
if (overviewRefresh) overviewRefresh.addEventListener('click', refreshOverview);

$('#btn-settings-save').addEventListener('click', async () => {
  const payload = collectSettings();
  if (payload.autoImportMin && !payload.autoImportSourceIds.length) return toast('请至少勾选一个抓取源');
  if (!validateGhDraft()) return;
  // 勾了「仅 HTTPS 传输」但当前是 http 打开 → 提醒会把自己锁在门外
  if (payload.cookieSecure && location.protocol !== 'https:') {
    const go = await confirmDialog({
      title: '确认开启「仅 HTTPS 传输」？',
      message: '你现在是用 http:// 打开本站。开启后浏览器不会再保存登录凭证，会立刻掉线且无法登录。\n确定要开启吗？（除非你已配好 HTTPS，否则建议保持关闭）',
      okText: '仍要开启',
    });
    if (!go) return;
  }
  try {
    await api('/api/settings', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ...payload, githubMirrors: ghMirrorDraft }),
    });
    closeModal('#modal-settings');
    // 摘要的保留/显示条数改了，若自动发现弹窗开着就顺手刷一次
    if (!$('#modal-tvbox').hidden) loadDisc().catch(() => {});
    const parts = [];
    if (payload.autoCheckOnStart) parts.push('启动时检测');
    if (payload.autoCheckIntervalMin) parts.push(`每 ${payload.autoCheckIntervalMin} 分钟检测`);
    if (payload.autoImportMin) parts.push(`每 ${payload.autoImportMin} 分钟导入（${payload.autoImportSourceIds.length} 个源）`);
    toast(parts.length ? `已保存：${parts.join('，')}` : '已保存：自动任务已全部关闭', 2800);
  } catch (err) {
    toast(err.message);
  }
});

/* 加密方式与端口联动：换 SSL/STARTTLS 时给个合理默认端口 */
$('#set-smtp-secure').addEventListener('change', (e) => {
  const portEl = $('#set-smtp-port');
  const p = Number(portEl.value) || 0;
  if (e.target.value === '1') {
    if (p === 0 || p === 25 || p === 587) portEl.value = 465;
  } else if (p === 0 || p === 465) {
    portEl.value = 587;
  }
});

$('#btn-smtp-test').addEventListener('click', async () => {
  const to = $('#smtp-test-to').value.trim();
  if (!to) return toast('请先填写测试收件邮箱', 2600);
  const btn = $('#btn-smtp-test');
  const origin = btn.textContent;
  btn.disabled = true;
  btn.textContent = '发送中…';
  try {
    const r = await api('/api/smtp-test', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        to,
        smtpHost: $('#set-smtp-host').value.trim(),
        smtpPort: Number($('#set-smtp-port').value) || 465,
        smtpSecure: $('#set-smtp-secure').value === '1',
        smtpUser: $('#set-smtp-user').value.trim(),
        smtpPass: $('#set-smtp-pass').value,
        smtpFrom: $('#set-smtp-from').value.trim(),
      }),
    });
    toast(`测试邮件已发往 ${r.to}（${r.host}:${r.port}），请查收`, 4200);
  } catch (err) {
    toast('发送失败：' + err.message, 6000);
  } finally {
    btn.disabled = false;
    btn.textContent = origin;
  }
});

$('#btn-settings-import').addEventListener('click', async () => {
  const btn = $('#btn-settings-import');
  const origin = btn.textContent;
  btn.disabled = true;
  btn.textContent = '导入中…';
  try {
    const r = await api('/api/run-import', { method: 'POST' });
    await load();
    if (!r.sources) toast('没有选中的抓取源，请先勾选', 2600);
    else toast(`导入完成：${r.sources} 个源，扫描 ${r.scanned} 条，新增 ${r.added} 条${r.dropped ? `，丢弃无效 ${r.dropped} 条` : ''}`, 3400);
  } catch (err) {
    toast(err.message);
  } finally {
    btn.disabled = false;
    btn.textContent = origin;
  }
});

$('#btn-settings-test').addEventListener('click', async () => {
  const btn = $('#btn-settings-test');
  const origin = btn.textContent;
  btn.disabled = true;
  btn.textContent = '检测中…';
  try {
    const r = await api('/api/run-check', { method: 'POST' });
    state.status.clear();
    await hydrateFromServer();
    render();
    toast(`检测完成：共 ${r.total} 条，可用 ${r.ok}，失效 ${r.bad}`, 3000);
  } catch (err) {
    toast(err.message);
  } finally {
    btn.disabled = false;
    btn.textContent = origin;
  }
});
/* ---------- 配置备份：导出 / 导入 / 恢复默认 ---------- */
$('#btn-config-export').addEventListener('click', async () => {
  const btn = $('#btn-config-export');
  btn.disabled = true;
  try {
    const res = await fetch('/api/config/export');
    if (res.status === 401) {
      await askLogin();
      return;
    }
    if (!res.ok) {
      const d = await res.json().catch(() => ({}));
      throw new Error(d.error || `导出失败 (${res.status})`);
    }
    const blob = await res.blob();
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = 'tvbox-hub-backup.json';
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
    toast('已导出配置备份文件', 2200);
  } catch (err) {
    toast(err.message);
  } finally {
    btn.disabled = false;
  }
});

$('#btn-config-import').addEventListener('click', () => {
  $('#config-import-file').click();
});

$('#config-import-file').addEventListener('change', async (e) => {
  const file = e.target.files && e.target.files[0];
  e.target.value = '';
  if (!file) return;
  const go = await confirmDialog({
    title: '导入配置',
    message: `将用「${file.name}」覆盖当前全部站点数据，此操作不可撤销。\n确定要导入吗？`,
    okText: '导入',
  });
  if (!go) return;
  try {
    const text = await file.text();
    const payload = JSON.parse(text);
    const r = await api('/api/config/import', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    toast(`导入完成：恢复 ${r.count} 份数据`, 2600);
    await load();
    await openSettings();
  } catch (err) {
    toast('导入失败：' + err.message, 5000);
  }
});

$('#btn-config-reset').addEventListener('click', async () => {
  const go = await confirmDialog({
    title: '恢复默认配置',
    message: '设置将恢复为出厂默认，抓取源恢复为内置清单（手动添加的抓取源会被清掉），接口列表保留。\n确定要继续吗？',
    okText: '恢复默认',
  });
  if (!go) return;
  try {
    const r = await api('/api/config/reset', { method: 'POST' });
    toast(`已恢复默认配置（内置抓取源 ${r.sources} 个）`, 2600);
    await load();
    await openSettings();
  } catch (err) {
    toast(err.message);
  }
});

/* ---------- 用户管理 ---------- */
let usersCache = [];
const userPw = { shown: new Map() }; // uid -> 是否显示明文

function pwVisible(uid) {
  return userPw.shown.get(uid) === true;
}

function renderUsers(list) {
  usersCache = list;
  $('#users-count').textContent = list.length ? `共 ${list.length} 人` : '';
  const unknown = list.filter((u) => !u.password).length;
  $('#users-pw-hint').textContent = unknown
    ? `${unknown} 个旧账号的密码无法还原（登录或重置一次后即可见）`
    : '';
  const el = $('#users-list');
  if (!list.length) {
    el.innerHTML = '<div class="fetch-empty muted small">还没有前台用户注册</div>';
    $('#users-show-pw').checked = false;
    return;
  }
  $('#users-show-pw').checked = list.every((u) => pwVisible(u.id));
  el.innerHTML = list.map((u) => {
    const shown = pwVisible(u.id);
    const pw = u.password || '';
    const pwText = !pw ? '—' : (shown ? pw : '••••••••');
    const pwTitle = !pw
      ? '旧账号密码不可还原，重置或让其登录一次后可见'
      : (shown ? '点击隐藏' : '点击显示明文');
    const contact = [
      u.qq ? `QQ：${escapeHtml(u.qq)}` : '',
      u.wechat ? `微信：${escapeHtml(u.wechat)}` : '',
      u.email ? `邮箱：${escapeHtml(u.email)}` : '',
    ].filter(Boolean);
    const contactHtml = contact.length
      ? `<span class="um-line contact">${contact.join('　·　')}</span>`
      : '<span class="um-line contact muted">未填写联系方式</span>';
    return `
    <div class="fetch-item user-row" data-uid="${u.id}">
      <span class="fi-name">${escapeHtml(u.username)}${u.role === 'admin' ? '<span class="role-badge">管理员</span>' : ''}</span>
      <span class="pw-cell ${pw ? '' : 'pw-none'} ${shown ? 'pw-shown' : ''}" data-uact="pw" title="${pwTitle}">${escapeHtml(pwText)}</span>
      <span class="fi-url user-meta">
        <span class="um-line">收藏 ${u.favorites} 个 · 注册于 ${fmtTime(u.createdAt)}</span>
        ${contactHtml}
      </span>
      <button type="button" class="btn btn-sm" data-uact="pw" ${pw ? '' : 'disabled'}>${shown ? '隐藏' : '显示'}</button>
      <button type="button" class="btn btn-sm" data-uact="pwd">重置密码</button>
      ${u.role === 'admin' ? '' : '<button type="button" class="btn btn-sm btn-primary" data-uact="promote" title="提拔为管理员，分配后台权限">设为管理员</button>'}
      <button type="button" class="btn btn-sm btn-ghost btn-danger" data-uact="del">删除</button>
    </div>`;
  }).join('');
}

$('#users-show-pw').addEventListener('change', (e) => {
  const on = e.target.checked;
  usersCache.forEach((u) => userPw.shown.set(u.id, on));
  renderUsers(usersCache);
});

async function openUsers() {
  setUsersTab('registered');
  try {
    const r = await api('/api/users');
    usersCache = r.items || [];
    renderUsers(usersCache);
    renderAdmins(usersCache);
    openModal('#modal-users');
  } catch (err) {
    toast(err.message);
  }
}

/* 子管理员权限事件的中文标签（与服务端 ADMIN_PERMS 对应） */
const ADMIN_PERM_LABELS = {
  review: '审核投稿', viewConfigs: '查看列表', editConfig: '编辑接口',
  deleteConfig: '删除接口', check: '检测', importExport: '导入导出', manageSources: '抓取源/发现',
};

function renderAdmins(list) {
  const admins = list.filter((u) => u.role === 'admin');
  const el = $('#admins-list');
  if (!admins.length) {
    el.innerHTML = '<div class="fetch-empty muted small">还没有管理员。在「注册用户管理」里点「设为管理员」即可提拔，默认获得「审核投稿 / 查看列表 / 检测」三项权限，之后可点「编辑权限」调整。</div>';
    return;
  }
  el.innerHTML = admins.map((u) => {
    const on = (u.perms && typeof u.perms === 'object') ? Object.keys(ADMIN_PERM_LABELS).filter((k) => u.perms[k]) : [];
    const permText = on.length ? on.map((k) => ADMIN_PERM_LABELS[k]).join(' · ') : '（无任何权限）';
    return `
    <div class="fetch-item admin-row" data-uid="${u.id}">
      <span class="fi-name">${escapeHtml(u.username)}<span class="role-badge">管理员</span></span>
      <span class="fi-url user-meta">
        <span class="um-line">权限：${escapeHtml(permText)}</span>
        <span class="um-line muted">注册于 ${fmtTime(u.createdAt)}</span>
      </span>
      <button type="button" class="btn btn-sm" data-aact="perm">编辑权限</button>
      <button type="button" class="btn btn-sm btn-ghost btn-danger" data-aact="demote">降为普通用户</button>
    </div>`;
  }).join('');
}

/* 权限分配弹窗：mode = 'promote'（提拔）| 'edit'（改权限） */
let permEditor = { uid: null, username: '', mode: 'edit' };
function openPermEditor(uid, username, perms, mode) {
  permEditor = { uid, username, mode };
  $('#admin-perm-title').textContent = mode === 'promote' ? `提拔「${username}」为管理员` : `设置「${username}」的管理员权限`;
  $('#admin-perm-sub').textContent = mode === 'promote'
    ? '请勾选该账号可以操作的事件，默认已开启「审核主页投稿」。保存后即可用其账号登录后台。'
    : '';
  const p = perms || { review: true, viewConfigs: true, check: true };
  document.querySelectorAll('#perm-grid input[data-perm]').forEach((cb) => { cb.checked = !!p[cb.dataset.perm]; });
  openModal('#modal-admin-perm');
}

$('#admin-perm-save').addEventListener('click', async () => {
  if (!permEditor.uid) return;
  const perms = {};
  document.querySelectorAll('#perm-grid input[data-perm]').forEach((cb) => { perms[cb.dataset.perm] = cb.checked; });
  const btn = $('#admin-perm-save');
  btn.disabled = true;
  try {
    await api(`/api/users/${permEditor.uid}/role`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ role: 'admin', perms }),
    });
    closeModal('#modal-admin-perm');
    toast(permEditor.mode === 'promote' ? `已将「${permEditor.username}」提拔为管理员` : '已更新权限', 2600);
    await openUsers();
  } catch (err) {
    toast(err.message);
  } finally {
    btn.disabled = false;
  }
});

/* 注册用户列表里的「设为管理员」 */
$('#users-list').addEventListener('click', async (e) => {
  const btn = e.target.closest('[data-uact="promote"]');
  if (!btn) return;
  const row = btn.closest('[data-uid]');
  const uid = row.dataset.uid;
  const name = row.querySelector('.fi-name').textContent.replace('管理员', '').trim();
  btn.disabled = true;
  try {
    // 立即授予默认三项权限：审核主页投稿 / 查看接口列表 / 检测接口
    await api(`/api/users/${uid}/role`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ role: 'admin', perms: { review: true, viewConfigs: true, check: true } }),
    });
    toast(`已将「${name}」设为管理员（默认：审核投稿 / 查看列表 / 检测）`, 2800);
    await openUsers();       // 重新拉取：注册用户列表与管理员列表同步刷新
    setUsersTab('admins');   // 立即切到「管理员」页，马上能看到刚提拔的账号
  } catch (err) {
    toast(err.message);
    btn.disabled = false;
  }
});

/* 管理员列表里的「编辑权限 / 降为普通用户」 */
$('#admins-list').addEventListener('click', async (e) => {
  const btn = e.target.closest('[data-aact]');
  if (!btn) return;
  const row = btn.closest('[data-uid]');
  const uid = row.dataset.uid;
  const name = row.querySelector('.fi-name').textContent.replace('管理员', '').trim();
  if (btn.dataset.aact === 'perm') {
    const u = usersCache.find((x) => x.id === uid);
    openPermEditor(uid, name, (u && u.perms) || null, 'edit');
  } else if (btn.dataset.aact === 'demote') {
    const ok = await confirmDialog({
      title: '降为普通用户',
      message: `将「${name}」从管理员降为普通注册用户，其后台权限会被收回（不影响其收藏）。`,
      okText: '降级',
    });
    if (!ok) return;
    try {
      await api(`/api/users/${uid}/role`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ role: 'user' }),
      });
      toast(`已将「${name}」降为普通用户`);
      await openUsers();
    } catch (err) {
      toast(err.message);
    }
  }
});

$('#btn-users').addEventListener('click', openUsers);

$('#users-list').addEventListener('click', async (e) => {
  const btn = e.target.closest('[data-uact]');
  if (!btn) return;
  const row = btn.closest('[data-uid]');
  const uid = row.dataset.uid;
  const name = row.querySelector('.fi-name').textContent;

  if (btn.dataset.uact === 'pw') {
    const u = usersCache.find((x) => x.id === uid);
    if (!u || !u.password) return;
    userPw.shown.set(uid, !pwVisible(uid));
    renderUsers(usersCache);
    return;
  }

  if (btn.dataset.uact === 'pwd') {
    const pwd = prompt(`给「${name}」设置新密码（至少 6 位）`);
    if (pwd === null) return;
    if (pwd.length < 6) return toast('密码至少 6 位');
    try {
      await api(`/api/users/${uid}/password`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ password: pwd }),
      });
      toast(`已重置「${name}」的密码`);
      await openUsers();
    } catch (err) {
      toast(err.message);
    }
  } else if (btn.dataset.uact === 'del') {
    const okDelUser = await confirmDialog({
      title: '删除用户',
      message: `删除用户「${name}」？\n该账号的收藏会一起消失，不影响接口列表。`,
      okText: '删除用户',
    });
    if (!okDelUser) return;
    try {
      const r = await api(`/api/users/${uid}`, { method: 'DELETE' });
      toast(`已删除「${r.username}」，剩余 ${r.total} 个用户`);
      await openUsers();
    } catch (err) {
      toast(err.message);
    }
  }
});

(async function init() {
  let st = { authed: false, defaultPassword: false };
  try {
    st = await fetch('/api/auth/status').then((r) => r.json());
  } catch { /* 忽略，按未登录处理 */ }

  setAuthUi(st.authed, st);
  if (!st.authed) {
    await askLogin();
  }
  try {
    await loadAdminFav(); // 先取收藏，load 渲染时才能带 ⭐ 并排在前面
    await load();
    await maybeLoadPending();
    await maybeLoadMessages();
  } catch (err) {
    toast('加载失败：' + err.message, 4000);
  }
})();
