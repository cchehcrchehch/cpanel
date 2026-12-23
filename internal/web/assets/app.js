/* cPanel web UI — vanilla JS, no external requests. */
'use strict';

const state = {
  user: null, csrf: '', panelName: 'cPanel', version: '',
  entrance: location.pathname !== '/' ? decodeURIComponent(location.pathname.slice(1)) : '',
  view: 'dashboard', timer: null, ws: null,
  openKeys: null, menuQuery: '', sideCollapsed: false, refreshOnVisible: null,
  tabs: [{ id: 'dashboard', label: '概览' }],
  clusterVersion: 0, clusterHosts: [], clusterEditing: null,
};

const $ = (sel, root = document) => root.querySelector(sel);
const $$ = (sel, root = document) => Array.from(root.querySelectorAll(sel));
const main = () => $('#main');

function esc(s) {
  return String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
}
function fmtBytes(n) {
  n = Number(n || 0);
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let i = 0;
  while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
  return (i < 2 ? n.toFixed(0) : n.toFixed(1)) + ' ' + units[i];
}
function fmtUptime(sec) {
  sec = Math.floor(Number(sec || 0));
  const d = Math.floor(sec / 86400), h = Math.floor(sec % 86400 / 3600), m = Math.floor(sec % 3600 / 60);
  return (d ? d + '天 ' : '') + (h ? h + '小时 ' : '') + m + '分钟';
}
function fmtTime(t) {
  if (!t) return '—';
  const d = new Date(Number(t) * 1000);
  return Number.isNaN(d.getTime()) ? String(t) : d.toLocaleString();
}
function toast(msg, isErr) {
  const el = document.createElement('div');
  el.textContent = msg;
  if (isErr) el.className = 'err';
  $('#toast').appendChild(el);
  setTimeout(() => el.remove(), 4000);
}

/* --- modal dialogs (confirm/prompt; replaces native dialogs) --- */

let modalResolve = null;

function openModal(opts = {}) {
  const { title = '确认操作', message = '', input = null, okText = '确定', cancelText = '取消', showCancel = true, danger = false } = opts;
  return new Promise(resolve => {
    modalResolve = resolve;
    $('#modal-title').textContent = title;
    $('#modal-body').textContent = message;
    const wrap = $('#modal-input-wrap'), inp = $('#modal-input');
    if (input !== null) {
      wrap.classList.remove('hidden');
      inp.value = typeof input === 'string' ? input : '';
    } else {
      wrap.classList.add('hidden');
      inp.value = '';
    }
    const ok = $('#modal-ok');
    ok.textContent = okText;
    ok.classList.toggle('danger', !!danger);
    const cancel = $('#modal-cancel');
    cancel.textContent = cancelText;
    cancel.style.display = showCancel ? '' : 'none';
    $('#modal-root').classList.remove('hidden');
    setTimeout(() => {
      if (input !== null) {
        inp.focus();
        if (typeof input === 'string') inp.select();
      } else {
        ok.focus();
      }
    }, 20);
  });
}

function closeModal(result) {
  const root = $('#modal-root');
  if (!root || root.classList.contains('hidden')) return;
  root.classList.add('hidden');
  const resolve = modalResolve;
  modalResolve = null;
  if (resolve) resolve(result);
}

function modalConfirm() {
  const wrap = $('#modal-input-wrap');
  if (wrap && !wrap.classList.contains('hidden')) closeModal($('#modal-input').value.trim());
  else closeModal(true);
}

function uiConfirm(message, title = '确认操作', opts = {}) {
  return openModal({ title, message, okText: opts.okText || '确定', danger: opts.danger !== false }).then(v => v === true);
}

function uiPrompt(message, defaultValue = '', title = '请输入', opts = {}) {
  return openModal({ title, message, input: defaultValue, okText: opts.okText || '确定', danger: false });
}

function uiInfo(title, message, okText = '知道了') {
  return openModal({ title, message, okText, showCancel: false });
}

/* --- theme: independent light/dark token sets --- */

function currentTheme() {
  return document.documentElement.getAttribute('data-theme') === 'dark' ? 'dark' : 'light';
}

function applyTheme(theme) {
  const dark = theme === 'dark';
  document.documentElement.setAttribute('data-theme', dark ? 'dark' : 'light');
  document.documentElement.style.colorScheme = dark ? 'dark' : 'light';
  $$('.theme-toggle').forEach(b => {
    b.setAttribute('aria-pressed', dark ? 'true' : 'false');
    b.title = dark ? '切换到浅色' : '切换到深色';
  });
}

function initTheme() {
  let saved = null;
  try { saved = localStorage.getItem('cpanel:theme'); } catch (e) { /* storage unavailable */ }
  const prefersDark = !!(window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches);
  applyTheme(saved === 'dark' || saved === 'light' ? saved : (prefersDark ? 'dark' : 'light'));
  if (window.matchMedia) {
    const mq = window.matchMedia('(prefers-color-scheme: dark)');
    const onChange = ev => {
      let explicit = null;
      try { explicit = localStorage.getItem('cpanel:theme'); } catch (e) { /* ignore */ }
      if (!explicit) applyTheme(ev.matches ? 'dark' : 'light');
    };
    if (mq.addEventListener) mq.addEventListener('change', onChange);
    else if (mq.addListener) mq.addListener(onChange);
  }
}

function toggleTheme() {
  const next = currentTheme() === 'dark' ? 'light' : 'dark';
  try { localStorage.setItem('cpanel:theme', next); } catch (e) { /* ignore */ }
  applyTheme(next);
}

async function api(path, opts = {}) {
  const method = (opts.method || 'GET').toUpperCase();
  const headers = { Accept: 'application/json' };
  let body = opts.body;
  if (method !== 'GET' && method !== 'HEAD') {
    headers['X-CSRF-Token'] = state.csrf;
    if (body !== undefined && !(body instanceof FormData) && typeof body !== 'string') {
      headers['Content-Type'] = 'application/json';
      body = JSON.stringify(body);
    }
  }
  const resp = await fetch('/api/v2' + path, { method, headers, body, credentials: 'same-origin' });
  let data;
  try { data = await resp.json(); } catch { throw new Error('服务器返回无效响应 (HTTP ' + resp.status + ')'); }
  if (resp.status === 401) {
    showLogin();
    throw new Error(data.message || '请先登录');
  }
  if (data.code !== 200) throw new Error(data.message || ('错误代码 ' + data.code));
  return data.data;
}

/* --- auth ---------------------------------------------------------------- */

function showLogin() {
  stopView();
  state.user = null;
  $('#app-view').classList.add('hidden');
  $('#login-view').classList.remove('hidden');
  $('#login-title').textContent = state.panelName || 'cPanel';
  fetch('/api/v2/core/auth/settings', { credentials: 'same-origin' })
    .then(r => r.json())
    .then(d => {
      if (d.code === 200 && d.data) {
        state.panelName = d.data.panelName || state.panelName;
        state.version = d.data.version || state.version;
        $('#login-title').textContent = state.panelName;
        document.title = state.panelName;
      }
    }).catch(() => { });
  setTimeout(() => $('#login-user').focus(), 30);
}

async function boot() {
  try {
    const cur = await api('/core/auth/current');
    if (cur && cur.user) {
      state.user = cur.user;
      state.csrf = cur.csrfToken || '';
      state.panelName = cur.panelName || 'cPanel';
      state.version = cur.version || '';
      await refreshVirtCaps();
      showApp();
      go('dashboard');
      return;
    }
  } catch (e) { /* not logged in */ }
  showLogin();
}

function showAccountDialog() {
  const old = $('#account-modal');
  if (old) old.remove();
  const el = document.createElement('div');
  el.id = 'account-modal';
  el.className = 'modal-root';
  el.innerHTML = `<div class="modal-mask"></div>
    <div class="modal-box">
      <h3>修改用户名 / 密码</h3>
      <div class="modal-body">登录成功。可在此修改登录用户名或密码；用户名为选填项，留空保持不变。</div>
      <label class="field">新用户名（选填）<input id="acct-username" autocomplete="username" placeholder="${esc(state.user && state.user.name ? state.user.name : 'admin')}"></label>
      <label class="field">新密码（选填，至少 10 位）<input id="acct-password" type="password" autocomplete="new-password" placeholder="留空保持不变"></label>
      <div class="modal-actions">
        <button class="sec" id="acct-skip" type="button">稍后</button>
        <button id="acct-save" type="button">保存修改</button>
      </div>
    </div>`;
  document.body.appendChild(el);
  const close = () => { el.remove(); document.removeEventListener('keydown', onKey); };
  const onKey = (e) => { if (e.key === 'Escape') close(); };
  document.addEventListener('keydown', onKey);
  el.querySelector('.modal-mask').onclick = close;
  el.querySelector('#acct-skip').onclick = close;
  el.querySelector('#acct-save').onclick = async () => {
    const username = el.querySelector('#acct-username').value.trim();
    const newPassword = el.querySelector('#acct-password').value;
    if (!username && !newPassword) { toast('请填写新用户名或新密码'); return; }
    try {
      const r = await api('/core/auth/account', { method: 'POST', body: { username, newPassword } });
      if (r.username) state.user = Object.assign({}, state.user, { name: r.username });
      $('#who').textContent = state.user && state.user.name ? state.user.name : '';
      if ($('#avatar')) $('#avatar').textContent = ((state.user && state.user.name) || 'A').slice(0, 1).toUpperCase();
      close();
      toast(r.message || '账号信息已更新');
    } catch (e) { toast(e.message, true); }
  };
  setTimeout(() => { const inp = el.querySelector('#acct-username'); if (inp) inp.focus(); }, 20);
}

async function doLogin(ev) {
  ev.preventDefault();
  $('#login-error').textContent = '';
  const name = $('#login-user').value.trim();
  const password = $('#login-pass').value;
  const headers = { 'Content-Type': 'application/json' };
  if (state.entrance) headers.EntranceCode = btoa(state.entrance);
  try {
    const resp = await fetch('/api/v2/core/auth/login', {
      method: 'POST', headers, credentials: 'same-origin',
      body: JSON.stringify({ name, password }),
    });
    const data = await resp.json();
    if (data.code !== 200) throw new Error(data.message || '登录失败');
    const d = data.data;
    state.user = d.user;
    state.csrf = d.csrfToken;
    state.panelName = d.panelName || 'cPanel';
    state.version = d.version || '';
    $('#login-pass').value = '';
    await refreshVirtCaps();
    showApp();
    go('dashboard');
    if (d.showAccountPrompt) showAccountDialog();
  } catch (e) {
    $('#login-error').textContent = e.message;
  }
}

async function doLogout() {
  try { await api('/core/auth/logout', { method: 'POST' }); } catch (e) { /* ignore */ }
  state.csrf = '';
  showLogin();
}

function showApp() {
  $('#login-view').classList.add('hidden');
  $('#app-view').classList.remove('hidden');
  refreshBrand();
  $('#who').textContent = state.user ? state.user.name : '';
  if ($('#avatar')) $('#avatar').textContent = (state.user && state.user.name ? state.user.name : 'A').slice(0, 1).toUpperCase();
  $('#foot').textContent = `${state.panelName || 'cPanel'} v${state.version || '0.9.3'} · Go stdlib`;
  renderSidebar();
  renderTabs();
}

function refreshBrand() {
  const name = state.panelName || 'cPanel';
  if ($('#brand')) $('#brand').textContent = name;
  if ($('#mobile-brand')) $('#mobile-brand').textContent = name;
  document.title = name;
}

/* --- navigation: vertical grouped sidebar --- */

const ICONS = {
  overview: '<rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/>',
  cluster: '<circle cx="5" cy="6" r="2"/><circle cx="19" cy="6" r="2"/><circle cx="12" cy="18" r="2"/><path d="M7 6h10"/><path d="M6 8l5 8"/><path d="M18 8l-5 8"/>',
  server: '<rect x="3" y="4" width="18" height="7" rx="2"/><rect x="3" y="13" width="18" height="7" rx="2"/><path d="M7 7.5h.01"/><path d="M7 16.5h.01"/>',
  folder: '<path d="M3 7a2 2 0 0 1 2 -2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1 -2 2h-14a2 2 0 0 1 -2 -2z"/>',
  terminal: '<path d="M5 7l5 5l-5 5"/><path d="M12 17h7"/>',
  grid: '<rect x="3" y="3" width="7" height="7" rx="1"/><rect x="14" y="3" width="7" height="7" rx="1"/><rect x="3" y="14" width="7" height="7" rx="1"/><rect x="14" y="14" width="7" height="7" rx="1"/>',
  apps: '<rect x="3" y="3" width="6" height="6" rx="1"/><rect x="15" y="3" width="6" height="6" rx="1"/><rect x="3" y="15" width="6" height="6" rx="1"/><rect x="15" y="15" width="6" height="6" rx="1"/>',
  box: '<path d="M3 7l9 -4l9 4v10l-9 4l-9 -4z"/><path d="M3 7l9 4l9 -4"/><path d="M12 11v10"/>',
  globe: '<circle cx="12" cy="12" r="9"/><path d="M3.6 9h16.8"/><path d="M3.6 15h16.8"/><path d="M11.5 3a17 17 0 0 0 0 18"/><path d="M12.5 3a17 17 0 0 1 0 18"/>',
  tools: '<path d="M14 6a4 4 0 0 1 5 5l-8 8l-4 1l1 -4z"/><path d="M5 5l4 4"/>',
  spark: '<path d="M12 3l1.8 5.2L19 10l-5.2 1.8L12 17l-1.8-5.2L5 10l5.2-1.8z"/><path d="M19 15l.8 2.2L22 18l-2.2.8L19 21l-.8-2.2L16 18l2.2-.8z"/>',
  database: '<ellipse cx="12" cy="5" rx="8" ry="3"/><path d="M4 5v6c0 1.7 3.6 3 8 3s8-1.3 8-3V5"/><path d="M4 11v6c0 1.7 3.6 3 8 3s8-1.3 8-3v-6"/>',
  bell: '<path d="M15 17h5l-1.4-1.4A2 2 0 0 1 18 14.2V11a6 6 0 0 0-4-5.7V4a2 2 0 1 0-4 0v1.3A6 6 0 0 0 6 11v3.2a2 2 0 0 1-.6 1.4L4 17h5"/><path d="M9 17a3 3 0 0 0 6 0"/>',
  clock: '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>',
  archive: '<rect x="3" y="4" width="18" height="4" rx="1"/><path d="M5 8v10a2 2 0 0 0 2 2h10a2 2 0 0 0 2 -2v-10"/><path d="M10 12h4"/>',
  list: '<path d="M9 6h11"/><path d="M9 12h11"/><path d="M9 18h11"/><path d="M4 6h.01"/><path d="M4 12h.01"/><path d="M4 18h.01"/>',
  settings: '<path d="M4 6h16"/><path d="M4 12h16"/><path d="M4 18h16"/><circle cx="9" cy="6" r="2" fill="#fff"/><circle cx="15" cy="12" r="2" fill="#fff"/><circle cx="7" cy="18" r="2" fill="#fff"/>',
  sliders: '<path d="M4 6h16"/><path d="M4 12h16"/><path d="M4 18h16"/><circle cx="9" cy="6" r="2" fill="#fff"/><circle cx="15" cy="12" r="2" fill="#fff"/><circle cx="7" cy="18" r="2" fill="#fff"/>',
  chevron: '<path d="M9 6l6 6l-6 6"/>',
};

const MENU = [
  { id: 'desktop', label: '桌面模式', icon: 'grid' },
  { id: 'dashboard', label: '概览', icon: 'overview' },
  { id: 'websites', label: '网站管理', icon: 'globe' },
  { id: 'databases', label: '数据库', icon: 'database' },
  { id: 'apps', label: '应用商店', icon: 'apps' },
  { id: 'containers', label: 'Docker', icon: 'box' },
  { label: '主机管理', icon: 'server', children: [
    { id: 'files', label: '文件管理', icon: 'folder' },
    { id: 'terminal', label: '终端', icon: 'terminal' },
    { id: 'system', label: '系统管理', icon: 'server' },
  ] },
  { label: '虚拟化', icon: 'grid', children: [
    { id: 'kvm', label: 'KVM 虚拟机', icon: 'server' },
    { id: 'lxc', label: 'LXC 容器', icon: 'box' },
  ] },
  { id: 'cluster', label: '集群管理', icon: 'cluster' },
  { label: 'AI', icon: 'spark', children: [
    { id: 'ai', label: 'AI 助手', icon: 'spark' },
    { id: 'aigateway', label: 'AI 网关', icon: 'globe' },
  ] },
  { label: '运维工具', icon: 'tools', children: [
    { id: 'cron', label: '计划任务', icon: 'clock' },
    { id: 'backups', label: '备份', icon: 'archive' },
  ] },
  { id: 'logs', label: '日志', icon: 'list' },
  { label: '系统', icon: 'settings', children: [
    { id: 'settings', label: '面板设置', icon: 'sliders' },
  ] },
];

function icon(name) {
  const path = ICONS[name] || '';
  return `<svg class="menu-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${path}</svg>`;
}

function allGroupKeys(list = MENU, trail = [], out = []) {
  for (const item of list) {
    if (item.children && item.children.length) {
      const key = trail.concat([item.label]).join('/');
      out.push(key);
      allGroupKeys(item.children, trail.concat([item.label]), out);
    }
  }
  return out;
}

function loadMenuState() {
  if (state.openKeys !== null) return;
  const valid = allGroupKeys();
  state.openKeys = new Set(valid);
  try {
    const raw = localStorage.getItem('cpanel:menu');
    if (raw) {
      const saved = JSON.parse(raw);
      if (Array.isArray(saved.open)) {
        const validSet = new Set(valid);
        const kept = saved.open.filter(k => validSet.has(k));
        state.openKeys = new Set(kept.length ? kept : valid);
      }
      state.sideCollapsed = !!saved.collapsed;
    }
  } catch (e) { /* ignore unavailable storage */ }
  document.body.classList.toggle('side-collapsed', state.sideCollapsed);
}

function saveMenuState() {
  try {
    localStorage.setItem('cpanel:menu', JSON.stringify({ open: [...state.openKeys], collapsed: !!state.sideCollapsed }));
  } catch (e) { /* ignore storage errors */ }
}

function findMenuTrail(viewId, list = MENU, trail = []) {
  for (const item of list) {
    if (item.id === viewId) return { trail, item };
    if (item.children) {
      const found = findMenuTrail(viewId, item.children, trail.concat([item]));
      if (found) return found;
    }
  }
  return null;
}

function menuLabelOf(viewId) {
  const found = findMenuTrail(viewId);
  return found ? found.item.label : viewId;
}

// True when this subtree should stay visible under the sidebar filter. A
// matching group label keeps its whole subtree; otherwise only matching branches.
function menuFilterMatch(node, query) {
  if (!query) return true;
  if (String(node.label).toLowerCase().includes(query)) return true;
  if (!node.children) return false;
  return node.children.some(c => menuFilterMatch(c, query));
}

function renderMenuItems(list, trail, level, force) {
  const q = (state.menuQuery || '').trim().toLowerCase();
  let html = '';
  for (const item of list) {
    const selfMatch = !!q && String(item.label).toLowerCase().includes(q);
    if (!force && !menuFilterMatch(item, q)) continue;
    const style = `--indent:${Math.min(level, 4) * 7}px`;
    if (!item.children || !item.children.length) {
      const active = state.view === item.id;
      html += `<button class="menu-item ${active ? 'on' : ''}" style="${style}" data-view="${item.id}" title="${esc(item.label)}">${icon(item.icon || 'list')}<span class="menu-label">${esc(item.label)}</span></button>`;
      continue;
    }
    const key = trail.concat([item.label]).join('/');
    const open = q ? true : state.openKeys.has(key);
    const hasActive = !!findMenuTrail(state.view, item.children, []);
    html += `<div class="menu-group ${open ? 'open' : ''} ${hasActive ? 'has-active' : ''}" data-menu-key="${esc(key)}">
      <button class="menu-group-head" style="${style}" data-group-toggle="${esc(key)}" title="${esc(item.label)}" aria-expanded="${open}">${icon(item.icon)}<span class="menu-label">${esc(item.label)}</span><span class="menu-chevron">${icon('chevron')}</span></button>
      <div class="menu-children">${renderMenuItems(item.children, trail.concat([item.label]), level + 1, force || selfMatch)}</div>
    </div>`;
  }
  return html;
}

function virtualizationSupport() {
  const caps = state.virtCaps;
  if (!caps) return { kvm: true, lxc: true, any: true };
  const k = caps.kvm || {};
  const l = caps.lxc || {};
  const kvm = !!(k.installed || k.compatible);
  const lxc = !!l.installed;
  return { kvm, lxc, any: kvm || lxc };
}

async function refreshVirtCaps() {
  try {
    state.virtCaps = await api('/virt/overview');
  } catch (e) {
    state.virtCaps = null;
  }
  renderSidebar();
}

function visibleMenuItems(list) {
  const v = virtualizationSupport();
  return list.map(item => {
    if (item.label === '虚拟化' && item.children) {
      const children = item.children.filter(c => c.id === 'kvm' ? v.kvm : c.id === 'lxc' ? v.lxc : true);
      return children.length ? Object.assign({}, item, { children }) : null;
    }
    if (item.children) {
      const children = visibleMenuItems(item.children);
      return children.length ? Object.assign({}, item, { children }) : null;
    }
    return item;
  }).filter(Boolean);
}

function renderSidebar() {
  loadMenuState();
  const nav = $('#nav');
  if (!nav) return;
  nav.innerHTML = renderMenuItems(visibleMenuItems(MENU), [], 0, false);
  $$('[data-view]', nav).forEach(b => b.onclick = () => go(b.dataset.view));
  $$('[data-group-toggle]', nav).forEach(b => b.onclick = () => {
    const key = b.dataset.groupToggle;
    if (state.sideCollapsed) {
      state.sideCollapsed = false;
      state.openKeys.add(key);
      document.body.classList.remove('side-collapsed');
      saveMenuState();
      renderSidebar();
      return;
    }
    if (state.menuQuery) {
      state.menuQuery = '';
      const f = $('#menu-filter');
      if (f) f.value = '';
    }
    if (state.openKeys.has(key)) state.openKeys.delete(key); else state.openKeys.add(key);
    saveMenuState();
    renderSidebar();
  });
  document.body.classList.toggle('side-collapsed', state.sideCollapsed);
}

function addTab(viewId) {
  if (!state.tabs) state.tabs = [];
  if (!state.tabs.some(t => t.id === viewId)) {
    state.tabs.push({ id: viewId, label: menuLabelOf(viewId) });
  }
}

function renderTabs() {
  const bar = $('#tabs-bar');
  if (!bar) return;
  addTab(state.view);
  bar.innerHTML = state.tabs.map(t =>
    `<div class="tab-item ${t.id === state.view ? 'on' : ''}" data-tab="${t.id}" role="tab" title="${esc(t.label)}（双击刷新）"><span>${esc(t.label)}</span>${state.tabs.length > 1 ? `<span class="tab-close" data-tab-close="${t.id}" aria-label="关闭">×</span>` : ''}</div>`
  ).join('');
  $$('.tab-item', bar).forEach(el => {
    el.onclick = () => {
      if (el.dataset.tab !== state.view) go(el.dataset.tab);
    };
    el.ondblclick = () => {
      if (el.dataset.tab === state.view) go(state.view);
    };
  });
  $$('.tab-close', bar).forEach(el => el.onclick = (ev) => {
    ev.stopPropagation();
    closeTab(el.dataset.tabClose);
  });
  const active = bar.querySelector('.tab-item.on');
  if (active && active.scrollIntoView) active.scrollIntoView({ block: 'nearest', inline: 'nearest' });
}

function closeTab(viewId) {
  const idx = (state.tabs || []).findIndex(t => t.id === viewId);
  if (idx < 0 || state.tabs.length <= 1) return;
  state.tabs.splice(idx, 1);
  if (state.view === viewId) {
    const next = state.tabs[Math.max(0, idx - 1)];
    go(next.id);
  } else {
    renderTabs();
  }
}

function closeDrawer() {
  document.body.classList.remove('drawer-open');
}

function stopView() {
  if (state.timer) { clearInterval(state.timer); state.timer = null; }
  if (state.ws) { try { state.ws.close(); } catch (e) { } state.ws = null; }
  if (Array.isArray(state.wsList)) { state.wsList.forEach(w => { try { w.close(); } catch (e) { } }); state.wsList = []; }
  state.refreshOnVisible = null;
}

function go(view) {
  stopView();
  state.view = view;
  loadMenuState();
  const found = findMenuTrail(view);
  if (found && found.trail.length) {
    let changed = false;
    for (let i = 0; i < found.trail.length; i++) {
      const key = found.trail.slice(0, i + 1).map(n => n.label).join('/');
      if (!state.openKeys.has(key)) { state.openKeys.add(key); changed = true; }
    }
    if (changed) saveMenuState();
  }
  addTab(view);
  renderSidebar();
  renderTabs();
  closeDrawer();
  const fn = views[view] || views.dashboard;
  main().innerHTML = '<div class="card muted">加载中…</div>';
  Promise.resolve(fn()).catch(e => {
    main().innerHTML = `<div class="card"><div class="note err">${esc(e.message)}</div></div>`;
  });
}

/* --- cluster (local node + remote nodes, one-time code) --- */

const views = {};



views.cluster = async () => {
  state.clusterEditing = null;
  main().innerHTML = `
    <div class="card">
      <h2>集群管理 <span class="badge" id="cluster-count">…</span> <span class="muted" id="cluster-meta" style="font-weight:400;font-size:12px"></span></h2>
      <div class="toolbar">
        <button class="sec" id="cluster-refresh">强制刷新</button>
        <button id="cluster-enroll-btn">生成一次性接入密钥</button>
        <button class="sec" id="cluster-dyn-btn">生成动态接入密钥</button>
        <button class="sec" id="cluster-bare-btn">生成裸机节点密钥</button>
        <span class="muted">本机自动纳入集群；一次性密钥 5 分钟内仅可用一次；动态密钥可重复使用直到删除</span>
      </div>
      <div id="cluster-enroll-box" class="note" style="display:none"></div>
    </div>
    <div class="cards" id="cluster-summary"></div>
    <div id="cluster-grid" class="cluster-grid"><div class="card muted">加载中…</div></div>
    <div class="grid2">
      <div class="card">
        <h2>添加节点</h2>
        <div class="note">在另一台 cPanel 的「集群管理」中点击生成接入密钥（一次性或动态），将得到的整串密钥粘贴到下方即可，无需填写地址或接入码。</div>
        <label class="field">接入密钥<textarea id="cluster-add-key" rows="3" spellcheck="false" style="width:100%;font-family:var(--mono);font-size:12px;word-break:break-all" placeholder="粘贴以 cpanel-join-v1. 或 cpanel-join-v2. 开头的整串接入密钥"></textarea></label>
        <button id="cluster-add-btn">添加节点</button>
      </div>
      <div class="card">
        <h2>已授权控制端 <span class="badge" id="cluster-token-count">0</span></h2>
        <div class="note">使用本机接入密钥接入的其他面板会出现在此处；撤销后其只读遥测令牌立即失效。</div>
        <div id="cluster-tokens" class="muted">加载中…</div>
      </div>
    </div>
    <div class="card">
      <h2>动态接入密钥 <span class="badge" id="cluster-join-key-count">0</span></h2>
      <div class="note">动态接入密钥可被多个中心重复使用，直到删除撤销；密钥仅在创建时完整显示一次。</div>
      <div id="cluster-join-keys" class="muted">加载中…</div>
    </div>`;

  const statusView = st => st === 'online' ? ['ok', '在线'] : st === 'degraded' ? ['warn', '降级'] : ['bad', '离线'];

  const bindHostActions = () => {
    const grid = $('#cluster-grid');
    $$('[data-cluster-edit]', grid).forEach(b => b.onclick = () => {
      const host = state.clusterHosts.find(x => x.id === b.dataset.clusterEdit);
      if (!host) return;
      state.clusterEditing = host.id;
      state.clusterDraft = { name: host.name || '', note: host.note || '', group: host.group || '', expiryDate: host.expiryDate || '', price: host.price || '' };
      renderHosts(state.clusterHosts);
    });
    $$('[data-cluster-del]', grid).forEach(b => b.onclick = async () => {
      if (!(await uiConfirm('移除该节点？', '移除节点'))) return;
      try {
        await api('/core/cluster/hosts/delete', { method: 'POST', body: { id: b.dataset.clusterDel, expectedVersion: state.clusterVersion } });
        toast('已移除');
        go('cluster');
      } catch (e) { toast(e.message, true); }
    });
    const save = $('#host-edit-save'), cancel = $('#host-edit-cancel');
    if (save) save.onclick = async () => {
      try {
        await api('/core/cluster/hosts/update', { method: 'POST', body: {
          id: state.clusterEditing,
          name: $('#host-edit-name').value.trim(),
          note: $('#host-edit-note').value.trim(),
          group: $('#host-edit-group').value.trim(),
          expiryDate: $('#host-edit-expiry').value.trim(),
          price: $('#host-edit-price').value.trim(),
          expectedVersion: state.clusterVersion,
        } });
        state.clusterEditing = null;
        toast('节点资料已保存');
        go('cluster');
      } catch (e) { toast(e.message, true); }
    };
    if (cancel) cancel.onclick = () => { state.clusterEditing = null; renderHosts(state.clusterHosts); };
  };

  const renderHosts = items => {
    state.clusterHosts = items || [];
    $('#cluster-count').textContent = `共 ${state.clusterHosts.length} 个节点`;
    const grid = $('#cluster-grid');
    if (!state.clusterHosts.length) { grid.innerHTML = '<div class="card muted">暂无节点</div>'; return; }
    grid.innerHTML = state.clusterHosts.map(h => {
      const [cls, txt] = statusView(h.status);
      const tel = h.telemetry || {};
      if (state.clusterEditing === h.id) {
        const d = state.clusterDraft || {};
        return `<div class="cluster-card ${h.isLocal ? 'local' : ''}">
          <div class="cluster-head"><h3>编辑节点资料</h3><span class="spacer"></span><span class="badge ${cls}">${txt}</span></div>
          <label class="field">显示名称<input id="host-edit-name" maxlength="64" value="${esc(d.name || '')}"></label>
          <label class="field">备注<input id="host-edit-note" maxlength="200" value="${esc(d.note || '')}"></label>
          <label class="field">分组<input id="host-edit-group" maxlength="32" placeholder="默认分组" value="${esc(d.group || '')}"></label>
          <div class="grid2">
            <label class="field">到期日期<input id="host-edit-expiry" placeholder="YYYY-MM-DD" value="${esc(d.expiryDate || '')}"></label>
            <label class="field">价格<input id="host-edit-price" maxlength="40" placeholder="例如 ￥20/月" value="${esc(d.price || '')}"></label>
          </div>
          <div class="toolbar" style="margin-bottom:0"><button id="host-edit-save">保存</button><button class="sec" id="host-edit-cancel">取消</button></div>
        </div>`;
      }
      return `<div class="cluster-card ${h.isLocal ? 'local' : ''}">
        <div class="cluster-head">
          <h3>${esc(h.name || h.id)}</h3>
          ${h.isLocal ? '<span class="badge">本机</span>' : ''}
          ${h.bare ? '<span class="badge">裸机节点</span>' : ''}
          ${h.group ? `<span class="badge">${esc(h.group)}</span>` : ''}
          <span class="spacer"></span>
          <span class="badge ${cls}">${txt}</span>
        </div>
        <div class="cluster-meta">${esc(h.bare ? '裸机节点（遥测推送）' : (h.url || 'Unix Socket 本地执行面'))}${h.note ? ' · ' + esc(h.note) : ''}</div>
        <div class="cluster-metrics">
          <div>CPU <b>${tel.cpuPercent != null ? Number(tel.cpuPercent).toFixed(1) + '%' : '—'}</b></div>
          <div>内存 <b>${tel.memTotal ? fmtBytes(tel.memUsed) + ' / ' + fmtBytes(tel.memTotal) : '—'}</b></div>
          <div>磁盘 <b>${tel.diskTotal ? fmtBytes(tel.diskUsed) + ' / ' + fmtBytes(tel.diskTotal) : '—'}</b></div>
          <div>负载 <b>${tel.load1 != null ? Number(tel.load1).toFixed(2) : '—'}</b></div>
          <div>系统 <b>${esc(tel.os || '—')}</b></div>
          <div>内核 <b>${esc(tel.kernel || '—')}</b></div>
          <div>架构 <b>${esc(tel.arch || '—')}</b></div>
          <div>运行 <b>${tel.uptimeSec != null ? fmtUptime(tel.uptimeSec) : '—'}</b></div>
          <div>版本 <b>${esc(tel.panelVersion || tel.version || '—')}</b></div>
          <div>延迟 <b>${h.latencyMs != null ? h.latencyMs + ' ms' : '—'}</b></div>
          ${h.expiryDate ? `<div>到期 <b>${esc(h.expiryDate)}</b></div>` : ''}
          ${h.price ? `<div>价格 <b>${esc(h.price)}</b></div>` : ''}
        </div>
        ${h.consecutiveFailures > 0 ? `<div class="note err">连续失败 ${h.consecutiveFailures} 次${h.error ? '：' + esc(h.error) : ''}</div>` : ''}
        <div class="cluster-foot">
          <span>最近成功：${h.lastSuccessAt ? fmtTime(h.lastSuccessAt) : '—'}</span>
          <span class="spacer"></span>
          ${h.bare ? '' : `<a class="badge" href="${esc(h.url || location.origin)}" target="_blank" rel="noopener" title="在新窗口打开该节点面板">打开面板</a>`}
          <button class="sec" data-cluster-edit="${esc(h.id)}">编辑资料</button>
          ${h.isLocal ? '' : `<button class="sec danger" data-cluster-del="${esc(h.id)}">移除</button>`}
        </div>
      </div>`;
    }).join('');
    bindHostActions();
  };

  const renderSummary = s => {
    if (!s) return;
    const abn = (s.degraded || 0) + (s.offline || 0);
    const tiles = [
      ['节点总数', String(s.total || 0), '含本机节点', ''],
      ['在线节点', String(s.online || 0), `在线率 ${s.total ? Math.round((s.online / s.total) * 100) : 0}%`, ''],
      ['异常节点', String(abn), `降级 ${s.degraded || 0} · 离线 ${s.offline || 0}`, abn > 0 ? (s.offline > 0 ? 'bad' : 'warn') : ''],
      ['平均延迟', `${s.avgLatencyMs || 0} ms`, '在线节点平均值', ''],
    ];
    $('#cluster-summary').innerHTML = tiles.map(([l, v, sub, tone]) =>
      `<div class="stat ${tone}"><div class="l">${l}</div><div class="v">${esc(v)}</div><div class="s">${esc(sub)}</div></div>`).join('');
  };

  const refreshHosts = async (force = false) => {
    const data = await api('/core/cluster/hosts' + (force ? '?refresh=1' : ''));
    if (data.resourceVersion) state.clusterVersion = data.resourceVersion;
    renderSummary(data.summary);
    renderHosts(data.items || []);
    $('#cluster-meta').textContent = `· 采样 ${fmtTime(data.checkedAt)}${data.cached ? '（缓存）' : ''} · 配置 v${state.clusterVersion}`;
  };

  const loadTokens = async () => {
    try {
      const data = await api('/core/cluster/tokens');
      if (data.resourceVersion) state.clusterVersion = data.resourceVersion;
      const items = data.items || [];
      $('#cluster-token-count').textContent = String(items.length);
      if (!items.length) { $('#cluster-tokens').textContent = '暂无已授权控制端'; return; }
      $('#cluster-tokens').innerHTML = `<div class="table-wrap"><table><thead><tr><th>控制端名称</th><th>授权时间</th><th>最近使用</th><th></th></tr></thead><tbody>${items.map(t => `<tr><td>${esc(t.name)}</td><td class="muted">${fmtTime(t.createdAt)}</td><td class="muted">${t.lastUsedAt ? fmtTime(t.lastUsedAt) : '—'}</td><td class="act"><button class="sec danger" data-token-del="${esc(t.id)}">撤销</button></td></tr>`).join('')}</tbody></table></div>`;
      $$('[data-token-del]').forEach(b => b.onclick = async () => {
        if (!(await uiConfirm('撤销该控制端的只读访问权限？', '撤销授权'))) return;
        try {
          await api('/core/cluster/tokens/delete', { method: 'POST', body: { id: b.dataset.tokenDel, expectedVersion: state.clusterVersion } });
          toast('已撤销');
          loadTokens();
        } catch (e) { toast(e.message, true); }
      });
    } catch (e) { $('#cluster-tokens').textContent = e.message; }
  };

  const loadJoinKeys = async () => {
    try {
      const data = await api('/core/cluster/join-keys');
      if (data.resourceVersion) state.clusterVersion = data.resourceVersion;
      const items = data.items || [];
      const cnt = $('#cluster-join-key-count');
      if (cnt) cnt.textContent = String(items.length);
      const box = $('#cluster-join-keys');
      if (!box) return;
      if (!items.length) { box.textContent = '暂无动态接入密钥'; return; }
      box.innerHTML = `<div class="table-wrap"><table><thead><tr><th>名称</th><th>密钥前缀</th><th>创建时间</th><th>最近使用</th><th></th></tr></thead><tbody>${items.map(k => `<tr><td>${esc(k.name)}</td><td><code>${esc(k.preview)}</code></td><td class="muted">${fmtTime(k.createdAt)}</td><td class="muted">${k.lastUsedAt ? fmtTime(k.lastUsedAt) : '—'}</td><td class="act"><button class="sec danger" data-join-key-del="${esc(k.id)}">删除</button></td></tr>`).join('')}</tbody></table></div>`;
      $$('[data-join-key-del]').forEach(b => b.onclick = async () => {
        if (!(await uiConfirm('删除后该动态接入密钥不能再用于添加节点（已接入的节点不受影响），确定继续？', '删除动态接入密钥'))) return;
        try {
          await api('/core/cluster/join-keys/delete', { method: 'POST', body: { id: b.dataset.joinKeyDel, expectedVersion: state.clusterVersion } });
          toast('动态接入密钥已删除');
          loadJoinKeys();
        } catch (e) { toast(e.message, true); }
      });
    } catch (e) { const box = $('#cluster-join-keys'); if (box) box.textContent = e.message; }
  };

  const showKey = (key, hint) => {
    const box = $('#cluster-enroll-box');
    box.style.display = 'block';
    box.innerHTML = `接入密钥（整串复制到另一台面板的集群管理 → 添加节点）：<textarea id="cluster-key-box" readonly rows="3" spellcheck="false" style="width:100%;margin-top:8px;font-family:var(--mono);font-size:12px;word-break:break-all">${esc(key)}</textarea><div class="toolbar" style="margin:8px 0 0"><button class="sec" id="cluster-key-copy">复制接入密钥</button><span class="muted">${esc(hint)}</span></div>`;
    $('#cluster-key-copy').onclick = async () => {
      try { await navigator.clipboard.writeText(key); toast('接入密钥已复制'); }
      catch (e) { const el = $('#cluster-key-box'); el.select(); toast('请手动复制接入密钥'); }
    };
  };

  $('#cluster-refresh').onclick = () => refreshHosts(true).catch(e => toast(e.message, true));
  $('#cluster-enroll-btn').onclick = async () => {
    try {
      const r = await api('/core/cluster/enroll-code', { method: 'POST', body: { address: location.origin } });
      const exp = new Date(r.expiresAt * 1000).toLocaleTimeString();
      showKey(r.key, `5 分钟内有效（至 ${exp}），仅可使用一次${r.address ? ' · 节点地址 ' + r.address : ''}`);
    } catch (e) { toast(e.message, true); }
  };
  $('#cluster-dyn-btn').onclick = async () => {
    const name = await uiPrompt('给动态接入密钥起个名称（可留空，最多 32 字）', '', '生成动态接入密钥');
    if (name === null) return;
    try {
      const r = await api('/core/cluster/join-keys', { method: 'POST', body: { name, address: location.origin, expectedVersion: state.clusterVersion } });
      if (r.resourceVersion) state.clusterVersion = r.resourceVersion;
      showKey(r.key, `可重复使用，删除后失效 · 名称 ${r.name}${r.address ? ' · 节点地址 ' + r.address : ''}`);
      loadJoinKeys();
    } catch (e) { toast(e.message, true); }
  };
  $('#cluster-bare-btn').onclick = async () => {
    try {
      const r = await api('/core/cluster/bare-key', { method: 'POST', body: {} });
      if (r.resourceVersion) state.clusterVersion = r.resourceVersion;
      const cmd = `curl -fsSL ${location.origin}/api/v2/cluster/join.sh | bash -s -- ${location.origin} ${r.token}`;
      const box = $('#cluster-enroll-box');
      box.style.display = 'block';
      box.innerHTML = `<b>裸机节点接入命令</b>（在未安装 cPanel 的 Linux 服务器上以 root 执行）：<textarea id="cluster-bare-cmd" readonly rows="3" spellcheck="false" style="width:100%;margin-top:8px;font-family:var(--mono);font-size:12px;word-break:break-all">${esc(cmd)}</textarea><div class="toolbar" style="margin:8px 0 0"><button class="sec" id="cluster-bare-copy">复制接入命令</button><span class="muted">密钥 30 分钟内有效且仅可使用一次；执行后节点会自动注册并每 30 秒上报遥测</span></div>`;
      $('#cluster-bare-copy').onclick = async () => {
        try { await navigator.clipboard.writeText(cmd); toast('接入命令已复制'); }
        catch (e) { const el = $('#cluster-bare-cmd'); el.select(); toast('请手动复制接入命令'); }
      };
    } catch (e) { toast(e.message, true); }
  };
  $('#cluster-add-btn').onclick = async () => {
    const key = $('#cluster-add-key').value.trim();
    if (!key) { toast('请粘贴接入密钥', true); return; }
    try {
      await api('/core/cluster/hosts', { method: 'POST', body: { key, expectedVersion: state.clusterVersion } });
      toast('节点已添加');
      go('cluster');
    } catch (e) { toast(e.message, true); }
  };
  await refreshHosts();
  loadTokens();
  loadJoinKeys();
  state.timer = setInterval(() => { if (!document.hidden && !state.clusterEditing) refreshHosts().catch(() => { }); }, 15000);
};

/* --- AI assistant & gateway --- */

views.ai = async () => {
  if (!state.aiSessionsArchived) state.aiSessionsArchived = false;
  main().innerHTML = `
    <div class="card">
      <h2>AI 助手 <span class="muted" style="font-weight:400;font-size:12px">工作台 · 模型服务 · 模型池 · AI 设置</span></h2>
      <div class="toolbar"><button class="sec" id="ai-refresh">刷新</button><span class="muted" id="ai-meta"></span><span class="spacer"></span><span id="ai-stats" class="muted"></span></div>
      <div class="toolbar" id="ai-subnav" style="margin-bottom:0"><button data-ai-sec="workspace">工作台</button><button class="sec" data-ai-sec="models">模型服务</button><button class="sec" data-ai-sec="settings">AI 设置</button></div>
    </div>
    <div id="ai-sec-models" class="ai-section">
    <div class="grid2">
      <div class="card">
        <h2>模型服务 <span class="badge" id="ai-provider-count">0</span></h2>
        <div class="toolbar"><button id="ai-provider-add">添加服务</button><span class="muted">Key 加密保存，仅显示末四位；支持 OpenAI 兼容 / Anthropic / Gemini / Ollama</span></div>
        <div id="ai-provider-form" style="display:none">
          <input id="ai-pf-id" type="hidden">
          <label class="field">服务商预设（自动填充地址与协议，可继续修改）<select id="ai-pf-preset"><option value="">自定义</option><option value="openai">OpenAI</option><option value="deepseek">DeepSeek</option><option value="dashscope">通义千问 DashScope</option><option value="moonshot">Moonshot / Kimi</option><option value="zhipu">智谱 BigModel</option><option value="openrouter">OpenRouter</option><option value="groq">Groq</option><option value="siliconflow">硅基流动</option><option value="anthropic">Anthropic Claude</option><option value="gemini">Google Gemini</option><option value="ollama">Ollama 本地</option></select></label>
          <div class="grid2">
            <label class="field">名称<input id="ai-pf-name" maxlength="64" placeholder="例如 DeepSeek"></label>
            <label class="field">类型<select id="ai-pf-type"><option value="openai_compatible">OpenAI 兼容</option><option value="anthropic">Anthropic</option><option value="gemini">Gemini</option><option value="ollama">Ollama</option></select></label>
          </div>
          <label class="field">Base URL<input id="ai-pf-url" placeholder="https://api.deepseek.com"></label>
          <div class="grid2">
            <label class="field">API Mode（仅 OpenAI 兼容）<select id="ai-pf-mode"><option value="chat_completions">chat_completions</option><option value="responses">responses</option></select></label>
            <label class="field">API Key<div style="display:flex;gap:6px"><input id="ai-pf-key" type="password" autocomplete="new-password" placeholder="留空则保留原 Key" style="flex:1"><button class="sec" type="button" id="ai-pf-key-toggle">显示</button></div></label>
          </div>
          <label class="field" style="display:flex;align-items:center;gap:8px"><input id="ai-pf-local" type="checkbox" style="width:auto"> 允许内网/HTTP（本地 Ollama 或内网中转）</label>
          <label class="field" style="display:flex;align-items:center;gap:8px"><input id="ai-pf-enabled" type="checkbox" style="width:auto" checked> 启用该服务</label>
          <div class="toolbar" style="margin-bottom:0"><button id="ai-pf-save">保存服务</button><button class="sec" id="ai-pf-test">测试连接</button><button class="sec" id="ai-pf-cancel">取消</button></div>
        </div>
        <div id="ai-providers" class="muted">加载中…</div>
      </div>
      <div class="card">
        <h2>模型池 <span class="badge" id="ai-model-count">0</span></h2>
        <div class="note">同步模型后可启用/停用、设置默认模型；聊天与网关只使用已启用模型；若服务商不支持自动发现模型，可在下方手动添加模型 ID。</div>
        <div class="toolbar"><select id="ai-model-provider"></select><input id="ai-model-id" class="grow" placeholder="模型 ID，如 gpt-4o / claude-3-5-sonnet / llama3"><input id="ai-model-name" placeholder="显示名称（可选）"><button class="sec" id="ai-model-add">添加模型</button></div>
        <div class="toolbar" style="margin-bottom:8px"><input id="ai-model-search" placeholder="搜索模型 ID 或服务名称…" style="max-width:260px"><span class="muted" id="ai-model-hint"></span></div>
        <div id="ai-models" class="muted">加载中…</div>
      </div>
    </div>
    </div>
    <div id="ai-sec-settings" class="ai-section">
    <div class="card">
      <h2>AI 设置</h2>
      <div class="grid2">
        <label class="field">默认模型<select id="ai-set-default"></select></label>
        <label class="field">工具审批模式<select id="ai-set-approval"><option value="manual">manual（写操作全部需确认）</option><option value="auto">auto（安全写操作自动执行，高风险仍需确认）</option></select></label>
      </div>
      <label class="field">系统提示词（最多 4000 字）<textarea id="ai-set-prompt" rows="3" maxlength="4000" placeholder="例如：你是服务器运维助手，回答简洁，执行危险操作前先说明风险。"></textarea></label>
      <div class="toolbar" style="margin-top:-6px"><button class="sec" type="button" id="ai-set-prompt-preset">填入推荐提示词</button><button class="sec" type="button" id="ai-set-prompt-clear">清空提示词</button><span class="muted" id="ai-set-prompt-count">0 / 4000</span></div>
      <div style="display:flex;gap:10px;align-items:flex-end">
        <label class="field" style="width:180px">最大工具步数<input id="ai-set-steps" type="number" min="1" max="16"></label>
        <button id="ai-set-save">保存 AI 设置</button><span id="ai-set-dirty" class="muted"></span>
      </div>
    </div>
    </div>
    <div id="ai-sec-workspace" class="ai-section">
    <div class="card">
      <h2>AI 工作台</h2>
      <div class="ai-workspace">
        <div class="ai-side">
          <div class="toolbar" style="margin-bottom:8px"><button id="ai-new-session">＋ 新建会话</button><button class="sec" id="ai-archive-toggle">归档</button><span class="spacer"></span><span class="muted" id="ai-session-count">0</span></div>
          <input id="ai-session-search" placeholder="搜索会话标题或消息…" style="width:100%;margin-bottom:8px">
          <div id="ai-sessions" class="ai-sessions muted">加载中…</div>
        </div>
        <div class="ai-main">
          <div class="toolbar" style="margin-bottom:6px">
            <input id="ai-session-title" class="grow" placeholder="会话标题（修改后点击重命名）" maxlength="80">
            <button class="sec" id="ai-session-rename">重命名</button>
            <button class="sec" id="ai-session-pin">置顶</button>
          </div>
          <div class="toolbar ai-controls" style="margin-bottom:8px">
            <label class="muted">模型 <select id="ai-chat-model"></select></label>
            <label class="muted">审批 <select id="ai-chat-approval"><option value="manual">manual（写操作需确认）</option><option value="auto">auto（安全写操作自动执行）</option></select></label>
            <span class="spacer"></span>
            <span class="muted" id="ai-session-msg-count"></span>
          </div>
          <div id="ai-messages" class="ai-messages"><div class="ai-welcome"><div class="ai-welcome-title">开始一段新对话</div><div class="muted">选择或新建会话，输入问题或点击下方快捷指令。助手可通过固定工具读取主机状态，写操作需批准后执行。</div></div></div>
          <div class="ai-quick-prompts" id="ai-quick-prompts">
            <span class="muted">快捷指令：</span>
            <button class="sec ai-quick-btn" type="button" data-prompt="查看当前主机状态（CPU、内存、磁盘负载）">主机状态</button>
            <button class="sec ai-quick-btn" type="button" data-prompt="列出当前运行中的 Docker 容器">容器列表</button>
            <button class="sec ai-quick-btn" type="button" data-prompt="检查当前监听端口与防火墙规则">监听端口</button>
            <button class="sec ai-quick-btn" type="button" data-prompt="列出计划任务及其最近运行状态">计划任务</button>
            <button class="sec ai-quick-btn" type="button" data-prompt="查看最近的备份及结果">最近备份</button>
            <button class="sec ai-quick-btn" type="button" data-prompt="分析当前磁盘占用最高的目录并给出清理建议">磁盘清理</button>
            <button class="sec ai-quick-btn" type="button" data-prompt="检查系统服务是否有异常退出并给出排查步骤">服务排查</button>
          </div>
          <div class="ai-composer">
            <textarea id="ai-input" rows="2" placeholder="描述你要查询或处理的问题…（Enter 发送，Shift+Enter 换行）"></textarea>
            <button id="ai-send">发送</button>
          </div>
          <div class="muted" style="margin-top:6px;font-size:12px">提示：写操作工具会先请求审批；可在「AI 设置」中配置系统提示词与最大工具步数。</div>
        </div>
      </div>
    </div>
    </div>`;

  state.aiProviders = state.aiProviders || [];
  state.aiModels = state.aiModels || [];
  let aiSec = state.aiSection || 'workspace';
  const AI_PRESETS = {
    openai: { name: 'OpenAI', type: 'openai_compatible', baseUrl: 'https://api.openai.com', apiMode: 'responses', local: false },
    deepseek: { name: 'DeepSeek', type: 'openai_compatible', baseUrl: 'https://api.deepseek.com', apiMode: 'chat_completions', local: false },
    dashscope: { name: '通义千问', type: 'openai_compatible', baseUrl: 'https://dashscope.aliyuncs.com/compatible-mode/v1', apiMode: 'chat_completions', local: false },
    moonshot: { name: 'Moonshot Kimi', type: 'openai_compatible', baseUrl: 'https://api.moonshot.cn', apiMode: 'chat_completions', local: false },
    zhipu: { name: '智谱 BigModel', type: 'openai_compatible', baseUrl: 'https://open.bigmodel.cn/api/paas/v4', apiMode: 'chat_completions', local: false },
    openrouter: { name: 'OpenRouter', type: 'openai_compatible', baseUrl: 'https://openrouter.ai/api', apiMode: 'chat_completions', local: false },
    groq: { name: 'Groq', type: 'openai_compatible', baseUrl: 'https://api.groq.com/openai', apiMode: 'chat_completions', local: false },
    siliconflow: { name: '硅基流动', type: 'openai_compatible', baseUrl: 'https://api.siliconflow.cn', apiMode: 'chat_completions', local: false },
    anthropic: { name: 'Anthropic Claude', type: 'anthropic', baseUrl: 'https://api.anthropic.com', apiMode: '', local: false },
    gemini: { name: 'Google Gemini', type: 'gemini', baseUrl: 'https://generativelanguage.googleapis.com', apiMode: '', local: false },
    ollama: { name: 'Ollama 本地', type: 'ollama', baseUrl: 'http://127.0.0.1:11434', apiMode: '', local: true },
  };
  const applyAiSec = () => {
    ['workspace', 'models', 'settings'].forEach(k => { const el = $('#ai-sec-' + k); if (el) el.style.display = k === aiSec ? '' : 'none'; });
    $$('[data-ai-sec]').forEach(b => b.className = b.dataset.aiSec === aiSec ? '' : 'sec');
  };
  $$('[data-ai-sec]').forEach(b => b.onclick = () => { aiSec = b.dataset.aiSec; state.aiSection = aiSec; applyAiSec(); });
  applyAiSec();

  const loadOverview = async () => {
    const d = await api('/core/ai/overview');
    $('#ai-stats').textContent = `服务 ${d.enabledProviders}/${d.providers} · 模型 ${d.enabledModels}/${d.models} · 会话 ${d.activeSessions}`;
  };

  const openProviderForm = p => {
    const form = $('#ai-provider-form');
    form.style.display = 'block';
    $('#ai-pf-preset').value = '';
    $('#ai-pf-id').value = p ? p.id : '';
    $('#ai-pf-name').value = p ? p.name : '';
    $('#ai-pf-type').value = p ? p.type : 'openai_compatible';
    $('#ai-pf-url').value = p ? p.baseUrl : '';
    $('#ai-pf-mode').value = p && p.apiMode ? p.apiMode : 'chat_completions';
    $('#ai-pf-key').value = '';
    $('#ai-pf-key').type = 'password';
    $('#ai-pf-key-toggle').textContent = '显示';
    $('#ai-pf-key').placeholder = p && p.apiKeySet ? `已保存 ${p.apiKeyHint || ''}，留空保留` : '输入 API Key';
    $('#ai-pf-local').checked = !!(p && p.local);
    $('#ai-pf-enabled').checked = p ? !!p.enabled : true;
    $('#ai-pf-mode').disabled = (p ? p.type : 'openai_compatible') !== 'openai_compatible';
    $('#ai-pf-save').textContent = p ? '保存修改' : '保存服务';
    form.scrollIntoView({ block: 'nearest' });
  };

  const providerPayload = () => ({
    id: $('#ai-pf-id').value,
    name: $('#ai-pf-name').value.trim(),
    type: $('#ai-pf-type').value,
    baseUrl: $('#ai-pf-url').value.trim(),
    apiMode: $('#ai-pf-mode').value,
    apiKey: $('#ai-pf-key').value,
    local: $('#ai-pf-local').checked,
    enabled: $('#ai-pf-enabled').checked,
  });

  const renderProviders = () => {
    const items = state.aiProviders || [];
    $('#ai-provider-count').textContent = String(items.length);
    const box = $('#ai-providers');
    if (!items.length) { box.innerHTML = '<div class="muted">暂无模型服务，点击「添加服务」配置 Provider。</div>'; return; }
    box.innerHTML = `<div class="table-wrap"><table><thead><tr><th>名称</th><th>类型</th><th>地址</th><th>Key</th><th>状态</th><th></th></tr></thead><tbody>${items.map(p => `<tr>
      <td>${esc(p.name)}</td>
      <td class="muted">${esc(p.type)}${p.apiMode ? ' · ' + esc(p.apiMode) : ''}</td>
      <td class="muted" style="max-width:200px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="${esc(p.baseUrl)}">${esc(p.baseUrl)}</td>
      <td class="muted">${p.apiKeySet ? esc(p.apiKeyHint || '已保存') : '—'}</td>
      <td><span class="badge ${p.enabled ? 'ok' : ''}">${p.enabled ? '启用' : '停用'}</span> <span class="muted">${(p.models || []).length} 模型</span></td>
      <td class="act"><button class="sec" data-p-test="${esc(p.id)}">测试</button><button class="sec" style="margin-left:4px" data-p-sync="${esc(p.id)}">同步</button><button class="sec" style="margin-left:4px" data-p-edit="${esc(p.id)}">编辑</button><button class="sec danger" style="margin-left:4px" data-p-del="${esc(p.id)}">删除</button></td>
    </tr>`).join('')}</tbody></table></div>`;
    $$('[data-p-edit]', box).forEach(b => b.onclick = () => openProviderForm(items.find(x => x.id === b.dataset.pEdit)));
    $$('[data-p-test]', box).forEach(b => b.onclick = async () => {
      try { const r = await api('/core/ai/providers/test', { method: 'POST', body: { id: b.dataset.pTest } }); toast(`连接成功，发现 ${r.models} 个模型`); }
      catch (e) { toast(e.message, true); }
    });
    $$('[data-p-sync]', box).forEach(b => b.onclick = async () => {
      try { const r = await api('/core/ai/providers/sync', { method: 'POST', body: { id: b.dataset.pSync } }); toast(`已同步 ${r.count} 个模型`); await loadProviders(); await loadModels(); await loadOverview(); }
      catch (e) { toast(e.message, true); }
    });
    $$('[data-p-del]', box).forEach(b => b.onclick = async () => {
      if (!(await uiConfirm('删除模型服务会同时移除其模型并从会话中清除该模型引用，确定继续？', '删除模型服务'))) return;
      try { await api('/core/ai/providers/delete', { method: 'POST', body: { id: b.dataset.pDel } }); toast('模型服务已删除'); await loadProviders(); await loadModels(); await loadOverview(); }
      catch (e) { toast(e.message, true); }
    });
  };

  const loadProviders = async () => {
    try {
      const d = await api('/core/ai/providers');
      state.aiProviders = d.items || [];
      renderProviders();
    } catch (e) { $('#ai-providers').textContent = e.message; }
  };

  const modelKeyOf = m => `${m.providerId}/${m.id}`;
  const modelLabelOf = m => `${m.providerName} · ${m.id}${m.name ? ' (' + m.name + ')' : ''}`;

  const renderModels = () => {
    const all = state.aiModels || [];
    const provSel = $('#ai-model-provider');
    if (provSel) {
      const cur = provSel.value;
      provSel.innerHTML = (state.aiProviders || []).map(p => `<option value="${esc(p.id)}">${esc(p.name)}</option>`).join('') || '<option value="">（请先添加模型服务）</option>';
      if (cur && [...provSel.options].some(o => o.value === cur)) provSel.value = cur;
    }
    $('#ai-model-count').textContent = String(all.length);
    const mq = ($('#ai-model-search') && $('#ai-model-search').value || '').trim().toLowerCase();
    const items = !mq ? all : all.filter(m => [m.id, m.name, m.providerName].join(' ').toLowerCase().includes(mq));
    if ($('#ai-model-hint')) $('#ai-model-hint').textContent = mq ? `匹配 ${items.length} / ${all.length} 个模型` : `已启用 ${all.filter(m => m.enabled).length} / ${all.length}`;
    const box = $('#ai-models');
    if (!all.length) { box.innerHTML = '<div class="muted">暂无模型，请先添加服务并点击「同步」。</div>'; return; }
    if (!items.length) { box.innerHTML = '<div class="muted">没有匹配的模型</div>'; return; }
    box.innerHTML = `<div class="table-wrap"><table><thead><tr><th>服务</th><th>模型</th><th>能力</th><th>状态</th><th></th></tr></thead><tbody>${items.map(m => `<tr>
      <td class="muted">${esc(m.providerName)}</td>
      <td>${esc(m.id)}${m.name ? `<div class="muted">${esc(m.name)}</div>` : ''}</td>
      <td>${m.reasoning ? '<span class="badge">推理</span> ' : ''}${m.vision ? '<span class="badge">多模态</span>' : ''}${!m.reasoning && !m.vision ? '<span class="muted">—</span>' : ''}</td>
      <td>${m.enabled ? '<span class="badge ok">启用</span>' : '<span class="badge">停用</span>'}${m.default ? ' <span class="badge">默认</span>' : ''}</td>
      <td class="act"><button class="sec" data-m-toggle="${esc(m.providerId)}|${esc(m.id)}" data-m-enabled="${m.enabled ? '1' : '0'}">${m.enabled ? '停用' : '启用'}</button><button class="sec" style="margin-left:4px" data-m-default="${esc(m.providerId)}|${esc(m.id)}">设为默认</button><button class="sec danger" style="margin-left:4px" data-m-del="${esc(m.providerId)}|${esc(m.id)}">移除</button></td>
    </tr>`).join('')}</tbody></table></div>`;
    $$('[data-m-toggle]', box).forEach(b => b.onclick = async () => {
      const [pid, mid] = b.dataset.mToggle.split('|');
      try { await api('/core/ai/models/update', { method: 'POST', body: { providerId: pid, modelId: mid, enabled: b.dataset.mEnabled !== '1' } }); await loadModels(); await loadOverview(); }
      catch (e) { toast(e.message, true); }
    });
    $$('[data-m-default]', box).forEach(b => b.onclick = async () => {
      const [pid, mid] = b.dataset.mDefault.split('|');
      try { await api('/core/ai/models/update', { method: 'POST', body: { providerId: pid, modelId: mid, default: true } }); toast('已设为默认模型'); await loadModels(); }
      catch (e) { toast(e.message, true); }
    });
    $$('[data-m-del]', box).forEach(b => b.onclick = async () => {
      const [pid, mid] = b.dataset.mDel.split('|');
      if (!(await uiConfirm(`从模型池移除 ${mid}？`, '移除模型'))) return;
      try { await api('/core/ai/models/delete', { method: 'POST', body: { providerId: pid, modelId: mid } }); await loadModels(); await loadOverview(); }
      catch (e) { toast(e.message, true); }
    });
  };

  const fillModelSelects = settings => {
    const enabled = (state.aiModels || []).filter(m => m.enabled);
    const defSel = $('#ai-set-default');
    defSel.innerHTML = '<option value="">（自动选择第一个可用模型）</option>' + enabled.map(m => `<option value="${esc(modelKeyOf(m))}">${esc(modelLabelOf(m))}</option>`).join('');
    defSel.value = (settings && settings.defaultModel) || '';
    const chatSel = $('#ai-chat-model');
    const cur = chatSel.value;
    chatSel.innerHTML = '<option value="">默认模型</option>' + enabled.map(m => `<option value="${esc(modelKeyOf(m))}">${esc(modelLabelOf(m))}</option>`).join('');
    if (cur && [...chatSel.options].some(o => o.value === cur)) chatSel.value = cur;
  };

  const loadModels = async () => {
    try {
      const d = await api('/core/ai/models');
      state.aiModels = d.items || [];
      state.aiSettings = d.settings || {};
      renderModels();
      fillModelSelects(state.aiSettings);
      const s = state.aiSettings;
      $('#ai-set-approval').value = s.approvalMode || 'manual';
      $('#ai-set-prompt').value = s.systemPrompt || '';
      if ($('#ai-set-prompt-count')) $('#ai-set-prompt-count').textContent = `${(s.systemPrompt || '').length} / 4000`;
      $('#ai-set-steps').value = s.maxSteps || 8;
    } catch (e) { $('#ai-models').textContent = e.message; }
  };

  const renderSessions = items => {
    if ($('#ai-session-count')) $('#ai-session-count').textContent = String(items.length);
    const box = $('#ai-sessions');
    if (!items.length) { box.textContent = state.aiSessionsArchived ? '暂无归档会话' : '暂无会话'; return; }
    box.innerHTML = items.map(s => `<div class="ai-session ${s.id === state.aiSession ? 'on' : ''}" data-session-id="${esc(s.id)}">
      <div class="ai-session-title">${s.pinned ? '★ ' : ''}${esc(s.title)}${s.pendingApprovals ? ` <span class="badge warn">待审批 ${s.pendingApprovals}</span>` : ''}</div>
      <div class="ai-session-sub">${esc(s.lastMessage || '—')}</div>
      <div class="ai-session-actions">
        <button class="sec" data-s-pin="${esc(s.id)}" data-s-pinned="${s.pinned ? '1' : '0'}">${s.pinned ? '取消置顶' : '置顶'}</button>
        <button class="sec" data-s-archive="${esc(s.id)}" data-s-status="${esc(s.status)}">${s.status === 'archived' ? '恢复' : '归档'}</button>
        <button class="sec danger" data-s-del="${esc(s.id)}">删除</button>
      </div>
    </div>`).join('');
    $$('.ai-session', box).forEach(el => el.onclick = ev => {
      if (ev.target.tagName === 'BUTTON') return;
      state.aiSession = el.dataset.sessionId;
      loadSessionDetail(state.aiSession).then(loadSessions).catch(e => toast(e.message, true));
    });
    $$('[data-s-pin]', box).forEach(b => b.onclick = async ev => {
      ev.stopPropagation();
      try { await api('/core/ai/sessions/update', { method: 'POST', body: { id: b.dataset.sPin, pinned: b.dataset.sPinned !== '1' } }); await loadSessions(); }
      catch (e) { toast(e.message, true); }
    });
    $$('[data-s-archive]', box).forEach(b => b.onclick = async ev => {
      ev.stopPropagation();
      try { await api('/core/ai/sessions/update', { method: 'POST', body: { id: b.dataset.sArchive, status: b.dataset.sStatus === 'archived' ? 'active' : 'archived' } }); toast('已更新'); await loadSessions(); }
      catch (e) { toast(e.message, true); }
    });
    $$('[data-s-del]', box).forEach(b => b.onclick = async ev => {
      ev.stopPropagation();
      if (!(await uiConfirm('删除会话及其全部消息？', '删除会话'))) return;
      try {
        await api('/core/ai/sessions/delete', { method: 'POST', body: { id: b.dataset.sDel } });
        if (state.aiSession === b.dataset.sDel) { state.aiSession = ''; state.aiDetail = null; renderMessages(); $('#ai-session-title').value = ''; }
        await loadSessions(); await loadOverview();
      } catch (e) { toast(e.message, true); }
    });
  };

  const loadSessions = async () => {
    try {
      const q = ($('#ai-session-search').value || '').trim();
      const d = await api(`/core/ai/sessions?archived=${state.aiSessionsArchived ? '1' : '0'}${q ? '&q=' + encodeURIComponent(q) : ''}`);
      renderSessions(d.items || []);
    } catch (e) { $('#ai-sessions').textContent = e.message; }
  };

  const renderMessages = () => {
    const box = $('#ai-messages');
    const s = state.aiDetail;
    const msgCount = $('#ai-session-msg-count');
    if (!s) {
      if (msgCount) msgCount.textContent = '';
      box.innerHTML = '<div class="ai-welcome"><div class="ai-welcome-title">开始一段新对话</div><div class="muted">选择或新建会话，输入问题或点击下方快捷指令。助手可通过固定工具读取主机状态，写操作需批准后执行。</div></div>';
      return;
    }
    const messages = s.messages || [];
    if (msgCount) msgCount.textContent = `${messages.length} 条消息`;
    const wasAtBottom = box.scrollHeight - box.scrollTop - box.clientHeight < 120;
    let html = '';
    messages.forEach((m, mi) => {
      if (m.role === 'user') {
        html += `<div class="ai-msg user"><div class="ai-role">你</div><div class="ai-bubble">${esc(m.content)}</div></div>`;
      } else if (m.role === 'assistant') {
        if (m.content) html += `<div class="ai-msg assistant ${m.error ? 'error' : ''}"><div class="ai-msg-head"><span class="ai-role">AI 助手</span><button class="sec ai-copy" type="button" data-copy-msg="${mi}">复制</button></div><div class="ai-bubble">${esc(m.content)}</div></div>`;
        for (const tc of m.toolCalls || []) {
          html += `<div class="ai-msg assistant"><details class="ai-tool-details"><summary><b>调用工具</b> <code>${esc(tc.name)}</code></summary><pre>${esc(tc.arguments || '{}')}</pre></details></div>`;
        }
      } else if (m.role === 'tool') {
        const body = m.content && m.content.length > 4000 ? m.content.slice(0, 4000) + '\n…（预览已截断）' : (m.content || '');
        html += `<div class="ai-msg tool"><details class="ai-tool-details"><summary>工具结果 · <code>${esc(m.name || 'tool')}</code></summary><div class="ai-bubble">${esc(body)}</div></details></div>`;
      }
    });
    for (const a of s.approvals || []) {
      if (a.status !== 'pending') continue;
      html += `<div class="ai-approval"><b>等待审批：<code>${esc(a.name)}</code></b><pre>${esc(a.arguments || '{}')}</pre><div class="toolbar" style="margin-bottom:0"><button data-approve-call="${esc(a.callId)}" data-approve="1">批准执行</button><button class="sec danger" data-approve-call="${esc(a.callId)}" data-approve="0">拒绝</button></div></div>`;
    }
    box.innerHTML = html || '<div class="ai-welcome"><div class="ai-welcome-title">暂无消息</div><div class="muted">输入下方内容开始对话，或点击快捷指令。</div></div>';
    $$('[data-copy-msg]', box).forEach(b => b.onclick = () => {
      const m = messages[+b.dataset.copyMsg];
      if (m) copyToClipboard(m.content || '', '回复已复制');
    });
    $$('[data-approve-call]', box).forEach(b => b.onclick = async () => {
      b.disabled = true;
      try {
        const r = await api('/core/ai/approvals/action', { method: 'POST', body: { sessionId: s.id, callId: b.dataset.approveCall, approve: b.dataset.approve === '1' } });
        state.aiDetail = r.session;
        renderMessages();
        await loadSessions();
        loadOverview().catch(() => { });
      } catch (e) { toast(e.message, true); }
      finally { b.disabled = false; }
    });
    if (wasAtBottom || messages.length <= 1) box.scrollTop = box.scrollHeight;
  };

  const loadSessionDetail = async id => {
    if (!id) { state.aiDetail = null; renderMessages(); return; }
    try {
      const d = await api('/core/ai/sessions/detail?id=' + encodeURIComponent(id));
      state.aiDetail = d.session;
      const s = d.session;
      $('#ai-session-title').value = s.title || '';
      $('#ai-chat-approval').value = s.approvalMode || (state.aiSettings && state.aiSettings.approvalMode) || 'manual';
      const sel = $('#ai-chat-model');
      if (s.providerId && s.model && [...sel.options].some(o => o.value === `${s.providerId}/${s.model}`)) {
        sel.value = `${s.providerId}/${s.model}`;
      }
      renderMessages();
    } catch (e) { toast(e.message, true); }
  };

  const loadAll = async () => {
    await Promise.all([loadOverview(), loadProviders(), loadModels(), loadSessions()]);
    if (state.aiSession) await loadSessionDetail(state.aiSession);
    $('#ai-meta').textContent = `更新于 ${new Date().toLocaleTimeString()}`;
  };

  $('#ai-refresh').onclick = () => loadAll().catch(e => toast(e.message, true));
  $('#ai-provider-add').onclick = () => openProviderForm(null);
  $('#ai-pf-preset').onchange = () => {
    const p = AI_PRESETS[$('#ai-pf-preset').value];
    if (!p) return;
    $('#ai-pf-id').value = '';
    $('#ai-pf-name').value = p.name;
    $('#ai-pf-type').value = p.type;
    $('#ai-pf-url').value = p.baseUrl;
    $('#ai-pf-mode').value = p.apiMode || 'chat_completions';
    $('#ai-pf-local').checked = !!p.local;
    $('#ai-pf-enabled').checked = true;
    $('#ai-pf-key').value = '';
    $('#ai-pf-mode').disabled = p.type !== 'openai_compatible';
  };
  $('#ai-model-add').onclick = async () => {
    const providerId = $('#ai-model-provider').value;
    const id = $('#ai-model-id').value.trim();
    if (!providerId) { toast('请先添加模型服务', true); return; }
    if (!id) { toast('请输入模型 ID', true); return; }
    try {
      await api('/core/ai/models/create', { method: 'POST', body: { providerId, id, name: $('#ai-model-name').value.trim() } });
      toast('模型已添加');
      $('#ai-model-id').value = ''; $('#ai-model-name').value = '';
      await loadModels(); await loadOverview();
    } catch (e) { toast(e.message, true); }
  };
  $('#ai-pf-cancel').onclick = () => { $('#ai-provider-form').style.display = 'none'; };
  $('#ai-pf-key-toggle').onclick = () => {
    const inp = $('#ai-pf-key');
    const show = inp.type === 'password';
    inp.type = show ? 'text' : 'password';
    $('#ai-pf-key-toggle').textContent = show ? '隐藏' : '显示';
  };
  $('#ai-pf-type').onchange = () => { $('#ai-pf-mode').disabled = $('#ai-pf-type').value !== 'openai_compatible'; };
  $('#ai-pf-test').onclick = async () => {
    try {
      const payload = providerPayload();
      payload.address = location.origin;
      const r = await api('/core/ai/providers/test', { method: 'POST', body: payload });
      toast(`连接成功，发现 ${r.models} 个模型`);
    } catch (e) { toast(e.message, true); }
  };
  $('#ai-pf-save').onclick = async () => {
    const payload = providerPayload();
    payload.address = location.origin;
    try {
      let r;
      if (payload.id) r = await api('/core/ai/providers/update', { method: 'POST', body: payload });
      else r = await api('/core/ai/providers/create', { method: 'POST', body: payload });
      const id = (r.provider && r.provider.id) || payload.id;
      $('#ai-provider-form').style.display = 'none';
      toast('模型服务已保存，正在同步模型…');
      try {
        const s = await api('/core/ai/providers/sync', { method: 'POST', body: { id } });
        toast(`已同步 ${s.count} 个模型`);
      } catch (e) { toast('模型同步失败：' + e.message, true); }
      await loadProviders(); await loadModels(); await loadOverview();
    } catch (e) { toast(e.message, true); }
  };

  $('#ai-set-save').onclick = async () => {
    try {
      const r = await api('/core/ai/settings', { method: 'POST', body: {
        defaultModel: $('#ai-set-default').value,
        approvalMode: $('#ai-set-approval').value,
        systemPrompt: $('#ai-set-prompt').value,
        maxSteps: +$('#ai-set-steps').value || 8,
      } });
      state.aiSettings = r.settings;
      $('#ai-set-dirty').textContent = '';
      toast('AI 设置已保存');
      await loadModels();
    } catch (e) { toast(e.message, true); }
  };
  ['#ai-set-default', '#ai-set-approval', '#ai-set-prompt', '#ai-set-steps'].forEach(sel => {
    const el = $(sel); if (el) el.addEventListener('input', () => { $('#ai-set-dirty').textContent = '有未保存修改'; });
  });
  const updatePromptCount = () => {
    const el = $('#ai-set-prompt'), c = $('#ai-set-prompt-count');
    if (el && c) c.textContent = `${el.value.length} / 4000`;
  };
  $('#ai-set-prompt').addEventListener('input', updatePromptCount);
  $('#ai-set-prompt-preset').onclick = () => {
    $('#ai-set-prompt').value = '你是服务器运维助手。回答简洁、准确，优先使用提供的工具查询真实状态；执行写操作前先说明影响和风险，等待管理员审批。';
    $('#ai-set-prompt').dispatchEvent(new Event('input'));
  };
  $('#ai-set-prompt-clear').onclick = () => {
    $('#ai-set-prompt').value = '';
    $('#ai-set-prompt').dispatchEvent(new Event('input'));
  };

  $('#ai-archive-toggle').onclick = () => {
    state.aiSessionsArchived = !state.aiSessionsArchived;
    $('#ai-archive-toggle').textContent = state.aiSessionsArchived ? '返回活跃' : '归档';
    $('#ai-new-session').style.display = state.aiSessionsArchived ? 'none' : '';
    loadSessions();
  };
  $('#ai-session-search').oninput = () => loadSessions();
  if ($('#ai-model-search')) $('#ai-model-search').oninput = () => renderModels();
  $$('[data-prompt]').forEach(b => b.onclick = () => {
    const input = $('#ai-input');
    input.value = b.dataset.prompt || '';
    input.focus();
    input.dispatchEvent(new Event('input'));
  });
  const autoGrowAi = () => {
    const el = $('#ai-input');
    if (!el) return;
    el.style.height = 'auto';
    el.style.height = Math.min(180, Math.max(60, el.scrollHeight)) + 'px';
  };
  $('#ai-input').addEventListener('input', autoGrowAi);
  $('#ai-new-session').onclick = async () => {
    try {
      const sel = $('#ai-chat-model').value;
      const body = {};
      if (sel && sel.includes('/')) { const [pid, mid] = sel.split('/'); body.providerId = pid; body.model = mid; }
      const r = await api('/core/ai/sessions/create', { method: 'POST', body });
      state.aiSession = r.session.id;
      state.aiDetail = r.session;
      await loadSessions(); await loadSessionDetail(state.aiSession);
      $('#ai-input').focus();
    } catch (e) { toast(e.message, true); }
  };
  $('#ai-session-rename').onclick = async () => {
    if (!state.aiSession) { toast('请先选择会话', true); return; }
    try { await api('/core/ai/sessions/update', { method: 'POST', body: { id: state.aiSession, title: $('#ai-session-title').value.trim() } }); toast('标题已更新'); await loadSessions(); await loadSessionDetail(state.aiSession); }
    catch (e) { toast(e.message, true); }
  };
  $('#ai-session-pin').onclick = async () => {
    if (!state.aiDetail) { toast('请先选择会话', true); return; }
    try { await api('/core/ai/sessions/update', { method: 'POST', body: { id: state.aiDetail.id, pinned: !state.aiDetail.pinned } }); toast(state.aiDetail.pinned ? '已取消置顶' : '已置顶'); await loadSessions(); await loadSessionDetail(state.aiDetail.id); }
    catch (e) { toast(e.message, true); }
  };
  const applySessionModel = async () => {
    if (!state.aiSession) return;
    const sel = $('#ai-chat-model').value;
    const body = { id: state.aiSession, approvalMode: $('#ai-chat-approval').value };
    if (sel && sel.includes('/')) { const [pid, mid] = sel.split('/'); body.providerId = pid; body.model = mid; }
    try { await api('/core/ai/sessions/update', { method: 'POST', body }); if (state.aiDetail) { state.aiDetail.approvalMode = body.approvalMode; } }
    catch (e) { toast(e.message, true); }
  };
  $('#ai-chat-model').onchange = applySessionModel;
  $('#ai-chat-approval').onchange = applySessionModel;

  let aiAbort = null;
  const sendMessage = async () => {
    if (aiAbort) { aiAbort.abort(); return; }
    const input = $('#ai-input');
    const text = input.value.trim();
    if (!text) return;
    const btn = $('#ai-send');
    const box = $('#ai-messages');
    const body = { sessionId: state.aiSession || '', message: text, approvalMode: $('#ai-chat-approval').value || 'manual' };
    const sel = $('#ai-chat-model').value;
    if (sel && sel.includes('/')) { const [pid, mid] = sel.split('/'); body.providerId = pid; body.model = mid; }
    // Optimistically show user message and live assistant area.
    if (!state.aiDetail || state.aiDetail.id !== state.aiSession) { box.innerHTML = ''; }
    const uEl = document.createElement('div');
    uEl.className = 'ai-msg user';
    const uB = document.createElement('div'); uB.className = 'ai-bubble'; uB.textContent = text; uEl.appendChild(uB);
    box.appendChild(uEl);
    const live = document.createElement('div');
    live.className = 'ai-msg assistant';
    const liveBubble = document.createElement('div'); liveBubble.className = 'ai-bubble';
    const liveTools = document.createElement('div');
    const liveStatus = document.createElement('div'); liveStatus.className = 'ai-live-status muted';
    live.append(liveBubble, liveTools, liveStatus);
    box.appendChild(live);
    box.scrollTop = box.scrollHeight;
    const scroll = () => { if (box.scrollHeight - box.scrollTop - box.clientHeight < 120) box.scrollTop = box.scrollHeight; };
    const showStatus = t => { liveStatus.textContent = t || ''; scroll(); };
    let gotFinal = false;
    aiAbort = new AbortController();
    btn.textContent = '停止'; btn.disabled = false;
    input.value = '';
    input.style.height = '';
    try {
      const res = await fetch('/api/v2/core/ai/chat/stream', {
        method: 'POST', credentials: 'same-origin', signal: aiAbort.signal,
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': state.csrf },
        body: JSON.stringify(body),
      });
      if (!res.ok || !res.body) {
        let msg = '请求失败'; try { const e = await res.json(); msg = e.message || msg; } catch (x) { }
        throw new Error(msg);
      }
      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      let buf = '';
      const handleEvent = (evName, data) => {
        if (evName === 'status') { showStatus(data.phase === 'thinking' ? '思考中…' : '处理中…'); }
        else if (evName === 'retry') { showStatus(`模型传输失败，正在重试（第 ${data.attempt} 次）：${data.error || ''}`); }
        else if (evName === 'delta') { liveBubble.textContent += data.text || ''; scroll(); }
        else if (evName === 'message') { if (!liveBubble.textContent && data.content) liveBubble.textContent = data.content; showStatus(''); }
        else if (evName === 'tool_call') {
          const d = document.createElement('div'); d.className = 'ai-tool-call';
          const b = document.createElement('b'); b.textContent = '调用工具 '; const c = document.createElement('code'); c.textContent = data.name || '';
          const pre = document.createElement('pre'); pre.textContent = data.arguments || '{}';
          d.append(b, c, pre); liveTools.appendChild(d); showStatus(data.write ? '等待审批：' + (data.name || '') : '执行工具：' + (data.name || '')); scroll();
        } else if (evName === 'tool_result') {
          const d = document.createElement('div'); d.className = 'ai-msg tool';
          const head = document.createElement('div'); head.className = 'ai-tool-call'; head.textContent = '工具结果 · ' + (data.name || 'tool') + (data.status === 'error' ? '（失败）' : '');
          const bub = document.createElement('div'); bub.className = 'ai-bubble'; bub.textContent = data.content || '';
          d.append(head, bub); liveTools.appendChild(d); showStatus(''); scroll();
        } else if (evName === 'approval') { showStatus('等待管理员审批：' + (data.name || '')); }
        else if (evName === 'error') { toast(data.message || 'AI 请求失败', true); }
        else if (evName === 'cancelled') { toast('已停止生成'); }
        else if (evName === 'done') {
          gotFinal = true;
          const session = data.session;
          if (session && session.id) {
            state.aiSession = session.id;
            state.aiDetail = session;
            $('#ai-session-title').value = session.title || '';
            renderMessages();
            loadSessions().catch(() => { });
            loadOverview().catch(() => { });
                      }
        }
      };
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        buf += decoder.decode(value, { stream: true });
        let idx;
        while ((idx = buf.indexOf('\n\n')) >= 0) {
          const block = buf.slice(0, idx);
          buf = buf.slice(idx + 2);
          let evName = 'message', dataStr = '';
          for (const line of block.split('\n')) {
            if (line.startsWith('event: ')) evName = line.slice(7).trim();
            else if (line.startsWith('data: ')) dataStr += line.slice(6);
          }
          if (!dataStr) continue;
          let data = {};
          try { data = JSON.parse(dataStr); } catch (x) { continue; }
          handleEvent(evName, data);
        }
      }
      if (!gotFinal && state.aiSession) await loadSessionDetail(state.aiSession).catch(() => { });
    } catch (e) {
      if (e && e.name === 'AbortError') {
        toast('已停止生成');
        if (state.aiSession) await loadSessionDetail(state.aiSession).catch(() => { });
      } else {
        toast((e && e.message) || '请求失败', true);
        if (state.aiSession) await loadSessionDetail(state.aiSession).catch(() => { });
      }
    } finally {
      aiAbort = null;
      btn.disabled = false;
      btn.textContent = '发送';
    }
  };
  $('#ai-send').onclick = () => sendMessage();
  $('#ai-input').onkeydown = ev => {
    if (ev.key === 'Enter' && !ev.shiftKey) { ev.preventDefault(); sendMessage(); }
  };

  await loadAll().catch(e => toast(e.message, true));
};


/* --- 桌面模式 ------------------------------------------------------------ */
views.desktop = async () => {
  const dock = [
    ['files', '文件管理', 'folder'], ['terminal', '终端', 'terminal'], ['containers', 'Docker', 'box'],
    ['websites', '网站', 'globe'], ['databases', '数据库', 'database'], ['cron', '计划任务', 'clock'],
    ['backups', '备份', 'archive'], ['system', '系统', 'server'], ['kvm', '虚拟机', 'grid'],
    ['ai', 'AI 助手', 'spark'], ['cluster', '集群', 'cluster'], ['settings', '设置', 'sliders'],
  ];
  main().innerHTML = `
    <div class="kp-desktop" id="kp-desktop">
      <div class="kp-dock">
        ${dock.map(([v, label, ic]) => `<button class="kp-dock-item" data-kp-go="${v}" title="${label}">${icon(ic)}<span>${label}</span></button>`).join('')}
      </div>
      <div class="kp-desk-title">CPanel · 桌面模式</div>
      <div class="kp-widgets">
        <div class="kp-widget kp-clock">
          <div class="kp-time" id="kpd-time">--:--:--</div>
          <div class="kp-date" id="kpd-date"></div>
          <div class="kp-host" id="kpd-host">加载中…</div>
        </div>
        <div class="kp-widget">
          <div class="kp-w-title">系统信息</div>
          <div id="kpd-sysinfo" class="kp-lines">加载中…</div>
        </div>
        <div class="kp-widget">
          <div class="kp-w-title">资源监控</div>
          <div id="kpd-res" class="kp-res">
            <div class="kp-bar-row"><span>CPU</span><div class="kp-bar"><i id="kpd-cpu-bar"></i></div><b id="kpd-cpu">0%</b></div>
            <div class="kp-bar-row"><span>内存</span><div class="kp-bar"><i id="kpd-mem-bar"></i></div><b id="kpd-mem">0%</b></div>
            <div class="kp-bar-row"><span>磁盘</span><div class="kp-bar"><i id="kpd-disk-bar"></i></div><b id="kpd-disk">0%</b></div>
          </div>
          <div class="kp-kv"><span>负载</span><b id="kpd-load">-</b></div>
          <div class="kp-kv"><span>运行时间</span><b id="kpd-uptime">-</b></div>
          <div class="kp-kv"><span>网络</span><b id="kpd-net">-</b></div>
        </div>
      </div>
    </div>`;
  const tickClock = () => {
    const d = new Date();
    const z = n => String(n).padStart(2, '0');
    const timeEl = document.getElementById('kpd-time');
    if (!timeEl) return;
    timeEl.textContent = `${z(d.getHours())}:${z(d.getMinutes())}:${z(d.getSeconds())}`;
    const weeks = ['星期日','星期一','星期二','星期三','星期四','星期五','星期六'];
    document.getElementById('kpd-date').textContent = `${d.getFullYear()}-${z(d.getMonth()+1)}-${z(d.getDate())} ${weeks[d.getDay()]}`;
  };
  const refresh = async () => {
    try {
      const h = await api('/hosts/monitor');
      if (!document.getElementById('kp-desktop')) return;
      const memPct = h.memTotal ? h.memUsed / h.memTotal * 100 : 0;
      const diskPct = h.diskTotal ? h.diskUsed / h.diskTotal * 100 : 0;
      document.getElementById('kpd-cpu-bar').style.width = Math.min(100, h.cpuPercent).toFixed(1) + '%';
      document.getElementById('kpd-mem-bar').style.width = Math.min(100, memPct).toFixed(1) + '%';
      document.getElementById('kpd-disk-bar').style.width = Math.min(100, diskPct).toFixed(1) + '%';
      document.getElementById('kpd-cpu').textContent = h.cpuPercent.toFixed(1) + '%';
      document.getElementById('kpd-mem').textContent = memPct.toFixed(1) + '%';
      document.getElementById('kpd-disk').textContent = diskPct.toFixed(1) + '%';
      document.getElementById('kpd-load').textContent = `${h.load1.toFixed(2)} / ${h.load5.toFixed(2)} / ${h.load15.toFixed(2)}`;
      document.getElementById('kpd-uptime').textContent = fmtUptime(h.uptimeSec);
      document.getElementById('kpd-net').textContent = `↓ ${fmtBytes(h.netRxBytes)}  ↑ ${fmtBytes(h.netTxBytes)}`;
      document.getElementById('kpd-host').textContent = `${h.hostname} · ${h.os}`;
      document.getElementById('kpd-sysinfo').innerHTML = `
        <div class="kp-kv"><span>主机名</span><b>${esc(h.hostname)}</b></div>
        <div class="kp-kv"><span>系统</span><b>${esc(h.os)}</b></div>
        <div class="kp-kv"><span>内核</span><b>${esc(h.kernel)}</b></div>
        <div class="kp-kv"><span>架构</span><b>${esc(h.arch)} · ${h.cpuCores} 核</b></div>
        <div class="kp-kv"><span>面板版本</span><b>${esc(h.panelVersion)}</b></div>`;
      if ($('#kpd-date')) document.querySelector('.kp-host').textContent = `${h.hostname} · ${h.os}`;
    } catch (e) {}
  };
  $$('[data-kp-go]').forEach(b => b.onclick = () => go(b.dataset.kpGo));
  tickClock();
  await refresh();
  state.timer = setInterval(() => { if (!document.hidden) { tickClock(); refresh(); } }, 2000);
};

views.dashboard = async () => {
  main().innerHTML = `
    <div class="cards" id="dash-cards"><div class="card muted">加载中…</div></div>
    <div class="card"><h2>主机信息</h2><div class="toolbar" style="margin-bottom:8px"><button class="sec" id="dash-refresh">刷新</button><span class="muted" id="dash-updated"></span></div><div id="dash-info" class="muted">加载中…</div></div>`;
  const refresh = async () => {
    try {
      const h = await api('/hosts/monitor');
      const memPct = h.memTotal ? h.memUsed / h.memTotal * 100 : 0;
      const diskPct = h.diskTotal ? h.diskUsed / h.diskTotal * 100 : 0;
      const tiles = [
        ['CPU', h.cpuPercent.toFixed(1) + '%', `${h.cpuCores} 核`, h.cpuPercent > 90 ? 'bad' : h.cpuPercent > 75 ? 'warn' : ''],
        ['内存', fmtBytes(h.memUsed), `共 ${fmtBytes(h.memTotal)} (${memPct.toFixed(1)}%)`, memPct > 90 ? 'bad' : memPct > 75 ? 'warn' : ''],
        ['磁盘', fmtBytes(h.diskUsed), `共 ${fmtBytes(h.diskTotal)} (${diskPct.toFixed(1)}%)`, diskPct > 90 ? 'bad' : diskPct > 80 ? 'warn' : ''],
        ['负载', `${h.load1.toFixed(2)}`, `5m ${h.load5.toFixed(2)} · 15m ${h.load15.toFixed(2)}`, ''],
        ['运行时间', fmtUptime(h.uptimeSec), '', ''],
        ['网络', fmtBytes(h.netRxBytes) + ' ↓', fmtBytes(h.netTxBytes) + ' ↑ 发送', ''],
      ];
      $('#dash-cards').innerHTML = tiles.map(([l, v, s, tone]) =>
        `<div class="stat ${tone}"><div class="l">${l}</div><div class="v">${esc(v)}</div><div class="s">${esc(s)}</div></div>`).join('');
      $('#dash-info').innerHTML = `<table>
        <tr><th style="width:120px">主机名</th><td>${esc(h.hostname)}</td></tr>
        <tr><th>系统</th><td>${esc(h.os)}</td></tr>
        <tr><th>内核</th><td>${esc(h.kernel)} (${esc(h.arch)})</td></tr>
        <tr><th>面板版本</th><td>${esc(h.panelVersion)}</td></tr></table>`;
      if ($('#dash-updated')) $('#dash-updated').textContent = '更新于 ' + new Date().toLocaleTimeString();
    } catch (e) {
      $('#dash-cards').innerHTML = `<div class="card"><div class="note err">${esc(e.message)}</div></div>`;
    }
  };
  if ($('#dash-refresh')) $('#dash-refresh').onclick = () => refresh();
  state.refreshOnVisible = () => refresh();
  await refresh();
  state.timer = setInterval(() => { if (!document.hidden) refresh(); }, 3000);
};

/* --- system: processes, listening ports / firewall, services --- */

/* --- virtualization: KVM (virsh) and LXC (lxc-*) --- */

function drawVmChart(canvasId, series, opts = {}) {
  const canvas = document.getElementById(canvasId);
  if (!canvas) return;
  const dpr = window.devicePixelRatio || 1;
  const cssW = canvas.clientWidth || 320;
  const cssH = 150;
  if (canvas.width !== Math.round(cssW * dpr) || canvas.height !== Math.round(cssH * dpr)) {
    canvas.width = Math.round(cssW * dpr);
    canvas.height = Math.round(cssH * dpr);
  }
  const ctx = canvas.getContext('2d');
  if (!ctx) return;
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  ctx.clearRect(0, 0, cssW, cssH);
  const pad = { l: 48, r: 10, t: 10, b: 16 };
  const w = cssW - pad.l - pad.r;
  const h = cssH - pad.t - pad.b;
  let maxV = opts.maxY || 0;
  series.forEach(s => (s.values || []).forEach(v => { if (v > maxV) maxV = v; }));
  if (!maxV || maxV <= 0) maxV = opts.maxY || 1;
  if (!opts.maxY) maxV *= 1.15;
  const fmt = opts.fmt || (v => String(Math.round(v)));
  ctx.font = '10px sans-serif';
  ctx.textAlign = 'right';
  ctx.textBaseline = 'middle';
  ctx.strokeStyle = 'rgba(128,128,128,.25)';
  ctx.lineWidth = 1;
  for (let i = 0; i <= 4; i++) {
    const y = pad.t + h * i / 4;
    ctx.beginPath(); ctx.moveTo(pad.l, y); ctx.lineTo(pad.l + w, y); ctx.stroke();
    ctx.fillStyle = '#8b93a3';
    ctx.fillText(fmt(maxV * (1 - i / 4)), pad.l - 5, y);
  }
  const n = Math.max(1, ...series.map(s => (s.values || []).length));
  series.forEach(s => {
    const vals = s.values || [];
    if (!vals.length) return;
    ctx.strokeStyle = s.color;
    ctx.lineWidth = 1.8;
    ctx.beginPath();
    vals.forEach((val, i) => {
      const x = pad.l + (n === 1 ? w : w * i / (n - 1));
      const y = pad.t + h - Math.min(1, Math.max(0, val / maxV)) * h;
      if (i === 0) ctx.moveTo(x, y); else ctx.lineTo(x, y);
    });
    ctx.stroke();
    if (opts.fill !== false && vals.length > 1) {
      ctx.globalAlpha = 0.12;
      ctx.fillStyle = s.color;
      ctx.lineTo(pad.l + w, pad.t + h);
      ctx.lineTo(pad.l, pad.t + h);
      ctx.closePath();
      ctx.fill();
      ctx.globalAlpha = 1;
    }
  });
}

function openVmMonitor(name) {
  const old = document.getElementById('vm-monitor-modal');
  if (old) old.remove();
  const el = document.createElement('div');
  el.id = 'vm-monitor-modal';
  el.className = 'vm-monitor-modal';
  el.innerHTML = `<div class="vm-monitor-mask"></div>
    <div class="vm-monitor-box">
      <div class="vm-monitor-head">
        <div>
          <div class="vm-title">${esc(name)} <span id="vm-mon-state" class="badge">加载中…</span></div>
          <div class="muted" id="vm-mon-sub">正在连接 libvirt 获取监控数据…</div>
        </div>
        <div class="toolbar" style="margin:0">
          <button class="sec" id="vm-mon-pause" type="button">暂停轮询</button>
          <button class="sec" id="vm-mon-refresh" type="button">立即刷新</button>
          <button class="sec" id="vm-mon-close" type="button">关闭</button>
        </div>
      </div>
      <div class="cards vm-mon-cards" id="vm-mon-cards"></div>
      <div class="vm-mon-charts">
        <div class="vm-mon-chart">
          <div class="vm-mon-chart-title">CPU / 内存使用率</div>
          <canvas id="vm-chart-cpu"></canvas>
          <div class="vm-legend"><span class="dot cpu"></span>CPU <b id="vm-leg-cpu">0%</b><span class="dot mem"></span>内存 <b id="vm-leg-mem">0%</b></div>
        </div>
        <div class="vm-mon-chart">
          <div class="vm-mon-chart-title">网络流量</div>
          <canvas id="vm-chart-net"></canvas>
          <div class="vm-legend"><span class="dot rx"></span>接收 <b id="vm-leg-rx">0 B/s</b><span class="dot tx"></span>发送 <b id="vm-leg-tx">0 B/s</b></div>
        </div>
        <div class="vm-mon-chart">
          <div class="vm-mon-chart-title">磁盘 I/O</div>
          <canvas id="vm-chart-disk"></canvas>
          <div class="vm-legend"><span class="dot rd"></span>读取 <b id="vm-leg-rd">0 B/s</b><span class="dot wr"></span>写入 <b id="vm-leg-wr">0 B/s</b></div>
        </div>
      </div>
      <div class="vm-mon-details" id="vm-mon-details"></div>
    </div>`;
  document.body.appendChild(el);
  const hist = { cpu: [], mem: [], rx: [], tx: [], rd: [], wr: [] };
  const MAX = 30;
  let last = null;
  let paused = false;
  let timer = null;
  let quickTimer = null;
  const rate = v => fmtBytes(Math.max(0, Math.round(v || 0))) + '/s';
  const sum = (arr, key) => (arr || []).reduce((acc, x) => acc + (Number(x[key]) || 0), 0);
  const push = (arr, v) => { arr.push(v); if (arr.length > MAX) arr.shift(); };
  const close = () => {
    if (timer) clearInterval(timer);
    if (quickTimer) clearTimeout(quickTimer);
    document.removeEventListener('keydown', onKey);
    el.remove();
  };
  const onKey = ev => { if (ev.key === 'Escape') close(); };
  document.addEventListener('keydown', onKey);
  el.querySelector('.vm-monitor-mask').onclick = close;
  el.querySelector('#vm-mon-close').onclick = close;
  el.querySelector('#vm-mon-pause').onclick = () => {
    paused = !paused;
    el.querySelector('#vm-mon-pause').textContent = paused ? '继续轮询' : '暂停轮询';
    if (!paused) tick();
  };
  el.querySelector('#vm-mon-refresh').onclick = () => tick();
  const updateView = (snap, cpuPct, memPct, rxRate, txRate, rdRate, wrRate) => {
    const state = String(snap.state || 'unknown');
    const stateEl = document.getElementById('vm-mon-state');
    stateEl.textContent = state;
    stateEl.className = 'badge ' + (state === 'running' ? 'ok' : (state === 'paused' || state === 'blocked' ? 'warn' : ''));
    const maxMem = snap.memoryMaximum || 0;
    const curMem = snap.memoryCurrent || 0;
    const tiles = [
      ['CPU 使用率', cpuPct.toFixed(1) + '%', `${snap.vcpus || 1} vCPU`, cpuPct > 90 ? 'bad' : (cpuPct > 75 ? 'warn' : '')],
      ['内存使用率', memPct.toFixed(1) + '%', `${fmtBytes(curMem)} / ${fmtBytes(maxMem)}`, memPct > 90 ? 'bad' : (memPct > 75 ? 'warn' : '')],
      ['网络速率', rate(rxRate) + ' ↓', rate(txRate) + ' ↑', ''],
      ['磁盘 I/O', rate(rdRate) + ' 读', rate(wrRate) + ' 写', ''],
    ];
    document.getElementById('vm-mon-cards').innerHTML = tiles.map(([l, v, s, tone]) => `<div class="stat ${tone}"><div class="l">${l}</div><div class="v">${esc(v)}</div><div class="s">${esc(s)}</div></div>`).join('');
    document.getElementById('vm-leg-cpu').textContent = cpuPct.toFixed(1) + '%';
    document.getElementById('vm-leg-mem').textContent = memPct.toFixed(1) + '%';
    document.getElementById('vm-leg-rx').textContent = rate(rxRate);
    document.getElementById('vm-leg-tx').textContent = rate(txRate);
    document.getElementById('vm-leg-rd').textContent = rate(rdRate);
    document.getElementById('vm-leg-wr').textContent = rate(wrRate);
    document.getElementById('vm-mon-sub').textContent = `最后更新 ${new Date().toLocaleTimeString()} · 每 2 秒刷新`;
    drawVmChart('vm-chart-cpu', [{ values: hist.cpu, color: '#f59e0b' }, { values: hist.mem, color: '#3b82f6' }], { maxY: 100, fmt: v => Math.round(v) + '%' });
    drawVmChart('vm-chart-net', [{ values: hist.rx, color: '#10b981' }, { values: hist.tx, color: '#8b5cf6' }], { fmt: v => fmtBytes(v) + '/s' });
    drawVmChart('vm-chart-disk', [{ values: hist.rd, color: '#f97316' }, { values: hist.wr, color: '#ef4444' }], { fmt: v => fmtBytes(v) + '/s' });
    const disks = snap.disks || [];
    const nets = snap.nets || [];
    const diskRows = disks.map(d => `<tr><td>${esc(d.name || '—')}</td><td>${fmtBytes(d.capacity || 0)}</td><td>${fmtBytes(d.allocation || 0)}</td><td>${fmtBytes(d.readBytes || 0)}</td><td>${fmtBytes(d.writeBytes || 0)}</td></tr>`).join('') || '<tr><td class="muted" colspan="5">无磁盘数据</td></tr>';
    const netRows = nets.map(n => `<tr><td>${esc(n.name || '—')}</td><td>${fmtBytes(n.rxBytes || 0)} / ${n.rxPkts || 0}</td><td>${fmtBytes(n.txBytes || 0)} / ${n.txPkts || 0}</td></tr>`).join('') || '<tr><td class="muted" colspan="3">无网卡数据</td></tr>';
    const cpuSec = ((snap.cpuTime || 0) / 1e9).toFixed(1);
    document.getElementById('vm-mon-details').innerHTML = `
      <div class="card">
        <h2>虚拟机信息</h2>
        <table class="vm-detail-table">
          <tr><th>状态</th><td>${esc(state)}</td></tr>
          <tr><th>vCPU</th><td>${esc(String(snap.vcpus || 1))}</td></tr>
          <tr><th>内存</th><td>${fmtBytes(curMem)} / ${fmtBytes(maxMem)}${snap.memoryAvailable ? '（可用 ' + fmtBytes(snap.memoryAvailable) + '）' : ''}</td></tr>
          <tr><th>累计 CPU 时间</th><td>${cpuSec} 秒</td></tr>
          <tr><th>磁盘数量</th><td>${disks.length}</td></tr>
          <tr><th>网卡数量</th><td>${nets.length}</td></tr>
        </table>
      </div>
      <div class="card">
        <h2>磁盘 / 网络累计</h2>
        <div class="table-wrap"><table><thead><tr><th>磁盘</th><th>容量</th><th>分配</th><th>读取总量</th><th>写入总量</th></tr></thead><tbody>${diskRows}</tbody></table></div>
        <div class="table-wrap" style="margin-top:10px"><table><thead><tr><th>网卡</th><th>接收 / 包</th><th>发送 / 包</th></tr></thead><tbody>${netRows}</tbody></table></div>
      </div>`;
  };
  const tick = async () => {
    if (paused) return;
    try {
      const snap = await api('/kvm/monitor?name=' + encodeURIComponent(name));
      if (!document.getElementById('vm-monitor-modal')) return;
      const now = performance.now() / 1000;
      const rx = sum(snap.nets, 'rxBytes');
      const tx = sum(snap.nets, 'txBytes');
      const rd = sum(snap.disks, 'readBytes');
      const wr = sum(snap.disks, 'writeBytes');
      let cpuPct = hist.cpu.length ? hist.cpu[hist.cpu.length - 1] : 0;
      let rxRate = 0, txRate = 0, rdRate = 0, wrRate = 0;
      if (last) {
        const dt = Math.max(0.1, now - last.t);
        const dCpu = Math.max(0, (snap.cpuTime || 0) - last.cpuTime);
        cpuPct = Math.min(100, Math.max(0, dCpu / (dt * 1e9) * 100 / Math.max(1, snap.vcpus || 1)));
        rxRate = Math.max(0, rx - last.rx) / dt;
        txRate = Math.max(0, tx - last.tx) / dt;
        rdRate = Math.max(0, rd - last.rd) / dt;
        wrRate = Math.max(0, wr - last.wr) / dt;
      }
      last = { t: now, cpuTime: snap.cpuTime || 0, rx, tx, rd, wr };
      const memPct = snap.memoryMaximum > 0 ? Math.min(100, (snap.memoryCurrent || 0) / snap.memoryMaximum * 100) : 0;
      push(hist.cpu, cpuPct); push(hist.mem, memPct);
      push(hist.rx, rxRate); push(hist.tx, txRate);
      push(hist.rd, rdRate); push(hist.wr, wrRate);
      updateView(snap, cpuPct, memPct, rxRate, txRate, rdRate, wrRate);
    } catch (e) {
      const sub = document.getElementById('vm-mon-sub');
      if (sub) sub.textContent = '获取监控数据失败：' + e.message;
    }
  };
  tick();
  quickTimer = setTimeout(tick, 700);
  timer = setInterval(tick, 2000);
}

views.kvm = async () => {
  let snapVM = '';
  let isos = [];
  const load = async () => {
    const [d, ov, isosRes] = await Promise.all([api('/kvm'), api('/virt/overview'), api('/kvm/isos')]);
    isos = (isosRes && isosRes.items) || [];
    const rows = (d.items || []).map(v => `
      <tr data-vname="${esc((v.name || '').toLowerCase())}">
        <td>${esc(v.id || '—')}</td>
        <td>${esc(v.name)}</td>
        <td><span class="badge ${String(v.state || '').includes('running') ? 'ok' : (String(v.state || '').includes('pause') ? 'warn' : '')}">${esc(v.state || '')}</span></td>
        <td class="muted">${v.cpus || '—'}</td>
        <td class="muted">${v.memory ? fmtBytes(v.memory) : '—'}</td>
        <td>${v.autostart ? '<span class="badge ok">是</span>' : '<span class="muted">否</span>'}</td>
        <td class="act">
          <button class="sec" data-kvm-act="start" data-name="${esc(v.name)}">启动</button>
          <button class="sec" data-kvm-act="shutdown" data-name="${esc(v.name)}">关机</button>
          <button class="sec danger" data-kvm-act="destroy" data-name="${esc(v.name)}">强制停止</button>
          <button class="sec" data-kvm-act="reboot" data-name="${esc(v.name)}">重启</button>
          <button class="sec" data-kvm-act="suspend" data-name="${esc(v.name)}">暂停</button>
          <button class="sec" data-kvm-act="resume" data-name="${esc(v.name)}">恢复</button>
          <button class="sec" data-kvm-act="${v.autostart ? 'autostart-disable' : 'autostart-enable'}" data-name="${esc(v.name)}">${v.autostart ? '取消自启' : '开机自启'}</button>
          <button class="sec" data-kvm-monitor="${esc(v.name)}">监控</button>
          <button class="sec" data-kvm-snap="${esc(v.name)}">快照</button>
          <button class="sec" data-kvm-config="${esc(v.name)}">配置</button>
          <button class="sec danger" data-kvm-act="delete" data-name="${esc(v.name)}">删除定义</button>
        </td>
      </tr>`).join('') || '<tr><td class="muted" colspan="7">暂无虚拟机</td></tr>';
    const k = (ov && ov.kvm) || {}, l = (ov && ov.lxc) || {};
    const kvmTiles = [
      ['KVM 运行 / 总数', `${k.running || 0} / ${k.total || 0}`, (k.installed ? 'libvirt 已连接' : 'virsh 未安装'), (k.running || 0) > 0 ? '' : ''],
      ['LXC 运行 / 总数', `${l.running || 0} / ${l.total || 0}`, l.frozen ? `冻结 ${l.frozen}` : (l.installed ? 'LXC 已连接' : 'LXC 未安装'), ''],
      ['已分配 vCPU', String(k.vcpus || 0), '所有 KVM 虚拟机', ''],
      ['已分配内存', k.memory ? fmtBytes(k.memory) : '0 B', '所有 KVM 虚拟机', ''],
    ];
    main().innerHTML = `
      <div class="card">
        <h2>虚拟化管理 <span class="badge ${d.installed ? 'ok' : 'warn'}">${d.installed ? 'libvirt 可用' : '未安装'}</span>${d.installed ? '' : ' <button class="sec" id="kvm-install-deps" type="button">一键安装 KVM 依赖</button>'}</h2>
        <div class="toolbar">
          <button id="kvm-create-toggle">新建虚拟机</button>
          <input id="kvm-search" class="grow" placeholder="搜索虚拟机名称…">
          <button class="sec" id="kvm-refresh">刷新</button>
        </div>
        <div class="note">${esc(d.reason || 'Proxmox 风格资源视图：新建虚拟机（qcow2 磁盘 + libvirt XML 定义 + 可选 ISO）、启停、快照与配置查看；删除定义不会自动删除磁盘')}</div>
      </div>
      <div class="cards" id="virt-summary">${kvmTiles.map(([t, v, s]) => `<div class="stat"><div class="l">${t}</div><div class="v">${esc(v)}</div><div class="s">${esc(s)}</div></div>`).join('')}</div>
      <div class="card" id="kvm-create-card" style="display:none">
        <h2>新建 KVM 虚拟机</h2>
        <div class="grid2">
          <label class="field">名称（字母/数字/._-）<input id="kvm-new-name" maxlength="64" placeholder="web-01"></label>
          <label class="field">vCPU<input id="kvm-new-vcpus" type="number" min="1" max="64" value="2"></label>
          <label class="field">内存（MB）<input id="kvm-new-mem" type="number" min="64" max="1048576" value="2048"></label>
          <label class="field">磁盘（GB）<input id="kvm-new-disk" type="number" min="1" max="2048" value="20"></label>
          <label class="field">ISO（可选）<select id="kvm-new-iso"><option value="">不使用 ISO</option>${isos.map(i => `<option value="${esc(i.path)}">${esc(i.name)} (${fmtBytes(i.size)})</option>`).join('')}</select></label>
          <label class="field">网络名称<input id="kvm-new-net" value="default" maxlength="64"></label>
        </div>
        <div class="toolbar" style="margin-bottom:0"><button id="kvm-create-submit">创建并定义</button><button class="sec" id="kvm-create-cancel">取消</button><span class="muted">ISO 可放入数据目录 kvm/isos 或 /var/lib/libvirt/images</span></div>
      </div>
      <div class="card"><h2>虚拟机列表 <span class="badge">${(d.items || []).length}</span></h2>
        <div class="table-wrap"><table><thead><tr><th>ID</th><th>名称</th><th>状态</th><th>vCPU</th><th>内存</th><th>自启</th><th></th></tr></thead><tbody id="kvm-rows">${rows}</tbody></table></div>
      </div>
      <div class="card" id="kvm-snap-card" style="display:none">
        <h2>快照 · <span id="kvm-snap-vm"></span></h2>
        <div class="toolbar"><button id="kvm-snap-create">创建快照</button><button class="sec" id="kvm-snap-close">关闭</button></div>
        <div id="kvm-snap-list" class="muted"></div>
      </div>`;
    $('#kvm-refresh').onclick = () => load().catch(e => toast(e.message, true));
    const search = $('#kvm-search');
    if (search) search.oninput = () => {
      const q = search.value.trim().toLowerCase();
      $$('#kvm-rows tr').forEach(tr => { tr.style.display = !q || (tr.dataset.vname || '').includes(q) ? '' : 'none'; });
    };
    const card = $('#kvm-create-card');
    const kvmCreateBtn = $('#kvm-create-toggle');
    if (kvmCreateBtn) kvmCreateBtn.onclick = () => { card.style.display = card.style.display === 'none' ? 'block' : 'none'; if (card.style.display === 'block') card.scrollIntoView({ behavior: 'smooth', block: 'nearest' }); };
    const kvmDepBtn = $('#kvm-install-deps');
    if (kvmDepBtn) kvmDepBtn.onclick = () => installDependency('kvm', 'KVM / libvirt', kvmDepBtn, async () => { await load(); });
    $('#kvm-create-cancel').onclick = () => { card.style.display = 'none'; };
    $('#kvm-create-submit').onclick = async () => {
      const body = { name: $('#kvm-new-name').value.trim(), vcpus: +$('#kvm-new-vcpus').value || 1, memoryMB: +$('#kvm-new-mem').value || 1024, diskGB: +$('#kvm-new-disk').value || 10, iso: $('#kvm-new-iso').value, network: $('#kvm-new-net').value.trim() || 'default' };
      if (!body.name) { toast('请输入虚拟机名称', true); return; }
      const btn = $('#kvm-create-submit'); btn.disabled = true; btn.textContent = '创建中…';
      try { await api('/kvm/create', { method: 'POST', body }); toast('虚拟机已创建并定义'); await load(); }
      catch (e) { toast(e.message, true); btn.disabled = false; btn.textContent = '创建并定义'; }
    };
    $$('[data-kvm-config]').forEach(b => b.onclick = async () => {
      try { const r = await api('/kvm/config?name=' + encodeURIComponent(b.dataset.kvmConfig)); await uiInfo('虚拟机配置 · ' + r.name, r.xml || '(空)'); } catch (e) { toast(e.message, true); }
    });
    $$('[data-kvm-monitor]').forEach(b => b.onclick = () => openVmMonitor(b.dataset.kvmMonitor));
    $$('[data-kvm-act]').forEach(b => b.onclick = async () => {
      const action = b.dataset.kvmAct, name = b.dataset.name;
      if (['shutdown', 'destroy', 'delete', 'delete-storage'].includes(action) && !(await uiConfirm(`对虚拟机 ${name} 执行 ${action}？`, 'KVM 操作', { danger: action !== 'shutdown' }))) return;
      try { await api('/kvm/action', { method: 'POST', body: { name, action } }); toast('操作成功'); load(); } catch (e) { toast(e.message, true); }
    });
    $$('[data-kvm-snap]').forEach(b => b.onclick = () => { snapVM = b.dataset.kvmSnap; openSnaps(); });
    $('#kvm-snap-close').onclick = () => { snapVM = ''; $('#kvm-snap-card').style.display = 'none'; };
    $('#kvm-snap-create').onclick = async () => {
      const name = await uiPrompt('输入快照名称', '', '创建快照');
      if (!name) return;
      try { await api('/kvm/snapshots/action', { method: 'POST', body: { vm: snapVM, snapshot: name, action: 'create' } }); toast('快照已创建'); openSnaps(); } catch (e) { toast(e.message, true); }
    };
  };
  const openSnaps = async () => {
    if (!snapVM) return;
    $('#kvm-snap-card').style.display = 'block';
    $('#kvm-snap-vm').textContent = snapVM;
    try {
      const d = await api('/kvm/snapshots?name=' + encodeURIComponent(snapVM));
      const items = d.items || [];
      $('#kvm-snap-list').innerHTML = items.length ? `<div class="table-wrap"><table><thead><tr><th>名称</th><th></th></tr></thead><tbody>${items.map(s => `<tr><td>${esc(s.name)}</td><td class="act"><button class="sec" data-snap-revert="${esc(s.name)}">回滚</button><button class="sec danger" style="margin-left:4px" data-snap-del="${esc(s.name)}">删除</button></td></tr>`).join('')}</tbody></table></div>` : '<span class="muted">暂无快照</span>';
      $$('[data-snap-revert]').forEach(b => b.onclick = async () => {
        if (!(await uiConfirm(`将 ${snapVM} 回滚到快照 ${b.dataset.snapRevert}？当前状态将丢失。`, '快照回滚'))) return;
        try { await api('/kvm/snapshots/action', { method: 'POST', body: { vm: snapVM, snapshot: b.dataset.snapRevert, action: 'revert' } }); toast('已回滚'); openSnaps(); } catch (e) { toast(e.message, true); }
      });
      $$('[data-snap-del]').forEach(b => b.onclick = async () => {
        if (!(await uiConfirm(`删除快照 ${b.dataset.snapDel}？`, '删除快照'))) return;
        try { await api('/kvm/snapshots/action', { method: 'POST', body: { vm: snapVM, snapshot: b.dataset.snapDel, action: 'delete' } }); toast('已删除'); openSnaps(); } catch (e) { toast(e.message, true); }
      });
    } catch (e) { $('#kvm-snap-list').textContent = e.message; }
  };
  await load();
};

views.lxc = async () => {
  const load = async () => {
    const d = await api('/lxc');
    const rows = (d.items || []).map(c => `
      <tr>
        <td>${esc(c.name)}</td>
        <td><span class="badge ${c.state === 'running' ? 'ok' : (c.state === 'frozen' ? 'warn' : '')}">${esc(c.state || '')}</span></td>
        <td class="muted">${esc(c.ip || '—')}</td>
        <td class="act">
          <button class="sec" data-lxc-act="start" data-name="${esc(c.name)}">启动</button>
          <button class="sec" data-lxc-act="stop" data-name="${esc(c.name)}">停止</button>
          <button class="sec" data-lxc-act="restart" data-name="${esc(c.name)}">重启</button>
          <button class="sec" data-lxc-act="freeze" data-name="${esc(c.name)}">冻结</button>
          <button class="sec" data-lxc-act="unfreeze" data-name="${esc(c.name)}">解冻</button>
          <button class="sec danger" data-lxc-act="destroy" data-name="${esc(c.name)}">销毁</button>
        </td>
      </tr>`).join('') || '<tr><td class="muted" colspan="4">暂无 LXC 容器</td></tr>';
    main().innerHTML = `
      <div class="card">
        <h2>LXC 容器 <span class="badge ${d.installed ? 'ok' : 'warn'}">${d.installed ? 'LXC 可用' : '未安装'}</span>${d.installed ? '' : ' <button class="sec" id="lxc-install-deps" type="button">一键安装 LXC</button>'}</h2>
        <div class="toolbar" style="margin-bottom:0"><button class="sec" id="lxc-refresh">刷新</button><span class="muted">${esc(d.reason || (d.compatible ? '基于 lxc-* 管理系统级容器' : '当前环境不支持 LXC（如面板运行在容器内）'))}</span></div>
      </div>
      <div class="card">
        <h2>创建容器</h2>
        <div class="grid2">
          <label class="field">容器名称（字母/数字/._-）<input id="lxc-name" maxlength="64" placeholder="web1"></label>
          <label class="field">模板<input id="lxc-template" value="ubuntu" maxlength="32"></label>
        </div>
        <div class="toolbar" style="margin-bottom:0"><button id="lxc-create">创建并下载模板</button><span class="muted">创建过程可能需下载模板，耗时较长</span></div>
      </div>
      <div class="card"><h2>容器列表 <span class="badge">${(d.items || []).length}</span></h2>
        <div class="table-wrap"><table><thead><tr><th>名称</th><th>状态</th><th>IP</th><th></th></tr></thead><tbody>${rows}</tbody></table></div>
      </div>`;
    $('#lxc-refresh').onclick = () => load().catch(e => toast(e.message, true));
    const lxcDepBtn = $('#lxc-install-deps');
    if (lxcDepBtn) lxcDepBtn.onclick = () => installDependency('lxc', 'LXC', lxcDepBtn, async () => { await load(); });
    $('#lxc-create').onclick = async () => {
      const name = $('#lxc-name').value.trim();
      if (!name) { toast('请输入容器名称', true); return; }
      if (!(await uiConfirm(`创建 LXC 容器 ${name}（模板 ${$('#lxc-template').value.trim() || 'ubuntu'}）？`, '创建 LXC 容器'))) return;
      const btn = $('#lxc-create'); btn.disabled = true; btn.textContent = '创建中…';
      try { const r = await api('/lxc/create', { method: 'POST', body: { name, template: $('#lxc-template').value.trim() } }); toast('容器已创建：' + r.name); load(); }
      catch (e) { toast(e.message, true); btn.disabled = false; btn.textContent = '创建并下载模板'; }
    };
    $$('[data-lxc-act]').forEach(b => b.onclick = async () => {
      const action = b.dataset.lxcAct, name = b.dataset.name;
      if (['destroy', 'stop', 'restart'].includes(action) && !(await uiConfirm(`对容器 ${name} 执行 ${action}？`, 'LXC 操作', { danger: action === 'destroy' }))) return;
      try { await api('/lxc/action', { method: 'POST', body: { name, action } }); toast('操作成功'); load(); } catch (e) { toast(e.message, true); }
    });
  };
  await load();
};

/* --- databases: external/local database profiles, TCP test, CLI query --- */

async function installDependency(id, label, btn, after) {
  if (!(await uiConfirm(`一键安装 ${label}？将使用系统包管理器安装所需依赖，耗时取决于网络。`, '一键安装依赖'))) return;
  const old = btn ? btn.textContent : '';
  if (btn) { btn.disabled = true; btn.textContent = '安装中…'; }
  try {
    const r = await api('/deps/install', { method: 'POST', body: { id } });
    await uiInfo(`${label} 安装完成`, (r.output || r.message || '安装完成').slice(-4000));
    if (after) await after();
  } catch (e) { toast(e.message, true); }
  finally { if (btn) { btn.disabled = false; btn.textContent = old; } }
}

async function copyToClipboard(text, okMsg = '已复制') {
  try {
    await navigator.clipboard.writeText(String(text));
    toast(okMsg);
  } catch (e) {
    try {
      const ta = document.createElement('textarea');
      ta.value = String(text);
      ta.style.position = 'fixed';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      document.execCommand('copy');
      ta.remove();
      toast(okMsg);
    } catch (e2) { toast('复制失败', true); }
  }
}

views.databases = async () => {
  let items = [];
  let querying = null;
  let keyword = '';
  let typeFilter = 'all';
  const testState = {};
  const typeLabel = { mysql: 'MySQL', postgres: 'PostgreSQL', redis: 'Redis' };
  const templates = {
    mysql: ['SELECT 1;', 'SHOW DATABASES;', 'SHOW TABLES;', 'SELECT VERSION();'],
    postgres: ['SELECT 1;', 'SELECT version();', '\\l', '\\dt'],
    redis: ['PING', 'INFO', 'DBSIZE', 'KEYS *'],
  };
  main().innerHTML = `
    <div class="cards" id="db-summary"></div>
    <div class="card">
      <h2><span id="db-form-title">添加数据库连接档案</span> <span class="badge" id="db-edit-badge" style="display:none">编辑中</span></h2>
      <input id="db-id" type="hidden">
      <div class="grid2">
        <label class="field">名称<input id="db-name" maxlength="64" placeholder="例如 本地 MySQL"></label>
        <label class="field">类型<select id="db-type"><option value="mysql">MySQL</option><option value="postgres">PostgreSQL</option><option value="redis">Redis</option></select></label>
        <label class="field">主机<input id="db-host" placeholder="127.0.0.1"></label>
        <label class="field">端口（0 用默认）<input id="db-port" type="number" min="0" max="65535" value="3306"></label>
        <label class="field">用户名<input id="db-user" maxlength="64" placeholder="mysql / postgres"></label>
        <label class="field">密码<div style="display:flex;gap:6px"><input id="db-password" type="password" autocomplete="new-password" placeholder="输入密码" style="flex:1"><button class="sec" type="button" id="db-pw-toggle">显示</button></div></label>
        <label class="field">数据库名（Redis 可留空）<input id="db-name-db" maxlength="64" placeholder="appdb"></label>
        <label class="field">备注<input id="db-note" maxlength="200"></label>
      </div>
      <div class="toolbar" style="margin-bottom:0"><button id="db-save">保存档案</button><button class="sec" id="db-reset">重置表单</button><span class="muted">密码 AES-GCM 加密保存；查询通过本机 mysql / psql / redis-cli 执行，密码只通过环境变量传递</span></div>
      <div class="toolbar" style="margin-top:10px;margin-bottom:0"><span class="muted">查询客户端一键安装：</span><button class="sec" type="button" data-dep-install="db-mysql" data-dep-label="MySQL 客户端">mysql 客户端</button><button class="sec" type="button" data-dep-install="db-postgres" data-dep-label="PostgreSQL 客户端">psql 客户端</button><button class="sec" type="button" data-dep-install="db-redis" data-dep-label="Redis 客户端">redis-cli</button></div>
    </div>
    <div class="card"><h2>数据库连接 <span class="badge" id="db-count">0</span></h2>
      <div class="toolbar">
        <input id="db-search" placeholder="搜索名称、主机、库名或备注…" style="max-width:260px">
        <select id="db-type-filter" style="max-width:160px"><option value="all">全部类型</option><option value="mysql">MySQL</option><option value="postgres">PostgreSQL</option><option value="redis">Redis</option></select>
        <button class="sec" id="db-refresh">刷新</button>
      </div>
      <div id="db-list" class="muted">加载中…</div></div>
    <div class="card" id="db-query-card" style="display:none">
      <h2 id="db-query-title">查询执行</h2>
      <div class="toolbar" id="db-query-templates"></div>
      <label class="field">SQL / Redis 命令（Ctrl/⌘ + Enter 执行）<textarea id="db-query-input" rows="4" spellcheck="false" style="font-family:var(--mono);font-size:12px"></textarea></label>
      <div class="toolbar"><button id="db-query-run">执行</button><button class="sec" id="db-query-clear">清空输出</button><button class="sec" id="db-query-copy">复制输出</button><button class="sec" id="db-query-close">关闭查询</button><span class="muted" id="db-query-meta">非只读操作将直接影响目标数据库，请确认后执行</span></div>
      <pre class="out" id="db-query-out" style="min-height:80px"></pre>
    </div>`;
  const defaultPort = t => ({ mysql: 3306, postgres: 5432, redis: 6379 }[t] || 3306);
  const setTypeUI = (keepPort) => {
    const t = $('#db-type').value;
    if (!keepPort) $('#db-port').value = defaultPort(t);
    $('#db-user').placeholder = t === 'redis' ? 'Redis 可留空' : (t === 'postgres' ? 'postgres' : 'root');
    $('#db-name-db').placeholder = t === 'redis' ? 'Redis 可留空' : 'appdb';
  };
  const resetForm = () => {
    $('#db-form-title').textContent = '添加数据库连接档案';
    $('#db-edit-badge').style.display = 'none';
    $('#db-id').value = '';
    $('#db-name').value = '';
    $('#db-type').value = 'mysql';
    $('#db-host').value = '127.0.0.1';
    $('#db-port').value = 3306;
    $('#db-user').value = '';
    $('#db-password').value = '';
    $('#db-password').type = 'password';
    $('#db-password').placeholder = '输入密码';
    $('#db-pw-toggle').textContent = '显示';
    $('#db-name-db').value = '';
    $('#db-note').value = '';
    setTypeUI(true);
  };
  const fillForm = (p, duplicate) => {
    $('#db-form-title').textContent = duplicate ? '复制数据库连接档案' : '编辑数据库连接档案：' + p.name;
    $('#db-edit-badge').style.display = duplicate ? 'none' : '';
    $('#db-id').value = duplicate ? '' : p.id;
    $('#db-name').value = duplicate ? ((p.name + '-copy').slice(0, 64)) : p.name;
    $('#db-type').value = p.type;
    $('#db-host').value = p.host;
    $('#db-port').value = p.port;
    $('#db-user').value = p.username || '';
    $('#db-password').value = '';
    $('#db-password').type = 'password';
    $('#db-password').placeholder = duplicate ? '输入密码（不复用原密码）' : (p.passwordSet ? '已保存密码，留空保留' : '输入密码');
    $('#db-pw-toggle').textContent = '显示';
    $('#db-name-db').value = p.database || '';
    $('#db-note').value = p.note || '';
    setTypeUI(true);
    window.scrollTo({ top: 0, behavior: 'smooth' });
  };
  const renderQueryTemplates = (type) => {
    const box = $('#db-query-templates');
    box.innerHTML = '<span class="muted">快捷命令：</span>' + (templates[type] || []).map(t => `<button class="sec" type="button" data-tpl="${esc(t)}">${esc(t)}</button>`).join('');
    $$('[data-tpl]', box).forEach(b => b.onclick = () => { $('#db-query-input').value = b.dataset.tpl; $('#db-query-input').focus(); });
  };
  const renderList = () => {
    const counts = { mysql: 0, postgres: 0, redis: 0 };
    items.forEach(p => { if (counts[p.type] !== undefined) counts[p.type]++; });
    const tiles = [['连接档案', items.length, ''], ['MySQL', counts.mysql, ''], ['PostgreSQL', counts.postgres, ''], ['Redis', counts.redis, '']];
    $('#db-summary').innerHTML = tiles.map(([l, v, s]) => `<div class="stat"><div class="l">${l}</div><div class="v">${v}</div><div class="s">${esc(String(s))}</div></div>`).join('');
    const q = keyword.trim().toLowerCase();
    const list = items.filter(p => {
      if (typeFilter !== 'all' && p.type !== typeFilter) return false;
      if (!q) return true;
      return [p.name, p.type, p.host, p.username, p.database, p.note].join(' ').toLowerCase().includes(q);
    });
    $('#db-count').textContent = String(list.length);
    const box = $('#db-list');
    box.classList.remove('muted');
    const rows = list.map(p => {
      const ts = testState[p.id];
      const testBadge = !ts ? '' : (ts.loading ? '<span class="badge">测试中…</span>' : (ts.ok ? `<span class="badge ok">连接正常 ${esc(ts.text)}</span>` : `<span class="badge bad">${esc(ts.text)}</span>`));
      return `<tr>
        <td><strong>${esc(p.name)}</strong>${testBadge ? `<div style="margin-top:4px">${testBadge}</div>` : ''}</td>
        <td><span class="badge">${esc(typeLabel[p.type] || p.type)}</span></td>
        <td class="muted"><code style="font-size:12px">${esc(p.host)}:${p.port}</code></td>
        <td class="muted">${esc(p.username || '—')}</td>
        <td class="muted">${esc(p.database || '—')}</td>
        <td>${p.passwordSet ? '<span class="badge ok">已保存</span>' : '<span class="muted">—</span>'}</td>
        <td class="muted">${esc(p.note || '')}</td>
        <td class="act">
          <button class="sec" data-db-test="${esc(p.id)}">${ts && ts.loading ? '测试中…' : '连通测试'}</button>
          <button class="sec" data-db-query="${esc(p.id)}">查询</button>
          <button class="sec" data-db-edit="${esc(p.id)}">编辑</button>
          <button class="sec" data-db-dup="${esc(p.id)}">复制</button>
          <button class="sec danger" data-db-del="${esc(p.id)}">删除</button>
        </td></tr>`;
    }).join('') || `<tr><td class="muted" colspan="8">${items.length ? '没有匹配的连接档案' : '暂无数据库连接档案，先在上方添加一个'}</td></tr>`;
    box.innerHTML = `<div class="table-wrap"><table><thead><tr><th>名称 / 状态</th><th>类型</th><th>地址</th><th>用户</th><th>库名</th><th>密码</th><th>备注</th><th></th></tr></thead><tbody>${rows}</tbody></table></div>`;
    $$('[data-db-test]', box).forEach(b => b.onclick = async () => {
      const id = b.dataset.dbTest;
      testState[id] = { loading: true };
      renderList();
      try {
        const r = await api('/databases/test', { method: 'POST', body: { id } });
        testState[id] = { ok: true, text: `${r.latencyMs} ms` };
        toast(`连接成功 ${r.target}（${r.latencyMs} ms）`);
      } catch (e) {
        testState[id] = { ok: false, text: e.message || '连接失败' };
        toast(e.message, true);
      }
      renderList();
    });
    $$('[data-db-query]', box).forEach(b => b.onclick = () => {
      const p = items.find(x => x.id === b.dataset.dbQuery);
      if (!p) return;
      querying = p.id;
      $('#db-query-card').style.display = 'block';
      $('#db-query-title').textContent = `查询执行 · ${p.name}（${typeLabel[p.type] || p.type} ${p.host}:${p.port}）`;
      $('#db-query-input').value = p.type === 'redis' ? 'PING' : (p.type === 'postgres' ? 'SELECT version();' : 'SELECT 1;');
      $('#db-query-out').textContent = '';
      $('#db-query-meta').textContent = '非只读操作将直接影响目标数据库，请确认后执行';
      renderQueryTemplates(p.type);
      $('#db-query-card').scrollIntoView({ behavior: 'smooth', block: 'start' });
    });
    $$('[data-db-edit]', box).forEach(b => b.onclick = () => {
      const p = items.find(x => x.id === b.dataset.dbEdit);
      if (p) fillForm(p, false);
    });
    $$('[data-db-dup]', box).forEach(b => b.onclick = () => {
      const p = items.find(x => x.id === b.dataset.dbDup);
      if (p) fillForm(p, true);
    });
    $$('[data-db-del]', box).forEach(b => b.onclick = async () => {
      const p = items.find(x => x.id === b.dataset.dbDel);
      if (!(await uiConfirm(`删除数据库连接档案「${p ? p.name : ''}」？`, '删除数据库档案'))) return;
      try {
        await api('/databases/delete', { method: 'POST', body: { id: b.dataset.dbDel } });
        toast('已删除');
        await load();
      } catch (e) { toast(e.message, true); }
    });
  };
  const load = async () => {
    const data = await api('/databases');
    items = data.items || [];
    renderList();
  };
  const runQuery = async () => {
    if (!querying) return;
    const cmd = $('#db-query-input').value.trim();
    if (!cmd) { toast('请输入 SQL / Redis 命令', true); return; }
    const btn = $('#db-query-run');
    btn.disabled = true;
    btn.textContent = '执行中…';
    const start = performance.now();
    try {
      const r = await api('/databases/query', { method: 'POST', body: { id: querying, command: cmd } });
      $('#db-query-out').textContent = r.output || '(无输出)';
      $('#db-query-meta').textContent = `执行成功 · ${Math.round(performance.now() - start)} ms`;
    } catch (e) {
      $('#db-query-out').textContent = e.message;
      $('#db-query-meta').textContent = '执行失败';
      toast(e.message, true);
    } finally {
      btn.disabled = false;
      btn.textContent = '执行';
    }
  };
  $('#db-type').onchange = () => setTypeUI(false);
  $('#db-pw-toggle').onclick = () => {
    const inp = $('#db-password');
    const show = inp.type === 'password';
    inp.type = show ? 'text' : 'password';
    $('#db-pw-toggle').textContent = show ? '隐藏' : '显示';
  };
  $('#db-reset').onclick = resetForm;
  $('#db-search').oninput = () => { keyword = $('#db-search').value; renderList(); };
  $('#db-type-filter').onchange = () => { typeFilter = $('#db-type-filter').value; renderList(); };
  $('#db-refresh').onclick = async () => { try { await load(); toast('已刷新'); } catch (e) { toast(e.message, true); } };
  $$('[data-dep-install]').forEach(b => b.onclick = () => installDependency(b.dataset.depInstall, b.dataset.depLabel, b));
  $('#db-save').onclick = async () => {
    const name = $('#db-name').value.trim();
    const host = $('#db-host').value.trim();
    if (!name) { toast('请输入档案名称', true); $('#db-name').focus(); return; }
    if (!host) { toast('请输入主机地址', true); $('#db-host').focus(); return; }
    const body = {
      id: $('#db-id').value, name, type: $('#db-type').value, host,
      port: +$('#db-port').value || 0, username: $('#db-user').value.trim(), passwordEnc: $('#db-password').value,
      database: $('#db-name-db').value.trim(), note: $('#db-note').value.trim(),
    };
    const btn = $('#db-save');
    btn.disabled = true;
    const old = btn.textContent;
    btn.textContent = '保存中…';
    try {
      await api('/databases/save', { method: 'POST', body });
      toast('数据库档案已保存');
      resetForm();
      await load();
    } catch (e) { toast(e.message, true); }
    finally { btn.disabled = false; btn.textContent = old; }
  };
  $('#db-query-run').onclick = runQuery;
  $('#db-query-input').addEventListener('keydown', (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') { e.preventDefault(); runQuery(); }
  });
  $('#db-query-clear').onclick = () => { $('#db-query-out').textContent = ''; $('#db-query-meta').textContent = '输出已清空'; };
  $('#db-query-copy').onclick = () => copyToClipboard($('#db-query-out').textContent || '', '查询结果已复制');
  $('#db-query-close').onclick = () => {
    querying = null;
    $('#db-query-card').style.display = 'none';
  };
  resetForm();
  await load();
};
/* --- script bridge (cyjh.sh --api) --- */

views.cyjh = async () => {
  let info = null;
  const run = async (action, args, confirmText) => {
    if (confirmText && !(await uiConfirm(confirmText, '执行脚本动作'))) return;
    const status = $('#cyjh-status');
    if (status) status.textContent = '执行中…';
    try {
      const r = await api('/cyjh/run', { method: 'POST', body: { action, args: args || [] } });
      const text = (r.ok ? '' : '（命令返回非零退出码）\n') + (r.output || r.error || '(无输出)');
      $('#cyjh-output').textContent = text;
      toast(r.ok ? '执行完成' : '执行失败', !r.ok);
      await load();
      if ($('#cyjh-output')) $('#cyjh-output').textContent = text;
    } catch (e) {
      $('#cyjh-output').textContent = e.message;
      toast(e.message, true);
    } finally { if (status) status.textContent = ''; }
  };
  const render = () => {
    const avail = info && info.available;
    const noArg = ['system_info', 'bbr_status', 'bbr_on', 'bbr_off', 'update_system', 'clean_system', 'install_docker'];
    const confirmMap = { update_system: '确定执行系统更新？耗时较长且会升级软件包。', clean_system: '确定执行系统清理（清理包缓存日志等）？', install_docker: '确定安装/确认 Docker？', bbr_off: '确定关闭 BBR？' };
    const btns = noArg.map(a => `<button class="sec" data-cyjh="${a}" ${confirmMap[a] ? 'data-confirm="' + esc(confirmMap[a]) + '"' : ''}>${{ system_info: '系统信息', bbr_status: 'BBR 状态', bbr_on: '开启 BBR', bbr_off: '关闭 BBR', update_system: '更新系统', clean_system: '系统清理', install_docker: '安装 Docker' }[a]}</button>`).join('');
    const hist = (info && info.history) || [];
    return `
      <div class="card"><h2>cyjh 脚本工具 <span class="badge ${avail ? 'ok' : 'warn'}">${avail ? '可用' : '未找到脚本'}</span></h2>
        <div class="muted">脚本路径：<code>${esc((info && info.scriptPath) || '—')}</code>。面板以白名单动作调用 <code>cyjh.sh --api</code>，脚本与本面板共享真实主机状态（iptables/sysctl/systemd/apt）。</div>
        <div class="toolbar" style="margin-bottom:0"><button class="sec" id="cyjh-refresh">刷新</button><span class="muted" id="cyjh-status"></span></div>
      </div>
      <div class="card">
        <h2>快捷动作</h2>
        <div class="toolbar">${btns}</div>
        <div class="grid2">
          <div>
            <label class="field">端口（空格分隔）<input id="cyjh-ports" placeholder="80 443"></label>
            <div class="toolbar"><button class="sec" id="cyjh-open-port">开放端口</button><button class="sec" id="cyjh-close-port">关闭端口</button></div>
            <label class="field">虚拟内存大小（MB，128-65536）<input id="cyjh-swap" type="number" min="128" max="65536" placeholder="1024"></label>
            <button class="sec" id="cyjh-swap-btn">设置虚拟内存</button>
            <label class="field" style="margin-top:10px">更换软件源<select id="cyjh-mirror"><option value="aliyun">阿里云</option><option value="tuna">清华大学</option><option value="ustc">中科大</option></select></label>
            <button class="sec" id="cyjh-mirror-btn">更换软件源</button>
          </div>
          <div>
            <label class="field">软件包（空格分隔）<input id="cyjh-pkgs" placeholder="curl wget"></label>
            <div class="toolbar"><button class="sec" id="cyjh-pkg-install">安装软件包</button><button class="sec danger" id="cyjh-pkg-remove">卸载软件包</button></div>
            <label class="field">服务动作<select id="cyjh-svc-act"><option value="status">status</option><option value="start">start</option><option value="stop">stop</option><option value="restart">restart</option><option value="enable">enable</option><option value="disable">disable</option></select></label>
            <label class="field">服务名<input id="cyjh-svc-name" placeholder="nginx"></label>
            <button class="sec" id="cyjh-svc-btn">执行服务操作</button>
          </div>
        </div>
      </div>
      <div class="card"><h2>输出</h2><pre class="out" id="cyjh-output" style="min-height:100px">（选择动作后显示输出）</pre></div>
      <div class="card"><h2>最近执行 <span class="badge">${hist.length}</span></h2>
        <div class="table-wrap"><table><thead><tr><th>时间</th><th>动作</th><th>参数</th><th>结果</th><th>耗时</th></tr></thead><tbody>${hist.slice().reverse().map(h => `<tr><td class="muted">${esc(h.time)}</td><td>${esc(h.action)}</td><td class="muted">${esc((h.args || []).join(' '))}</td><td><span class="badge ${h.ok ? 'ok' : 'bad'}">${h.ok ? '成功' : '失败'}</span></td><td class="muted">${h.durationMs} ms</td></tr>`).join('') || '<tr><td class="muted" colspan="5">暂无记录</td></tr>'}</tbody></table></div>
      </div>`;
  };
  const bind = () => {
    $$('[data-cyjh]').forEach(b => b.onclick = () => run(b.dataset.cyjh, [], b.dataset.confirm || ''));
    $('#cyjh-refresh').onclick = () => load().catch(e => toast(e.message, true));
    $('#cyjh-open-port').onclick = () => { const p = $('#cyjh-ports').value.trim().split(/\s+/).filter(Boolean); if (!p.length) { toast('请输入端口', true); return; } run('open_port', p); };
    $('#cyjh-close-port').onclick = () => { const p = $('#cyjh-ports').value.trim().split(/\s+/).filter(Boolean); if (!p.length) { toast('请输入端口', true); return; } run('close_port', p, '确定关闭这些端口（添加 DROP 规则）？'); };
    $('#cyjh-swap-btn').onclick = () => { const v = $('#cyjh-swap').value.trim(); if (!v) { toast('请输入大小', true); return; } run('add_swap', [v], '确定将虚拟内存调整为 ' + v + ' MB？'); };
    $('#cyjh-mirror-btn').onclick = () => run('mirror', [$('#cyjh-mirror').value], '确定更换软件源并执行 apt-get update？');
    const pkgs = () => $('#cyjh-pkgs').value.trim().split(/\s+/).filter(Boolean);
    $('#cyjh-pkg-install').onclick = () => { const p = pkgs(); if (!p.length) { toast('请输入软件包', true); return; } run('pkg_install', p); };
    $('#cyjh-pkg-remove').onclick = () => { const p = pkgs(); if (!p.length) { toast('请输入软件包', true); return; } run('pkg_remove', p, '确定卸载这些软件包？'); };
    $('#cyjh-svc-btn').onclick = () => { const n = $('#cyjh-svc-name').value.trim(); if (!n) { toast('请输入服务名', true); return; } const act = $('#cyjh-svc-act').value; run('service', [act, n], act === 'stop' || act === 'disable' ? '确定对该服务执行 ' + act + '？' : ''); };
  };
  const load = async () => {
    info = await api('/cyjh/info');
    main().innerHTML = render();
    bind();
  };
  await load();
};

/* --- alert notifications --- */

views.alerts = async () => {
  let rules = {}, channels = [], history = [];
  const load = async () => {
    const d = await api('/core/alerts');
    rules = d.rules || {}; channels = d.channels || []; history = d.history || [];
    render();
  };
  const render = () => {
    const rows = channels.map(c => `<tr><td>${esc(c.name)}</td><td><span class="badge">${esc(c.type)}</span></td><td class="muted">${esc(c.hint || '—')}</td><td><span class="badge ${c.enabled ? 'ok' : ''}">${c.enabled ? '启用' : '停用'}</span></td>
      <td class="act"><button class="sec" data-ch-test="${esc(c.id)}">测试</button><button class="sec" style="margin-left:4px" data-ch-edit="${esc(c.id)}">编辑</button><button class="sec danger" style="margin-left:4px" data-ch-del="${esc(c.id)}">删除</button></td></tr>`).join('') || '<tr><td class="muted" colspan="5">暂无通知渠道</td></tr>';
    const histRows = history.slice(0, 50).map(e => `<tr><td class="muted">${esc(e.time)}</td><td>${esc(e.kind)}</td><td><span class="badge ${e.status === 'resolved' ? 'ok' : (e.severity === 'critical' ? 'bad' : 'warn')}">${esc(e.status)}</span></td><td>${esc(e.message)}</td><td class="muted">${(e.deliveries || []).map(d => esc(d.channelName) + ':' + esc(d.status) + (d.error ? '(' + esc(d.error) + ')' : '')).join('；') || '—'}</td></tr>`).join('') || '<tr><td class="muted" colspan="5">暂无告警记录</td></tr>';
    main().innerHTML = `
      <div class="card">
        <h2>告警规则 <span class="muted" style="font-weight:400;font-size:12px">本地历史始终记录；启用后按规则评估并外部推送</span></h2>
        <div class="toolbar"><label style="display:flex;align-items:center;gap:6px"><input id="al-enabled" type="checkbox" style="width:auto" ${rules.enabled ? 'checked' : ''}> 启用告警评估与推送</label>
          <label style="display:flex;align-items:center;gap:6px"><input id="al-recovery" type="checkbox" style="width:auto" ${rules.notifyRecovery ? 'checked' : ''}> 发送恢复通知</label>
          <label style="display:flex;align-items:center;gap:6px"><input id="al-node" type="checkbox" style="width:auto" ${rules.nodeOffline ? 'checked' : ''}> 节点离线告警</label>
          <label style="display:flex;align-items:center;gap:6px"><input id="al-login" type="checkbox" style="width:auto" ${rules.loginFailure ? 'checked' : ''}> 登录失败告警</label>
        </div>
        <div class="grid2">
          <label class="field">CPU 阈值（%）<input id="al-cpu" type="number" min="1" max="100" value="${rules.cpu || 90}"></label>
          <label class="field">内存阈值（%）<input id="al-mem" type="number" min="1" max="100" value="${rules.mem || 90}"></label>
          <label class="field">磁盘阈值（%）<input id="al-disk" type="number" min="1" max="100" value="${rules.disk || 90}"></label>
          <label class="field">连续采样次数<input id="al-consec" type="number" min="1" max="10" value="${rules.consecutive || 3}"></label>
          <label class="field">重复告警间隔（分钟）<input id="al-cooldown" type="number" min="1" max="1440" value="${rules.cooldownMin || 360}"></label>
        </div>
        <div class="toolbar" style="margin-bottom:0"><button id="al-save">保存规则</button><button class="sec" id="al-evaluate">立即检测</button><span class="muted" id="al-msg"></span></div>
      </div>
      <div class="card">
        <h2>通知渠道 <span class="badge">${channels.length}</span></h2>
        <div class="toolbar"><button id="al-ch-add">添加渠道</button><span class="muted">凭据 AES-GCM 加密保存且不回显；支持 Telegram / 飞书 / 钉钉 / 企业微信 / Webhook</span></div>
        <div id="al-ch-form" style="display:none">
          <input id="al-ch-id" type="hidden">
          <div class="grid2">
            <label class="field">渠道名称<input id="al-ch-name" maxlength="64"></label>
            <label class="field">类型<select id="al-ch-type"><option value="telegram">Telegram</option><option value="feishu">飞书</option><option value="dingtalk">钉钉</option><option value="wecom">企业微信</option><option value="webhook">Webhook</option></select></label>
            <label class="field">凭据（Telegram Bot Token 或 Webhook URL）<input id="al-ch-cred" type="password" autocomplete="new-password" placeholder="编辑时留空保留"></label>
            <label class="field">Telegram Chat ID<input id="al-ch-chat" placeholder="仅 Telegram 需要"></label>
          </div>
          <label class="field">Telegram API Base（可选，留空使用官方地址）<input id="al-ch-base" placeholder="https://api.telegram.org"></label>
          <label class="field" style="display:flex;align-items:center;gap:8px"><input id="al-ch-enabled" type="checkbox" style="width:auto" checked> 启用该渠道</label>
          <div class="toolbar" style="margin-bottom:0"><button id="al-ch-save">保存渠道</button><button class="sec" id="al-ch-cancel">取消</button></div>
        </div>
        <div class="table-wrap"><table><thead><tr><th>名称</th><th>类型</th><th>目标</th><th>状态</th><th></th></tr></thead><tbody>${rows}</tbody></table></div>
      </div>
      <div class="card"><h2>告警记录 <span class="badge">${history.length}</span></h2>
        <div class="table-wrap"><table><thead><tr><th>时间</th><th>类型</th><th>状态</th><th>消息</th><th>投递</th></tr></thead><tbody>${histRows}</tbody></table></div></div>`;
    const openForm = c => {
      $('#al-ch-form').style.display = 'block';
      $('#al-ch-id').value = c ? c.id : '';
      $('#al-ch-name').value = c ? c.name : '';
      $('#al-ch-type').value = c ? c.type : 'webhook';
      $('#al-ch-cred').value = '';
      $('#al-ch-cred').placeholder = c && c.credentialSet ? '已保存凭据，留空保留' : (c && c.type === 'telegram' ? 'Bot Token' : 'Webhook URL');
      $('#al-ch-chat').value = c ? (c.chatId || '') : '';
      $('#al-ch-base').value = c ? (c.apiBase || '') : '';
      $('#al-ch-enabled').checked = c ? !!c.enabled : true;
      $('#al-ch-form').scrollIntoView({ block: 'nearest' });
    };
    $('#al-save').onclick = async () => {
      try {
        await api('/core/alerts/rules', { method: 'POST', body: {
          enabled: $('#al-enabled').checked, cpu: +$('#al-cpu').value, mem: +$('#al-mem').value, disk: +$('#al-disk').value,
          consecutive: +$('#al-consec').value, cooldownMin: +$('#al-cooldown').value,
          notifyRecovery: $('#al-recovery').checked, nodeOffline: $('#al-node').checked, loginFailure: $('#al-login').checked,
        } });
        toast('告警规则已保存'); $('#al-msg').textContent = ''; await load();
      } catch (e) { toast(e.message, true); }
    };
    $('#al-evaluate').onclick = async () => {
      try { const r = await api('/core/alerts/evaluate', { method: 'POST', body: {} }); toast(`检测完成，新事件 ${r.count} 条`); await load(); } catch (e) { toast(e.message, true); }
    };
    $('#al-ch-add').onclick = () => openForm(null);
    $('#al-ch-cancel').onclick = () => { $('#al-ch-form').style.display = 'none'; };
    $('#al-ch-save').onclick = async () => {
      try {
        await api('/core/alerts/channels/save', { method: 'POST', body: {
          id: $('#al-ch-id').value, name: $('#al-ch-name').value.trim(), type: $('#al-ch-type').value,
          credential: $('#al-ch-cred').value, chatId: $('#al-ch-chat').value.trim(), apiBase: $('#al-ch-base').value.trim(),
          enabled: $('#al-ch-enabled').checked,
        } });
        toast('通知渠道已保存'); $('#al-ch-form').style.display = 'none'; await load();
      } catch (e) { toast(e.message, true); }
    };
    $$('[data-ch-edit]').forEach(b => b.onclick = () => openForm(channels.find(c => c.id === b.dataset.chEdit)));
    $$('[data-ch-test]').forEach(b => b.onclick = async () => { try { const r = await api('/core/alerts/channels/test', { method: 'POST', body: { id: b.dataset.chTest } }); toast('测试通知已发送：' + r.channel); } catch (e) { toast(e.message, true); } });
    $$('[data-ch-del]').forEach(b => b.onclick = async () => {
      if (!(await uiConfirm('删除该通知渠道？', '删除通知渠道'))) return;
      try { await api('/core/alerts/channels/delete', { method: 'POST', body: { id: b.dataset.chDel } }); toast('已删除'); await load(); } catch (e) { toast(e.message, true); }
    });
  };
  await load();
};

/* --- AI gateway (split from AI assistant) --- */

views.aigateway = async () => {
  let gw = { settings: {}, stats: {} }, models = [], inv = [], overview = {}, keys = [], createdKey = null;
  const load = async () => {
    const [g, m, i, o, k] = await Promise.all([api('/core/ai/gateway'), api('/core/ai/models'), api('/core/ai/invocations'), api('/core/ai/overview'), api('/core/api-keys')]);
    gw = g || { settings: {}, stats: {} };
    models = m.items || [];
    inv = i.items || [];
    overview = o || {};
    keys = k.items || [];
    render();
  };
  const render = () => {
    const s = gw.settings || {}, stats = gw.stats || {};
    const info = overview.gateway || {};
    const aliases = s.aliases || [];
    const tiles = [['总调用', stats.total || 0], ['成功', stats.succeeded || 0], ['失败', stats.failed || 0], ['平均耗时', (stats.avgDurationMs || 0) + ' ms'], ['输入 Tokens', stats.inputTokens || 0], ['输出 Tokens', stats.outputTokens || 0]];
    const invRows = inv.slice(0, 80).map(i => `<tr><td class="muted">${esc(i.time)}</td><td>${esc(i.kind)}</td><td>${esc(i.model || i.name || '—')}</td><td><span class="badge ${i.status === 'ok' ? 'ok' : 'bad'}">${esc(i.status)}</span></td><td class="muted">${i.durationMs} ms</td><td class="muted">${esc(i.inputTokens || 0)} / ${esc(i.outputTokens || 0)}</td><td class="muted" style="max-width:200px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="${esc(i.detail || '')}">${esc(i.detail || '—')}</td></tr>`).join('') || '<tr><td class="muted" colspan="7">暂无调用记录</td></tr>';
    const aliasRows = aliases.map(a => `<tr><td><code>${esc(a.name)}</code></td><td class="muted">${esc(a.target)}</td><td class="muted">${esc(a.note || '')}</td><td class="act"><button class="sec danger" data-gw-alias-del="${esc(a.name)}">删除</button></td></tr>`).join('') || '<tr><td class="muted" colspan="4">暂无别名</td></tr>';
    const targetOpts = models.filter(m => m.enabled).map(m => `<option value="${esc(m.key)}">${esc(m.providerName)} · ${esc(m.id)}</option>`).join('') || '<option value="">（请先在 AI 助手同步模型）</option>';
    const keyRows = keys.map(k => `<tr><td>${esc(k.name)}</td><td><code>${esc(k.id)}</code></td><td class="muted">${esc(k.prefix)}…</td><td class="muted">${fmtTime(k.createdAt)}</td><td class="muted">${k.lastUsedAt ? fmtTime(k.lastUsedAt) : '—'}</td><td class="act"><button class="sec danger" data-ai-key-del="${esc(k.id)}">删除</button></td></tr>`).join('') || '<tr><td class="muted" colspan="6">暂无 API Key</td></tr>';
    const createdBox = createdKey ? `<div class="note ok"><b>只显示这一次，请立即保存：</b><br>Key ID: <code>${esc(createdKey.id)}</code><br>Secret: <code>${esc(createdKey.secret)}</code><br>Bearer：<code>Authorization: Bearer ${esc(createdKey.id)}:${esc(createdKey.secret)}</code></div>` : '';
    main().innerHTML = `
      <div class="card">
        <h2>AI 网关 <span class="muted" style="font-weight:400;font-size:12px">OpenAI 兼容 · Chat Completions / Responses · 独立于 AI 助手</span></h2>
        <div class="toolbar" style="margin-bottom:0"><button class="sec" id="ai-gw-refresh">刷新</button><button class="sec" id="ai-gw-copy-base">复制网关地址</button><button class="sec" id="ai-gw-copy-chat">复制请求示例</button><span class="muted">模型服务与模型池请在「AI 助手」中维护；此处管理网关开关、鉴权、限流、别名与调用统计</span></div>
      </div>
      <div class="card">
        <h2>接口与认证</h2>
        <div class="note">网关地址：<code>${esc(location.origin + (info.basePath || '/api/v2/ai/gateway/v1'))}</code><br>
          Chat Completions：<code>POST ${esc(info.chatCompletions || '/api/v2/ai/gateway/v1/chat/completions')}</code> · Responses：<code>POST ${esc(info.responses || '/api/v2/ai/gateway/v1/responses')}</code><br>
          模型列表：<code>GET ${esc(info.models || '/api/v2/ai/gateway/v1/models')}</code> · MCP：<code>${esc(info.mcp || '/mcp')}</code><br>
          认证方式：<code>Authorization: Bearer &lt;keyId&gt;:&lt;secret&gt;</code>（API Key 在下方创建与管理），或 CPanel-* 签名头，或登录会话。可用模型：已启用模型 + 下方别名。</div>
      </div>
      <div class="card">
        <h2>API Key <span class="badge">${keys.length}</span></h2>
        <div class="toolbar"><input id="ai-key-name" class="grow" placeholder="Key 名称（例如 openai-sdk）" maxlength="64"><button id="ai-key-add">创建 API Key</button></div>
        <div class="note">用于网关 Bearer 鉴权、CPanel-* 签名与 <code>/mcp</code> MCP 网关；Secret 仅在创建时显示一次，服务端加密保存。</div>
        <div id="ai-key-secret">${createdBox}</div>
        <div class="table-wrap"><table><thead><tr><th>名称</th><th>Key ID</th><th>前缀</th><th>创建时间</th><th>最近使用</th><th></th></tr></thead><tbody>${keyRows}</tbody></table></div>
      </div>
      <div class="grid2">
        <div class="card">
          <h2>网关设置</h2>
          <div class="toolbar">
            <label style="display:flex;align-items:center;gap:6px"><input id="ai-gw-disabled" type="checkbox" style="width:auto" ${s.disabled ? 'checked' : ''}> 停用网关</label>
            <label style="display:flex;align-items:center;gap:6px"><input id="ai-gw-require" type="checkbox" style="width:auto" ${s.requireApiKey ? 'checked' : ''}> 仅允许 API Key</label>
            <label style="display:flex;align-items:center;gap:6px">限流/分钟 <input id="ai-gw-rate" type="number" min="0" max="100000" style="width:100px" value="${s.rateLimitPerMin || 0}"></label>
          </div>
          <div class="toolbar"><button id="ai-gw-save">保存网关设置</button><span id="ai-gw-msg" class="muted"></span></div>
          <h3 style="margin:12px 0 6px;font-size:14px">模型别名</h3>
          <div class="toolbar"><input id="ai-gw-alias-name" placeholder="别名，如 fast" maxlength="64"><select id="ai-gw-alias-target">${targetOpts}</select><input id="ai-gw-alias-note" placeholder="备注"><button class="sec" id="ai-gw-alias-add">添加别名</button></div>
          <div class="table-wrap"><table><thead><tr><th>别名</th><th>目标模型</th><th>备注</th><th></th></tr></thead><tbody id="ai-gw-alias-rows">${aliasRows}</tbody></table></div>
        </div>
        <div class="card">
          <h2>调用统计</h2>
          <div class="cards">${tiles.map(([l, v]) => `<div class="stat"><div class="l">${l}</div><div class="v">${esc(String(v))}</div><div class="s"></div></div>`).join('')}</div>
          <div class="note">按模型统计：${esc(Object.keys(stats.byModel || {}).map(k => k + ' ×' + stats.byModel[k]).join('，') || '暂无')}</div>
        </div>
      </div>
      <div class="card">
        <h2>最近调用 <span class="badge">${inv.length}</span></h2>
        <div class="table-wrap"><table><thead><tr><th>时间</th><th>类型</th><th>模型 / 工具</th><th>状态</th><th>耗时</th><th>输入/输出</th><th>详情</th></tr></thead><tbody>${invRows}</tbody></table></div>
      </div>`;
    const saveSettings = async aliasesList => {
      try {
        await api('/core/ai/gateway/settings', { method: 'POST', body: {
          disabled: $('#ai-gw-disabled').checked, requireApiKey: $('#ai-gw-require').checked,
          rateLimitPerMin: +$('#ai-gw-rate').value || 0, aliases: aliasesList,
        } });
        toast('网关设置已保存');
        await load();
      } catch (e) { toast(e.message, true); }
    };
    $('#ai-gw-refresh').onclick = () => { createdKey = null; load().catch(e => toast(e.message, true)); };
    const copyText = async (txt, tip) => { try { await navigator.clipboard.writeText(txt); toast(tip || '已复制'); } catch (e) { toast('复制失败，请手动复制', true); } };
    $('#ai-gw-copy-base') && ($('#ai-gw-copy-base').onclick = () => copyText(location.origin + (info.basePath || '/api/v2/ai/gateway/v1'), '网关地址已复制'));
    $('#ai-gw-copy-chat') && ($('#ai-gw-copy-chat').onclick = () => copyText(
      `curl ${location.origin}${info.chatCompletions || '/api/v2/ai/gateway/v1/chat/completions'} \\\n  -H "Content-Type: application/json" \\\n  -H "Authorization: Bearer <keyId>:<secret>" \\\n  -d '{"model":"<模型或别名>","messages":[{"role":"user","content":"你好"}]}'`,
      '请求示例已复制'));

    $('#ai-key-add').onclick = async () => {
      const name = $('#ai-key-name').value.trim();
      if (!name) { toast('请输入 Key 名称', true); return; }
      try {
        createdKey = await api('/core/api-keys/create', { method: 'POST', body: { name } });
        toast('API Key 已创建');
        await load();
      } catch (e) { toast(e.message, true); }
    };
    $$('[data-ai-key-del]').forEach(b => b.onclick = async () => {
      if (!(await uiConfirm('删除该 API Key？使用它的网关客户端将立即失效。', '删除 API Key'))) return;
      try { await api('/core/api-keys/delete', { method: 'POST', body: { id: b.dataset.aiKeyDel } }); createdKey = null; toast('已删除'); await load(); }
      catch (e) { toast(e.message, true); }
    });
    $('#ai-gw-save').onclick = () => saveSettings(aliases);
    $('#ai-gw-alias-add').onclick = () => {
      const name = $('#ai-gw-alias-name').value.trim();
      const target = $('#ai-gw-alias-target').value;
      const note = $('#ai-gw-alias-note').value.trim();
      if (!name || !target) { toast('请输入别名并选择目标模型', true); return; }
      if (aliases.some(a => a.name === name)) { toast('别名已存在', true); return; }
      saveSettings(aliases.concat([{ name, target, note }]));
    };
    $$('[data-gw-alias-del]').forEach(b => b.onclick = async () => {
      if (!(await uiConfirm('删除别名 ' + b.dataset.gwAliasDel + '？', '删除别名'))) return;
      saveSettings(aliases.filter(a => a.name !== b.dataset.gwAliasDel));
    });
    ['#ai-gw-disabled', '#ai-gw-require', '#ai-gw-rate'].forEach(sel => {
      const el = $(sel); if (!el) return;
      el.addEventListener('change', () => { $('#ai-gw-msg').textContent = '有未保存修改'; });
      el.addEventListener('input', () => { $('#ai-gw-msg').textContent = '有未保存修改'; });
    });
  };
  await load();
};

views.system = async () => {
  main().innerHTML = `
    <div class="card">
      <h2>系统管理 <span class="muted" style="font-weight:400;font-size:12px">进程 · 端口与防火墙 · 系统服务 · 系统信息</span></h2>
      <div class="toolbar" style="margin-bottom:0"><button class="sec" id="sys-refresh">刷新全部</button><span class="muted" id="sys-meta"></span></div>
    </div>
    <div class="card">
      <h2>进程管理 <span class="badge" id="proc-count">0</span></h2>
      <div class="toolbar"><input id="proc-filter" class="grow" placeholder="过滤进程（PID / 名称 / 用户 / 命令）…"></div>
      <div class="table-wrap"><table id="proc-table"><tbody><tr><td class="muted">加载中…</td></tr></tbody></table></div>
    </div>
    <div class="grid2">
      <div class="card">
        <h2>监听端口与防火墙 <span class="badge" id="fw-backend">—</span></h2>
        <div class="table-wrap"><table id="port-table"><tbody><tr><td class="muted">加载中…</td></tr></tbody></table></div>
        <div class="toolbar" style="margin-top:10px;margin-bottom:0">
          <input id="fw-port" type="number" min="1" max="65535" placeholder="端口" style="width:90px">
          <select id="fw-proto"><option value="tcp">TCP</option><option value="udp">UDP</option></select>
          <select id="fw-action"><option value="allow">允许</option><option value="deny">拒绝</option></select>
          <button id="fw-apply">添加规则</button>
        </div>
      </div>
      <div class="card">
        <h2>系统服务 <span class="badge" id="svc-count">0</span></h2>
        <div class="toolbar"><input id="svc-filter" class="grow" placeholder="过滤服务…"></div>
        <div id="svc-note" class="note" style="display:none"></div>
        <div class="table-wrap"><table id="svc-table"><tbody><tr><td class="muted">加载中…</td></tr></tbody></table></div>
      </div>
    </div>
    <div class="card">
      <h2>cyjh 脚本工具箱 <span class="badge" id="cyjh-badge">—</span></h2>
      <div class="muted" id="cyjh-path">加载中…</div>
      <div class="toolbar" id="cyjh-quick"></div>
      <div class="grid2">
        <div>
          <label class="field">端口（空格分隔）<input id="cyjh-ports" placeholder="80 443"></label>
          <div class="toolbar"><button class="sec" id="cyjh-open-port">开放端口</button><button class="sec" id="cyjh-close-port">关闭端口</button></div>
          <label class="field">虚拟内存大小（MB）<input id="cyjh-swap" type="number" placeholder="1024"></label>
          <div class="toolbar"><button class="sec" id="cyjh-swap-btn">设置虚拟内存</button><select id="cyjh-mirror"><option value="aliyun">阿里云源</option><option value="tuna">清华大学源</option><option value="ustc">中科大源</option></select><button class="sec" id="cyjh-mirror-btn">更换软件源</button></div>
        </div>
        <div>
          <label class="field">软件包（空格分隔）<input id="cyjh-pkgs" placeholder="curl wget"></label>
          <div class="toolbar"><button class="sec" id="cyjh-pkg-install">安装软件包</button><button class="sec danger" id="cyjh-pkg-remove">卸载软件包</button></div>
          <label class="field">服务名<input id="cyjh-svc-name" placeholder="nginx"></label>
          <div class="toolbar"><select id="cyjh-svc-act"><option value="status">status</option><option value="start">start</option><option value="stop">stop</option><option value="restart">restart</option><option value="enable">enable</option><option value="disable">disable</option></select><button class="sec" id="cyjh-svc-btn">执行服务操作</button></div>
        </div>
      </div>
      <pre class="out" id="cyjh-out" style="min-height:60px">（选择动作后显示输出）</pre>
    </div>
    <div class="card">
      <h2>系统信息与工具箱</h2>
      <div id="sys-info" class="muted">加载中…</div>
    </div>`;

  let procs = [];
  const renderProcs = () => {
    const q = ($('#proc-filter').value || '').trim().toLowerCase();
    const list = procs.filter(p => !q || `${p.pid} ${p.name} ${p.user} ${p.command}`.toLowerCase().includes(q));
    $('#proc-count').textContent = `${list.length}/${procs.length}`;
    $('#proc-table').innerHTML = `<thead><tr><th>PID</th><th>名称</th><th>用户</th><th>状态</th><th>内存</th><th>CPU 时间</th><th>命令</th><th></th></tr></thead><tbody>${list.length ? list.map(p => `<tr><td>${p.pid}</td><td>${esc(p.name)}</td><td class="muted">${esc(p.user || '—')}</td><td class="muted">${esc(p.state || '—')}</td><td class="muted">${fmtBytes((p.rssKb || 0) * 1024)}</td><td class="muted">${Number(p.cpuTimeSec || 0).toFixed(1)}s</td><td class="muted" title="${esc(p.command || '')}" style="max-width:220px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${esc(p.command || '')}</td><td class="act"><button class="sec" data-proc-term="${p.pid}" data-proc-name="${esc(p.name)}">TERM</button><button class="sec danger" style="margin-left:4px" data-proc-kill="${p.pid}" data-proc-name="${esc(p.name)}">KILL</button></td></tr>`).join('') : '<tr><td class="muted" colspan="8">没有匹配的进程</td></tr>'}</tbody>`;
    $$('[data-proc-term],[data-proc-kill]', $('#proc-table')).forEach(b => b.onclick = async () => {
      const pid = +(b.dataset.procTerm || b.dataset.procKill);
      const sig = b.dataset.procKill ? 'KILL' : 'TERM';
      if (!(await uiConfirm(`向进程 ${pid} (${b.dataset.procName}) 发送 ${sig} 信号？`, '结束进程', { danger: sig === 'KILL' }))) return;
      try { await api('/processes/kill', { method: 'POST', body: { pid, signal: sig } }); toast(`已发送 ${sig}`); loadProcs(); } catch (e) { toast(e.message, true); }
    });
  };
  const loadProcs = async () => {
    try { const d = await api('/processes'); procs = d.items || []; renderProcs(); }
    catch (e) { $('#proc-table').innerHTML = `<tbody><tr><td class="note err">${esc(e.message)}</td></tr></tbody>`; }
  };

  let ports = [];
  const renderPorts = backend => {
    $('#fw-backend').textContent = backend || '未检测到防火墙';
    $('#port-table').innerHTML = ports.length ? `<thead><tr><th>端口</th><th>协议</th><th>监听地址</th></tr></thead><tbody>${ports.map(p => `<tr><td>${p.port}</td><td>${esc(p.protocol)}</td><td class="muted">${esc(p.address || '—')}</td></tr>`).join('')}</tbody>` : '<tbody><tr><td class="muted">暂无监听端口</td></tr></tbody>';
  };
  const loadPorts = async () => {
    try { const d = await api('/firewall/ports'); ports = d.items || []; renderPorts(d.backend); }
    catch (e) { $('#port-table').innerHTML = `<tbody><tr><td class="note err">${esc(e.message)}</td></tr></tbody>`; }
  };

  let services = [];
  let svcAvailable = true;
  const renderServices = () => {
    const q = ($('#svc-filter').value || '').trim().toLowerCase();
    const list = services.filter(s => !q || `${s.name} ${s.description}`.toLowerCase().includes(q));
    $('#svc-count').textContent = `${list.length}/${services.length}`;
    const note = $('#svc-note');
    if (!svcAvailable) { $('#svc-table').innerHTML = ''; note.style.display = 'block'; note.textContent = '当前环境未提供 systemctl，无法管理系统服务。'; return; }
    note.style.display = 'none';
    $('#svc-table').innerHTML = `<thead><tr><th>服务</th><th>状态</th><th>描述</th><th></th></tr></thead><tbody>${list.length ? list.slice(0, 150).map(s => `<tr><td>${esc(s.name)}</td><td><span class="badge ${s.active === 'active' ? 'ok' : ''}">${esc(s.active)}</span></td><td class="muted">${esc(s.description || '')}</td><td class="act"><button class="sec" data-svc="${esc(s.name)}" data-act="start">启动</button><button class="sec danger" style="margin-left:4px" data-svc="${esc(s.name)}" data-act="stop">停止</button><button class="sec" style="margin-left:4px" data-svc="${esc(s.name)}" data-act="restart">重启</button></td></tr>`).join('') : '<tr><td class="muted" colspan="4">没有匹配的服务</td></tr>'}</tbody>`;
    $$('[data-svc]', $('#svc-table')).forEach(b => b.onclick = async () => {
      const name = b.dataset.svc, act = b.dataset.act;
      if (!(await uiConfirm(`对服务 ${name} 执行「${act}」？`, '系统服务', { danger: act === 'stop' }))) return;
      try { await api('/services/action', { method: 'POST', body: { name, action: act } }); toast(`服务 ${name}：${act} 完成`); loadServices(); } catch (e) { toast(e.message, true); }
    });
  };
  const loadServices = async () => {
    try {
      const d = await api('/services');
      services = d.items || []; svcAvailable = d.available !== false; renderServices();
    } catch (e) { $('#svc-table').innerHTML = `<tbody><tr><td class="note err">${esc(e.message)}</td></tr></tbody>`; }
  };

  $('#proc-filter').oninput = renderProcs;
  $('#svc-filter').oninput = renderServices;
  $('#fw-apply').onclick = async () => {
    const port = +$('#fw-port').value;
    if (!port || port < 1 || port > 65535) { toast('请输入 1-65535 的端口', true); return; }
    const protocol = $('#fw-proto').value, action = $('#fw-action').value;
    const actTxt = action === 'allow' ? '允许' : '拒绝';
    if (!(await uiConfirm(`向防火墙添加规则：${actTxt} ${protocol.toUpperCase()} ${port}？`, '防火墙规则', { danger: action !== 'allow' }))) return;
    try { const r = await api('/firewall/rule', { method: 'POST', body: { port, protocol, action } }); toast(`规则已应用（${r.backend}）`); $('#fw-port').value = ''; } catch (e) { toast(e.message, true); }
  };
  const loadCyjh = async () => {
    try {
      const info = await api('/cyjh/info');
      $('#cyjh-badge').textContent = info.available ? '可用' : '未找到脚本';
      $('#cyjh-badge').className = 'badge ' + (info.available ? 'ok' : 'warn');
      $('#cyjh-path').innerHTML = `脚本：<code>${esc(info.scriptPath || '—')}</code>；面板以白名单动作调用 <code>cyjh.sh --api</code>，脚本与面板共享真实主机状态。`;
      const quick = [['system_info', '系统信息'], ['bbr_status', 'BBR 状态'], ['bbr_on', '开启 BBR'], ['bbr_off', '关闭 BBR'], ['update_system', '更新系统'], ['clean_system', '系统清理'], ['install_docker', '安装 Docker']];
      $('#cyjh-quick').innerHTML = quick.map(([a, l]) => `<button class="sec" data-cyjh="${a}">${l}</button>`).join('');
      $$('[data-cyjh]').forEach(b => b.onclick = () => runCyjh(b.dataset.cyjh, [], b.dataset.confirm || ''));
    } catch (e) { $('#cyjh-path').textContent = e.message; }
  };
  const runCyjh = async (action, args, confirmText) => {
    if (confirmText && !(await uiConfirm(confirmText, '执行 cyjh.sh 动作'))) return;
    const st = $('#cyjh-status');
    if (st) st.textContent = 'cyjh 执行中…';
    try {
      const r = await api('/cyjh/run', { method: 'POST', body: { action, args: args || [] } });
      const text = (r.ok ? '' : '（命令返回非零退出码）\n') + (r.output || r.error || '(无输出)');
      $('#cyjh-out').textContent = text;
      toast(r.ok ? '执行完成' : '执行失败：' + action, !r.ok);
    } catch (e) { $('#cyjh-out').textContent = e.message; toast(e.message, true); }
    finally { if (st) st.textContent = ''; }
  };
  const pickPorts = () => $('#cyjh-ports').value.trim().split(/\s+/).filter(Boolean);
  const pickPkgs = () => $('#cyjh-pkgs').value.trim().split(/\s+/).filter(Boolean);
  $('#cyjh-open-port').onclick = () => { const p = pickPorts(); if (!p.length) { toast('请输入端口', true); return; } runCyjh('open_port', p); };
  $('#cyjh-close-port').onclick = () => { const p = pickPorts(); if (!p.length) { toast('请输入端口', true); return; } runCyjh('close_port', p); };
  $('#cyjh-swap-btn').onclick = () => { const v = $('#cyjh-swap').value.trim(); if (!v) { toast('请输入大小', true); return; } runCyjh('add_swap', [v]); };
  $('#cyjh-mirror-btn').onclick = () => runCyjh('mirror', [$('#cyjh-mirror').value]);
  $('#cyjh-pkg-install').onclick = () => { const p = pickPkgs(); if (!p.length) { toast('请输入软件包', true); return; } runCyjh('pkg_install', p); };
  $('#cyjh-pkg-remove').onclick = () => { const p = pickPkgs(); if (!p.length) { toast('请输入软件包', true); return; } runCyjh('pkg_remove', p, '确定卸载这些软件包？'); };
  $('#cyjh-svc-btn').onclick = () => { const n = $('#cyjh-svc-name').value.trim(); if (!n) { toast('请输入服务名', true); return; } runCyjh('service', [$('#cyjh-svc-act').value, n]); };
  const loadSystemInfo = async () => {
    try {
      const d = await api('/system/info');
      const osr = d.osRelease || {};
      const ssh = d.ssh || {};
      const swaps = d.swapTotal ? fmtBytes(d.swapTotal - d.swapFree) + ' / ' + fmtBytes(d.swapTotal) : '未启用';
      const memUse = d.memTotal ? fmtBytes(Math.max(0, d.memTotal - d.memAvailable)) + ' / ' + fmtBytes(d.memTotal) : '—';
      const ifaces = (d.interfaces || []).map(i => `<tr><td>${esc(i.name)}</td><td><span class="badge ${i.up ? 'ok' : ''}">${i.up ? 'UP' : 'DOWN'}</span></td><td class="muted">${esc((i.addrs || []).join(', ') || '—')}</td><td class="muted">${esc(i.mac || '—')}</td></tr>`).join('');
      const mounts = (d.mounts || []).map(m => `<tr><td>${esc(m.device)}</td><td>${esc(m.mountpoint)}</td><td class="muted">${esc(m.fstype)}</td></tr>`).join('');
      $('#sys-info').innerHTML = `
        <div class="grid2">
          <div><h3 style="margin-top:0;font-size:14px">主机</h3><table>
            <tr><th style="width:120px">主机名</th><td>${esc(d.hostname || '—')}</td></tr>
            <tr><th>系统</th><td>${esc(osr.PRETTY_NAME || osr.NAME || '—')}</td></tr>
            <tr><th>内核 / 架构</th><td>${esc(d.kernel || '—')} · ${esc(d.arch || '—')}</td></tr>
            <tr><th>时区</th><td>${esc(d.timezone || '—')}</td></tr>
            <tr><th>运行时间</th><td>${d.uptimeSec != null ? fmtUptime(d.uptimeSec) : '—'}</td></tr>
            <tr><th>内存</th><td>${esc(memUse)}</td></tr>
            <tr><th>Swap</th><td>${esc(swaps)}</td></tr>
            <tr><th>DNS</th><td>${esc((d.dns || []).join(', ') || '—')}</td></tr>
            <tr><th>Go 运行时</th><td>${esc(d.goVersion || '—')}</td></tr>
          </table></div>
          <div><h3 style="margin-top:0;font-size:14px">SSH 配置（只读）</h3><table>
            <tr><th style="width:120px">配置文件</th><td>${ssh.available ? '已读取' : '未找到 ' + esc(ssh.configPath || '/etc/ssh/sshd_config')}</td></tr>
            <tr><th>端口</th><td>${esc(ssh.port || '22')}</td></tr>
            <tr><th>密码登录</th><td>${esc(ssh.passwordAuthentication || '未配置')}</td></tr>
            <tr><th>root 登录</th><td>${esc(ssh.permitRootLogin || '未配置')}</td></tr>
          </table>
          <h3 style="font-size:14px">网卡</h3><div class="table-wrap"><table><thead><tr><th>名称</th><th>状态</th><th>地址</th><th>MAC</th></tr></thead><tbody>${ifaces || '<tr><td class="muted" colspan="4">无网卡信息</td></tr>'}</tbody></table></div></div>
        </div>
        <h3 style="font-size:14px">挂载点</h3><div class="table-wrap"><table><thead><tr><th>设备</th><th>挂载点</th><th>文件系统</th></tr></thead><tbody>${mounts || '<tr><td class="muted" colspan="3">无挂载信息</td></tr>'}</tbody></table></div>`;
    } catch (e) { $('#sys-info').textContent = e.message; }
  };
  const loadAll = async () => {
    await Promise.all([loadProcs(), loadPorts(), loadServices(), loadSystemInfo(), loadCyjh()]);
    $('#sys-meta').textContent = `更新于 ${new Date().toLocaleTimeString()}`;
  };
  $('#sys-refresh').onclick = () => loadAll().catch(e => toast(e.message, true));
  await loadAll();
};

/* --- files --------------------------------------------------------------- */

let filesState = { path: '/', editorPath: '', entries: [] };
let filesOriginal = '';

function syncFileEditorState() {
  const ta = $('#files-content'), btn = $('#files-save');
  if (!ta || !btn) return;
  const changed = ta.value !== filesOriginal;
  btn.disabled = !changed;
  const msg = $('#files-save-msg');
  if (msg && (changed || msg.textContent === '有未保存修改')) msg.textContent = changed ? '有未保存修改' : '';
}
views.files = async () => {
  filesState.search = null;
  await loadFiles(filesState.path, true);
};

async function loadFiles(path, renderShell) {
  const data = await api('/files/list?path=' + encodeURIComponent(path));
  filesState.path = data.path;
  filesState.parent = data.parent || '';
  filesState.entries = data.entries || [];
  filesState.search = null;
  if (renderShell || !$('#files-table')) {
    main().innerHTML = `
      <div class="card">
        <h2>文件管理</h2>
        <div class="toolbar">
          <input id="files-path" class="grow" value="${esc(data.path)}" placeholder="绝对路径">
          <button class="sec" id="files-go">打开</button>
          <button class="sec" id="files-up">上级</button>
          <select id="files-quick"><option value="">快捷路径…</option><option value="/">/</option><option value="/root">/root</option><option value="/tmp">/tmp</option><option value="/var/log">/var/log</option><option value="/var/www">/var/www</option><option value="/home">/home</option></select>
        </div>
        <div class="toolbar">
          <button class="sec" id="files-mkdir">新建目录</button>
          <button class="sec" id="files-create">新建文件</button>
          <label class="sec" style="display:inline-flex;align-items:center;height:32px;padding:0 12px;border:1px solid var(--line-strong);border-radius:6px;cursor:pointer;font-size:13px">上传<input id="files-upload" type="file" style="display:none"></label>
          <input id="files-search" class="grow" placeholder="在当前目录递归搜索文件名…">
          <button class="sec" id="files-search-btn">搜索</button>
          <button class="sec" id="files-search-clear" style="display:none">返回目录</button>
        </div>
        <div id="files-search-info" class="note" style="display:none"></div>
        <div class="table-wrap"><table id="files-table"></table></div>
      </div>
      <div class="card editor" id="files-editor" style="display:none">
        <h2>编辑文件 <span id="files-editor-path" class="muted" style="font-weight:400"></span></h2>
        <textarea id="files-content" spellcheck="false"></textarea>
        <div class="toolbar" style="margin-top:10px"><button id="files-save">保存</button><button class="sec" id="files-close">关闭</button><span id="files-save-msg" class="muted"></span></div>
      </div>`;
    $('#files-go').onclick = () => { filesState.path = $('#files-path').value.trim() || '/'; loadFiles(filesState.path).catch(e => toast(e.message, true)); };
    $('#files-up').onclick = () => { if (filesState.parent) { filesState.path = filesState.parent; loadFiles(filesState.path).catch(e => toast(e.message, true)); } };
    $('#files-quick').onchange = ev => { if (ev.target.value) { filesState.path = ev.target.value; loadFiles(filesState.path).catch(e => toast(e.message, true)); } };
    $('#files-mkdir').onclick = async () => {
      const name = await uiPrompt('输入新目录名称', '', '新建目录');
      if (!name) return;
      try { await api('/files/mkdir', { method: 'POST', body: { path: joinPath(filesState.path, name) } }); toast('目录已创建'); loadFiles(filesState.path); } catch (e) { toast(e.message, true); }
    };
    $('#files-create').onclick = async () => {
      const name = await uiPrompt('输入新文件名', '', '新建文件');
      if (!name) return;
      try { await api('/files/create', { method: 'POST', body: { path: joinPath(filesState.path, name), content: '' } }); toast('文件已创建'); loadFiles(filesState.path); } catch (e) { toast(e.message, true); }
    };
    $('#files-upload').onchange = async (ev) => {
      const file = ev.target.files[0];
      if (!file) return;
      const fd = new FormData();
      fd.append('file', file);
      try {
        await api('/files/upload?dir=' + encodeURIComponent(filesState.path), { method: 'POST', body: fd });
        toast('上传完成：' + file.name);
        loadFiles(filesState.path);
      } catch (e) { toast(e.message, true); }
      ev.target.value = '';
    };
    $('#files-search-btn').onclick = () => runFileSearch();
    $('#files-search').onkeydown = ev => { if (ev.key === 'Enter') { ev.preventDefault(); runFileSearch(); } };
    $('#files-search-clear').onclick = () => loadFiles(filesState.path).catch(e => toast(e.message, true));
    $('#files-save').onclick = async () => {
      try {
        const content = $('#files-content').value;
        const r = await api('/files/write', { method: 'POST', body: { path: filesState.editorPath, content } });
        filesOriginal = content;
        syncFileEditorState();
        $('#files-save-msg').textContent = `已保存 (${fmtBytes(r.size)})`;
        toast('已保存');
      } catch (e) { toast(e.message, true); }
    };
    $('#files-content').oninput = syncFileEditorState;
    $('#files-close').onclick = () => { $('#files-editor').style.display = 'none'; };
  }
  renderFileRows();
}

function refreshFiles() {
  if (filesState.search) return runFileSearch(filesState.search.base, filesState.search.query);
  return loadFiles(filesState.path).catch(e => toast(e.message, true));
}

async function runFileSearch(base, query) {
  base = base || filesState.path;
  const q = query !== undefined ? query : ($('#files-search') ? $('#files-search').value.trim() : '');
  if (!q) { toast('请输入搜索关键词', true); return; }
  try {
    const d = await api(`/files/search?path=${encodeURIComponent(base)}&q=${encodeURIComponent(q)}&limit=100`);
    filesState.search = { base: d.base || base, query: d.query || q };
    filesState.entries = d.items || [];
    if ($('#files-search-info')) {
      $('#files-search-info').style.display = 'block';
      $('#files-search-info').textContent = `在 ${filesState.search.base} 下搜索 “${filesState.search.query}”：${filesState.entries.length} 条${d.truncated ? '（已截断）' : ''}`;
    }
    if ($('#files-search-clear')) $('#files-search-clear').style.display = '';
    if ($('#files-search')) $('#files-search').value = filesState.search.query;
    renderFileRows();
  } catch (e) { toast(e.message, true); }
}

function renderFileRows() {
  const table = $('#files-table');
  if (!table) return;
  $('#files-path').value = filesState.search ? filesState.search.base : filesState.path;
  if (!filesState.search && $('#files-search-info')) {
    $('#files-search-info').style.display = 'none';
    if ($('#files-search-clear')) $('#files-search-clear').style.display = 'none';
    if ($('#files-search')) $('#files-search').value = '';
  }
  const rows = filesState.entries.map((en, idx) => {
    const canExtract = !en.isDir && /\.(tar\.gz|tgz|zip)$/i.test(en.name);
    return `<tr>
      <td>${en.isDir ? '📁' : '📄'} ${esc(en.name)}${en.isSymlink ? ' <span class="badge">链接</span>' : ''}</td>
      <td class="muted">${en.isDir ? '—' : fmtBytes(en.size)}</td>
      <td class="muted">${esc(en.mode || '')}</td>
      <td class="muted">${fmtTime(en.modTime)}</td>
      <td class="act">
        ${en.isDir ? `<button class="sec" data-open="${idx}">打开</button>` : `<button class="sec" data-edit="${idx}">编辑</button><a class="sec" style="margin-left:4px" href="/api/v2/files/download?path=${encodeURIComponent(en.path)}">下载</a>`}
        <button class="sec" style="margin-left:4px" data-rename="${idx}">重命名</button>
        <button class="sec" style="margin-left:4px" data-chmod="${idx}">权限</button>
        <button class="sec" style="margin-left:4px" data-copy="${idx}">复制</button>
        <button class="sec" style="margin-left:4px" data-compress="${idx}">压缩</button>
        ${canExtract ? `<button class="sec" style="margin-left:4px" data-extract="${idx}">解压</button>` : ''}
        <button class="sec danger" style="margin-left:4px" data-del="${idx}">删除</button>
      </td>
    </tr>`;
  }).join('') || `<tr><td class="muted">${filesState.search ? '没有匹配的文件' : '空目录'}</td></tr>`;
  table.innerHTML = `<thead><tr><th>名称</th><th>大小</th><th>权限</th><th>修改时间</th><th></th></tr></thead><tbody>${rows}</tbody>`;
  const entryAt = b => filesState.entries[+(b.dataset.open ?? b.dataset.edit ?? b.dataset.rename ?? b.dataset.chmod ?? b.dataset.copy ?? b.dataset.compress ?? b.dataset.extract ?? b.dataset.del)];
  $$('[data-open]', table).forEach(b => b.onclick = () => {
    const en = entryAt(b);
    filesState.search = null;
    filesState.path = en.path;
    loadFiles(filesState.path).catch(e => toast(e.message, true));
  });
  $$('[data-edit]', table).forEach(b => b.onclick = async () => {
    const en = entryAt(b);
    try {
      const f = await api('/files/read?path=' + encodeURIComponent(en.path));
      filesState.editorPath = f.path;
      $('#files-editor').style.display = 'block';
      $('#files-editor-path').textContent = f.path;
      $('#files-content').value = f.content;
      filesOriginal = f.content;
      syncFileEditorState();
      $('#files-save-msg').textContent = '';
      $('#files-content').focus();
    } catch (e) { toast(e.message, true); }
  });
  $$('[data-rename]', table).forEach(b => b.onclick = async () => {
    const en = entryAt(b);
    const name = await uiPrompt('输入新名称（或完整路径）', en.name, '重命名');
    if (!name) return;
    const target = name.includes('/') ? name : joinPath(en.path.slice(0, en.path.lastIndexOf('/')) || '/', name);
    try { await api('/files/rename', { method: 'POST', body: { path: en.path, newPath: target } }); toast('已重命名'); refreshFiles(); } catch (e) { toast(e.message, true); }
  });
  $$('[data-chmod]', table).forEach(b => b.onclick = async () => {
    const en = entryAt(b);
    const guess = en.isDir ? '755' : '644';
    const mode = await uiPrompt('输入八进制权限（如 644 / 755）', guess, '修改权限');
    if (mode === null) return;
    try { await api('/files/chmod', { method: 'POST', body: { path: en.path, mode } }); toast('权限已修改'); refreshFiles(); } catch (e) { toast(e.message, true); }
  });
  $$('[data-copy]', table).forEach(b => b.onclick = async () => {
    const en = entryAt(b);
    const target = await uiPrompt('输入目标路径', en.path + '.copy', '复制文件/目录');
    if (!target) return;
    try { const r = await api('/files/copy', { method: 'POST', body: { path: en.path, target } }); toast(`已复制 ${r.files} 个文件`); refreshFiles(); } catch (e) { toast(e.message, true); }
  });
  $$('[data-compress]', table).forEach(b => b.onclick = async () => {
    const en = entryAt(b);
    if (!(await uiConfirm(`将 ${en.name} 压缩为 tar.gz 归档（保存在同目录）？`, '压缩'))) return;
    try { const r = await api('/files/compress', { method: 'POST', body: { path: en.path, format: 'tar.gz' } }); toast(`已压缩：${r.path.split('/').pop()}`); refreshFiles(); } catch (e) { toast(e.message, true); }
  });
  $$('[data-extract]', table).forEach(b => b.onclick = async () => {
    const en = entryAt(b);
    const dir = en.path.slice(0, en.path.lastIndexOf('/')) || '/';
    const target = await uiPrompt('解压到目录', joinPath(dir, en.name.replace(/\.(tar\.gz|tgz|zip)$/i, '') + '-extracted'), '解压归档');
    if (!target) return;
    try { const r = await api('/files/extract', { method: 'POST', body: { path: en.path, target } }); toast(`已解压 ${r.files} 个文件到 ${r.path}`); refreshFiles(); } catch (e) { toast(e.message, true); }
  });
  $$('[data-del]', table).forEach(b => b.onclick = async () => {
    const en = entryAt(b);
    if (!(await uiConfirm(`确定删除 ${en.path}？`, '删除文件'))) return;
    try { await api('/files/delete', { method: 'POST', body: { path: en.path } }); toast('已删除'); refreshFiles(); } catch (e) { toast(e.message, true); }
  });
}

function joinPath(dir, name) {
  if (!dir) return '/' + name;
  return (dir.endsWith('/') ? dir : dir + '/') + name;
}

/* --- terminal ------------------------------------------------------------ */

views.terminal = async () => {
  main().innerHTML = `
    <div class="card term-card">
      <div class="term-head">
        <h2>终端 <span class="muted" style="font-weight:400">多标签会话 · 支持快捷命令 / 复制粘贴 / 字号 / 全屏</span></h2>
        <div class="term-head-actions">
          <button class="sec" id="term-font-dec" title="减小字号">A-</button>
          <button class="sec" id="term-font-inc" title="增大字号">A+</button>
          <button class="sec" id="term-copy" title="复制当前终端内容">复制</button>
          <button class="sec" id="term-paste" title="粘贴到终端">粘贴</button>
          <button class="sec" id="term-full" title="全屏切换">全屏</button>
        </div>
      </div>
      <div class="term-layout">
        <aside class="term-node-side">
          <div class="term-node-title">节点</div>
          <div id="term-nodes" class="term-nodes"><button class="term-node on" data-node-id="">本机</button></div>
          <div class="term-node-tip">点击节点切换终端</div>
        </aside>
        <div class="term-main">
      <div id="term-tabs" class="term-tabs"></div>
      <div class="term-wrap" id="term-wrap">
        <div id="term" class="term" tabindex="0"></div>
        <div class="term-mobile-keys">
          <button class="sec" data-term-key="esc">Esc</button>
          <button class="sec" data-term-key="tab">Tab</button>
          <button class="sec" data-term-key="ctrlc">Ctrl+C</button>
          <button class="sec" data-term-key="ctrld">Ctrl+D</button>
          <button class="sec" data-term-key="up">↑</button>
          <button class="sec" data-term-key="down">↓</button>
          <button class="sec" data-term-key="left">←</button>
          <button class="sec" data-term-key="right">→</button>
        </div>
      </div>
      <div class="term-cmdbar">
        <span class="term-cmd-prompt">$</span>
        <input id="term-cmd-input" class="term-cmd-input" placeholder="输入命令后回车发送（支持整行命令，发送时自动带回车）" autocomplete="off" spellcheck="false">
        <button id="term-cmd-send" class="primary">发送</button>
      </div>
      <div class="toolbar term-toolbar">
        <button id="term-new">新建标签</button>
        <button class="sec" id="term-clear">清屏</button>
        <button class="sec" id="term-reconnect">重新连接</button>
        <select id="term-quick-cmd" class="term-quick-cmd" title="快捷命令">
          <option value="">快捷命令…</option>
          <option value="htop">系统监视 htop</option>
          <option value="df -h">磁盘占用 df -h</option>
          <option value="free -h">内存情况 free -h</option>
          <option value="ip a">查看 IP ip a</option>
          <option value="docker ps">Docker 容器 docker ps</option>
          <option value="systemctl --failed">失败服务检查</option>
          <option value="journalctl -n 50 --no-pager">最近系统日志</option>
        </select>
        <span class="term-status-badge" id="term-status">正在连接…</span>
        <span class="spacer"></span>
        <span class="muted" id="term-tip">Ctrl+C 中断 · Tab 补全 · ↑/↓ 历史 · 右键粘贴</span>
      </div>
        </div>
      </div>
    </div>`;
  const term = $('#term');
  const tabs = [];
  let seq = 0;
  let activeTab = null;
  let termFontSize = +(localStorage.getItem('cpanel_term_font') || 14);
  const decoder = new TextDecoder();
  const alive = () => document.body.contains(term);
  const clean = text => text.replace(/\x1b\[[0-9;?]*[ -/]*[@-~]/g, '').replace(/\x1b\][^\x07]*\x07/g, '');
  const setStatus = t => {
    const el = $('#term-status');
    if (!alive() || !el) return;
    el.textContent = t;
    el.className = 'term-status-badge ' + (t.includes('已连接') ? 'ok' : (t.includes('关闭') || t.includes('出错') ? 'bad' : 'pending'));
  };
  const applyFont = () => { if (alive()) term.style.fontSize = termFontSize + 'px'; localStorage.setItem('cpanel_term_font', String(termFontSize)); };
  const syncWs = () => {
    if (activeTab && activeTab.ws) state.ws = activeTab.ws;
    state.wsList = tabs.map(t => t.ws).filter(Boolean);
  };
  const renderTabs = () => {
    const box = $('#term-tabs');
    if (!box) return;
    box.innerHTML = tabs.map(t => `<div class="term-tab ${t === activeTab ? 'on' : ''}" data-term-tab="${t.id}"><span class="term-tab-dot ${t.status === '已连接' ? 'on' : ''}"></span><span>${esc(t.title)}</span><span class="term-tab-close" data-term-close="${t.id}">×</span></div>`).join('');
    $$('[data-term-tab]', box).forEach(el => el.onclick = ev => {
      if (ev.target.dataset.termClose) return;
      const t = tabs.find(x => String(x.id) === el.dataset.termTab);
      if (t) switchTab(t);
    });
    $$('[data-term-close]', box).forEach(el => el.onclick = ev => {
      ev.stopPropagation();
      const t = tabs.find(x => String(x.id) === el.dataset.termClose);
      if (t) closeTab(t);
    });
  };
  const renderTerm = () => {
    if (!alive()) return;
    term.textContent = activeTab ? activeTab.output : '';
    term.scrollTop = term.scrollHeight;
    setStatus(activeTab ? activeTab.status : '无会话');
    renderTabs();
  };
  const switchTab = tab => {
    activeTab = tab;
    syncWs();
    renderTabs();
    renderTerm();
    if (alive()) term.focus();
  };
  const connectTab = tab => {
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const wsPath = tab.nodeId ? `/api/v2/core/cluster/hosts/${encodeURIComponent(tab.nodeId)}/terminal/ws` : '/api/v2/terminal/ws';
    const ws = new WebSocket(`${proto}//${location.host}${wsPath}`);
    ws.binaryType = 'arraybuffer';
    tab.ws = ws;
    tab.status = '正在连接…';
    syncWs();
    renderTabs();
    ws.onopen = () => { tab.status = '已连接'; if (tab === activeTab) { setStatus('已连接'); term.focus(); } renderTabs(); };
    ws.onclose = () => { tab.status = '连接已关闭'; if (tab === activeTab) setStatus('连接已关闭'); renderTabs(); };
    ws.onerror = () => { tab.status = '连接出错'; if (tab === activeTab) setStatus('连接出错'); renderTabs(); };
    ws.onmessage = ev => {
      const text = typeof ev.data === 'string' ? ev.data : decoder.decode(new Uint8Array(ev.data));
      tab.output += clean(text);
      if (tab.output.length > 240000) tab.output = tab.output.slice(-120000);
      if (tab === activeTab && alive()) {
        const nearBottom = term.scrollHeight - term.scrollTop - term.clientHeight < 60;
        term.textContent = tab.output;
        if (nearBottom) term.scrollTop = term.scrollHeight;
      }
    };
  };
  const newTab = () => {
    seq++;
    const tab = { id: seq, title: '终端 ' + seq, ws: null, output: '', status: '正在连接…', nodeId: null };
    tabs.push(tab);
    connectTab(tab);
    switchTab(tab);
  };
  const closeTab = tab => {
    try { if (tab.ws) tab.ws.close(); } catch (e) { }
    const idx = tabs.indexOf(tab);
    if (idx >= 0) tabs.splice(idx, 1);
    if (activeTab === tab) {
      activeTab = tabs[Math.min(idx, tabs.length - 1)] || null;
      if (!activeTab) { newTab(); return; }
      syncWs();
      renderTabs();
      renderTerm();
    } else {
      syncWs();
      renderTabs();
    }
  };
  const sendRaw = str => { if (activeTab && activeTab.ws && activeTab.ws.readyState === 1) activeTab.ws.send(str); };
  term.onkeydown = ev => {
    if (!activeTab || !activeTab.ws || activeTab.ws.readyState !== 1) return;
    let out = '';
    if (ev.key === 'Enter') out = '\r';
    else if (ev.key === 'Backspace') out = '\x7f';
    else if (ev.key === 'Tab') out = '\t';
    else if (ev.key === 'Escape') out = '\x1b';
    else if (ev.key === 'ArrowUp') out = '\x1b[A';
    else if (ev.key === 'ArrowDown') out = '\x1b[B';
    else if (ev.key === 'ArrowRight') out = '\x1b[C';
    else if (ev.key === 'ArrowLeft') out = '\x1b[D';
    else if (ev.ctrlKey && ev.key.toLowerCase() === 'c' && String(window.getSelection())) { return; }
    else if (ev.ctrlKey && ev.key.length === 1) out = String.fromCharCode(ev.key.toUpperCase().charCodeAt(0) - 64);
    else if (ev.key.length === 1 && !ev.ctrlKey && !ev.metaKey) out = ev.key;
    if (out) { ev.preventDefault(); activeTab.ws.send(out); }
  };
  term.onpaste = ev => {
    ev.preventDefault();
    const text = (ev.clipboardData || window.clipboardData).getData('text');
    if (text) sendRaw(text);
  };
  term.oncontextmenu = ev => {
    ev.preventDefault();
    navigator.clipboard && navigator.clipboard.readText && navigator.clipboard.readText().then(t => t && sendRaw(t)).catch(() => { });
  };
  $$('[data-term-key]').forEach(btn => btn.onclick = () => {
    const map = { esc: '\x1b', tab: '\t', ctrlc: '\x03', ctrld: '\x04', up: '\x1b[A', down: '\x1b[B', left: '\x1b[D', right: '\x1b[C' };
    sendRaw(map[btn.dataset.termKey] || '');
    if (alive()) term.focus();
  });
  $('#term-new').onclick = () => newTab();
  $('#term-clear').onclick = () => { if (activeTab) { activeTab.output = ''; renderTerm(); } if (alive()) term.focus(); };
  $('#term-reconnect').onclick = () => {
    if (!activeTab) return;
    try { if (activeTab.ws) activeTab.ws.close(); } catch (e) { }
    activeTab.output += '\r\n[重新连接…]\r\n';
    connectTab(activeTab);
    renderTerm();
  };
  $('#term-font-dec').onclick = () => { termFontSize = Math.max(11, termFontSize - 1); applyFont(); term.focus(); };
  $('#term-font-inc').onclick = () => { termFontSize = Math.min(22, termFontSize + 1); applyFont(); term.focus(); };
  $('#term-copy').onclick = async () => {
    const txt = (activeTab && activeTab.output) || '';
    try { await navigator.clipboard.writeText(txt); toast('已复制终端输出'); } catch (e) { toast('复制失败', true); }
  };
  $('#term-paste').onclick = async () => {
    try { const t = await navigator.clipboard.readText(); if (t) { sendRaw(t); toast('已粘贴'); } } catch (e) { toast('请允许剪贴板权限，或直接在终端右键粘贴', true); }
    if (alive()) term.focus();
  };
  $('#term-full').onclick = () => {
    const card = document.querySelector('.term-card');
    if (!card) return;
    if (!document.fullscreenElement) { card.requestFullscreen && card.requestFullscreen(); }
    else { document.exitFullscreen && document.exitFullscreen(); }
  };
  const quickSel = $('#term-quick-cmd');
  if (quickSel) quickSel.onchange = () => {
    const cmd = quickSel.value;
    if (!cmd) return;
    sendRaw(cmd + '\r');
    quickSel.value = '';
    if (alive()) term.focus();
  };
  const cmdInput = $('#term-cmd-input');
  const cmdSend = $('#term-cmd-send');
  const cmdHistory = [];
  let cmdHistIdx = -1;
  const sendCommand = () => {
    if (!cmdInput) return;
    const v = cmdInput.value;
    if (!activeTab || !activeTab.ws || activeTab.ws.readyState !== 1) { toast('终端尚未连接', true); return; }
    if (v) { cmdHistory.push(v); cmdHistIdx = cmdHistory.length; }
    sendRaw(v + '\r');
    cmdInput.value = '';
    if (alive()) term.focus();
  };
  if (cmdSend) cmdSend.onclick = sendCommand;
  if (cmdInput) {
    cmdInput.addEventListener('keydown', ev => {
      if (ev.key === 'Enter') { ev.preventDefault(); sendCommand(); }
      else if (ev.key === 'ArrowUp' && cmdHistory.length) {
        ev.preventDefault();
        cmdHistIdx = Math.max(0, cmdHistIdx - 1);
        cmdInput.value = cmdHistory[cmdHistIdx] || '';
      } else if (ev.key === 'ArrowDown' && cmdHistory.length) {
        ev.preventDefault();
        cmdHistIdx = Math.min(cmdHistory.length, cmdHistIdx + 1);
        cmdInput.value = cmdHistory[cmdHistIdx] || '';
      }
    });
  }
  // ---- 集群节点菜单（始终显示） ----
  const nodeBox = $('#term-nodes');
  const loadNodes = async () => {
    if (!nodeBox) return;
    let nodes = [];
    try {
      const d = await api('/core/cluster/hosts');
      nodes = (d && (d.items || d.hosts || d.nodes || d)) || [];
      if (!Array.isArray(nodes)) nodes = [];
    } catch (e) { nodes = []; }
    const cur = activeTab ? (activeTab.nodeId || '') : '';
    nodeBox.innerHTML = `<button class="term-node ${cur === '' ? 'on' : ''}" data-node-id="">本机</button>` +
      (nodes.length ? nodes.map(n => `<button class="term-node ${cur === String(n.id || n.nodeId || '') ? 'on' : ''}" data-node-id="${esc(String(n.id || n.nodeId || ''))}" title="${esc(n.url || n.address || '')}"><span class="term-node-dot ${['online','ok','connected'].includes(String(n.status || n.state || '').toLowerCase()) ? 'on' : ''}"></span>${esc(n.name || n.hostname || n.id || '节点')}</button>`).join('')
        : '<div class="term-node-empty">暂无其他集群节点</div>');
    $$('[data-node-id]', nodeBox).forEach(btn => btn.onclick = () => {
      const nid = btn.dataset.nodeId || '';
      if (!activeTab) return;
      activeTab.nodeId = nid || null;
      activeTab.title = (nid ? (btn.textContent || '节点').trim() : '终端 ' + activeTab.id);
      try { if (activeTab.ws) activeTab.ws.close(); } catch (e) { }
      activeTab.output = '';
      connectTab(activeTab);
      switchTab(activeTab);
      loadNodes();
    });
  };
  loadNodes();
  applyFont();
  newTab();
};

/* --- containers ---------------------------------------------------------- */

views.containers = async () => {
  const tabs = [['containers', '容器'], ['images', '镜像'], ['networks', '网络'], ['volumes', '卷'], ['compose', 'Compose 项目']];
  let tab = state.containersTab || 'containers';
  let logState = { id: '', name: '', raw: '', tail: 200, search: '', timer: null };
  const stopLogTimer = () => { if (logState.timer) { clearInterval(logState.timer); logState.timer = null; } };
  const logRender = () => {
    const box = $('#log-lines');
    if (!box) return;
    const raw = logState.raw || '';
    const all = raw ? raw.replace(/\r\n/g, '\n').split('\n') : [];
    const q = (logState.search || '').trim().toLowerCase();
    const lines = q ? all.filter(l => l.toLowerCase().includes(q)) : all;
    const meta = $('#log-meta');
    if (meta) meta.textContent = raw ? `${lines.length}${q ? ' / ' + all.length : ''} 行 · ${new Date().toLocaleTimeString()}` : '暂无日志';
    if (!raw) { box.innerHTML = '<div class="log-empty">暂无日志输出</div>'; return; }
    if (!lines.length) { box.innerHTML = '<div class="log-empty">没有匹配该关键词的日志</div>'; return; }
    box.innerHTML = lines.map((line, i) => {
      const cls = /(^|\s)(error|err|fatal|panic|exception|fail|failed)(\s|:|$)/i.test(line) ? 'log-err' : /(^|\s)(warn|warning)(\s|:|$)/i.test(line) ? 'log-warn' : '';
      return `<div class="log-line ${cls}"><span class="log-no">${i + 1}</span><span class="log-text">${esc(line)}</span></div>`;
    }).join('');
  };
  const logFetch = async silent => {
    if (!logState.id) return;
    const meta = $('#log-meta');
    if (meta && !silent) meta.textContent = '加载中…';
    try {
      const r = await api('/containers/logs?id=' + encodeURIComponent(logState.id) + '&tail=' + logState.tail);
      if (!document.getElementById('container-logs')) { stopLogTimer(); return; }
      logState.raw = r.logs || '';
      logRender();
    } catch (e) {
      if (meta) meta.textContent = '加载失败：' + e.message;
      toast(e.message, true);
    }
  };
  const bindLogTools = () => {
    const tailSel = $('#log-tail');
    if (!tailSel) return;
    tailSel.onchange = () => { logState.tail = +tailSel.value || 200; logFetch(); };
    $('#log-search').oninput = () => { logState.search = $('#log-search').value; logRender(); };
    $('#log-refresh').onclick = () => logFetch();
    $('#log-copy').onclick = () => copyToClipboard(logState.raw || '', '容器日志已复制');
    $('#log-download').onclick = () => {
      const blob = new Blob([logState.raw || ''], { type: 'text/plain;charset=utf-8' });
      const a = document.createElement('a');
      a.href = URL.createObjectURL(blob);
      a.download = (logState.name || 'container').replace(/[^A-Za-z0-9_.-]/g, '_') + '.log';
      a.click();
      setTimeout(() => URL.revokeObjectURL(a.href), 1000);
    };
    $('#log-close').onclick = () => { stopLogTimer(); $('#container-logs').style.display = 'none'; };
    $('#log-auto').onchange = () => {
      stopLogTimer();
      if ($('#log-auto').checked) {
        logState.timer = setInterval(() => {
          if (!document.getElementById('container-logs')) { stopLogTimer(); return; }
          if ($('#container-logs').style.display !== 'none') logFetch(true);
        }, 3000);
      }
    };
  };
  main().innerHTML = `
    <div class="card"><div class="toolbar" id="ct-tabs" style="margin-bottom:0"></div></div>
    <div id="ct-panel"><div class="card muted">加载中…</div></div>`;
  const renderTabs = () => {
    const bar = $('#ct-tabs');
    if (!bar) return;
    bar.innerHTML = tabs.map(([k, l]) => `<button class="${k === tab ? '' : 'sec'}" data-ct-tab="${k}">${l}</button>`).join('');
    $$('[data-ct-tab]', bar).forEach(b => b.onclick = () => { tab = b.dataset.ctTab; state.containersTab = tab; renderTabs(); load().catch(e => toast(e.message, true)); });
  };
  const load = async () => {
    const panel = $('#ct-panel');
    if (!panel) return;
    if (tab !== 'containers') stopLogTimer();
    if (tab === 'containers') {
      const data = await api('/containers');
      const rows = (data.items || []).map(c => `
        <tr>
          <td><code>${esc(String(c.ID || '').slice(0, 12))}</code></td>
          <td>${esc(c.Names || c.Name || '')}</td>
          <td class="muted">${esc(c.Image || '')}</td>
          <td><span class="badge ${String(c.State || '').toLowerCase() === 'running' ? 'ok' : ''}">${esc(c.State || '')}</span></td>
          <td class="muted">${esc(c.Ports || '')}</td>
          <td class="act">
            <button class="sec" data-act="start" data-name="${esc(c.Names || c.ID)}">启动</button>
            <button class="sec" data-act="stop" data-name="${esc(c.Names || c.ID)}">停止</button>
            <button class="sec" data-act="restart" data-name="${esc(c.Names || c.ID)}">重启</button>
            <button class="sec" data-logs="${esc(c.ID)}" data-name="${esc(c.Names || c.Name || c.ID)}">日志</button>
            <button class="sec danger" data-act="remove" data-name="${esc(c.Names || c.ID)}">删除</button>
          </td>
        </tr>`).join('') || '<tr><td class="muted" colspan="6">暂无容器（Docker 未安装或没有容器）</td></tr>';
      stopLogTimer();
      panel.innerHTML = `<div class="card"><h2>容器 <span class="badge">${data.total || 0}</span></h2><div class="table-wrap"><table><thead><tr><th>ID</th><th>名称</th><th>镜像</th><th>状态</th><th>端口</th><th></th></tr></thead><tbody>${rows}</tbody></table></div></div><div class="card" id="container-logs" style="display:none"><div class="log-head"><h2 style="margin:0">容器日志 <span class="badge" id="log-container-name"></span></h2><span class="muted" id="log-meta"></span></div><div class="log-toolbar"><select id="log-tail"><option value="100">最近 100 行</option><option value="200" selected>最近 200 行</option><option value="500">最近 500 行</option><option value="1000">最近 1000 行</option></select><input id="log-search" class="grow" placeholder="过滤日志关键词，如 error / timeout…"><label class="muted" style="display:flex;align-items:center;gap:4px"><input id="log-auto" type="checkbox" style="width:auto"> 自动刷新（3s）</label><button class="sec" id="log-refresh">刷新</button><button class="sec" id="log-copy">复制</button><button class="sec" id="log-download">下载</button><button class="sec" id="log-close">关闭</button></div><div class="log-viewer" id="log-lines"><div class="log-empty">点击容器行的「日志」按钮查看日志</div></div></div>`;
      bindLogTools();
      $$('[data-act]', panel).forEach(b => b.onclick = async () => {
        const action = b.dataset.act;
        if (action === 'remove' && !(await uiConfirm('确定删除容器 ' + b.dataset.name + '？', '删除容器'))) return;
        try { await api('/containers/action', { method: 'POST', body: { id: b.dataset.name, action } }); toast('操作成功'); load(); } catch (e) { toast(e.message, true); }
      });
      $$('[data-logs]', panel).forEach(b => b.onclick = async () => {
        logState.id = b.dataset.logs;
        logState.name = b.dataset.name || b.dataset.logs;
        logState.raw = '';
        logState.search = '';
        const s = $('#log-search');
        if (s) s.value = '';
        const sel = $('#log-tail');
        logState.tail = sel ? (+sel.value || 200) : 200;
        $('#container-logs').style.display = 'block';
        $('#log-container-name').textContent = logState.name;
        bindLogTools();
        await logFetch();
        $('#container-logs').scrollIntoView({ behavior: 'smooth' });
      });
      return;
    }
    if (tab === 'images') {
      const data = await api('/images');
      const rows = (data.items || []).map(i => `
        <tr>
          <td><code>${esc(String(i.ID || '').slice(0, 19))}</code></td>
          <td>${esc(i.Repository || '')}</td><td class="muted">${esc(i.Tag || '')}</td>
          <td class="muted">${esc(i.Size || '')}</td><td class="muted">${esc(i.CreatedAt || i.CreatedSince || '')}</td>
          <td class="act"><button class="sec danger" data-img-del="${esc(i.ID || '')}">删除</button></td>
        </tr>`).join('') || '<tr><td class="muted" colspan="6">暂无镜像</td></tr>';
      panel.innerHTML = `<div class="card"><h2>镜像 <span class="badge">${data.total || 0}</span></h2>
        <div class="toolbar"><input id="img-pull-input" class="grow" placeholder="镜像名，例如 nginx:latest"><button id="img-pull-btn">拉取镜像</button></div>
        <div class="table-wrap"><table><thead><tr><th>ID</th><th>仓库</th><th>标签</th><th>大小</th><th>创建时间</th><th></th></tr></thead><tbody>${rows}</tbody></table></div></div>`;
      $('#img-pull-btn').onclick = async () => {
        const image = $('#img-pull-input').value.trim();
        if (!image) { toast('请输入镜像名', true); return; }
        const btn = $('#img-pull-btn'); btn.disabled = true; btn.textContent = '拉取中…';
        try { await api('/images/pull', { method: 'POST', body: { image } }); toast('拉取完成'); load(); }
        catch (e) { toast(e.message, true); btn.disabled = false; btn.textContent = '拉取镜像'; }
      };
      $$('[data-img-del]', panel).forEach(b => b.onclick = async () => {
        if (!(await uiConfirm('删除镜像 ' + b.dataset.imgDel + '？', '删除镜像'))) return;
        try { await api('/images/remove', { method: 'POST', body: { image: b.dataset.imgDel } }); toast('已删除'); load(); } catch (e) { toast(e.message, true); }
      });
      return;
    }
    if (tab === 'networks') {
      const data = await api('/networks');
      const rows = (data.items || []).map(n => `
        <tr><td><code>${esc(n.ID || '')}</code></td><td>${esc(n.Name || '')}</td><td class="muted">${esc(n.Driver || '')}</td><td class="muted">${esc(n.Scope || '')}</td>
        <td class="act"><button class="sec danger" data-net-del="${esc(n.ID || n.Name || '')}">删除</button></td></tr>`).join('') || '<tr><td class="muted" colspan="5">暂无网络</td></tr>';
      panel.innerHTML = `<div class="card"><h2>网络 <span class="badge">${data.total || 0}</span></h2>
        <div class="toolbar"><input id="net-name" placeholder="网络名称"><select id="net-driver"><option value="bridge">bridge</option><option value="overlay">overlay</option><option value="macvlan">macvlan</option><option value="ipvlan">ipvlan</option><option value="host">host</option><option value="none">none</option></select><button id="net-create">新建网络</button></div>
        <div class="table-wrap"><table><thead><tr><th>ID</th><th>名称</th><th>驱动</th><th>范围</th><th></th></tr></thead><tbody>${rows}</tbody></table></div></div>`;
      $('#net-create').onclick = async () => {
        const name = $('#net-name').value.trim();
        if (!name) { toast('请输入网络名称', true); return; }
        try { await api('/networks/create', { method: 'POST', body: { name, driver: $('#net-driver').value } }); toast('网络已创建'); load(); } catch (e) { toast(e.message, true); }
      };
      $$('[data-net-del]', panel).forEach(b => b.onclick = async () => {
        if (!(await uiConfirm('删除网络 ' + b.dataset.netDel + '？', '删除网络'))) return;
        try { await api('/networks/remove', { method: 'POST', body: { id: b.dataset.netDel } }); toast('已删除'); load(); } catch (e) { toast(e.message, true); }
      });
      return;
    }
    if (tab === 'volumes') {
      const data = await api('/volumes');
      const rows = (data.items || []).map(v => `
        <tr><td>${esc(v.Name || '')}</td><td class="muted">${esc(v.Driver || '')}</td><td class="muted">${esc(v.Mountpoint || '')}</td>
        <td class="act"><button class="sec danger" data-vol-del="${esc(v.Name || '')}">删除</button></td></tr>`).join('') || '<tr><td class="muted" colspan="4">暂无卷</td></tr>';
      panel.innerHTML = `<div class="card"><h2>卷 <span class="badge">${data.total || 0}</span></h2>
        <div class="toolbar"><input id="vol-name" placeholder="卷名称"><button id="vol-create">新建卷</button></div>
        <div class="table-wrap"><table><thead><tr><th>名称</th><th>驱动</th><th>挂载点</th><th></th></tr></thead><tbody>${rows}</tbody></table></div></div>`;
      $('#vol-create').onclick = async () => {
        const name = $('#vol-name').value.trim();
        if (!name) { toast('请输入卷名称', true); return; }
        try { await api('/volumes/create', { method: 'POST', body: { name } }); toast('卷已创建'); load(); } catch (e) { toast(e.message, true); }
      };
      $$('[data-vol-del]', panel).forEach(b => b.onclick = async () => {
        if (!(await uiConfirm('删除卷 ' + b.dataset.volDel + '？', '删除卷'))) return;
        try { await api('/volumes/remove', { method: 'POST', body: { name: b.dataset.volDel } }); toast('已删除'); load(); } catch (e) { toast(e.message, true); }
      });
      return;
    }
    // compose
    const data = await api('/compose');
    const rows = (data.items || []).map(p => `
      <tr><td>${esc(p.name)}</td><td class="muted">${fmtTime(p.updatedAt)}</td><td class="muted">${fmtBytes(p.size)}</td>
      <td class="act">
        <button class="sec" data-c-edit="${esc(p.name)}">编辑</button>
        <button class="sec" style="margin-left:4px" data-c-act="up" data-c-name="${esc(p.name)}">启动</button>
        <button class="sec" style="margin-left:4px" data-c-act="down" data-c-name="${esc(p.name)}">停止</button>
        <button class="sec" style="margin-left:4px" data-c-act="restart" data-c-name="${esc(p.name)}">重启</button>
        <button class="sec danger" style="margin-left:4px" data-c-del="${esc(p.name)}">删除</button>
      </td></tr>`).join('') || '<tr><td class="muted" colspan="4">暂无 Compose 项目</td></tr>';
    panel.innerHTML = `<div class="card"><h2>Compose 项目 <span class="badge">${(data.items || []).length}</span></h2>
        ${data.dockerAvailable ? '' : '<div class="note warn">当前环境未检测到 docker，可编辑配置但无法启动。</div>'}
        <div class="table-wrap"><table><thead><tr><th>项目</th><th>更新时间</th><th>大小</th><th></th></tr></thead><tbody>${rows}</tbody></table></div></div>
      <div class="card"><h2>编辑 Compose 配置</h2>
        <label class="field">项目名称（小写字母/数字/_/-）<input id="c-name" maxlength="32" placeholder="my-app"></label>
        <label class="field">docker-compose.yml<textarea id="c-content" rows="12" spellcheck="false" style="font-family:var(--mono);font-size:12px" placeholder="services:\n  web:\n    image: nginx:latest"></textarea></label>
        <div class="toolbar" style="margin-bottom:0"><button id="c-save">保存项目</button><button class="sec" id="c-new">清空新建</button><span class="muted">保存后可在列表启动（docker compose up -d）</span></div>
      </div>`;
    $('#c-new').onclick = () => { $('#c-name').value = ''; $('#c-content').value = ''; $('#c-name').focus(); };
    $('#c-save').onclick = async () => {
      try {
        const r = await api('/compose/save', { method: 'POST', body: { name: $('#c-name').value.trim(), content: $('#c-content').value } });
        toast('Compose 项目已保存');
        await load();
        $('#c-name').value = r.name;
      } catch (e) { toast(e.message, true); }
    };
    $$('[data-c-edit]', panel).forEach(b => b.onclick = async () => {
      try { const r = await api('/compose/detail?name=' + encodeURIComponent(b.dataset.cEdit)); $('#c-name').value = r.name; $('#c-content').value = r.content; $('#c-content').scrollIntoView({ behavior: 'smooth' }); } catch (e) { toast(e.message, true); }
    });
    $$('[data-c-act]', panel).forEach(b => b.onclick = async () => {
      const name = b.dataset.cName, action = b.dataset.cAct;
      if ((action === 'down' || action === 'restart') && !(await uiConfirm(`对 Compose 项目 ${name} 执行 ${action}？`, 'Compose 操作'))) return;
      try { const r = await api('/compose/action', { method: 'POST', body: { name, action } }); await uiInfo(`Compose ${action} · ${name}`, r.output || '完成'); } catch (e) { toast(e.message, true); }
    });
    $$('[data-c-del]', panel).forEach(b => b.onclick = async () => {
      if (!(await uiConfirm('删除 Compose 项目 ' + b.dataset.cDel + '（不会自动停止已运行容器）？', '删除 Compose 项目'))) return;
      try { await api('/compose/delete', { method: 'POST', body: { name: b.dataset.cDel } }); toast('已删除'); load(); } catch (e) { toast(e.message, true); }
    });
  };
  renderTabs();
  await load().catch(e => {
    const p = $('#ct-panel');
    if (!p) return;
    const msg = String(e.message || '');
    if (/docker is not available|docker 不可用/i.test(msg)) {
      p.innerHTML = `<div class="card"><div class="note err">${esc(msg)}</div><div class="toolbar" style="margin-top:10px;margin-bottom:0"><button id="ct-install-docker" type="button">一键安装 Docker</button></div></div>`;
      const btn = $('#ct-install-docker');
      btn.onclick = () => installDependency('docker', 'Docker', btn, async () => { await load().catch(() => { }); });
    } else {
      p.innerHTML = `<div class="card"><div class="note err">${esc(msg)}</div></div>`;
    }
  });
};

/* --- apps ---------------------------------------------------------------- */

views.apps = async () => {
  let apps = [], dockerAvailable = false, q = '', cat = '全部', onlyInstalled = false, lastTaskSig = '';
  let sync = { source: '', lastSyncAt: 0, total: 0, iconsSynced: 0, iconErrors: 0, lastError: '' };
  const statusBadge = a => {
    if (!a.installed) return '<span class="badge">未安装</span>';
    if (a.detected) return '<span class="badge warn">本机已部署</span>';
    const st = String(a.status || '').toLowerCase();
    if (st === 'running') return '<span class="badge ok">运行中</span>';
    if (st === 'exited' || st === 'dead') return '<span class="badge warn">已停止</span>';
    return '<span class="badge ok">已安装</span>';
  };
  const render = () => {
    const cats = ['全部', ...new Set(apps.map(a => a.category || '其他'))];
    const kw = q.trim().toLowerCase();
    const list = apps.filter(a => {
      if (cat !== '全部' && a.category !== cat) return false;
      if (onlyInstalled && !a.installed) return false;
      if (!kw) return true;
      const hay = `${a.title || ''} ${a.name || ''} ${a.description || ''} ${(a.tags || []).join(' ')} ${a.category || ''} ${a.image || ''}`.toLowerCase();
      return kw.split(/\s+/).filter(Boolean).every(t => hay.includes(t));
    });
    const cards = list.map(a => `
      <div class="app">
        <div class="app-head">
          <img class="app-icon" src="${esc(a.icon || '')}" alt="${esc(a.title || a.name)}" loading="lazy">
          <div>
            <div class="app-title">${esc(a.title || a.name)} ${statusBadge(a)}</div>
            <div class="app-meta">${esc(a.category || '')}${a.version ? ' · v' + esc(a.version) : ''}</div>
          </div>
        </div>
        <p>${esc(a.description || '')}</p>
        <div class="app-tags">${(a.tags || []).map(t => `<span class="app-tag">${esc(t)}</span>`).join('')}</div>
        <div class="app-meta"><code>${esc(a.image || '')}</code>${(a.ports || []).length ? ' · 端口 ' + esc((a.ports || []).join(', ')) : ''}</div>
        <div class="app-actions">
          <button class="sec" data-app-detail="${esc(a.name)}">详情</button>
          ${a.image && !(a.tags || []).some(t => t === '1Panel 商店' || t === 'kPanel 商店') ? `<button class="sec" data-pull-image="${esc(a.image)}" data-pull-name="${esc(a.name)}" ${dockerAvailable ? '' : 'disabled'} title="仅下载镜像，不创建容器">下载镜像</button>` : ''}
          <span style="flex:1"></span>
          ${a.installed
        ? `<button class="sec danger" data-uninstall="${esc(a.name)}">卸载</button>`
        : `<button data-install="${esc(a.name)}" ${dockerAvailable ? '' : 'disabled'}>安装</button>`}
        </div>
      </div>`).join('') || '<div class="muted" style="padding:20px">没有匹配的应用</div>';
    main().innerHTML = `
      <div class="card">
        <h2>应用商店 <span class="badge">${apps.length}</span> ${dockerAvailable ? '' : '<span class="badge warn">Docker 不可用，仅可查看目录</span> <button class="sec" id="apps-install-docker" type="button">一键安装 Docker</button>'}</h2>
        <div class="toolbar">
          <input id="apps-search" class="grow" placeholder="搜索应用名、描述、标签、镜像名…（支持空格分隔多关键词）" value="${esc(q)}">
          <button class="sec" id="apps-search-clear">清空搜索</button>
          <button class="sec" id="apps-refresh">刷新</button>
          <button class="sec" id="apps-sync">同步应用商店</button>
          <label style="display:flex;align-items:center;gap:6px"><input id="apps-installed-only" type="checkbox" style="width:auto" ${onlyInstalled ? 'checked' : ''}> 仅看已安装</label>
        </div>
        <div class="note" style="margin-bottom:8px">应用商店：${sync.lastSyncAt ? `最近同步 ${fmtTime(sync.lastSyncAt)} · 同步应用 ${sync.total} 个 · 图标 ${sync.iconsSynced} 个${sync.iconErrors ? `（${sync.iconErrors} 个失败）` : ''}` : '尚未同步（点击「同步应用商店」拉取 Docker Hub / 1Panel / kPanel 应用目录与图标）'}${sync.source ? ' · 来源 ' + esc(sync.source) : ''}</div>
        ${sync.lastError ? `<div class="note err" style="margin-bottom:8px">上次同步错误：${esc(sync.lastError)}</div>` : ''}
        ${sync.lastWarning ? `<div class="note" style="margin-bottom:8px">上次同步告警：${esc(sync.lastWarning)}（已继续同步其他应用商店来源）</div>` : ''}
        <div class="toolbar" style="margin-bottom:0">${cats.map(c => `<button class="${c === cat ? '' : 'sec'}" data-app-cat="${esc(c)}">${esc(c)}</button>`).join('')}<span class="muted">显示 ${list.length} / ${apps.length} 个应用</span></div>
      </div>
      <div class="card"><div class="app-grid">${cards}</div></div>
      <div class="card"><h2>安装任务</h2><div id="apps-tasks" class="muted">加载中…</div></div>`;
    const search = $('#apps-search');
    search.oninput = () => { q = search.value; const pos = search.selectionStart; render(); const ns = $('#apps-search'); if (ns) { ns.focus(); try { ns.setSelectionRange(pos, pos); } catch (e) { } } };
    search.onkeydown = ev => { if (ev.key === 'Escape') { q = ''; render(); } };
    $('#apps-search-clear').onclick = () => { q = ''; render(); const ns = $('#apps-search'); if (ns) ns.focus(); };
    $$('[data-app-cat]').forEach(b => b.onclick = () => { cat = b.dataset.appCat; render(); });
    $('#apps-installed-only').onchange = ev => { onlyInstalled = ev.target.checked; render(); };
    $('#apps-refresh').onclick = () => load().catch(e => toast(e.message, true));
    const appsDockerBtn = $('#apps-install-docker');
    if (appsDockerBtn) appsDockerBtn.onclick = () => installDependency('docker', 'Docker', appsDockerBtn, async () => { await load(); });
    $('#apps-sync').onclick = async () => {
      if (!(await uiConfirm('同步应用商店目录与图标？将尝试 Docker Hub（可用中国大陆镜像源拉取镜像）、1Panel 应用商店与 kPanel 应用市场；Docker Hub 超时会自动跳过并继续同步其他来源。', '同步应用商店'))) return;
      const btn = $('#apps-sync'); btn.disabled = true; btn.textContent = '同步中…';
      try {
        const r = await api('/apps/sync', { method: 'POST', body: {} });
        const ex = r.extra || {};
        const lines = [
          `应用条目：${r.total}`,
          `图标已同步：${r.iconsSynced}（失败 ${r.iconErrors}）`,
          `来源：Docker Hub / 1Panel / kPanel${ex['1panel'] != null ? '（1Panel ' + ex['1panel'] + ' 个）' : ''}${ex['kpanel'] != null ? '（kPanel ' + ex['kpanel'] + ' 个）' : ''}`,
          `耗时：${r.durationMs} ms`,
        ];
        if (ex.dockerError) lines.push('\nDocker Hub 告警（已跳过）：' + ex.dockerError);
        if (ex['1panelError']) lines.push('1Panel 告警：' + ex['1panelError']);
        if (ex['kpanelError']) lines.push('kPanel 告警：' + ex['kpanelError']);
        await uiInfo('应用商店同步完成', lines.join('\n'));
        await load();
      } catch (e) { toast(e.message, true); btn.disabled = false; btn.textContent = '同步应用商店'; }
    };
    $$('[data-app-detail]').forEach(b => b.onclick = () => showDetail(b.dataset.appDetail));
    $$('[data-pull-image]').forEach(b => b.onclick = async () => {
      const btn = b;
      const old = btn.textContent;
      btn.disabled = true;
      btn.textContent = '下载中…';
      try {
        const r = await api('/images/pull', { method: 'POST', body: { image: b.dataset.pullImage } });
        toast(r.mirror ? `镜像下载完成（来源：${r.mirror}）` : '镜像下载完成');
        btn.textContent = '已下载';
        setTimeout(() => { btn.disabled = false; btn.textContent = old; }, 1500);
      } catch (e) {
        toast(e.message, true);
        btn.disabled = false;
        btn.textContent = old;
      }
    });
    $$('[data-install]').forEach(b => b.onclick = async () => {
      const name = b.dataset.install;
      if (!(await uiConfirm(`确认安装 ${name}？将拉取镜像并创建容器。`, '安装应用'))) return;
      b.disabled = true;
      try {
        const r = await api('/apps/install', { method: 'POST', body: { name } });
        toast('已开始安装，任务 ' + r.taskId);
        if (r.generatedEnv && Object.keys(r.generatedEnv).length) {
          await uiInfo('自动生成的凭据（请妥善保存）', Object.entries(r.generatedEnv).map(([k, v]) => `${k} = ${v}`).join('\n'));
        }
        await load();
      } catch (e) { toast(e.message, true); b.disabled = false; }
    });
    $$('[data-uninstall]').forEach(b => b.onclick = async () => {
      const name = b.dataset.uninstall;
      if (!(await uiConfirm('确定卸载 ' + name + '？容器会被删除，数据卷保留。', '卸载应用'))) return;
      try { await api('/apps/uninstall', { method: 'POST', body: { name } }); toast('已开始卸载'); await load(); } catch (e) { toast(e.message, true); }
    });
  };
  const showDetail = async name => {
    try {
      const d = await api('/apps/detail?name=' + encodeURIComponent(name));
      const lines = [
        d.description || '', '',
        `分类：${d.category || '—'}　版本：${d.version || '—'}`,
        `镜像：${d.image || '—'}`,
        `端口：${(d.ports || []).join(', ') || '无'}（宿主机:容器）`,
        `数据卷：${(d.volumes || []).join(', ') || '无'}`,
        d.command && d.command.length ? `启动命令：${d.command.join(' ')}` : '',
        `标签：${(d.tags || []).join(' / ') || '—'}`,
        d.homepage ? `官网：${d.homepage}` : '',
        d.installed ? `状态：${d.status || 'installed'}　容器：${d.container || ''}` : '状态：未安装',
        d.installed && d.installedAt ? `安装时间：${fmtTime(d.installedAt)}` : '',
      ].filter(x => x !== '');
      const env = d.env || {};
      if (Object.keys(env).length) lines.push('', '凭据 / 环境变量（已安装）：', ...Object.entries(env).map(([k, v]) => `  ${k} = ${v}`));
      else if (d.defaultEnv && Object.keys(d.defaultEnv).length) lines.push('', '默认环境变量（$RANDOM 安装时自动生成）：', ...Object.entries(d.defaultEnv).map(([k, v]) => `  ${k} = ${v}`));
      await uiInfo(d.title || d.name, lines.join('\n'));
    } catch (e) { toast(e.message, true); }
  };
  const load = async () => {
    const data = await api('/apps');
    apps = data.items || [];
    dockerAvailable = !!data.dockerAvailable;
    if (data.sync) sync = data.sync;
    render();
    await refreshTasks();
  };
  const refreshTasks = async () => {
    const el = $('#apps-tasks');
    if (!el) return;
    await loadTasks(el);
    try {
      const t = await api('/tasks');
      const sig = (t.items || []).slice(0, 8).map(x => x.id + ':' + x.status).join(',');
      if (lastTaskSig && sig !== lastTaskSig && !sig.includes('running')) await load();
      lastTaskSig = sig;
    } catch (e) { /* ignore */ }
  };
  await load();
  state.timer = setInterval(() => { if (!document.hidden) refreshTasks(); }, 2500);
};

async function loadTasks(el) {
  try {
    const data = await api('/tasks');
    el.innerHTML = (data.items || []).slice(0, 8).map(t => `
      <div class="note">
        <b>${esc(t.name)}</b> <span class="badge ${t.status === 'success' ? 'ok' : t.status === 'failed' ? 'bad' : ''}">${esc(t.status)}</span>
        <span class="muted"> ${esc(t.id)}</span>
        <div style="margin-top:4px">${(t.steps || []).map(s => `<span class="badge ${s.status === 'success' ? 'ok' : s.status === 'failed' ? 'bad' : ''}">${esc(s.name)}: ${esc(s.status)}</span>`).join(' ')}</div>
        ${(t.logs || []).length ? `<pre class="out" style="margin-top:6px;max-height:140px">${esc(t.logs.slice(-8).join('\n'))}</pre>` : ''}
      </div>`).join('') || '<span class="muted">暂无任务</span>';
  } catch (e) { el.textContent = e.message; }
}

/* --- websites ------------------------------------------------------------ */

views.websites = async () => {
  let items = [];
  let nginxAvailable = false;
  let editing = '';
  let keyword = '';
  let typeFilter = 'all';
  const domainsOf = s => String(s.domain || '').split(/\s+/).filter(Boolean);
  main().innerHTML = `
    <div class="cards" id="site-summary"></div>
    <div class="card">
      <h2><span id="site-form-title">添加网站</span> <span id="site-nginx-badge"></span></h2>
      <div class="grid2">
        <label class="field">名称（小写字母/数字/-）<input id="site-name" placeholder="my-site" maxlength="31"><div class="muted">用于生成 nginx 配置文件名</div></label>
        <label class="field">域名（多个用空格分隔）<input id="site-domain" placeholder="example.com www.example.com"></label>
        <label class="field">类型<select id="site-type"><option value="proxy">反向代理</option><option value="static">静态目录</option></select></label>
        <label class="field"><span id="site-target-label">上游 URL</span><input id="site-target" placeholder="http://127.0.0.1:3000"></label>
      </div>
      <div class="toolbar">
        <label style="display:flex;align-items:center;gap:6px"><input id="site-ssl" type="checkbox" style="width:auto"> 启用 HTTPS（自签证书）</label>
        <label style="display:flex;align-items:center;gap:6px"><input id="site-force-https" type="checkbox" style="width:auto"> 强制 HTTP 跳转 HTTPS</label>
      </div>
      <div class="toolbar" style="margin-bottom:0">
        <button id="site-add">保存网站</button>
        <button class="sec" id="site-reset">重置表单</button>
        <span class="muted">自签证书有效期 1 年；域名变化后重新保存会自动重签。强制跳转会自动启用 HTTPS。</span>
      </div>
    </div>
    <div class="card">
      <h2>网站列表 <span class="badge" id="site-count">0</span></h2>
      <div class="toolbar">
        <input id="site-search" placeholder="搜索名称、域名或目标…" style="max-width:260px">
        <select id="site-type-filter" style="max-width:150px"><option value="all">全部类型</option><option value="proxy">反向代理</option><option value="static">静态目录</option></select>
        <button class="sec" id="site-refresh">刷新</button>
      </div>
      <div id="site-list" class="muted">加载中…</div>
    </div>`;
  const setTypeUI = () => {
    const type = $('#site-type').value;
    $('#site-target-label').textContent = type === 'static' ? '静态目录（绝对路径）' : '上游 URL';
    $('#site-target').placeholder = type === 'static' ? '/data/www' : 'http://127.0.0.1:3000';
  };
  const resetForm = () => {
    editing = '';
    $('#site-form-title').textContent = '添加网站';
    $('#site-name').value = '';
    $('#site-name').disabled = false;
    $('#site-domain').value = '';
    $('#site-type').value = 'proxy';
    $('#site-target').value = '';
    $('#site-ssl').checked = false;
    $('#site-force-https').checked = false;
    $('#site-add').textContent = '保存网站';
    setTypeUI();
  };
  const renderList = () => {
    const httpsCount = items.filter(s => s.ssl).length;
    const proxyCount = items.filter(s => s.type === 'proxy').length;
    const staticCount = items.filter(s => s.type === 'static').length;
    const tiles = [
      ['网站总数', items.length, ''],
      ['HTTPS 站点', httpsCount, items.length ? `${Math.round(httpsCount * 100 / items.length)}%` : ''],
      ['反向代理', proxyCount, ''],
      ['静态站点', staticCount, ''],
    ];
    $('#site-summary').innerHTML = tiles.map(([l, v, s]) => `<div class="stat"><div class="l">${l}</div><div class="v">${v}</div><div class="s">${esc(String(s))}</div></div>`).join('');
    $('#site-nginx-badge').innerHTML = nginxAvailable ? '<span class="badge ok">nginx 可用</span>' : '<span class="badge warn">nginx 未安装，仅生成配置</span> <button class="sec" id="site-install-nginx" type="button">一键安装 nginx</button>';
    const siteNginxDep = $('#site-install-nginx');
    if (siteNginxDep) siteNginxDep.onclick = () => installDependency('nginx', 'Nginx', siteNginxDep, async () => { await load(); });
    const q = keyword.trim().toLowerCase();
    const list = items.filter(s => {
      if (typeFilter !== 'all' && s.type !== typeFilter) return false;
      if (!q) return true;
      const target = s.type === 'static' ? s.root : s.upstream;
      return [s.name, s.domain, target, s.type, s.ssl ? 'https' : ''].join(' ').toLowerCase().includes(q);
    });
    $('#site-count').textContent = String(list.length);
    const box = $('#site-list');
    box.classList.remove('muted');
    const rows = list.map(s => {
      const domains = domainsOf(s);
      const first = domains[0] || '';
      const target = s.type === 'static' ? s.root : s.upstream;
      const url = (s.ssl ? 'https://' : 'http://') + first;
      const visit = first && !first.includes('*') ? `<a class="sec" style="display:inline-block;padding:4px 10px;text-decoration:none" href="${esc(url)}" target="_blank" rel="noopener">访问</a> ` : '';
      return `<tr>
        <td><strong>${esc(s.name)}</strong></td>
        <td>${domains.map(d => `<span class="badge">${esc(d)}</span>`).join(' ') || '<span class="muted">—</span>'}</td>
        <td><span class="badge">${s.type === 'static' ? '静态' : '反向代理'}</span></td>
        <td><code style="font-size:12px">${esc(target || '—')}</code></td>
        <td>${s.ssl ? `<span class="badge ok">HTTPS</span>${s.forceHttps ? ' <span class="badge">强制跳转</span>' : ''}${s.certNotAfter ? `<div class="muted">证书至 ${esc(s.certNotAfter)}</div>` : ''}` : '<span class="muted">未启用</span>'}</td>
        <td class="act">
          ${visit}<button class="sec" data-edit="${esc(s.name)}">编辑</button>
          <button class="sec" data-config="${esc(s.name)}">配置</button>
          <button class="sec" data-copy="${esc(s.name)}">复制配置</button>
          <button class="sec danger" data-del="${esc(s.name)}">删除</button>
        </td></tr>`;
    }).join('') || `<tr><td class="muted" colspan="6">${items.length ? '没有匹配的网站' : '还没有网站，先在上方添加一个站点'}</td></tr>`;
    box.innerHTML = `<div class="table-wrap"><table><thead><tr><th>名称</th><th>域名</th><th>类型</th><th>目标</th><th>HTTPS</th><th></th></tr></thead><tbody>${rows}</tbody></table></div>`;
    $$('[data-edit]', box).forEach(b => b.onclick = () => {
      const s = items.find(x => x.name === b.dataset.edit);
      if (!s) return;
      editing = s.name;
      $('#site-form-title').textContent = '编辑网站：' + s.name;
      $('#site-name').value = s.name;
      $('#site-name').disabled = true;
      $('#site-domain').value = s.domain || '';
      $('#site-type').value = s.type || 'proxy';
      $('#site-target').value = (s.type === 'static' ? s.root : s.upstream) || '';
      $('#site-ssl').checked = !!s.ssl;
      $('#site-force-https').checked = !!s.forceHttps;
      $('#site-add').textContent = '保存修改';
      setTypeUI();
      window.scrollTo({ top: 0, behavior: 'smooth' });
    });
    $$('[data-config]', box).forEach(b => b.onclick = async () => {
      try {
        const r = await api('/websites/config?name=' + encodeURIComponent(b.dataset.config));
        await uiInfo(`站点配置 · ${r.name}`, r.config);
      } catch (e) { toast(e.message, true); }
    });
    $$('[data-copy]', box).forEach(b => b.onclick = async () => {
      try {
        const r = await api('/websites/config?name=' + encodeURIComponent(b.dataset.copy));
        await copyToClipboard(r.config, '站点配置已复制');
      } catch (e) { toast(e.message, true); }
    });
    $$('[data-del]', box).forEach(b => b.onclick = async () => {
      if (!(await uiConfirm('删除网站 ' + b.dataset.del + '？将同时移除生成的 nginx 配置与证书。', '删除网站'))) return;
      try {
        const r = await api('/websites/delete', { method: 'POST', body: { name: b.dataset.del } });
        toast(r.message || '已删除');
        await load();
      } catch (e) { toast(e.message, true); }
    });
  };
  const load = async () => {
    const data = await api('/websites');
    items = data.items || [];
    nginxAvailable = !!data.nginxAvailable;
    renderList();
  };
  $('#site-type').onchange = setTypeUI;
  $('#site-force-https').onchange = () => { if ($('#site-force-https').checked) $('#site-ssl').checked = true; };
  $('#site-reset').onclick = resetForm;
  $('#site-search').oninput = () => { keyword = $('#site-search').value; renderList(); };
  $('#site-type-filter').onchange = () => { typeFilter = $('#site-type-filter').value; renderList(); };
  $('#site-refresh').onclick = async () => { try { await load(); toast('已刷新'); } catch (e) { toast(e.message, true); } };
  $('#site-add').onclick = async () => {
    const type = $('#site-type').value;
    const target = $('#site-target').value.trim();
    const name = $('#site-name').value.trim();
    if (!name) { toast('请输入网站名称', true); $('#site-name').focus(); return; }
    if (!/^[a-z0-9][a-z0-9-]{0,30}$/.test(name)) { toast('名称仅支持小写字母、数字和连字符，且以字母或数字开头', true); $('#site-name').focus(); return; }
    if (!$('#site-domain').value.trim()) { toast('请输入至少一个域名', true); $('#site-domain').focus(); return; }
    if (!target) { toast(type === 'static' ? '请输入静态目录绝对路径' : '请输入上游 URL', true); $('#site-target').focus(); return; }
    const ssl = $('#site-ssl').checked || $('#site-force-https').checked;
    const body = { name, domain: $('#site-domain').value.trim(), type, root: '', upstream: '', ssl, forceHttps: $('#site-force-https').checked };
    if (type === 'proxy') body.upstream = target; else body.root = target;
    const btn = $('#site-add');
    btn.disabled = true;
    const old = btn.textContent;
    btn.textContent = '保存中…';
    try {
      const r = await api('/websites', { method: 'POST', body });
      toast(r.message || '已保存');
      resetForm();
      await load();
    } catch (e) { toast(e.message, true); }
    finally { btn.disabled = false; btn.textContent = old; }
  };
  setTypeUI();
  await load();
};

/* --- cron ---------------------------------------------------------------- */

views.cron = async () => {
  const data = await api('/cronjobs');
  const rows = (data.items || []).map(j => `
    <tr>
      <td>${esc(j.name)}<div class="muted"><code>${esc(j.schedule)}</code></div></td>
      <td><code>${esc(j.command)}</code></td>
      <td><span class="badge ${j.status === 'success' ? 'ok' : j.status === 'failed' ? 'bad' : ''}">${esc(j.status || 'idle')}</span></td>
      <td class="muted">${fmtTime(j.nextRun)}</td>
      <td class="act">
        <button class="sec" data-toggle="${esc(j.id)}" data-en="${j.enabled ? '0' : '1'}">${j.enabled ? '停用' : '启用'}</button>
        <button class="sec" data-run="${esc(j.id)}">运行</button>
        <button class="sec danger" data-del="${esc(j.id)}">删除</button>
      </td>
    </tr>`).join('') || '<tr><td class="muted" colspan="5">暂无计划任务</td></tr>';
  main().innerHTML = `
    <div class="card">
      <h2>新建计划任务</h2>
      <div class="grid2">
        <label class="field">名称<input id="cron-name" placeholder="每日备份"></label>
        <label class="field">Cron 表达式（分 时 日 月 周）<input id="cron-sched" placeholder="0 3 * * *"></label>
      </div>
      <label class="field">命令（/bin/sh -c）<input id="cron-cmd" placeholder="echo hello"></label>
      <button id="cron-add">创建</button>
    </div>
    <div class="card"><h2>任务列表 <span class="badge">${(data.items || []).length}</span></h2>
      <div class="table-wrap"><table><thead><tr><th>名称 / 计划</th><th>命令</th><th>状态</th><th>下次运行</th><th></th></tr></thead><tbody>${rows}</tbody></table></div>
    </div>`;
  $('#cron-add').onclick = async () => {
    try {
      await api('/cronjobs', { method: 'POST', body: { name: $('#cron-name').value, schedule: $('#cron-sched').value, command: $('#cron-cmd').value } });
      toast('已创建');
      go('cron');
    } catch (e) { toast(e.message, true); }
  };
  $$('[data-toggle]').forEach(b => b.onclick = async () => {
    try { await api('/cronjobs/toggle', { method: 'POST', body: { id: b.dataset.toggle, enabled: b.dataset.en === '1' } }); go('cron'); } catch (e) { toast(e.message, true); }
  });
  $$('[data-run]').forEach(b => b.onclick = async () => {
    try { const r = await api('/cronjobs/run', { method: 'POST', body: { id: b.dataset.run } }); toast(`运行${r.status === 'success' ? '成功' : '失败'}`); await uiInfo('计划任务运行结果', (r.status === 'success' ? '运行成功' : '运行失败') + (r.output ? '\n\n' + r.output : '')); go('cron'); } catch (e) { toast(e.message, true); }
  });
  $$('[data-del]').forEach(b => b.onclick = async () => {
    if (!(await uiConfirm('删除该计划任务？', '删除任务'))) return;
    try { await api('/cronjobs/delete', { method: 'POST', body: { id: b.dataset.del } }); go('cron'); } catch (e) { toast(e.message, true); }
  });
};

/* --- backups ------------------------------------------------------------- */

views.backups = async () => {
  const data = await api('/backups');
  const rows = (data.items || []).map(b => `
    <tr>
      <td><code>${esc(b.name)}</code></td>
      <td class="muted">${fmtBytes(b.size)}</td>
      <td class="muted">${fmtTime(b.modTime)}</td>
      <td class="act">
        <button class="sec" data-restore="${esc(b.name)}">恢复</button>
        <button class="sec danger" data-del="${esc(b.name)}">删除</button>
      </td>
    </tr>`).join('') || '<tr><td class="muted" colspan="4">暂无备份</td></tr>';
  main().innerHTML = `
    <div class="card">
      <h2>创建备份</h2>
      <div class="toolbar">
        <input id="backup-path" class="grow" value="/data" placeholder="要备份的目录或文件绝对路径">
        <button id="backup-create">立即备份</button>
      </div>
      <div class="muted">备份以 tar.gz 保存到数据目录的 backups/ 下。</div>
    </div>
    <div class="card"><h2>备份列表 <span class="badge">${(data.items || []).length}</span></h2>
      <div class="table-wrap"><table><thead><tr><th>名称</th><th>大小</th><th>时间</th><th></th></tr></thead><tbody>${rows}</tbody></table></div>
    </div>`;
  $('#backup-create').onclick = async () => {
    const btn = $('#backup-create');
    btn.disabled = true; btn.textContent = '备份中…';
    try {
      const r = await api('/backups/create', { method: 'POST', body: { path: $('#backup-path').value.trim() } });
      toast('备份完成：' + r.name + ' (' + fmtBytes(r.size) + ')');
      go('backups');
    } catch (e) { toast(e.message, true); btn.disabled = false; btn.textContent = '立即备份'; }
  };
  $$('[data-restore]').forEach(b => b.onclick = async () => {
    const target = await uiPrompt('恢复到哪个目录？', '/', '恢复备份');
    if (target === null) return;
    try {
      const r = await api('/backups/restore', { method: 'POST', body: { name: b.dataset.restore, target } });
      toast(`已恢复 ${r.files} 个文件到 ${r.target}`);
    } catch (e) { toast(e.message, true); }
  });
  $$('[data-del]').forEach(b => b.onclick = async () => {
    if (!(await uiConfirm('删除备份 ' + b.dataset.del + '？', '删除备份'))) return;
    try { await api('/backups/delete', { method: 'POST', body: { name: b.dataset.del } }); go('backups'); } catch (e) { toast(e.message, true); }
  });
};

/* --- logs ---------------------------------------------------------------- */

views.logs = async () => {
  const [ops, logins] = await Promise.all([api('/core/logs/operations?limit=200'), api('/core/logs/login')]);
  const opRows = (ops.items || []).map(e => `
    <tr><td class="muted">${esc(e.time)}</td><td>${esc(e.user)}</td><td class="muted">${esc(e.ip)}</td>
    <td><code>${esc(e.method)}</code> ${esc(e.path)}</td><td>${esc(e.status)}</td></tr>`).join('') || '<tr><td class="muted" colspan="5">暂无记录</td></tr>';
  const loginRows = (logins.items || []).map(e => `
    <tr><td class="muted">${esc(e.time)}</td><td>${esc(e.name || '—')}</td><td class="muted">${esc(e.ip)}</td>
    <td><span class="badge ${e.success ? 'ok' : 'bad'}">${e.success ? '成功' : '失败'}</span></td><td class="muted">${esc(e.reason || '')}</td></tr>`).join('') || '<tr><td class="muted" colspan="5">暂无记录</td></tr>';
  main().innerHTML = `
    <div class="toolbar"><input id="logs-filter" class="grow" placeholder="过滤日志（时间 / 用户 / IP / 请求 / 结果）…"></div>
    <div class="card"><h2>操作日志 <span class="badge">${ops.total ?? 0}</span></h2>
      <div class="table-wrap"><table><thead><tr><th>时间</th><th>用户</th><th>IP</th><th>请求</th><th>状态</th></tr></thead><tbody>${opRows}</tbody></table></div></div>
    <div class="card"><h2>登录日志 <span class="badge">${logins.total ?? 0}</span></h2>
      <div class="table-wrap"><table><thead><tr><th>时间</th><th>用户</th><th>IP</th><th>结果</th><th>原因</th></tr></thead><tbody>${loginRows}</tbody></table></div></div>`;
  const filter = $('#logs-filter');
  if (filter) {
    filter.oninput = () => {
      const q = filter.value.trim().toLowerCase();
      $$('main .card table tbody tr').forEach(tr => {
        tr.hidden = !!q && !tr.innerText.toLowerCase().includes(q);
      });
    };
  }
};

/* --- settings ------------------------------------------------------------ */

views.settings = async () => {
  const [data, runtime] = await Promise.all([api('/core/settings'), api('/core/runtime')]);
  const s = data.settings || {};
  main().innerHTML = `
    <div class="grid2">
      <div class="card">
        <h2>面板设置</h2>
        <label class="field">面板名称<input id="set-name" value="${esc(s.panelName || '')}"></label>
        <label class="field">会话超时（分钟）<input id="set-timeout" type="number" min="5" max="4320" value="${esc(s.sessionTimeoutMin || 120)}"></label>
        <label class="field">安全入口（留空关闭，仅字母数字-_）<input id="set-entrance" value="${esc(s.entrance || '')}" placeholder="例如 mypanel"></label>
        <label class="field">IP 白名单（每行一个 IP 或 CIDR，留空不限制）<textarea id="set-ips" rows="3" style="font-family:var(--mono)">${esc((s.allowIPs || []).join('\n'))}</textarea></label>
        <label class="field">操作日志保留条数<input id="set-logkeep" type="number" min="100" max="10000" value="${esc(s.operationLogKeep || 1000)}"></label>
        <button id="set-save" disabled>保存设置</button><span id="set-dirty" class="muted" style="margin-left:10px"></span>
      </div>
      <div>
        <div class="card">
          <h2>修改密码</h2>
          <label class="field">当前密码<input id="pw-old" type="password" autocomplete="current-password"></label>
          <label class="field">新密码（至少 10 位）<input id="pw-new" type="password" autocomplete="new-password"></label>
          <button id="pw-save">修改密码</button>
        </div>
        <div class="card">
          <h2>运行时</h2>
          <table>
            <tr><th>版本</th><td>${esc(runtime.name)} ${esc(runtime.version)}</td></tr>
            <tr><th>Go</th><td>${esc(runtime.goVersion)}</td></tr>
            <tr><th>平台</th><td>${esc(runtime.os)}/${esc(runtime.arch)}</td></tr>
            <tr><th>数据目录</th><td><code>${esc(runtime.dataDir)}</code></td></tr>
          </table>
        </div>
        <div class="card">
          <h2>版本更新</h2>
          <div class="muted">当前版本：${esc(runtime.name)} ${esc(runtime.version)}</div>
          <div class="toolbar"><button id="update-check-btn">检测更新</button><span id="update-status" class="muted"></span></div>
          <div class="note">点击「检测更新」：若无更新会提示当前已是最新版本；若有更新将自动下载并替换二进制，通过 systemd 安装时自动重启服务。</div>
        </div>
      </div>
    </div>`;
  const setInitial = {
    name: $('#set-name').value, timeout: $('#set-timeout').value, entrance: $('#set-entrance').value,
    ips: $('#set-ips').value, logkeep: $('#set-logkeep').value,
  };
  const syncSettingsDirty = () => {
    const cur = {
      name: $('#set-name').value.trim(), timeout: $('#set-timeout').value, entrance: $('#set-entrance').value.trim(),
      ips: $('#set-ips').value, logkeep: $('#set-logkeep').value,
    };
    const dirty = Object.keys(setInitial).some(k => cur[k] !== setInitial[k]);
    $('#set-save').disabled = !dirty;
    const hint = $('#set-dirty');
    if (hint) hint.textContent = dirty ? '有未保存修改' : '';
  };
  ['#set-name', '#set-timeout', '#set-entrance', '#set-ips', '#set-logkeep'].forEach(sel => {
    const el = $(sel);
    if (el) el.addEventListener('input', syncSettingsDirty);
  });
  $('#set-save').onclick = async () => {
    const body = {
      panelName: $('#set-name').value.trim(),
      sessionTimeoutMin: +$('#set-timeout').value,
      entrance: $('#set-entrance').value.trim(),
      language: s.language || 'zh-CN',
      theme: s.theme || 'light',
      allowIPs: $('#set-ips').value.split('\n').map(x => x.trim()).filter(Boolean),
      operationLogKeep: +$('#set-logkeep').value,
    };
    try {
      await api('/core/settings', { method: 'POST', body });
      state.panelName = body.panelName;
      refreshBrand();
      $('#set-name').value = body.panelName;
      $('#set-timeout').value = String(body.sessionTimeoutMin);
      $('#set-entrance').value = body.entrance;
      $('#set-ips').value = body.allowIPs.join('\n');
      $('#set-logkeep').value = String(body.operationLogKeep);
      setInitial.name = $('#set-name').value; setInitial.timeout = $('#set-timeout').value;
      setInitial.entrance = $('#set-entrance').value; setInitial.ips = $('#set-ips').value; setInitial.logkeep = $('#set-logkeep').value;
      syncSettingsDirty();
      toast('设置已保存');
    } catch (e) { toast(e.message, true); }
  };
  $('#pw-save').onclick = async () => {
    try {
      await api('/core/auth/password', { method: 'POST', body: { oldPassword: $('#pw-old').value, newPassword: $('#pw-new').value } });
      toast('密码已修改，请重新登录');
      setTimeout(showLogin, 800);
    } catch (e) { toast(e.message, true); }
  };
  $('#update-check-btn').onclick = async () => {
    const btn = $('#update-check-btn'), status = $('#update-status');
    btn.disabled = true; btn.textContent = '检测中…'; status.textContent = '正在检查更新…';
    try {
      const r = await api('/update/check');
      if (!r.hasUpdate) {
        status.textContent = `当前已是最新版本（v${r.current}）`;
        toast('当前已是最新版本');
        await uiInfo('检测更新', `当前已是最新版本：cPanel ${r.current}`);
      } else {
        status.textContent = `发现新版本 v${r.latest}，正在自动更新…`;
        const u = await api('/update/apply', { method: 'POST', body: {} });
        if (u.updated) {
          status.textContent = `已更新到 v${u.latest}${u.restartRequired ? '，服务正在重启…' : ''}`;
          await uiInfo('更新完成', `已自动更新：v${r.current} → v${u.latest}` + (u.restartRequired ? '\n服务将在约 1.5 秒后自动重启，请稍后刷新页面。' : ''));
          toast(u.restartRequired ? '更新完成，服务正在重启' : '更新完成');
        } else {
          status.textContent = u.message || '当前已是最新版本';
          await uiInfo('检测更新', u.message || '当前已是最新版本');
        }
      }
    } catch (e) {
      status.textContent = '更新失败：' + e.message;
      toast(e.message, true);
    } finally {
      btn.disabled = false; btn.textContent = '检测更新';
    }
  };
};

/* --- entry --------------------------------------------------------------- */

$('#login-form').addEventListener('submit', doLogin);
$('#logout-btn').addEventListener('click', doLogout);
if ($('#side-collapse')) $('#side-collapse').onclick = () => {
  state.sideCollapsed = !state.sideCollapsed;
  loadMenuState();
  saveMenuState();
  renderSidebar();
};
if ($('#menu-toggle')) $('#menu-toggle').onclick = () => document.body.classList.toggle('drawer-open');
if ($('#side-mask')) $('#side-mask').onclick = closeDrawer;
if ($('#modal-ok')) $('#modal-ok').onclick = modalConfirm;
if ($('#modal-cancel')) $('#modal-cancel').onclick = () => closeModal(null);
if ($('#modal-mask')) $('#modal-mask').onclick = () => closeModal(null);
if ($('#modal-input')) $('#modal-input').addEventListener('keydown', e => {
  if (e.key === 'Enter') { e.preventDefault(); modalConfirm(); }
});
const menuFilter = $('#menu-filter');
if (menuFilter) {
  menuFilter.oninput = () => { state.menuQuery = menuFilter.value; renderSidebar(); };
  menuFilter.onkeydown = (e) => {
    if (e.key === 'Escape') {
      menuFilter.value = '';
      state.menuQuery = '';
      renderSidebar();
      menuFilter.blur();
    }
  };
}
document.addEventListener('keydown', e => {
  if (e.key !== 'Escape') return;
  if (!$('#modal-root').classList.contains('hidden')) { closeModal(null); return; }
  if (document.body.classList.contains('drawer-open')) closeDrawer();
});
document.addEventListener('visibilitychange', () => {
  if (!document.hidden && typeof state.refreshOnVisible === 'function') state.refreshOnVisible();
});
$$('.theme-toggle').forEach(b => b.onclick = toggleTheme);
initTheme();
boot();
