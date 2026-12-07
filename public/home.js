/* 公开主页 —— 配置源列表（只读）：检测 + 复制 */
const state = {
  items: [],
  status: new Map(), // id -> {state, status, ms, error}
  keyword: '',
  filter: 'all',
  sort: 'none', // none | asc | desc（按检测延时）
  onlyFav: false,
  user: { authed: false, username: '', favorites: new Set() },
  autoDiscover: false,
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

async function api(url, opts) {
  const res = await fetch(url, opts);
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || `请求失败 (${res.status})`);
  return data;
}

async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    const ok = document.execCommand('copy');
    ta.remove();
    return ok;
  }
}

function escapeHtml(s) {
  return String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
}

/** 检测延时；未检测 / 失败返回 Infinity（排序时总在最后） */
function latencyOf(it) {
  const s = state.status.get(it.id);
  return s && s.state === 'ok' && s.ms > 0 ? s.ms : Infinity;
}

function visibleItems() {
  const kw = state.keyword.trim().toLowerCase();
  const base = state.items.map((it, idx) => ({ it, idx })).filter(({ it }) => {
    if (state.onlyFav && !state.user.favorites.has(it.id)) return false;
    if (kw && !(`${it.name} ${it.url} ${it.note || ''}`.toLowerCase().includes(kw))) return false;
    const st = state.status.get(it.id)?.state || 'unknown';
    if (state.filter === 'all') return true;
    if (state.filter === 'ok') return st === 'ok';
    if (state.filter === 'bad') return st === 'bad';
    if (state.filter === 'unknown') return st === 'unknown' || st === 'loading';
    return true;
  });

  if (state.sort === 'none') {
    // 默认顺序：用户自己的收藏排最前，其次后台「推荐」的，其余按原顺序；
    // 「隐藏」的项已由服务端在公开接口里过滤掉，不会出现在主页
    base.sort((a, b) => {
      const fa = state.user.favorites.has(a.it.id) ? 0 : 1;
      const fb = state.user.favorites.has(b.it.id) ? 0 : 1;
      if (fa !== fb) return fa - fb;
      const ra = a.it.recommend ? 0 : 1;
      const rb = b.it.recommend ? 0 : 1;
      if (ra !== rb) return ra - rb;
      return a.idx - b.idx;
    });
    return base.map((x) => x.it);
  }
  return [...base.map((x) => x.it)].sort((a, b) => {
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
  th.innerHTML = `状态<span class="sort-ind">${state.sort === 'asc' ? ' ▲' : state.sort === 'desc' ? ' ▼' : ''}</span>`;
  th.classList.toggle('sorted', state.sort !== 'none');
  th.title = state.sort === 'asc' ? '延时从快到慢（点击切换）' : state.sort === 'desc' ? '延时从慢到快（点击取消）' : '点击按检测延时排序';
}

function statusCell(it) {
  const s = state.status.get(it.id) || { state: 'unknown' };
  if (s.state === 'loading') return `<span class="pill loading"><span class="dot"></span>检测中…</span>`;
  if (s.state === 'ok') return `<span class="pill ok"><span class="dot"></span>可用 <span class="ms">${s.ms}ms</span></span>`;
  if (s.state === 'bad') {
    const title = s.error ? ` title="${escapeHtml(s.error)}"` : '';
    const label = s.status ? `${s.status} 异常` : '失效';
    return `<span class="pill bad"${title}><span class="dot"></span>${escapeHtml(label)}</span>`;
  }
  return `<span class="dash">—</span>`;
}

function render() {
  const list = visibleItems();
  tbody.innerHTML = list.map((it, i) => `
    <tr data-id="${it.id}">
      <td class="c-idx">${i + 1}</td>
      <td class="c-name"><div class="name-cell">${state.user.favorites.has(it.id) ? '<span class="fav-mark">★</span>' : ''}${escapeHtml(it.name)}</div></td>
      <td class="c-url url-cell"><a href="${escapeHtml(it.url)}" target="_blank" rel="noopener">${escapeHtml(it.url)}</a></td>
      <td class="c-status" data-role="status">${statusCell(it)}</td>
      <td class="c-ops">
        <div class="ops">
          <button class="btn btn-sm" data-act="check">检测</button>
          <button class="btn btn-sm btn-copy" data-act="copy">复制</button>
          ${state.user.favorites.has(it.id)
            ? '<button class="btn btn-sm btn-fav on" data-act="fav" title="取消收藏">★</button>'
            : '<button class="btn btn-sm btn-fav" data-act="fav" title="收藏">☆</button>'}
        </div>
      </td>
    </tr>`).join('');

  const noData = state.items.length === 0;
  $('#empty').hidden = !noData;
  if (list.length === 0 && !noData) {
    tbody.innerHTML = `<tr><td colspan="5" class="no-match">没有匹配的接口</td></tr>`;
  }
  updateStats();
  renderSortIndicator();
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
}

function renderRow(id) {
  const tr = tbody.querySelector(`tr[data-id="${id}"]`);
  if (!tr) return;
  const it = state.items.find((x) => x.id === id);
  tr.querySelector('[data-role="status"]').innerHTML = statusCell(it);
  updateStats();
}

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

  // 结果先落到行上，边跑边能看
  const applyResults = (job) => {
    const r = job && job.results;
    if (!r) return;
    for (const id of Object.keys(r)) {
      const v = r[id];
      const prev = state.status.get(id);
      if (prev && prev.state === 'ok' && v.ok && prev.ms === v.ms && prev.status === v.status) continue;
      state.status.set(id, { state: v.ok ? 'ok' : 'bad', status: v.status, ms: v.ms, error: v.error });
      renderRow(id);
    }
    updateStats();
  };

  try {
    // 交给服务端排队执行：配额、批量、间隔、条数上限、并发都在服务端统一生效，
    // 前端也不再逐条打 /api/check（那样服务端根本认不出"这是一次全部检测"）
    const job = await api('/api/check-all', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ids }),
    });
    if (job.truncated) {
      toast(`本次只检测 ${job.total} 条（超出单次上限，已优先挑最久没检测的）`, 3600);
    }
    let cur = job;
    applyResults(cur);
    while (cur.state === 'queued' || cur.state === 'running') {
      btn.textContent = `检测中 ${cur.done}/${cur.total}`;
      await new Promise((r) => setTimeout(r, 800));
      cur = await api('/api/check-all/' + job.id);
      applyResults(cur);
    }
    if (cur.state === 'error') toast(cur.error || '检测失败，请稍后再试', 3600);
    else if (cur.state === 'cancelled') toast('已取消检测', 2400);
    else toast(`检测完成：${cur.ok} 可用 / ${cur.bad} 异常`, 3000);
  } catch (err) {
    // 429 会带上「请 X 秒后再试」，直接展示给用户
    toast(err.message, 4200);
  } finally {
    btn.disabled = false;
    btn.textContent = origin;
    if (state.sort !== 'none') render(); // 有排序时检测完重排
  }
}

tbody.addEventListener('click', async (e) => {
  const btn = e.target.closest('button[data-act]');
  if (!btn) return;
  const id = btn.closest('tr').dataset.id;
  const it = state.items.find((x) => x.id === id);
  if (!it) return;

  if (btn.dataset.act === 'check') {
    await checkItem(id);
  } else if (btn.dataset.act === 'fav') {
    await toggleFavorite(it);
  } else if (btn.dataset.act === 'copy') {
    const ok = await copyText(it.url);
    const old = btn.textContent;
    btn.textContent = ok ? '已复制' : '复制失败';
    btn.classList.toggle('copied', ok);
    setTimeout(() => { btn.textContent = old; btn.classList.remove('copied'); }, 1200);
    toast(ok ? '链接已复制，去播放器粘贴即可' : '复制失败，请手动选中链接复制');
  }
});

$('#search').addEventListener('input', (e) => { state.keyword = e.target.value; render(); });
$('#filter').addEventListener('change', (e) => { state.filter = e.target.value; render(); });
$('#btn-check-all').addEventListener('click', checkAll);

/* 点「状态」表头按延时排序：无 → 快→慢 → 慢→快 → 无 */
$('#th-status').addEventListener('click', () => {
  state.sort = state.sort === 'none' ? 'asc' : state.sort === 'asc' ? 'desc' : 'none';
  render();
  if (state.sort !== 'none' && !state.items.some((it) => state.status.get(it.id)?.state === 'ok')) {
    toast('先点「检测全部」，拿到延时后排序才有意义', 2600);
  }
});

/* 提交新配置 */
$('#submit-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  const name = $('#s-name').value.trim();
  const url = $('#s-url').value.trim();
  const contact = $('#s-contact') ? $('#s-contact').value.trim() : '';
  const note = $('#s-note') ? $('#s-note').value.trim() : '';
  if (!url) return toast('请填写配置 URL');
  const btn = $('#btn-submit');
  btn.disabled = true;
  const origin = btn.textContent;
  btn.textContent = '提交中…';
  try {
    await api('/api/submit', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name, url, contact, note }),
    });
    $('#s-name').value = '';
    $('#s-url').value = '';
    if ($('#s-contact')) $('#s-contact').value = '';
    if ($('#s-note')) $('#s-note').value = '';
    toast('已提交，等待审核通过后显示', 2600);
  } catch (err) {
    toast(err.message, 3000);
  } finally {
    btn.disabled = false;
    btn.textContent = origin;
  }
});

/* ---------- 我要留言（无需登录，后台可查看 / 编辑 / 删除） ---------- */
$('#btn-message').addEventListener('click', () => {
  $('#m-content').value = '';
  $('#m-contact').value = '';
  $('#m-count').textContent = '0';
  openModal('#modal-message');
  setTimeout(() => $('#m-content').focus(), 50);
});

$('#m-content').addEventListener('input', (e) => {
  const n = e.target.value.length;
  $('#m-count').textContent = String(n);
  $('#m-count').style.color = n > 100 ? 'var(--danger)' : '';
});

$('#form-message').addEventListener('submit', async (e) => {
  e.preventDefault();
  const content = $('#m-content').value.trim();
  const contact = $('#m-contact').value.trim();
  if (!content) return toast('请填写留言内容');
  if (content.length > 100) return toast('留言最多 100 字');
  const btn = $('#btn-message-send');
  btn.disabled = true;
  const origin = btn.textContent;
  btn.textContent = '提交中…';
  try {
    await api('/api/messages', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ content, contact }),
    });
    closeModal('#modal-message');
    toast('留言已提交，感谢反馈！', 2600);
  } catch (err) {
    toast(err.message, 3200);
  } finally {
    btn.disabled = false;
    btn.textContent = origin;
  }
});

/* ---------- 用户：登录 / 注册 / 收藏 ---------- */
/** 服务端持久化的检测状态（刷新后仍然显示，直到下次重新检测） */
async function hydrateChecks() {
  try {
    const r = await api('/api/checks');
    const map = r.items || {};
    for (const [id, v] of Object.entries(map)) {
      state.status.set(id, { state: v.ok ? 'ok' : 'bad', status: v.status, ms: v.ms, error: v.error });
    }
  } catch { /* 忽略 */ }
}

function openModal(sel) { $(sel).hidden = false; }
function closeModal(sel) { $(sel).hidden = true; }

/* 通用确认框 */
let confirmResolver = null;
function confirmDialog(opts) {
  const o = typeof opts === 'string' ? { message: opts } : (opts || {});
  $('#confirm-title').textContent = o.title || '确认操作';
  $('#confirm-msg').innerHTML = escapeHtml(o.message || '').replace(/\n/g, '<br>');
  $('#confirm-ok').textContent = o.okText || '确定';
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

/* 每个子画面右上角自动加一个统一关闭按钮 */
function mountModalCloseButtons() {
  document.querySelectorAll('.modal-box').forEach((box) => {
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

document.addEventListener('click', (e) => {
  const el = e.target.closest('[data-close]');
  if (!el) return;
  const m = el.closest('.modal');
  if (!m) return;
  if (m.id === 'modal-confirm') { closeConfirm(false); return; }
  m.hidden = true;
});
document.addEventListener('keydown', (e) => {
  if (e.key !== 'Escape') return;
  if (!$('#modal-confirm').hidden) { closeConfirm(false); return; }
  document.querySelectorAll('.modal').forEach((m) => { m.hidden = true; });
});

function setUserTab(tab) {
  document.querySelectorAll('.user-tabs .tab').forEach((t) => t.classList.toggle('on', t.dataset.tab === tab));
  $('#form-login').hidden = tab !== 'login';
  $('#form-register').hidden = tab !== 'register';
}

function openUserModal(tab = 'login') {
  setUserTab(tab);
  openModal('#modal-user');
  setTimeout(() => (tab === 'register' ? $('#r-name') : $('#u-name')).focus(), 50);
}

function applyUser(u) {
  state.user = {
    authed: !!u.authed,
    username: u.username || '',
    favorites: new Set(u.favorites || []),
  };
  if (u.authed && typeof u.autoDiscover === 'boolean') {
    state.autoDiscover = u.autoDiscover;
    try { localStorage.setItem('tvbox_auto_discover', u.autoDiscover ? '1' : '0'); } catch { /* 忽略 */ }
    const tg = $('#auto-disc-toggle');
    if (tg) tg.checked = u.autoDiscover;
  }
  $('#user-chip').textContent = state.user.authed ? `👤 ${state.user.username}` : '';
  $('#user-chip').hidden = !state.user.authed;
  $('#btn-user').hidden = state.user.authed;
  $('#btn-user-logout').hidden = !state.user.authed;
  $('#fav-filter-wrap').hidden = !state.user.authed;
  if (!state.user.authed) {
    state.onlyFav = false;
    $('#only-fav').checked = false;
  }
  render();
}

/* ---- 自动获取有效镜像代理（前台开关） ---- */
function fmtTime(iso) {
  try {
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return '';
    const p = (n) => String(n).padStart(2, '0');
    return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
  } catch {
    return '';
  }
}

/* 注：主页已不再展示「自动获取有效镜像代理 / 可用镜像 X/X 条 / 影视仓接口自动抓取」，
   这三项仍可在后台「功能设置」里配置，前台只保留「上次更新时间」。 */

async function toggleFavorite(it) {
  if (!state.user.authed) {
    openUserModal('login');
    toast('登录后即可收藏节点', 2400);
    return;
  }
  try {
    const r = await api('/api/user/favorite', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ id: it.id }),
    });
    state.user.favorites = new Set(r.favorites || []);
    render();
    toast(r.favorited ? '已收藏 ★' : '已取消收藏');
  } catch (err) {
    toast(err.message);
  }
}

document.querySelectorAll('.user-tabs .tab').forEach((t) => {
  t.addEventListener('click', () => setUserTab(t.dataset.tab));
});

$('#btn-user').addEventListener('click', () => openUserModal('login'));

$('#form-login').addEventListener('submit', async (e) => {
  e.preventDefault();
  try {
    const r = await api('/api/user/login', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ username: $('#u-name').value.trim(), password: $('#u-pass').value }),
    });
    applyUser({ authed: true, username: r.username, favorites: r.favorites });
    closeModal('#modal-user');
    $('#u-pass').value = '';
    toast(`欢迎回来，${r.username}`, 2200);
  } catch (err) {
    toast(err.message, 2600);
  }
});

/* ---------- 注册：邮箱验证码 ---------- */
let emailVerifyOn = false;
let codeTimer = null;

function enableEmailVerify() {
  emailVerifyOn = true;
  $('#code-row').hidden = false;
  $('#r-email-opt').textContent = '必填';
  $('#r-email').placeholder = '用于接收验证码';
  $('#register-hint').textContent = '邮箱用于接收注册验证码，仅管理员可见，不会公开展示。';
}

function countdownCode(sec) {
  const btn = $('#btn-send-code');
  let n = sec;
  clearInterval(codeTimer);
  btn.disabled = true;
  btn.textContent = `${n}s 后重发`;
  codeTimer = setInterval(() => {
    n -= 1;
    if (n <= 0) {
      clearInterval(codeTimer);
      btn.disabled = false;
      btn.textContent = '重新获取';
      return;
    }
    btn.textContent = `${n}s 后重发`;
  }, 1000);
}

$('#btn-send-code').addEventListener('click', async () => {
  const email = $('#r-email').value.trim();
  if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)) return toast('请先填写正确的邮箱地址', 2800);
  const btn = $('#btn-send-code');
  btn.disabled = true;
  btn.textContent = '发送中…';
  try {
    await api('/api/user/send-code', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ email }),
    });
    toast('验证码已发送，请查收邮箱（找不到就看下垃圾箱）', 3400);
    countdownCode(60);
  } catch (err) {
    btn.disabled = false;
    btn.textContent = '获取验证码';
    toast(err.message, 4000);
  }
});

/* 注册人机校验：后台开启后，注册前要先答对一道算术题 */
let captchaOn = false;
const captcha = { id: '', q: '' };

async function refreshCaptcha() {
  try {
    const r = await api('/api/captcha');
    if (!r.enabled) return;
    captcha.id = r.id;
    captcha.q = r.q;
    const qEl = $('#captcha-q');
    if (qEl) qEl.textContent = r.q;
    const iEl = $('#r-captcha');
    if (iEl) iEl.value = '';
  } catch { /* 忽略 */ }
}

function enableCaptcha() {
  captchaOn = true;
  const row = $('#captcha-row');
  if (row) row.hidden = false;
  refreshCaptcha();
}

const captchaRefreshBtn = $('#btn-captcha-refresh');
if (captchaRefreshBtn) captchaRefreshBtn.addEventListener('click', refreshCaptcha);

$('#form-register').addEventListener('submit', async (e) => {
  e.preventDefault();
  const p1 = $('#r-pass').value;
  const p2 = $('#r-pass2').value;
  if (p1 !== p2) return toast('两次输入的密码不一致');
  const qq = $('#r-qq').value.trim();
  const email = $('#r-email').value.trim();
  const code = $('#r-code').value.trim();
  const captchaAns = $('#r-captcha') ? $('#r-captcha').value.trim() : '';
  if (qq && !/^\d{5,12}$/.test(qq)) return toast('QQ 号应填 5-12 位数字，或留空');
  if (email && !/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)) return toast('邮箱格式看起来不对，或留空');
  if (emailVerifyOn) {
    if (!email) return toast('请填写邮箱并获取验证码', 2800);
    if (!/^\d{6}$/.test(code)) return toast('请填写 6 位邮箱验证码', 2800);
  }
  if (captchaOn && !captchaAns) return toast('请填写校验题答案', 2800);
  try {
    const r = await api('/api/user/register', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        username: $('#r-name').value.trim(),
        password: p1,
        qq,
        wechat: $('#r-wechat').value.trim(),
        email,
        code,
        captchaId: captcha.id,
        captcha: captchaAns,
      }),
    });
    applyUser({ authed: true, username: r.username, favorites: r.favorites });
    closeModal('#modal-user');
    ['#r-pass', '#r-pass2', '#r-qq', '#r-wechat', '#r-email', '#r-code', '#r-captcha'].forEach((s) => { if ($(s)) $(s).value = ''; });
    clearInterval(codeTimer);
    if (emailVerifyOn) {
      $('#btn-send-code').disabled = false;
      $('#btn-send-code').textContent = '获取验证码';
    }
    if (captchaOn) refreshCaptcha();
    toast(r.mailSent
      ? `注册成功，已登录为 ${r.username}；账号信息邮件已发到你的邮箱`
      : (r.mailError ? `注册成功，已登录为 ${r.username}；账号信息邮件未发送（${r.mailError}）` : `注册成功，已登录为 ${r.username}`), 3600);
  } catch (err) {
    if (captchaOn) refreshCaptcha();
    toast(err.message, 2600);
  }
});

$('#btn-user-logout').addEventListener('click', async () => {
  const okOut = await confirmDialog({
    title: '退出登录',
    message: '确定退出登录？收藏会保留在这个账号里，下次登录还在。',
    okText: '退出',
  });
  if (!okOut) return;
  try {
    await fetch('/api/user/logout', { method: 'POST' });
  } catch { /* 忽略 */ }
  applyUser({ authed: false, username: '', favorites: [] });
  toast('已退出登录');
});

$('#only-fav').addEventListener('change', (e) => {
  state.onlyFav = e.target.checked;
  render();
});

(async function init() {
  try {
    const meta = await api('/api/meta');
    if (meta.name) {
      $('#site-name').textContent = meta.name;
      document.title = meta.name;
    }
    if (meta.notice) $('#notice-text').textContent = meta.notice;
    // 「上次更新时间」的口径由后台「功能设置」决定：
    //   content = 只看接口列表增删改 | check = 只看状态检测 | both = 两个都显示
    const mode = meta.homeTimeMode || 'content';
    const bits = [];
    if (mode === 'content' && meta.updatedAt) bits.push('上次更新时间：' + fmtTime(meta.updatedAt));
    if (mode === 'check' && meta.checkedAt) bits.push('状态检测于：' + fmtTime(meta.checkedAt));
    if (mode === 'both') {
      if (meta.updatedAt) bits.push('内容更新：' + fmtTime(meta.updatedAt));
      if (meta.checkedAt) bits.push('状态检测：' + fmtTime(meta.checkedAt));
    }
    if (bits.length) {
      const uEl = $('#notice-updated');
      uEl.textContent = bits.join(' · ');
      uEl.hidden = false;
    }
    if (!meta.notice && !bits.length) $('#notice').hidden = true;
    if (meta.emailVerify) enableEmailVerify();
    state.checkAll = meta.checkAll || null;
    if (meta.checkAll && !meta.checkAll.unlimited) {
      const cb = $('#btn-check-all');
      if (cb) {
        cb.title = `游客每 ${meta.checkAll.windowMin} 分钟可检测 ${meta.checkAll.times} 次`
          + `，单次最多 ${meta.checkAll.maxItems > 0 ? meta.checkAll.maxItems + ' 条' : '不限'}`;
      }
    }
    if (meta.registerCaptcha) enableCaptcha();
  } catch { /* 用默认值 */ }

  try {
    const { items } = await api('/api/configs?scope=public');
    state.items = items;
    await hydrateChecks(); // 上次检测的状态
    render();
  } catch (err) {
    toast('加载失败：' + err.message, 4000);
  }

  try {
    applyUser(await api('/api/user/me'));
  } catch { /* 未登录或接口异常，忽略 */ }
})();
