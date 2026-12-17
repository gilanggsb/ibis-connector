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
let mustChange = false;

// show picks the one visible view: 'login', 'change' or 'app'.
function show(view) {
  $('login-view').hidden = view !== 'login';
  $('change-view').hidden = view !== 'change';
  $('app').hidden = view !== 'app';
  $('logout').hidden = view === 'login';
  if (view !== 'app') {
    clearInterval(timer);
    timer = null;
    $('me').textContent = '';
  }
}

function showLogin(text) {
  mustChange = false;
  show('login');
  $('login-msg').textContent = text || '';
  $('l-pass').value = '';
}

function enter(m) {
  mustChange = !!m.must_change;
  $('login-msg').textContent = '';
  $('change-msg').textContent = '';
  $('l-pass').value = '';
  if (mustChange) {
    show('change');
    return;
  }
  show('app');
  $('me').textContent = m.user;
  refresh();
  if (!timer) timer = setInterval(refresh, 10000);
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
  refresh();
}

async function refresh() {
  if (mustChange) return;
  try {
    const [devs, audit] = await Promise.all([api('devices'), api('audit')]);
    const tb = $('devices').tBodies[0];
    tb.replaceChildren();
    for (const d of devs) {
      const tr = document.createElement('tr');
      cell(tr, d.user, '', 'User');
      cell(tr, d.device, '', 'Device');
      cell(tr, d.online ? 'online' : 'offline', d.online ? 'online' : 'offline', 'State');
      cell(tr, fmt(d.last_seen), '', 'Last seen');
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
      tb.appendChild(tr);
    }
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
  refresh();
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
  showLogin('');
});

api('me').then(enter).catch(onFail);
