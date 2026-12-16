'use strict';
// All data is rendered with textContent and DOM APIs only.

const $ = (id) => document.getElementById(id);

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
    throw new Error((await res.text()).trim() || 'HTTP ' + res.status);
  }
  return res.json();
}

function cell(tr, text, cls) {
  const td = document.createElement('td');
  td.textContent = text;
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
    say(e.message);
  }
  refresh();
}

async function refresh() {
  try {
    const [devs, audit] = await Promise.all([api('devices'), api('audit')]);
    const tb = $('devices').tBodies[0];
    tb.replaceChildren();
    for (const d of devs) {
      const tr = document.createElement('tr');
      cell(tr, d.user);
      cell(tr, d.device);
      cell(tr, d.online ? 'online' : 'offline', d.online ? 'online' : 'offline');
      cell(tr, fmt(d.last_seen));
      const td = document.createElement('td');
      const b = document.createElement('button');
      b.type = 'button';
      b.textContent = 'Revoke';
      b.addEventListener('click', () => revoke(d.user, d.device));
      td.appendChild(b);
      const ba = document.createElement('button');
      ba.type = 'button';
      ba.textContent = 'Revoke user';
      ba.addEventListener('click', () => revoke(d.user, ''));
      td.appendChild(ba);
      tr.appendChild(td);
      tb.appendChild(tr);
    }
    const ab = $('audit').tBodies[0];
    ab.replaceChildren();
    for (const e of audit) {
      const tr = document.createElement('tr');
      cell(tr, fmt(e.time));
      cell(tr, e.who);
      cell(tr, e.action);
      cell(tr, e.target);
      ab.appendChild(tr);
    }
  } catch (e) {
    say(e.message);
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
    say(e.message);
  }
  refresh();
});

api('me').then((m) => { $('me').textContent = m.email; }).catch((e) => say(e.message));
refresh();
setInterval(refresh, 10000);
