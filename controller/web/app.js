'use strict';
let S = null;          // last /api/state
let order = [];        // working copy of channel order
let hidden = new Set();
let step = 1;

const $ = id => document.getElementById(id);
const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));

async function post(url, body) {
  const r = await fetch(url, {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify(body)});
  const j = await r.json().catch(() => ({}));
  if (!r.ok) { toast(j.error || 'Fehler'); throw new Error(j.error); }
  return j;
}

let toastTimer;
function toast(msg, undo) {
  const t = $('toast');
  t.innerHTML = esc(msg) + (undo ? ' <button type="button" id="undo">Rückgängig</button>' : '');
  t.hidden = false;
  if (undo) $('undo').onclick = () => { undo(); t.hidden = true; };
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => t.hidden = true, undo ? 30000 : 4000);
}

async function load() {
  S = await (await fetch('/api/state')).json();
  render();
}

function render() {
  const st = S.status;
  $('now').textContent = st.sleeping ? 'Ausgeschaltet' :
    st.channel ? `Läuft: ${st.number} ${st.channel}${st.message ? ' – ' + st.message : ''}` : (st.message || 'Kein Sender');
  if (!S.config.setup_done) { renderWizard(); return; }
  $('wizard').hidden = true; $('settings').hidden = false;
  renderChannels(); renderCfgInputs(); renderPerChannel(); renderLearn(); renderSat(); renderNet(); renderLog();
  $('devices').textContent = S.devices.length ? S.devices.join(', ') : 'keine';
  renderCEC();
  $('version').textContent = S.version;
}

// ---------- Assistent ----------
function renderWizard() {
  $('wizard').hidden = false; $('settings').hidden = true;
  document.querySelectorAll('#wizard [data-step]').forEach(s => s.hidden = +s.dataset.step !== step);
  const n = S.network;
  const online = n.connectivity === 'full' || n.wired || n.wifi_ssid;
  $('wiz-net').innerHTML = online
    ? `<p class="ok">✔ Internet verbunden${n.wifi_ssid ? ' (WLAN „' + esc(n.wifi_ssid) + '“)' : n.wired ? ' (Kabel)' : ''}.</p>`
    : `<p class="warn">Noch keine Internetverbindung.</p>`;
  $('wiz-wifi').hidden = !n.wifi_device;
  fillRegions($('wiz-region'));
  $('wiz-devices').textContent = S.devices.length ? S.devices.join(', ') : 'noch keine – bitte Empfänger/Controller einstecken';
  $('wiz-url').textContent = 'http://' + S.hostname + '.local';
}
function wizNext() { step = Math.min(4, step + 1); renderWizard(); }
function wizBack() { step = Math.max(1, step - 1); renderWizard(); }
async function wizFinish() {
  await post('/api/config', {region: $('wiz-region').value, setup_done: true});
  toast('Einrichtung abgeschlossen');
  load();
}

function fillRegions(sel) {
  const cur = S.config.region;
  sel.innerHTML = '<option value="">– bitte wählen –</option>' + Object.entries(S.regions)
    .sort((a, b) => a[1].localeCompare(b[1], 'de'))
    .map(([k, v]) => `<option value="${k}" ${k === cur ? 'selected' : ''}>${esc(v)}</option>`).join('');
}

// ---------- Sender ----------
function renderChannels(keepWorking) {
  if (!keepWorking) {
    order = S.channels.map(c => c.id);
    hidden = new Set(S.channels.filter(c => c.hidden).map(c => c.id));
  }
  const byId = Object.fromEntries(S.channels.map(c => [c.id, c]));
  let num = 0;
  $('channel-list').innerHTML = order.map((id, i) => {
    const c = byId[id];
    const vis = !hidden.has(id) && c.usable;
    if (vis) num++;
    const src = (c.sources || []).map(s => s === 'satip' ? 'SAT' : 'Internet').join(' / ');
    return `<div class="item ${vis ? '' : 'off'}">
      <span class="num">${vis ? num : ''}</span>
      <label class="name"><input type="checkbox" ${!hidden.has(id) ? 'checked' : ''} onchange="toggleCh('${id}',this.checked)"> ${esc(c.name)}
        <small>${esc(src)}${c.usable ? '' : ' – keine Quelle'}</small></label>
      <span class="btns">
        <button type="button" class="icon" title="nach oben" onclick="move(${i},-1)">▲</button>
        <button type="button" class="icon" title="nach unten" onclick="move(${i},1)">▼</button>
        <button type="button" class="icon" title="jetzt am Fernseher zeigen" onclick="playCh('${id}')" ${vis ? '' : 'disabled'}>▶</button>
        ${c.extra ? `<button type="button" class="icon danger" title="entfernen" onclick="removeExtra('${id}')">✕</button>` : ''}
      </span></div>`;
  }).join('');
  const sc = $('start_channel');
  sc.innerHTML = '<option value="last">zuletzt gesehener Sender</option>' +
    S.channels.filter(c => !c.hidden).map(c => `<option value="${c.id}">${esc(c.name)}</option>`).join('');
  sc.value = S.config.start_channel;
}
function move(i, d) {
  const j = i + d;
  if (j < 0 || j >= order.length) return;
  [order[i], order[j]] = [order[j], order[i]];
  renderChannels(true);
}
function toggleCh(id, on) { on ? hidden.delete(id) : hidden.add(id); renderChannels(true); }
async function saveChannels() {
  const prev = {order: S.channels.map(c => c.id), hidden: S.channels.filter(c => c.hidden).map(c => c.id)};
  await post('/api/channels', {order, hidden: [...hidden]});
  toast('Senderliste gespeichert', async () => { await post('/api/channels', prev); load(); });
  load();
}
function playCh(id) { post('/api/play', {id}).then(() => setTimeout(load, 800)); }
async function addExtra() {
  await post('/api/extra', {name: $('extra-name').value.trim(), url: $('extra-url').value.trim()});
  $('extra-name').value = $('extra-url').value = '';
  toast('Sender hinzugefügt'); load();
}
async function removeExtra(id) {
  if (!confirm('Sender entfernen?')) return;
  await post('/api/extra', {remove: id}); load();
}

// ---------- einfache Einstellungen ----------
function renderCfgInputs() {
  fillRegions($('region'));
  document.querySelectorAll('[data-cfg]').forEach(el => {
    const v = S.config[el.id];
    if (el.type === 'checkbox') el.checked = !!v;
    else if (el.id !== 'region') el.value = v;
  });
  $('volume-out').textContent = S.config.volume + ' %';
}
document.addEventListener('change', async e => {
  const el = e.target;
  if (!el.matches('[data-cfg]')) return;
  if (el.id === 'region' && !confirm('Senderliste nach neuem Bundesland neu sortieren?')) { el.value = S.config.region; return; }
  let v = el.type === 'checkbox' ? el.checked : el.value;
  if (el.dataset.num !== undefined) v = Number(v);
  const old = S.config[el.id];
  await post('/api/config', {[el.id]: v});
  toast('Gespeichert – wirkt sofort', async () => { await post('/api/config', {[el.id]: old}); load(); });
  load();
});
document.addEventListener('input', e => { if (e.target.id === 'volume') $('volume-out').textContent = e.target.value + ' %'; });

function renderPerChannel() {
  const c = S.config;
  $('per-channel').innerHTML = S.channels.filter(ch => !ch.hidden).map(ch => {
    const vol = c.channel_volume[ch.id] || 0;
    const sub = ch.id in c.subtitles_for ? (c.subtitles_for[ch.id] ? 'on' : 'off') : '';
    const src = c.source_pref[ch.id] || 'auto';
    const hasSat = (ch.sources || []).includes('satip');
    return `<div class="item"><span class="name">${esc(ch.name)}</span>
      <select onchange="perCh('channel_volume','${ch.id}',Number(this.value))" title="Lautstärke-Ausgleich">
        ${[-30,-20,-10,0,10,20,30].map(x => `<option value="${x}" ${x === vol ? 'selected' : ''}>${x > 0 ? '+' : ''}${x === 0 ? '± 0' : x} %</option>`).join('')}
      </select>
      <select onchange="perCh('subtitles_for','${ch.id}',this.value)" title="Untertitel">
        <option value="" ${sub === '' ? 'selected' : ''}>Untertitel wie oben</option>
        <option value="on" ${sub === 'on' ? 'selected' : ''}>Untertitel an</option>
        <option value="off" ${sub === 'off' ? 'selected' : ''}>Untertitel aus</option>
      </select>
      ${hasSat ? `<select onchange="perCh('source_pref','${ch.id}',this.value)" title="Empfangsweg">
        <option value="auto" ${src === 'auto' ? 'selected' : ''}>SAT, sonst Internet</option>
        <option value="sat" ${src === 'sat' ? 'selected' : ''}>nur SAT</option>
        <option value="ip" ${src === 'ip' ? 'selected' : ''}>Internet bevorzugen</option></select>` : ''}
    </div>`;
  }).join('');
}
async function perCh(key, id, val) {
  const m = {...S.config[key]};
  if (val === '' || (key === 'channel_volume' && val === 0)) delete m[id];
  else m[id] = key === 'subtitles_for' ? val === 'on' : val;
  await post('/api/config', {[key]: m});
  toast('Gespeichert'); load();
}

// ---------- Fernbedienung ----------
function renderCEC() {
  const c = S.cec || {};
  const pwr = {on: 'Fernseher an', standby: 'Fernseher aus'}[c.tv_power] || 'Zustand unbekannt';
  $('cec-status').textContent = !S.config.cec_enabled ? 'ausgeschaltet'
    : !c.available ? 'kein CEC-Anschluss gefunden (nur am Raspberry Pi verfügbar)'
    : c.error ? c.error
    : c.phys_addr === 'f.f.f.f' ? 'kein Fernseher erkannt – HDMI-Kabel und CEC-Einstellung am TV prüfen'
    : `verbunden${c.tv_name ? ' mit ' + c.tv_name : ''} (HDMI ${c.phys_addr || '?'}) – ${pwr}${c.last_key ? ', letzte Taste ' + c.last_key : ''}`;
}
function renderLearn() {
  const km = S.config.keymap;
  const keysFor = a => Object.entries(km).filter(([, v]) => v === a).length;
  $('learn-list').innerHTML = Object.entries(S.actions).map(([a, label]) =>
    `<div class="item"><span class="name">${esc(label)} <small>${keysFor(a)} Taste(n)</small></span>
     <button type="button" class="secondary" onclick="learn('${a}', this)">Anlernen</button></div>`).join('');
}
async function learn(action, btn) {
  btn.textContent = 'Jetzt Taste drücken …'; btn.disabled = true;
  try {
    const r = await post('/api/learn', {action});
    toast(`Taste ${r.code} → ${S.actions[action]}`);
  } catch (e) { /* toast shown */ }
  load();
}

// ---------- SAT>IP ----------
function renderSat() {
  const s = S.config.satip;
  const n = Object.keys(s.urls || {}).length;
  $('sat-status').textContent = s.enabled ? `${s.name || s.host || 'Receiver'} – ${n} Sender` : 'nicht eingerichtet';
  if (s.host && !$('sat-host').value) $('sat-host').value = s.host;
}
let satHost = '', satName = '';
async function satDiscover() {
  $('sat-found').innerHTML = '<p>Suche …</p>';
  const list = await (await fetch('/api/satip/discover')).json();
  $('sat-found').innerHTML = (list && list.length) ? list.map(s =>
    `<div class="item"><span class="name">${esc(s.name)} <small>${esc(s.host)} ${esc(s.tuners || '')}</small></span>
     <button type="button" class="secondary" onclick="satPick('${esc(s.host)}','${esc(s.name)}',${s.fritz ? 1 : 0})">Auswählen</button></div>`).join('')
    : '<p class="warn">Kein Receiver gefunden. Ist er eingeschaltet und im selben Netz?</p>';
}
function satPick(host, name, fritz) {
  satHost = host; satName = name;
  $('sat-host').value = host;
  if (fritz) { satImport(false, true); return; }
  toast(`${name} ausgewählt – jetzt die Senderliste wählen.`);
}
async function satImport(builtin, fritz) {
  let content = '';
  const f = $('sat-file').files[0];
  if (!builtin && f) content = await f.text();
  let host = $('sat-host').value.trim() || satHost;
  try { if (!host && $('sat-url').value) host = new URL($('sat-url').value).hostname; } catch (e) {}
  if (!host && fritz) host = '192.168.178.1';
  if (!host) { toast('Bitte zuerst den Receiver suchen oder seine IP-Adresse eintragen.'); return; }
  const r = await post('/api/satip/import', {host, name: satName, builtin, fritz: !!fritz, show_new: $('sat-shownew').checked,
    url: builtin || fritz || f ? '' : $('sat-url').value.trim(), content: fritz ? '' : content});
  $('sat-result').innerHTML = `<p class="ok">${r.matched?.length || 0} bekannte Sender empfangen jetzt über Satellit,
    ${r.added?.length || 0} neue Sender${$('sat-shownew').checked ? '' : ' (ausgeblendet – unter „Sender“ einschalten)'}, ${r.skipped} übersprungen.</p>`;
  load();
}

// ---------- Netzwerk ----------
function renderNet() {
  const n = S.network;
  if (!n.available) { $('net-status').innerHTML = '<p>Netzwerk wird vom System verwaltet.</p>'; return; }
  const sig = n.wifi_signal ? ` – Empfang ${n.wifi_signal} %${n.wifi_signal < 40 ? ' (schwach!)' : ''}` : '';
  $('net-status').innerHTML = `<p>Verbindung: <b>${n.wired ? 'Kabel' : n.wifi_ssid ? 'WLAN „' + esc(n.wifi_ssid) + '“' + sig : n.hotspot ? 'Einrichtungs-WLAN aktiv' : 'keine'}</b></p>
    <p>Internet: <b>${n.connectivity === 'full' ? 'ja' : esc(n.connectivity || '?')}</b> · Adresse: ${esc(n.ips)}</p>`;
  $('net-wifi').hidden = !n.wifi_device;
}
async function scanWifi(target) {
  $(target).innerHTML = '<p>Suche …</p>';
  const list = await (await fetch('/api/wifi/scan')).json();
  $(target).innerHTML = (list || []).map(w =>
    `<div class="item"><span class="name">${esc(w.ssid)} <small>${w.signal} %${w.security ? ' 🔒' : ''}</small></span>
     <button type="button" class="secondary" data-ssid="${esc(w.ssid)}" data-sec="${w.security ? 1 : ''}" onclick="connectWifi(this)">Verbinden</button></div>`).join('')
    || '<p class="warn">Keine WLANs gefunden.</p>';
}
async function connectWifi(btn) {
  const ssid = btn.dataset.ssid;
  const pw = btn.dataset.sec ? prompt(`Passwort für „${ssid}“:`) : '';
  if (pw === null) return;
  const r = await post('/api/wifi/connect', {ssid, password: pw});
  toast(r.message);
}

// ---------- Bluetooth ----------
const btIcon = i => ({'input-keyboard': '⌨️', 'input-gaming': '🎮', 'input-mouse': '🖱️', 'input-tablet': '✏️'}[i] || (String(i).startsWith('audio') ? '🎧' : '📶'));
async function loadBT() {
  let st;
  try { st = await (await fetch('/api/bt/status')).json(); } catch (e) { return; }
  if (!st.available) {
    $('bt-status').innerHTML = '<p class="warn">Kein Bluetooth gefunden (Raspberry Pi Zero W/2 W hat es eingebaut, sonst USB-Bluetooth-Stick).</p>';
    $('bt-scan-btn').disabled = true;
    $('bt-paired').innerHTML = '';
    return;
  }
  $('bt-scan-btn').disabled = !!st.busy;
  $('bt-status').innerHTML = st.devices && st.devices.length ? '<p>Gekoppelte Geräte:</p>' : '<p class="hint">Noch kein Bluetooth-Gerät gekoppelt.</p>';
  $('bt-paired').innerHTML = (st.devices || []).map(d =>
    `<div class="item"><span class="name">${btIcon(d.icon)} ${esc(d.name || d.mac)} <small>${d.connected ? '<span class="ok">verbunden</span>' : 'nicht verbunden'}</small></span>
     ${d.connected ? '' : `<button type="button" class="secondary" onclick="btDo('connect','${esc(d.mac)}',this)">Verbinden</button>`}
     <button type="button" class="danger" onclick="if(confirm('${esc(d.name || d.mac)} entfernen?'))btDo('remove','${esc(d.mac)}',this)">Entfernen</button></div>`).join('');
}
async function btScan() {
  const btn = $('bt-scan-btn');
  btn.disabled = true;
  $('bt-found').innerHTML = '<p>Suche läuft (ca. 15 Sekunden) …</p>';
  try {
    const list = await post('/api/bt/scan', {});
    $('bt-found').innerHTML = list.length ? '<p>Gefunden – passendes Gerät koppeln:</p>' + list.map(d =>
      `<div class="item"><span class="name">${btIcon(d.icon)} ${esc(d.name || d.mac)} <small>${esc(d.mac)}</small></span>
       <button type="button" onclick="btDo('pair','${esc(d.mac)}',this)">Koppeln</button></div>`).join('')
      : '<p class="warn">Nichts gefunden. Ist das Gerät im Kopplungsmodus (Licht blinkt)?</p>';
  } catch (e) { $('bt-found').innerHTML = ''; }
  btn.disabled = false;
}
async function btDo(action, mac, btn) {
  btn.disabled = true;
  const old = btn.textContent;
  btn.textContent = action === 'pair' ? 'Koppeln …' : '…';
  try {
    const r = await post('/api/bt/' + action, {mac});
    toast(r.message);
    if (action === 'pair') $('bt-found').innerHTML = '';
  } catch (e) { /* toast zeigt Fehler */ }
  btn.disabled = false; btn.textContent = old;
  loadBT(); load();
}

// ---------- Update ----------
let updTimer;
async function updCheck() {
  $('upd-info').innerHTML = '<p>Suche …</p>';
  const u = await (await fetch('/api/update')).json();
  let h = `<p class="hint">Installiert: <b>${esc(u.current)}</b>${u.latest ? ` · Neueste: <b>${esc(u.latest)}</b>` : ''}</p>`;
  if (u.error) h += `<p class="warn">${esc(u.error)}</p>`;
  else if (u.newer) h += `<p class="ok">Neue Version ${esc(u.latest)} verfügbar.</p>` + (u.notes ? `<details><summary>Was ist neu?</summary><pre class="log">${esc(u.notes)}</pre></details>` : '');
  else h += '<p class="ok">✔ Senior-TV ist aktuell.</p>';
  if (!u.available) h += '<p class="warn">Update-Dienst fehlt (ältere Installation): einmal install.sh erneut ausführen oder neues Image verwenden.</p>';
  h += updStatusHTML(u.status);
  $('upd-info').innerHTML = h;
  $('upd-install').hidden = !(u.newer && u.available);
}
function updStatusHTML(st) {
  if (!st || !st.state) return '';
  const cls = st.state === 'error' ? 'warn' : st.state === 'done' ? 'ok' : '';
  return `<p class="${cls}">Letztes Update: ${esc(st.message)}${st.time ? ' <small>(' + esc(new Date(st.time).toLocaleString('de-DE')) + ')</small>' : ''}</p>`;
}
async function updInstall() {
  if (!confirm('Update jetzt installieren? Das Bild ist dabei kurz weg.')) return;
  const r = await post('/api/update', {});
  toast(r.message);
  $('upd-install').hidden = true;
  clearInterval(updTimer);
  updTimer = setInterval(async () => {
    try {
      const u = await (await fetch('/api/update?status=1')).json();
      $('upd-info').innerHTML = `<p class="hint">Installiert: <b>${esc(u.current)}</b></p>` + updStatusHTML(u.status);
      if (u.status && u.status.state && u.status.state !== 'running') { clearInterval(updTimer); load(); }
    } catch (e) { /* Neustart läuft */ }
  }, 3000);
}

// ---------- Wartung ----------
function renderLog() {
  $('log').innerHTML = (S.log || []).slice(0, 60).map(l =>
    `<div><time>${new Date(l.time).toLocaleString('de-DE', {dateStyle: 'short', timeStyle: 'short'})}</time> ${esc(l.text)}</div>`).join('') || 'Keine Ereignisse';
}
$('restore-file').addEventListener('change', async e => {
  const f = e.target.files[0];
  if (!f) return;
  try { await post('/api/restore', JSON.parse(await f.text())); toast('Wiederhergestellt'); load(); }
  catch (err) { toast('Datei ungültig'); }
});
async function factoryReset() {
  if (!confirm('Alle Einstellungen löschen und Einrichtung neu starten? (WLAN-Verbindung bleibt erhalten)')) return;
  const r = await post('/api/system', {action: 'factory-reset'});
  toast(r.message); step = 1; setTimeout(load, 4000);
}

// ---------- Tabs ----------
document.querySelectorAll('#tabs button').forEach(b => b.onclick = () => {
  document.querySelectorAll('#tabs button').forEach(x => x.classList.toggle('active', x === b));
  document.querySelectorAll('.tab').forEach(t => t.hidden = t.id !== 'tab-' + b.dataset.tab);
  if (b.dataset.tab === 'fb') loadBT();
  if (b.dataset.tab === 'wartung') updCheck();
});

load();
setInterval(() => fetch('/api/state').then(r => r.json()).then(s => {
  S.status = s.status; S.log = s.log;
  const st = s.status;
  $('now').textContent = st.sleeping ? 'Ausgeschaltet' :
    st.channel ? `Läuft: ${st.number} ${st.channel}${st.message ? ' – ' + st.message : ''}` : (st.message || 'Kein Sender');
  if (S.config.setup_done) renderLog();
}).catch(() => {}), 5000);
