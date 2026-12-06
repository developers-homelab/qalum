// qalum inspector page (CD-107..CD-109).
//
// Everything shown here came from the public internet: paths, headers and
// bodies are written by whoever called the tunnel. Nothing is ever put into
// the page as HTML -- every value goes in through textContent.
'use strict';

const T = {
  en: {
    title: 'inspect', tunnel: 'Tunnel', clear: 'Clear', exportJson: 'Export JSON', exportHar: 'Export HAR',
    requests: 'Requests', filter: 'Filter by path, method or status', recording: 'Recording', paused: 'Not recording',
    empty: 'No requests yet. Requests to this tunnel show up here as they arrive.',
    emptyOff: 'This tunnel is not recording. Run qalum inspect {name} --enable, or set "inspect": true on the connection.',
    noTunnels: 'No tunnel has a record yet. Turn inspection on for a connection and open it.',
    pick: 'Select a request to see it.', replay: 'Replay', editReplay: 'Edit and replay',
    request: 'Request', response: 'Response', headers: 'Headers', body: 'Body', noBody: 'No body',
    truncated: 'cut off at {kept} of {size}', decompressed: 'decompressed from {enc}', compressedRaw: 'compressed ({enc}); shown as received',
    binary: 'Binary, {size}', replayOf: 'Replay of #{id}', from: 'from {addr}', to: 'to {addr}',
    rewritten: 'Rewritten for the caller (CD-003)', original: 'Original', thisReplay: 'This replay', status: 'Status', duration: 'Duration',
    confirmTitle: 'Replay #{id}?', confirmBody: '{method} is not idempotent: sending it again may repeat its side effects (a second charge, a duplicate record).',
    send: 'Send', cancel: 'Cancel', method: 'Method', path: 'Path', changes: 'Changes',
    noChanges: 'No changes: the request goes as recorded.', headersHint: 'One per line, Name: value',
    notReplayableTrunc: 'Its body was cut off when recorded, so it cannot be sent as it was. Edit and replace the body to send it.',
    notReplayableUpgrade: 'An upgrade (WebSocket) cannot be replayed.',
    replayFailed: 'The application could not be reached: {err}', ws: 'WebSocket', messages: '{n} messages',
    dropped: '{n} older messages not kept', closed: 'Closed {code} {reason}', parseError: 'Recording stopped: {err}',
    outcome_in_flight: 'in flight', outcome_upstream_error: 'application unreachable', outcome_unavailable: 'no server to forward to',
    outcome_cancelled: 'cancelled', outcome_aborted: 'broke off', outcome_upgraded: 'upgraded',
    clearConfirm: 'Clear every recorded request for {name}?', signedOut: 'Signed out. Run qalum inspect --web to sign in again.',
    inFlight: 'in flight', cutForDisplay: 'first {n} characters shown; export for all of it',
    loadMore: 'Load more', loading: 'Loading…', noMatch: 'No recorded request matches the filter.',
  },
  'zh-TW': {
    title: '請求檢視', tunnel: '通道', clear: '清除', exportJson: '匯出 JSON', exportHar: '匯出 HAR',
    requests: '請求', filter: '依路徑、方法或狀態篩選', recording: '記錄中', paused: '未記錄',
    empty: '還沒有請求。打到這條通道的請求會即時出現在這裡。',
    emptyOff: '這條通道沒有在記錄。請執行 qalum inspect {name} --enable，或在連線設定加上 "inspect": true。',
    noTunnels: '還沒有任何通道的紀錄。請先為連線開啟請求檢視再開通道。',
    pick: '選一筆請求來查看。', replay: '重播', editReplay: '修改後重播',
    request: '請求', response: '回應', headers: '標頭', body: '內容', noBody: '沒有內容',
    truncated: '已截斷，保留 {kept}／共 {size}', decompressed: '已從 {enc} 解壓', compressedRaw: '已壓縮（{enc}），顯示原始內容',
    binary: '二進位資料，{size}', replayOf: '重播自 #{id}', from: '來自 {addr}', to: '送往 {addr}',
    rewritten: '轉送時改寫（CD-003）', original: '原本', thisReplay: '這次重播', status: '狀態', duration: '耗時',
    confirmTitle: '重播 #{id}？', confirmBody: '{method} 不是冪等請求，重送可能重複產生副作用（例如重複扣款、重複建立資料）。',
    send: '送出', cancel: '取消', method: '方法', path: '路徑', changes: '變更',
    noChanges: '沒有變更：照原樣送出。', headersHint: '一行一個，格式 Name: value',
    notReplayableTrunc: '這筆的 body 記錄時被截斷，無法原樣重送。請用「修改後重播」換掉 body 再送。',
    notReplayableUpgrade: '升級連線（WebSocket）無法重播。',
    replayFailed: '連不到本機服務：{err}', ws: 'WebSocket', messages: '{n} 則訊息',
    dropped: '較早的 {n} 則訊息未保留', closed: '已關閉 {code} {reason}', parseError: '已停止記錄：{err}',
    outcome_in_flight: '進行中', outcome_upstream_error: '連不到本機服務', outcome_unavailable: '沒有可轉送的服務',
    outcome_cancelled: '已取消', outcome_aborted: '中斷', outcome_upgraded: '已升級',
    clearConfirm: '要清除 {name} 的所有請求紀錄嗎？', signedOut: '已登出。請執行 qalum inspect --web 重新登入。',
    inFlight: '進行中', cutForDisplay: '只顯示前 {n} 字；完整內容請匯出',
    loadMore: '載入更多', loading: '載入中…', noMatch: '沒有符合篩選條件的請求。',
  },
  ja: {
    title: 'インスペクト', tunnel: 'トンネル', clear: 'クリア', exportJson: 'JSON をエクスポート', exportHar: 'HAR をエクスポート',
    requests: 'リクエスト', filter: 'パス・メソッド・ステータスで絞り込み', recording: '記録中', paused: '記録していません',
    empty: 'まだリクエストはありません。このトンネルへのリクエストは届いた順にここに表示されます。',
    emptyOff: 'このトンネルは記録していません。qalum inspect {name} --enable を実行するか、接続設定に "inspect": true を追加してください。',
    noTunnels: '記録のあるトンネルはまだありません。接続でインスペクトを有効にしてから開いてください。',
    pick: 'リクエストを選択してください。', replay: '再送', editReplay: '編集して再送',
    request: 'リクエスト', response: 'レスポンス', headers: 'ヘッダー', body: 'ボディ', noBody: 'ボディなし',
    truncated: '{size} 中 {kept} で切り詰め', decompressed: '{enc} から展開', compressedRaw: '圧縮済み（{enc}）、受信したまま表示',
    binary: 'バイナリ、{size}', replayOf: '#{id} の再送', from: '送信元 {addr}', to: '送信先 {addr}',
    rewritten: '呼び出し元向けに書き換え（CD-003）', original: '元', thisReplay: '今回の再送', status: 'ステータス', duration: '所要時間',
    confirmTitle: '#{id} を再送しますか？', confirmBody: '{method} は冪等ではありません。再送すると副作用（二重課金、重複データなど）が繰り返される可能性があります。',
    send: '送信', cancel: 'キャンセル', method: 'メソッド', path: 'パス', changes: '変更点',
    noChanges: '変更なし：記録どおりに送信します。', headersHint: '1 行に 1 つ、Name: value',
    notReplayableTrunc: '記録時にボディが切り詰められたため、そのままでは再送できません。「編集して再送」でボディを差し替えてください。',
    notReplayableUpgrade: 'アップグレード（WebSocket）は再送できません。',
    replayFailed: 'アプリケーションに接続できません：{err}', ws: 'WebSocket', messages: '{n} 件のメッセージ',
    dropped: '古いメッセージ {n} 件は保持していません', closed: 'クローズ {code} {reason}', parseError: '記録を停止しました：{err}',
    outcome_in_flight: '処理中', outcome_upstream_error: 'アプリケーションに接続不可', outcome_unavailable: '転送先のサーバーなし',
    outcome_cancelled: 'キャンセル', outcome_aborted: '中断', outcome_upgraded: 'アップグレード',
    clearConfirm: '{name} の記録をすべてクリアしますか？', signedOut: 'サインアウトしました。qalum inspect --web を実行して再度サインインしてください。',
    inFlight: '処理中', cutForDisplay: '先頭 {n} 文字のみ表示。全体はエクスポートしてください',
    loadMore: 'さらに読み込む', loading: '読み込み中…', noMatch: '絞り込み条件に一致するリクエストはありません。',
  },
};

let lang = 'en';
const t = (key, vars) => {
  const table = T[lang] || T.en;
  let s = table[key] ?? T.en[key] ?? key;
  for (const [k, v] of Object.entries(vars || {})) s = s.split('{' + k + '}').join(String(v));
  return s;
};

const $ = (sel) => document.querySelector(sel);
function el(tag, attrs, ...kids) {
  const n = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k === 'class') n.className = v;
    else if (k === 'text') n.textContent = v;
    else if (k.startsWith('on')) n.addEventListener(k.slice(2), v);
    else n.setAttribute(k, v === true ? '' : v);
  }
  for (const kid of kids.flat()) {
    if (kid === null || kid === undefined || kid === false) continue;
    n.append(kid instanceof Node ? kid : document.createTextNode(String(kid)));
  }
  return n;
}

async function api(path, opts) {
  const o = Object.assign({ headers: {} }, opts || {});
  if (o.method && o.method !== 'GET') o.headers['X-Qalum-Inspector'] = '1';
  const r = await fetch(path, o);
  if (r.status === 401) { signedOut(); throw new Error('signed out'); }
  const body = r.headers.get('Content-Type')?.includes('json') ? await r.json() : null;
  if (!r.ok) { const e = new Error(body?.error || r.statusText); e.body = body; e.status = r.status; throw e; }
  return body;
}

function signedOut() {
  document.body.replaceChildren(el('main', { class: 'detail' }, el('p', { class: 'placeholder', text: t('signedOut') })));
}

const fmtBytes = (n) => {
  if (n < 1024) return n + ' B';
  if (n < 1 << 20) return (n / 1024).toFixed(n < 10240 ? 1 : 0) + ' KB';
  return (n / (1 << 20)).toFixed(1) + ' MB';
};
const fmtMs = (ms) => (ms < 1000 ? ms + 'ms' : ms < 60000 ? (ms / 1000).toFixed(1) + 's' : Math.floor(ms / 60000) + 'm' + Math.round((ms % 60000) / 1000) + 's');
const fmtTime = (iso) => new Date(iso).toLocaleTimeString(lang, { hour12: false });
const statusClass = (s) => (s >= 100 ? 's' + Math.floor(s / 100) : '');
const DISPLAY_LIMIT = 200000;
const IDEMPOTENT = new Set(['GET', 'HEAD', 'OPTIONS', 'TRACE']);

// rows is what the list shows, newest first; cursor is where the next page
// starts (empty: nothing older); pages is how many pages a refresh reads
// again, so a page brought in with "load more" stays when the list refreshes
// (CD-112).
const state = { tunnels: [], name: null, rows: [], cursor: '', pages: 1, loadingMore: false, selected: null, events: null, filter: '', compare: null };

function statusCell(s) {
  if (s.outcome === 'in_flight') return el('span', { class: 'status', text: t('inFlight') });
  if (s.status) return el('span', { class: 'status ' + statusClass(s.status), text: String(s.status) });
  return el('span', { class: 'status', text: t('outcome_' + s.outcome) });
}

function renderRows() {
  const list = $('#rows');
  // Newest first and already filtered: the daemon does both, so the filter
  // covers every recorded request and not only the pages loaded here.
  list.replaceChildren(...state.rows.map((s) => el('li', {
    class: 'row' + (s.id === state.selected ? ' sel' : ''), tabindex: '0', 'data-id': s.id,
    onclick: () => select(s.id),
    onkeydown: (e) => { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); select(s.id); } },
  },
  el('span', { class: 'id', text: '#' + s.id }),
  el('span', { class: 'method', text: s.method }),
  el('span', { class: 'path' }, s.replay_of ? el('span', { class: 'replay-mark', text: '↻' + s.replay_of }) : null, s.path + (s.query ? '?' + s.query : '')),
  statusCell(s),
  el('span', { class: 'sub' }, el('span', { text: fmtTime(s.start) }), el('span', { text: s.outcome === 'in_flight' ? '…' : fmtMs(s.duration_ms) }),
    el('span', { text: s.messages ? t('messages', { n: s.messages }) : fmtBytes(s.size) })))));
  const empty = $('#empty');
  const cur = state.tunnels.find((x) => x.name === state.name);
  empty.hidden = state.rows.length > 0;
  empty.textContent = !cur ? t('noTunnels') : state.filter.trim() ? t('noMatch') : cur.inspect.enabled ? t('empty') : t('emptyOff', { name: cur.name });
  const more = $('#more');
  more.parentElement.hidden = !state.cursor;
  more.disabled = state.loadingMore;
  more.textContent = state.loadingMore ? t('loading') : t('loadMore');
}

function renderBar() {
  const sel = $('#tunnel');
  sel.replaceChildren(...state.tunnels.map((x) => el('option', { value: x.name, selected: x.name === state.name, text: x.name })));
  const cur = state.tunnels.find((x) => x.name === state.name);
  $('#route').textContent = cur && (cur.public || cur.local) ? [cur.public, cur.local].filter(Boolean).join(' → ') : '';
  const rec = $('#recording');
  rec.className = 'pill ' + (cur?.inspect.enabled ? 'on' : 'off');
  rec.textContent = cur ? (cur.inspect.enabled ? t('recording') : t('paused')) : '';
  for (const b of ['#clear', '#export-json', '#export-har']) $(b).disabled = !cur;
}

async function loadTunnels() {
  state.tunnels = await api('/api/tunnels');
  if (!state.tunnels.some((x) => x.name === state.name)) {
    const fromHash = decodeURIComponent(location.hash.slice(1));
    // The one most likely wanted: named in the address, else a live tunnel
    // that is recording, else any live one, else whatever has a record.
    state.name = state.tunnels.find((x) => x.name === fromHash)?.name ||
      state.tunnels.find((x) => x.live && x.inspect.enabled)?.name ||
      state.tunnels.find((x) => x.live)?.name || state.tunnels[0]?.name || null;
  }
  renderBar();
}

function readPage(cursor) {
  const p = new URLSearchParams();
  if (state.filter.trim()) p.set('q', state.filter.trim());
  if (cursor) p.set('cursor', cursor);
  const qs = p.toString();
  return api('/api/tunnels/' + encodeURIComponent(state.name) + '/exchanges' + (qs ? '?' + qs : ''));
}

function appendRows(shown, page) {
  const known = new Set(shown.map((r) => r.id));
  return shown.concat(page.filter((r) => !known.has(r.id)));
}

// loadRows reads as many pages as are shown: a new request or a refresh
// keeps the older pages brought in with "load more".
async function loadRows() {
  if (!state.name) { state.rows = []; state.cursor = ''; renderRows(); return; }
  let rows = [];
  let cursor = '';
  for (let i = 0; i < state.pages; i++) {
    const body = await readPage(cursor);
    rows = appendRows(rows, body.exchanges);
    cursor = body.next_cursor;
    if (!cursor) break;
  }
  state.rows = rows;
  state.cursor = cursor;
  renderRows();
}

async function loadMore() {
  if (!state.cursor || state.loadingMore) return;
  state.loadingMore = true;
  renderRows();
  try {
    const body = await readPage(state.cursor);
    state.rows = appendRows(state.rows, body.exchanges);
    state.cursor = body.next_cursor;
    state.pages++;
  } finally {
    state.loadingMore = false;
    renderRows();
  }
}

function follow() {
  if (state.events) state.events.close();
  if (!state.name) return;
  let pending = null;
  state.events = new EventSource('/api/tunnels/' + encodeURIComponent(state.name) + '/events');
  state.events.onmessage = () => {
    // Coalesce bursts into one refresh.
    if (pending) return;
    pending = setTimeout(async () => {
      pending = null;
      await loadRows();
      if (state.selected && state.rows.find((r) => r.id === state.selected)?.outcome !== 'in_flight') {
        const shown = $('#detail').dataset.outcome;
        if (shown === 'in_flight') select(state.selected, true);
      }
    }, 150);
  };
}

async function switchTunnel(name) {
  state.name = name; state.selected = null; state.compare = null; state.pages = 1; state.cursor = '';
  history.replaceState(null, '', '#' + encodeURIComponent(name));
  renderBar();
  $('#detail').replaceChildren(el('p', { class: 'placeholder', text: t('pick') }));
  await loadRows();
  follow();
}

// --- bodies ---

function bytesB64(bytes) {
  let bin = '';
  for (let i = 0; i < bytes.length; i += 0x8000) bin += String.fromCharCode.apply(null, bytes.subarray(i, i + 0x8000));
  return btoa(bin);
}
function b64bytes(s) { const bin = atob(s); const out = new Uint8Array(bin.length); for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i); return out; }
function bodyBytes(b) { if (!b || !b.data) return new Uint8Array(0); return b.encoding === 'base64' ? b64bytes(b.data) : new TextEncoder().encode(b.data); }
function header(h, name) { if (!h) return ''; for (const [k, v] of Object.entries(h)) if (k.toLowerCase() === name.toLowerCase()) return v[0] || ''; return ''; }

async function decodeBody(b, headers) {
  const bytes = bodyBytes(b);
  const enc = header(headers, 'Content-Encoding').toLowerCase().trim();
  const notes = [];
  let data = bytes;
  if (enc && bytes.length) {
    const fmt = enc === 'gzip' || enc === 'x-gzip' ? 'gzip' : enc === 'deflate' ? 'deflate' : null;
    if (fmt && !b.truncated && 'DecompressionStream' in window) {
      try {
        const stream = new Blob([bytes]).stream().pipeThrough(new DecompressionStream(fmt));
        data = new Uint8Array(await new Response(stream).arrayBuffer());
        notes.push(t('decompressed', { enc }));
      } catch { notes.push(t('compressedRaw', { enc })); }
    } else notes.push(t('compressedRaw', { enc }));
  }
  return { data, notes };
}

function prettyText(data, contentType) {
  let text;
  try { text = new TextDecoder('utf-8', { fatal: true }).decode(data); } catch { return null; }
  const ct = (contentType || '').toLowerCase();
  const trimmed = text.trim();
  if (ct.includes('json') || /^[\[{]/.test(trimmed)) {
    try { return JSON.stringify(JSON.parse(trimmed), null, 2); } catch { /* not JSON after all */ }
  }
  if (ct.includes('x-www-form-urlencoded')) {
    try { return [...new URLSearchParams(trimmed)].map(([k, v]) => k + ' = ' + v).join('\n'); } catch { /* fall through */ }
  }
  return text;
}

async function bodyBlock(b, headers) {
  if (!b || !b.size) return el('p', { class: 'muted', text: t('noBody') });
  const { data, notes } = await decodeBody(b, headers);
  if (b.truncated) notes.unshift(t('truncated', { kept: fmtBytes(bodyBytes(b).length), size: fmtBytes(b.size) }));
  let text = prettyText(data, header(headers, 'Content-Type'));
  // A page holding a megabyte of text in one element stops scrolling well;
  // the whole body is in the export.
  if (text !== null && text.length > DISPLAY_LIMIT) {
    text = text.slice(0, DISPLAY_LIMIT) + '…';
    notes.push(t('cutForDisplay', { n: DISPLAY_LIMIT.toLocaleString(lang) }));
  }
  return el('div', {},
    notes.length ? el('div', { class: 'meta' }, ...notes.map((n) => el('span', { class: 'badge', text: n }))) : null,
    text === null ? el('p', { class: 'muted', text: t('binary', { size: fmtBytes(b.size) }) + ' · ' + (header(headers, 'Content-Type') || 'application/octet-stream') })
      : el('pre', { class: 'body', text }));
}

function headerTable(h, rewrittenFrom) {
  const rows = [];
  for (const k of Object.keys(h || {}).sort()) {
    h[k].forEach((v, i) => {
      // Value by value: of two Set-Cookie lines, only the one CD-003
      // changed is marked.
      const was = rewrittenFrom && (rewrittenFrom[k] || [])[i] !== v;
      rows.push(el('tr', {}, el('td', { class: 'k', text: k }), el('td', { class: 'v' + (was ? ' rewritten' : ''), text: v })));
    });
  }
  return el('table', { class: 'headers' }, el('tbody', {}, rows));
}

function wsBlock(ws) {
  const items = (ws.messages || []).map((m) => {
    let text;
    const bytes = bodyBytes(m.data);
    if (m.type === 'text' && !m.still_compressed) text = new TextDecoder().decode(bytes);
    else if (m.type === 'close' && bytes.length >= 2) text = ((bytes[0] << 8) | bytes[1]) + ' ' + new TextDecoder().decode(bytes.slice(2));
    else text = bytes.length ? t('binary', { size: fmtBytes(m.data.size) }) : '';
    if (m.data.truncated) text += ' … ' + t('truncated', { kept: fmtBytes(bytes.length), size: fmtBytes(m.data.size) });
    return el('li', {},
      el('span', { class: 'dir ' + (m.from_client ? 'in' : 'out'), text: m.from_client ? '→' : '←', title: m.from_client ? 'caller → app' : 'app → caller' }),
      el('span', { class: 'muted', text: fmtTime(m.at) }),
      el('span', { class: 'badge', text: m.type + (m.compressed ? ' ·z' : '') }),
      el('span', { class: 'data', text }));
  });
  return el('section', { class: 'part' },
    el('h3', {}, t('ws'), el('span', { class: 'muted', text: t('messages', { n: ws.total }) + ' · ↑' + fmtBytes(ws.bytes_in) + ' ↓' + fmtBytes(ws.bytes_out) })),
    ws.dropped ? el('div', { class: 'note', text: t('dropped', { n: ws.dropped }) }) : null,
    ws.close_code ? el('div', { class: 'note', text: t('closed', { code: ws.close_code, reason: ws.close_reason || '' }) }) : null,
    ws.parse_error ? el('div', { class: 'note warn', text: t('parseError', { err: ws.parse_error }) }) : null,
    el('ul', { class: 'ws' }, items));
}

// --- detail ---

async function select(id, keepScroll) {
  state.selected = id;
  renderRows();
  const ex = await api('/api/tunnels/' + encodeURIComponent(state.name) + '/exchanges/' + id);
  const d = $('#detail');
  const top = d.scrollTop;
  d.dataset.outcome = ex.outcome;
  const reqH = ex.request_header || {};
  const blocked = ex.websocket || ex.outcome === 'upgraded' ? 'upgrade' : ex.request_body.truncated ? 'trunc' : '';
  const outcomeNote = ex.outcome !== 'ok' && ex.outcome !== 'in_flight' && ex.outcome !== 'upgraded'
    ? el('div', { class: 'note bad', text: t('outcome_' + ex.outcome) + (ex.error ? ' — ' + ex.error : '') }) : null;
  const compare = state.compare && state.compare.replay === ex.id ? state.compare : null;

  const parts = [
    el('div', { class: 'head' },
      el('h2', { text: ex.method + ' ' + ex.path + (ex.query ? '?' + ex.query : '') }),
      statusCell(ex),
      el('div', { class: 'actions' },
        el('button', { type: 'button', class: 'primary', disabled: !!blocked, onclick: () => replay(ex), text: t('replay') }),
        el('button', { type: 'button', disabled: blocked === 'upgrade', onclick: () => editReplay(ex), text: t('editReplay') }))),
    el('div', { class: 'meta' },
      el('span', { text: '#' + ex.id }),
      el('span', { text: new Date(ex.start).toLocaleString(lang, { hour12: false }) }),
      el('span', { text: ex.outcome === 'in_flight' ? t('inFlight') : fmtMs(ex.duration_ms) }),
      ex.remote ? el('span', { text: t('from', { addr: ex.remote }) }) : null,
      ex.target ? el('span', { class: 'mono', text: t('to', { addr: ex.target }) }) : null,
      ex.replay_of ? el('a', { href: '#', onclick: (e) => { e.preventDefault(); select(ex.replay_of); }, text: t('replayOf', { id: ex.replay_of }) }) : null),
    outcomeNote,
    blocked === 'trunc' ? el('div', { class: 'note warn', text: t('notReplayableTrunc') }) : null,
    compare ? el('div', { class: 'compare' },
      el('span', {}), el('span', { class: 'h', text: t('original') + ' #' + compare.orig.id }), el('span', { class: 'h', text: t('thisReplay') + ' #' + ex.id }),
      el('span', { class: 'h', text: t('status') }), statusCell(compare.orig), statusCell(ex),
      el('span', { class: 'h', text: t('duration') }), el('span', { text: fmtMs(compare.orig.duration_ms) }), el('span', { text: fmtMs(ex.duration_ms) })) : null,
    el('section', { class: 'part' }, el('h3', {}, t('request'), el('span', { class: 'muted', text: fmtBytes(ex.request_body.size) })),
      headerTable(reqH), ex.websocket ? null : await bodyBlock(ex.request_body, reqH)),
  ];
  if (ex.status) {
    parts.push(el('section', { class: 'part' }, el('h3', {}, t('response'), el('span', { class: 'muted', text: ex.status + ' · ' + fmtBytes(ex.response_body.size) })),
      headerTable(ex.response_header || {}),
      ex.websocket ? null : await bodyBlock(ex.response_body, ex.response_header),
      ex.sent_header ? el('div', {}, el('h3', { class: 'muted', text: t('rewritten') }), headerTable(ex.sent_header, ex.response_header)) : null));
  }
  if (ex.websocket) parts.push(wsBlock(ex.websocket));
  if (state.selected !== id) return; // another row was picked while this one loaded
  d.replaceChildren(...parts.filter(Boolean));
  if (keepScroll) d.scrollTop = top;
}

// --- replay ---

function modal(...content) {
  const m = $('#modal');
  m.replaceChildren(el('div', { class: 'dialog', role: 'dialog', 'aria-modal': 'true' }, ...content));
  m.hidden = false;
  const close = () => { m.hidden = true; m.replaceChildren(); };
  m.onclick = (e) => { if (e.target === m) close(); };
  m.onkeydown = (e) => { if (e.key === 'Escape') close(); };
  setTimeout(() => m.querySelector('textarea, input, button.primary')?.focus(), 0);
  return close;
}

async function send(ex, mod, close, errBox) {
  try {
    const res = await api('/api/tunnels/' + encodeURIComponent(state.name) + '/exchanges/' + ex.id + '/replay', {
      method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(mod || {}),
    });
    close?.();
    state.compare = { orig: ex, replay: res.id };
    await loadRows();
    select(res.id);
  } catch (e) {
    const msg = e.body?.code === 'replay_failed' ? t('replayFailed', { err: e.body.error }) : e.message;
    if (errBox) errBox.textContent = msg; else alert(msg);
    if (e.body?.exchange?.id) { await loadRows(); }
  }
}

function replay(ex) {
  if (IDEMPOTENT.has(ex.method)) return send(ex);
  const err = el('div', { class: 'error' });
  let close;
  close = modal(
    el('h3', { text: t('confirmTitle', { id: ex.id }) }),
    el('p', { class: 'mono', text: ex.method + ' ' + ex.path + (ex.query ? '?' + ex.query : '') + ' → ' + (ex.target || '') + ' (' + fmtBytes(ex.request_body.size) + ')' }),
    el('div', { class: 'note warn', text: t('confirmBody', { method: ex.method }) }),
    err,
    el('div', { class: 'buttons' },
      el('button', { type: 'button', onclick: () => close(), text: t('cancel') }),
      el('button', { type: 'button', class: 'primary', onclick: () => send(ex, null, close, err), text: t('send') })));
}

function headerLines(h) {
  const out = [];
  for (const k of Object.keys(h || {}).sort()) for (const v of h[k]) out.push(k + ': ' + v);
  return out.join('\n');
}

function parseHeaderLines(s) {
  const out = {};
  for (const line of s.split('\n')) {
    const i = line.indexOf(':');
    if (i <= 0) continue;
    const k = line.slice(0, i).trim();
    (out[k] = out[k] || []).push(line.slice(i + 1).trim());
  }
  return out;
}

function editReplay(ex) {
  const origText = ex.request_body.encoding === 'base64' ? null : (ex.request_body.data || '');
  const method = el('input', { type: 'text', value: ex.method });
  const path = el('input', { type: 'text', value: ex.path + (ex.query ? '?' + ex.query : '') });
  const editable = Object.fromEntries(Object.entries(ex.request_header || {}).filter(([k]) => !['content-length', 'transfer-encoding'].includes(k.toLowerCase())));
  const headers = el('textarea', { spellcheck: 'false', 'aria-describedby': 'hh' });
  headers.value = headerLines(editable);
  const body = el('textarea', { spellcheck: 'false' });
  body.value = origText ?? '';
  const diff = el('div', { class: 'diff' });
  const err = el('div', { class: 'error' });

  const build = () => {
    const mod = {};
    const lines = [];
    const m = method.value.trim().toUpperCase();
    if (m && m !== ex.method) { mod.method = m; lines.push(['del', ex.method], ['add', m]); }
    const p = path.value.trim();
    const op = ex.path + (ex.query ? '?' + ex.query : '');
    if (p && p !== op) { mod.path = p; lines.push(['del', op], ['add', p]); }
    const nh = parseHeaderLines(headers.value);
    const lower = (o) => Object.fromEntries(Object.entries(o).map(([k, v]) => [k.toLowerCase(), [k, v]]));
    const before = lower(editable); const after = lower(nh);
    const set = {}; const remove = [];
    for (const [lk, [k, v]] of Object.entries(after)) {
      if (JSON.stringify(before[lk]?.[1]) !== JSON.stringify(v)) { set[k] = v; for (const x of before[lk]?.[1] || []) lines.push(['del', k + ': ' + x]); for (const x of v) lines.push(['add', k + ': ' + x]); }
    }
    for (const [lk, [k, v]] of Object.entries(before)) if (!after[lk]) { remove.push(k); for (const x of v) lines.push(['del', k + ': ' + x]); }
    if (Object.keys(set).length) mod.header = set;
    if (remove.length) mod.remove_header = remove;
    const bodyChanged = origText === null ? body.value !== '' : body.value !== origText;
    if (bodyChanged || ex.request_body.truncated) {
      mod.body_set = true;
      mod.body = bytesB64(new TextEncoder().encode(body.value));
      lines.push(['del', 'body ' + fmtBytes(ex.request_body.size)], ['add', 'body ' + fmtBytes(new TextEncoder().encode(body.value).length)]);
    }
    diff.replaceChildren(...(lines.length ? lines.map(([c, s]) => el('div', { class: c, text: (c === 'add' ? '+ ' : '- ') + s })) : [el('div', { class: 'muted', text: t('noChanges') })]));
    return mod;
  };
  for (const n of [method, path, headers, body]) n.addEventListener('input', build);
  build();
  let close;
  close = modal(
    el('h3', { text: t('editReplay') + ' #' + ex.id }),
    el('div', { class: 'grid' },
      el('label', { text: t('method') }), method,
      el('label', { text: t('path') }), path,
      el('label', { text: t('headers') }), el('div', {}, headers, el('div', { id: 'hh', class: 'muted', text: t('headersHint') })),
      el('label', { text: t('body') }), body,
      el('label', { text: t('changes') }), diff),
    err,
    el('div', { class: 'buttons' },
      el('button', { type: 'button', onclick: () => close(), text: t('cancel') }),
      el('button', { type: 'button', class: 'primary', onclick: () => send(ex, build(), close, err), text: t('send') })));
}

// --- wiring ---

function applyLanguage() {
  document.documentElement.lang = lang;
  for (const n of document.querySelectorAll('[data-t]')) n.textContent = t(n.dataset.t);
  for (const n of document.querySelectorAll('[data-tp]')) n.placeholder = t(n.dataset.tp);
  document.title = 'qalum ' + t('title');
}

async function main() {
  try {
    const meta = await api('/api/meta');
    lang = T[meta.lang] ? meta.lang : (meta.lang || '').startsWith('zh') ? 'zh-TW' : (meta.lang || '').startsWith('ja') ? 'ja' : 'en';
  } catch { return; }
  applyLanguage();
  $('#tunnel').addEventListener('change', (e) => switchTunnel(e.target.value));
  // The filter is the daemon's: a new one starts from the first page, a
  // moment after the typing stops rather than at every key.
  let filtering = null;
  $('#filter').addEventListener('input', (e) => {
    state.filter = e.target.value;
    clearTimeout(filtering);
    filtering = setTimeout(() => { state.pages = 1; loadRows(); }, 200);
  });
  $('#more').addEventListener('click', loadMore);
  $('#clear').addEventListener('click', async () => {
    if (!state.name || !confirm(t('clearConfirm', { name: state.name }))) return;
    await api('/api/tunnels/' + encodeURIComponent(state.name) + '/clear', { method: 'POST' });
    state.selected = null;
    $('#detail').replaceChildren(el('p', { class: 'placeholder', text: t('pick') }));
    await loadRows();
  });
  const exp = (fmt) => () => { if (state.name) location.href = '/api/tunnels/' + encodeURIComponent(state.name) + '/export?format=' + fmt; };
  $('#export-json').addEventListener('click', exp('json'));
  $('#export-har').addEventListener('click', exp('har'));
  await loadTunnels();
  $('#detail').replaceChildren(el('p', { class: 'placeholder', text: t('pick') }));
  if (state.name) await switchTunnel(state.name); else renderRows();
  // A tunnel opened after the page was: pick it up.
  setInterval(async () => { const before = state.tunnels.map((x) => x.name + x.inspect.enabled + x.live).join(); await loadTunnels(); if (state.tunnels.map((x) => x.name + x.inspect.enabled + x.live).join() !== before) { if (!state.events && state.name) switchTunnel(state.name); renderRows(); } }, 5000);
}

main();
