'use strict';
// All data is rendered with textContent and DOM APIs only.

const $ = (id) => document.getElementById(id);

class ApiError extends Error {
  constructor(status, message) {
    super(message);
    this.status = status;
  }
}

let timer = null;
let callTimer = null;
let mustChange = false;
let meName = '';
let loadSeq = 0;
let userDevices = [];

// show picks the one visible view: 'login', 'change', 'app' or 'user'.
function show(view) {
  $('login-view').hidden = view !== 'login';
  $('change-view').hidden = view !== 'change';
  $('app').hidden = view !== 'app';
  $('user-view').hidden = view !== 'user';
  $('logout').hidden = view === 'login';
  clearInterval(timer);
  timer = null;
  clearInterval(callTimer);
  callTimer = null;
  if (view === 'login' || view === 'change') $('me').textContent = '';
}

// currentUser returns the user name from the hash '#/user/<name>', or ''.
function currentUser() {
  const m = /^#\/user\/([a-z0-9][a-z0-9_-]{0,31})$/.exec(location.hash);
  return m ? m[1] : '';
}

// route shows the main view or the user page, based on the hash.
function route() {
  if (mustChange || !meName) return;
  const u = currentUser();
  if (u) {
    show('user');
    $('me').textContent = meName;
    $('u-name').textContent = u;
    openUser(u);
    return;
  }
  show('app');
  $('me').textContent = meName;
  refresh();
  timer = setInterval(refresh, 10000);
}

// reload refreshes whichever view is open.
function reload() {
  if (currentUser()) loadUser(); else refresh();
}

function showLogin(text) {
  mustChange = false;
  meName = '';
  show('login');
  $('login-msg').textContent = text || '';
  $('l-pass').value = '';
}

function enter(m) {
  mustChange = !!m.must_change;
  meName = mustChange ? '' : m.user;
  $('login-msg').textContent = '';
  $('change-msg').textContent = '';
  $('l-pass').value = '';
  if (mustChange) {
    show('change');
    return;
  }
  route();
}

// onFail handles a failed call: 401 means the session is gone.
function onFail(e) {
  if (e.status === 401) {
    showLogin('Please log in.');
    return;
  }
  if (e.status === 403) {
    // Maybe a password change is now required: re-read the state.
    api('me').then(enter).catch(() => say(e.message));
    return;
  }
  say(e.message);
}

async function api(path, body) {
  const opts = { headers: {} };
  if (body !== undefined) {
    opts.method = 'POST';
    opts.headers['Content-Type'] = 'application/json';
    opts.headers['X-Requested-With'] = 'ibis-admin';
    opts.body = JSON.stringify(body);
  }
  const res = await fetch('/admin/api/' + path, opts);
  if (!res.ok) {
    throw new ApiError(res.status, (await res.text()).trim() || 'HTTP ' + res.status);
  }
  return res.json();
}

function cell(tr, text, cls, label) {
  const td = document.createElement('td');
  td.textContent = text;
  if (label) td.dataset.label = label;
  if (cls) td.className = cls;
  tr.appendChild(td);
  return td;
}

function fmt(t) {
  return t ? new Date(t).toLocaleString() : 'never';
}

function say(text) {
  $('msg').textContent = text || '';
  $('calls-msg').textContent = text || '';
}

async function revoke(user, device) {
  const what = device ? user + '/' + device : 'ALL devices of ' + user;
  if (!window.confirm('Revoke ' + what + '?')) return;
  try {
    await api('revoke', device ? { user, device } : { user });
    say('');
  } catch (e) {
    onFail(e);
  }
  reload();
}

// deviceButtons adds the Revoke buttons to a table row.
function deviceButtons(tr, d) {
  const td = document.createElement('td');
  td.className = 'actions';
  const b = document.createElement('button');
  b.type = 'button';
  b.className = 'danger';
  b.textContent = 'Revoke';
  b.addEventListener('click', () => revoke(d.user, d.device));
  td.appendChild(b);
  const ba = document.createElement('button');
  ba.type = 'button';
  ba.className = 'danger';
  ba.textContent = 'Revoke user';
  ba.addEventListener('click', () => revoke(d.user, ''));
  td.appendChild(ba);
  tr.appendChild(td);
}

function userLink(name) {
  const a = document.createElement('a');
  a.href = '#/user/' + encodeURIComponent(name);
  a.textContent = name;
  return a;
}

function renderUsers(devs) {
  const ul = $('users');
  ul.replaceChildren();
  const seen = new Map();
  for (const d of devs) {
    const c = seen.get(d.user) || { n: 0, on: 0 };
    c.n++;
    if (d.online) c.on++;
    seen.set(d.user, c);
  }
  for (const name of [...seen.keys()].sort()) {
    const c = seen.get(name);
    const li = document.createElement('li');
    li.appendChild(userLink(name));
    const sp = document.createElement('span');
    sp.className = 'muted';
    sp.textContent = c.n + (c.n === 1 ? ' device, ' : ' devices, ') + c.on + ' online';
    li.appendChild(sp);
    ul.appendChild(li);
  }
  $('users-empty').hidden = seen.size > 0;
}

async function refresh() {
  if (mustChange) return;
  try {
    const [devs, audit] = await Promise.all([api('devices'), api('audit')]);
    const tb = $('devices').tBodies[0];
    tb.replaceChildren();
    for (const d of devs) {
      const tr = document.createElement('tr');
      const utd = cell(tr, '', '', 'User');
      utd.appendChild(userLink(d.user));
      cell(tr, d.device, '', 'Device');
      cell(tr, d.online ? 'online' : 'offline', d.online ? 'online' : 'offline', 'State');
      cell(tr, fmt(d.last_seen), '', 'Last seen');
      deviceButtons(tr, d);
      tb.appendChild(tr);
    }
    renderUsers(devs);
    $('devices-empty').hidden = devs.length > 0;
    $('audit-empty').hidden = audit.length > 0;
    const ab = $('audit').tBodies[0];
    ab.replaceChildren();
    for (const e of audit) {
      const tr = document.createElement('tr');
      cell(tr, fmt(e.time), '', 'Time');
      cell(tr, e.who, '', 'Who');
      cell(tr, e.action, '', 'Action');
      cell(tr, e.target, '', 'Target');
      ab.appendChild(tr);
    }
  } catch (e) {
    onFail(e);
  }
}

// ---- user page ----

function badge(status) {
  const sp = document.createElement('span');
  sp.className = 'badge st-' + (['ok', 'error', 'timeout'].includes(status) ? status : 'other');
  sp.textContent = status;
  return sp;
}

function openUser(u) {
  $('f-device').replaceChildren(new Option('All devices', ''));
  $('f-status').value = '';
  $('f-q').value = '';
  $('calls').tBodies[0].replaceChildren();
  $('detail').hidden = true;
  $('calls-empty').hidden = true;
  say('');
  loadUser();
  setAuto();
}

function setAuto() {
  clearInterval(callTimer);
  callTimer = null;
  if ($('f-auto').checked && currentUser()) callTimer = setInterval(loadUser, 5000);
}

function addDetail(dl, k, v) {
  const dt = document.createElement('dt');
  dt.textContent = k;
  const dd = document.createElement('dd');
  dd.textContent = v;
  dl.appendChild(dt);
  dl.appendChild(dd);
}

function showDetail(c) {
  const dl = $('detail-list');
  dl.replaceChildren();
  addDetail(dl, 'Time', fmt(c.time));
  addDetail(dl, 'User', c.user);
  addDetail(dl, 'Device', c.device);
  addDetail(dl, 'Request id', c.id || '-');
  addDetail(dl, 'Method', c.method);
  addDetail(dl, 'Tool', c.tool || '-');
  addDetail(dl, 'Status', c.status);
  addDetail(dl, 'Duration', c.dur_ms + ' ms');
  addDetail(dl, 'Result size', c.size + ' bytes');
  addDetail(dl, 'Arguments', c.args || '-');
  addDetail(dl, 'Error', c.error || '-');
  $('detail').hidden = false;
}

function renderCalls(calls) {
  const tb = $('calls').tBodies[0];
  tb.replaceChildren();
  for (const c of calls) {
    const tr = document.createElement('tr');
    tr.tabIndex = 0;
    tr.className = 'clickable';
    cell(tr, fmt(c.time), 'c-time', 'Time');
    cell(tr, c.device, 'c-dev', 'Device');
    const what = c.tool ? c.tool : c.method;
    const t = cell(tr, what, 'c-tool', 'Tool');
    t.title = c.error ? what + ' - ' + c.error : what;
    const st = cell(tr, '', 'c-status', 'Status');
    st.appendChild(badge(c.status));
    cell(tr, c.dur_ms + ' ms', 'c-dur', 'Duration');
    tr.addEventListener('click', () => showDetail(c));
    tr.addEventListener('keydown', (ev) => {
      if (ev.key === 'Enter' || ev.key === ' ') {
        ev.preventDefault();
        showDetail(c);
      }
    });
    tb.appendChild(tr);
  }
  $('calls-empty').hidden = calls.length > 0;
}

async function loadUser() {
  const u = currentUser();
  if (!u || mustChange) return;
  const seq = ++loadSeq;
  const q = new URLSearchParams({ user: u, limit: '200' });
  if ($('f-device').value) q.set('device', $('f-device').value);
  if ($('f-status').value) q.set('status', $('f-status').value);
  if ($('f-q').value.trim()) q.set('q', $('f-q').value.trim());
  try {
    const [devs, calls] = await Promise.all([api('devices'), api('calls?' + q.toString())]);
    if (seq !== loadSeq || u !== currentUser()) return;
    userDevices = devs.filter((d) => d.user === u);
    const tb = $('u-devices').tBodies[0];
    tb.replaceChildren();
    for (const d of userDevices) {
      const tr = document.createElement('tr');
      cell(tr, d.device, '', 'Device');
      cell(tr, d.online ? 'online' : 'offline', d.online ? 'online' : 'offline', 'State');
      cell(tr, fmt(d.last_seen), '', 'Last seen');
      deviceButtons(tr, d);
      tb.appendChild(tr);
    }
    $('u-devices-empty').hidden = userDevices.length > 0;
    const sel = $('f-device');
    const cur = sel.value;
    const names = userDevices.map((d) => d.device);
    if (cur && !names.includes(cur)) names.push(cur);
    sel.replaceChildren(new Option('All devices', ''));
    for (const n of names) sel.appendChild(new Option(n, n));
    sel.value = cur;
    renderCalls(calls || []);
    $('calls-msg').textContent = '';
  } catch (e) {
    onFail(e);
  }
}

$('f-device').addEventListener('change', loadUser);
$('f-status').addEventListener('change', loadUser);
$('f-q').addEventListener('input', () => {
  clearTimeout(loadUser.t);
  loadUser.t = setTimeout(loadUser, 300);
});
$('c-filter').addEventListener('submit', (ev) => {
  ev.preventDefault();
  loadUser();
});
$('f-auto').addEventListener('change', setAuto);
$('detail-close').addEventListener('click', () => {
  $('detail').hidden = true;
});
window.addEventListener('hashchange', route);

$('pair-form').addEventListener('submit', async (ev) => {
  ev.preventDefault();
  try {
    const r = await api('pair', { user: $('p-user').value, device: $('p-device').value });
    $('code').textContent = r.code;
    $('code-note').textContent = '(valid ' + Math.round(r.expires_in / 60) + ' min, single use)';
    $('code-box').hidden = false;
    say('');
  } catch (e) {
    onFail(e);
  }
  reload();
});

$('login-form').addEventListener('submit', async (ev) => {
  ev.preventDefault();
  try {
    const m = await api('login', { username: $('l-user').value, password: $('l-pass').value });
    enter(m);
  } catch (e) {
    $('l-pass').value = '';
    $('login-msg').textContent = e.status === 429
      ? 'Too many attempts. Try again later.'
      : e.status === 401
        ? 'Invalid username or password.'
        : e.message;
  }
});

$('change-form').addEventListener('submit', async (ev) => {
  ev.preventDefault();
  const msg = $('change-msg');
  const nw = $('c-new').value;
  if (nw.length < 12) {
    msg.textContent = 'New password must be at least 12 characters.';
    return;
  }
  if (nw !== $('c-new2').value) {
    msg.textContent = 'New password and confirmation do not match.';
    return;
  }
  try {
    const m = await api('change-password', { current: $('c-cur').value, new: nw });
    $('c-cur').value = '';
    $('c-new').value = '';
    $('c-new2').value = '';
    enter(m);
  } catch (e) {
    // 401 here means a wrong current password, not a lost session.
    msg.textContent = e.status === 429 ? 'Too many attempts. Try again later.' : e.message;
  }
});

$('logout').addEventListener('click', async () => {
  try {
    await api('logout', {});
  } catch (e) {
    // The session may already be gone; show the login form anyway.
  }
  location.hash = '';
  showLogin('');
});

api('me').then(enter).catch(onFail);
