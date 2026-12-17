const filter = document.querySelector('#filter');
const status = document.querySelector('#status');
const tbody = document.querySelector('#calls');
const empty = document.querySelector('#empty');
const pingResult = document.querySelector('#ping-result');

function cell(value) {
  const td = document.createElement('td');
  td.textContent = value || '—';
  return td;
}
function render(entries) {
  const query = filter.value.toLowerCase();
  const wanted = status.value;
  tbody.replaceChildren();
  const visible = entries.filter((e) => (!wanted || e.status === wanted) && (!query || JSON.stringify(e).toLowerCase().includes(query)));
  visible.forEach((e) => {
    const row = document.createElement('tr');
    row.append(cell(new Date(e.time).toLocaleString()));
    row.append(cell(e.tool ? `${e.method} / ${e.tool}` : e.method));
    row.append(cell(e.status));
    row.append(cell(`${e.duration_ms} ms`));
    row.append(cell(e.args));
    row.append(cell(e.error));
    tbody.append(row);
  });
  empty.hidden = visible.length !== 0;
}
async function load() {
  try { render(await (await fetch('api/calls')).json()); } catch (_) { pingResult.textContent = 'Unable to load call logs.'; }
}
filter.addEventListener('input', load);
status.addEventListener('change', load);
document.querySelector('#ping').addEventListener('click', async () => {
  pingResult.textContent = 'Checking relay and ibisOffice…';
  try {
    const result = await (await fetch('api/ping', {method: 'POST'})).json();
    pingResult.textContent = result.result;
  } catch (_) { pingResult.textContent = 'Ping failed.'; }
});
load();
setInterval(load, 2000);
