// tomonari の画面。中身は実行ファイルに埋め込まれていて、ネットからは何も読まない。
// 操作はすべて実行ファイルに頼み、受け付けるかどうかは実行ファイルの側が決める。トレイの画面は window.chrome.webview を通し、
// gui-serve の画面（ブラウザー）は HTTP で頼む。頼みと答えの形は同じで、画面の種類で変わる文は実行ファイルから受け取る。
"use strict";

// ---- 実行ファイルとのやり取り ----
const host = window.chrome && window.chrome.webview;
const waiting = new Map();
let lastID = 0;

class Refused extends Error {
  constructor(reply) { super(reply.error || "できませんでした"); this.ask = reply.ask; this.count = reply.count || 0; this.data = reply.data; }
}

function call(op, args) {
  if (!host) return overHTTP(op, args);
  return new Promise((ok, ng) => {
    const id = ++lastID;
    waiting.set(id, { ok, ng });
    host.postMessage(JSON.stringify({ id, op, args: args || {} }));
  });
}

const unreachable = "gui-serve に接続できません";
// stopped は、実行ファイルが入れ替わったという答え。受けた後は、何も頼まず、読み直さず、その文を出し続ける。
let stopped = null;

async function overHTTP(op, args) {
  if (stopped) throw stopped;
  let m;
  try {
    const res = await fetch("/op", {
      method: "POST", headers: { "Content-Type": "application/json" }, credentials: "omit",
      body: JSON.stringify({ id: ++lastID, op, args: args || {} }),
      signal: op === "status" || op === "screen" ? AbortSignal.timeout(10000) : undefined, // 読み直しは、返事の無いまま待たない
    });
    if (!res.ok) throw new Error(res.statusText);
    m = await res.json();
  } catch { throw new Error(unreachable); }
  if (m.ok) return m.data;
  const refused = new Refused(m);
  if (refused.ask === "replaced") stopped = refused;
  throw refused;
}

if (host) {
  host.addEventListener("message", (e) => {
    let m;
    try { m = JSON.parse(e.data); } catch { return; }
    if (m.goto) { go(m.goto); return; }
    const w = m.reply === true && waiting.get(m.id);
    if (!w) return;
    waiting.delete(m.id);
    if (m.ok) w.ok(m.data); else w.ng(new Refused(m));
  });
}

// ---- 部品 ----
// 文字はすべて文字として入れる（HTML としては読まない）。
function h(tag, props, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(props || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "class") el.className = v;
    else if (k === "value") el.value = v;
    else el.setAttribute(k, v === true ? "" : v);
  }
  add(el, children);
  return el;
}
function add(el, children) {
  for (const c of children.flat(Infinity)) if (c !== null && c !== undefined && c !== false) el.append(c);
}

const SVG = "http://www.w3.org/2000/svg";
function svg(view, ...paths) {
  const el = document.createElementNS(SVG, "svg");
  el.setAttribute("viewBox", view);
  el.setAttribute("aria-hidden", "true");
  for (const [tag, attrs] of paths) {
    const p = document.createElementNS(SVG, tag);
    for (const [k, v] of Object.entries(attrs)) p.setAttribute(k, v);
    el.append(p);
  }
  return el;
}
const line = (d) => ["path", { d, fill: "none", stroke: "currentColor", "stroke-width": "1.7", "stroke-linecap": "round", "stroke-linejoin": "round" }];

// トレイのアイコンと同じ形（internal/desktop/infrastructure/icon.go の designOf）。
const white = { fill: "#fff" };
const mark = (d) => ["path", { d, fill: "none", stroke: "#fff", "stroke-width": "12", "stroke-linecap": "round", "stroke-linejoin": "round" }];
const square = (fill) => ["rect", { x: 2, y: 2, width: 96, height: 96, rx: 24, fill }];
const circle = (fill) => ["circle", { cx: 50, cy: 50, r: 48, fill }];
const dot = (cx) => ["circle", { cx, cy: 50, r: 8.5, ...white }];
const gray = { fill: "none", stroke: "#757b82", "stroke-linecap": "round" };
const stateIcons = {
  "ok": [square("#0b7a5b"), mark("M22 36h38M78 68H40"), ["path", { d: "M58 17l27 19-27 19zM42 49L15 68l27 19z", ...white }]],
  "removed": [circle("#c62828"), mark("M32 32l36 36M68 32L32 68")],
  "pending-choice": [square("#d85a00"), mark("M50 82V56L26 30M50 56l24-26"), ["path", { d: "M13 17l29 3-25 26zM87 17l-29 3 25 26z", ...white }]],
  "offline": [["circle", { cx: 50, cy: 50, r: 40, "stroke-width": 14, ...gray }], ["path", { d: "M23 77l54-54", "stroke-width": 14, ...gray }]],
  "update-held": [square("#1e62c9"), ["path", { d: "M28 25h15v50H28zM57 25h15v50H57z", ...white }]],
  "leave-pending": [circle("#7b3fb5"), dot(25), dot(50), dot(75)],
  "bad-entry": [["path", { d: "M50 2l49 93H1z", fill: "#b98200" }], ["path", { d: "M44 36h12v32H44zM44 75h12v12H44z", ...white }]],
  "not-joined": [["circle", { cx: 50, cy: 50, r: 42, "stroke-width": 11, ...gray }], ["path", { d: "M50 30v40M30 50h40", "stroke-width": 12, ...gray }]],
};
const stateIcon = (name) => svg("0 0 100 100", ...(stateIcons[name] || stateIcons.ok));

const time = new Intl.DateTimeFormat("ja-JP", { year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit" });
const when = (t) => t ? time.format(new Date(t)) : "分からない";
const size = (n) => n < 1024 ? `${n} B` : n < 1048576 ? `${(n / 1024).toFixed(1)} KB` : `${(n / 1048576).toFixed(1)} MB`;

const note = (text, kind) => h("p", { class: "note " + (kind || ""), role: kind === "error" ? "alert" : null }, text);
const busy = (text) => h("p", { class: "busy", role: "status" }, text);
const empty = (title, ...rest) => h("div", { class: "empty" }, h("strong", {}, title), ...rest);

function toast(text) {
  const t = h("div", { class: "toast" }, text);
  document.getElementById("toasts").replaceChildren(t); // 積み重ねて中身を隠さない
  setTimeout(() => t.remove(), 6000);
}

// confirmBox は、取り返しの付きにくい操作の前に確かめる。続けるなら true。
function confirmBox({ title, body, yes, danger }) {
  const d = document.getElementById("dialog");
  return new Promise((done) => {
    const close = (v) => { d.close(); done(v); };
    d.replaceChildren(
      h("h2", { id: "dialog-title" }, title), h("p", { class: "body" }, body),
      h("div", { class: "row" },
        h("button", { type: "button", onclick: () => close(false), autofocus: true }, "キャンセル"),
        h("button", { type: "button", class: danger ? "danger primary" : "primary", onclick: () => close(true) }, yes)));
    d.oncancel = (e) => { e.preventDefault(); close(false); };
    d.showModal();
  });
}

// deleteBox は、「ファイルを消す」の確かめの窓。文は写しが返したものをそのまま出す。「消す」を選んだら work を呼び、
// 答えが返るまで「消しています」と出して窓のボタンを押せなくし、答えの文を同じ窓に出す（INV-0311）。答えを出した後は、
// 「閉じる」でも Esc でも、一覧を描き直す（true を返す）。
function deleteBox(name, text, work) {
  const d = document.getElementById("dialog");
  return new Promise((done) => {
    let running = false, answered = false; // answered：答えを出した（その後に閉じても、一覧を描き直す）
    const body = h("p", { class: "body" }, text);
    const stop = h("button", { type: "button", autofocus: true, onclick: () => { d.close(); done(false); } }, "やめる");
    const yes = h("button", {
      type: "button", class: "danger", onclick: async () => {
        running = true;
        stop.disabled = yes.disabled = true;
        body.replaceChildren(busy("消しています"));
        const ans = await work();
        running = false;
        answered = true;
        const close = h("button", { type: "button", class: "primary", onclick: () => { d.close(); done(true); } }, "閉じる");
        body.replaceChildren(ans.text);
        body.className = ans.refused || ans.partial ? "body note error" : "body";
        d.querySelector(".row").replaceChildren(close);
        close.focus();
      },
    }, "消す");
    d.replaceChildren(h("h2", { id: "dialog-title" }, `${name} の設定ファイルを消しますか`), body, h("div", { class: "row" }, stop, yes));
    d.oncancel = (e) => { e.preventDefault(); if (!running) { d.close(); done(answered); } };
    d.showModal();
  });
}

// pickBox は、フォルダーの項目で消すファイルを選ぶ窓。一覧は写しが返したもので、先頭に「すべて」を置く（INV-0311）。
// 選んだパスを返す（「すべて」なら空の配列。写しの口へはパス無しで渡す）。やめたら undefined。
function pickBox(name, list) {
  const d = document.getElementById("dialog");
  return new Promise((done) => {
    const close = (v) => { d.close(); done(v); };
    const all = h("input", { type: "checkbox" });
    const boxes = list.paths.map((p) => [p, h("input", { type: "checkbox" })]);
    const next = h("button", { type: "button", class: "primary", disabled: true, onclick: () => close(all.checked ? [] : boxes.filter(([, b]) => b.checked).map(([p]) => p)) }, "次へ");
    const sync = () => { next.disabled = !all.checked && !boxes.some(([, b]) => b.checked); };
    all.addEventListener("change", () => { for (const [, b] of boxes) { b.checked = all.checked; b.disabled = all.checked; } sync(); });
    for (const [, b] of boxes) b.addEventListener("change", sync);
    const row = (input, label) => h("li", {}, h("label", { class: "pick-row" }, input, label));
    d.replaceChildren(h("h2", { id: "dialog-title" }, `${name} の中のファイルを消す`),
      list.note ? note(list.note, "warn") : "",
      h("ul", { class: "files picks" }, row(all, h("strong", {}, "すべて")), boxes.map(([p, b]) => row(b, h("code", {}, p)))),
      h("div", { class: "row" }, h("button", { type: "button", autofocus: true, onclick: () => close(undefined) }, "やめる"), next));
    d.oncancel = (e) => { e.preventDefault(); close(undefined); };
    d.showModal();
  });
}

// deleting は、消す口の答えを待っている項目。その間は「ファイルを消す」を押せない。
const deleting = new Set();

// deleteFile は、「ファイルを消す」を押したときの流れ。確かめの口が断る・消すファイルが無いと答えたら、窓を出さずに文を出す。
// フォルダーの項目では、先に選ぶ窓を出し、選んだパスを確かめの口と消す口に添える。
async function deleteFile(it, button, err, redraw) {
  if (deleting.has(it.name)) return;
  button.disabled = true;
  err.replaceChildren();
  let check, paths;
  try {
    if (it.kind === "folder") {
      const list = await call("delete-list", { name: it.name });
      if (list.refused) { err.replaceChildren(note(list.refused, "error")); button.disabled = false; return; } // 消せない：選ぶ窓を開かない
      paths = await pickBox(it.name, list);
      if (paths === undefined) { button.disabled = false; return; } // 選ぶ窓でやめた：何も呼ばない
    }
    check = await call("delete-check", { name: it.name, paths });
  } catch (e) { err.replaceChildren(note(e.message, "error")); button.disabled = false; return; }
  if (!check.ask) {
    err.replaceChildren(note(check.text, check.kind === "refused" ? "error" : ""));
    button.disabled = false;
    return;
  }
  const done = await deleteBox(it.name, check.text, async () => {
    deleting.add(it.name);
    try { return await call("item delete", { name: it.name, token: check.token, paths }); } catch (e) { return { text: e.message, refused: true }; }
    finally { deleting.delete(it.name); }
  });
  button.disabled = false;
  if (done) await redraw();
}

// act は、ボタンの仕事をする間だけ押せなくし、断られた理由を box に出す。
async function act(button, box, work) {
  const label = button.textContent;
  button.disabled = true;
  box.replaceChildren();
  try { return await work(); } catch (e) { box.replaceChildren(note(e.message, "error")); return undefined; }
  finally { button.disabled = false; button.textContent = label; }
}

// callSure は、了承の要る操作を頼む。実行ファイルの側が示した数と注意を見せ、続けると答えたら行う。やめたら undefined。
async function callSure(op, args, { title, yes, danger }) {
  try { return await call(op, args) || {}; } catch (e) {
    if (e.ask !== "confirm") throw e;
    if (!await confirmBox({ title, body: e.message, yes, danger: danger === "count" ? e.count > 0 : danger })) return undefined;
    return await call(op, { ...args, yes: true }) || {};
  }
}

// cleanPath は、エクスプローラーの「パスのコピー」が付ける引用符と、前後の空白を取る。
const cleanPath = (s) => s.trim().replace(/^"(.*)"$/, "$1");

// ---- ページの切り替え ----
const pages = {
  status: { title: "状態", icon: line("M3 10h3l2.5-6 4 12L15 10h2"), draw: statusPage },
  items: { title: "同期する項目", icon: line("M4 5h12M4 10h12M4 15h8"), draw: itemsPage },
  pending: { title: "選び待ち", icon: line("M10 17v-6L4.5 5M10 11l5.5-6M4 9V4.5h4.5M16 9V4.5h-4.5"), draw: pendingPage },
  restore: { title: "前の版に戻す", icon: line("M4 10a6 6 0 1 0 2-4.5M4 3v3.5h3.5M10 7v3.5l2.5 1.5"), draw: restorePage },
  devices: { title: "同期している PC", icon: line("M3 4h14v9H3zM7 16.5h6M10 13v3.5"), draw: devicesPage },
  settings: { title: "設定", icon: line("M4 6h7M15 6h1M4 14h1M9 14h7M13 4v4M7 12v4"), draw: settingsPage },
};
let page = "", params = {}, turn = 0, pendingCount = 0;
let view = {}; // 画面の種類と、種類で変わる文（screen の答え）
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function drawNav() {
  document.getElementById("nav").replaceChildren(...Object.entries(pages).map(([key, p]) =>
    h("li", {}, h("a", { href: "#" + key, "aria-current": key === page ? "page" : null, onclick: (e) => { e.preventDefault(); go(key); } },
      svg("0 0 20 20", p.icon), p.title,
      key === "pending" && pendingCount > 0 && h("span", { class: "badge", "aria-label": `${pendingCount} 件` }, String(pendingCount))))));
}

function go(key, args) {
  if (!pages[key]) key = "status";
  page = key; params = args || {};
  const mine = ++turn;
  drawNav();
  document.title = pages[key].title + " — tomonari";
  const root = h("div", { class: "page" });
  const main = document.getElementById("main");
  document.getElementById("toasts").replaceChildren();
  if (params.toast) toast(params.toast);
  main.replaceChildren(root);
  main.scrollTop = 0;
  main.focus({ preventScroll: true });
  const alive = () => mine === turn;
  ready.then(() => { if (!alive()) return undefined; root.replaceChildren(); return pages[key].draw(root, alive); })
    .catch((e) => { if (alive()) root.append(note(e.message, "error")); });
}
const head = (title, lead) => h("header", {}, h("h1", {}, title), lead && h("p", { class: "lead" }, lead));

function remember(s) {
  if (s.pending !== pendingCount) { pendingCount = s.pending; drawNav(); }
  document.getElementById("foot").textContent = s.joined ? `この PC：${s.device}` : "この PC は加わっていません";
}

// ---- 状態 ----
async function statusPage(root, alive) {
  root.append(head("状態"));
  const notice = h("div", {}), body = h("div", { class: "page" }, busy("読み込んでいます"));
  root.append(notice, body);
  let shown = "";
  // 2 秒ごとにカードを作り直すので、断られた理由はカードの外に出し、開いた一覧は覚えておく。
  const ui = { opened: new Map(), done: async (why) => { notice.replaceChildren(why ? note(why, "error") : ""); if (why) notice.scrollIntoView({ block: "nearest" }); } };
  while (alive()) {
    try {
      const s = await call("status");
      if (!alive()) return;
      remember(s);
      const now = JSON.stringify(s);
      if (now !== shown) { shown = now; body.replaceChildren(...statusCards(s, ui)); }
    } catch (e) {
      if (!alive()) return;
      shown = "";
      body.replaceChildren(note(e.message, "error"));
      if (stopped) return;
    }
    await sleep(2000);
  }
}

// トレイの画面では、ログは PC のアプリで開く。ブラウザーの画面では、答えに返った末尾を窓に出す。
const openLog = () => call("log").then((r) => { if (!host) logBox(r); }).catch((e) => toast(e.message));
const logButton = () => h("button", { onclick: openLog }, "ログを開く");

function logBox(log) {
  const d = document.getElementById("dialog");
  const text = h("pre", { class: "log", tabindex: 0 }, log.text || "ログはまだありません");
  d.replaceChildren(h("h2", { id: "dialog-title" }, "ログ"), h("code", { class: "sub" }, log.path), text,
    h("div", { class: "row" }, h("button", { type: "button", class: "primary", autofocus: true, onclick: () => d.close() }, "閉じる")));
  d.oncancel = null;
  d.showModal();
  text.scrollTop = text.scrollHeight;
}

// quitButton は、ブラウザーの画面だけの「常駐の終了」。確かめに答えてから頼む。
const quitButton = () => !host && h("button", {
  class: "quiet danger", onclick: async () => {
    if (!await confirmBox({ title: "常駐を終了しますか", body: view.quitBody, yes: "常駐を終了", danger: true })) return;
    try { toast((await call("quit")).text); } catch (e) { toast(e.message); }
  },
}, "常駐の終了");

const troubles = (s) => s.troubles.map((t) => note(t, "error"));

// notJoinedState は、ブラウザーの画面で、加わっていないときにも様子を見せる。常駐が動いていないことは、ここに出る。
const notJoinedState = (s) => !host && h("section", { class: "card" }, h("h2", {}, s.title), h("ul", {}, s.lines.filter((l) => l !== s.title).map((l) => h("li", {}, l))));

function statusCards(s, ui) {
  if (s.icon === "not-joined") return [...troubles(s), notJoinedState(s) || "", welcomeCard(s), s.problems.length ? problemsCard(s.problems, ui.done) : "", updateCard(s), h("div", { class: "row" }, logButton(), quitButton())];
  const next = [];
  if (!s.joined) next.push(h("button", { class: "primary", onclick: () => go("settings") }, s.removed ? "もう一度加える" : "この PC を同期に加える"));
  else if (s.pending > 0) next.push(h("button", { class: "primary", onclick: () => go("pending") }, `どちらを使うか選ぶ（${s.pending} 件）`));
  else if (s.unlisted) { /* 一覧を読めない：足すことも勧めない */ }
  else if (s.items === 0) next.push(h("button", { class: "primary", onclick: () => go("items") }, "同期する項目を足す"));
  else if (s.placed === 0) next.push(h("button", { class: "primary", onclick: () => go("items") }, "置き場所を指定する"));
  if (s.compareHere) next.push(h("button", { onclick: () => go("pending") }, "保管庫と比べて、違うファイルを選ぶ"));
  if (s.icon === "offline") next.push(h("button", { onclick: () => go("settings") }, "設定を確かめる"));
  const held = s.icon === "ok" ? s.list.filter((i) => i.stopped || i.waiting.length).length : 0; // 見出しだけ読んでも、すべてがそろったと思わせない
  const said = summary(s), lines = s.lines.filter((l) => l !== s.title).map((l) => h("li", {}, l));
  const cards = [...troubles(s),
    h("section", { class: "card" },
      h("div", { class: "hero" }, stateIcon(s.icon),
        h("div", {}, h("h2", {}, s.title + (held ? `（${held} 件を除く）` : "")), said, s.update.failed && h("p", { class: "sub" }, "tomonari の新しい版への入れ替えに失敗しています（詳しくは下の「自動アップデート」）。"),
          lines.length > 0 && (said && s.icon !== "ok" ? h("details", { class: "lines" }, h("summary", {}, "詳しい状態"), h("ul", {}, lines)) : h("ul", {}, lines)),
          h("div", { class: "row" }, next, logButton(), quitButton())))),
  ];
  if (s.problems.length) cards.push(problemsCard(s.problems, ui.done));
  if (s.uncopyable && s.uncopyable.length) cards.push(placesCard(s.uncopyable));
  if (s.joined) {
    cards.push(h("section", { class: "card" }, h("dl", { class: "facts" },
      fact("この PC の名前", s.device), fact("この PC で同期する項目", s.unlisted ? "読めません" : `${s.placed} 件（全 ${s.items} 件）`), fact("送り待ち", `${s.queue} 件`),
      fact("最後にすべてを確かめた時刻", s.lastFull ? when(s.lastFull) : "まだ"), profileFact(s))));
    if (s.list.length) cards.push(listCard(s.list, ui));
  } else if (s.setUp) {
    cards.push(h("section", { class: "card" }, h("dl", { class: "facts" }, profileFact(s)))); // 外された・やめたことを書くのを待っている PC
  }
  cards.push(updateCard(s));
  return cards;
}

// placesCard は、1 分より長く同期できない置き場所の表。欄の文は写しが作ったものをそのまま出す（tomonari status と同じ中身）。
const placesCard = (rows) => h("section", { class: "card" },
  h("header", {}, h("h2", {}, "同期できない場所（1 分より長く続いています）")),
  h("p", { class: "sub" }, "この置き場所のファイルは変えずに待っています。ほかの置き場所とほかの PC との同期は続けています。"),
  h("div", { class: "scroll" }, h("table", { class: "places" },
    h("thead", {}, h("tr", {}, h("th", {}, "項目"), h("th", {}, "置き場所"), h("th", {}, "理由"), h("th", {}, "直し方"))),
    h("tbody", {}, rows.map((r) => h("tr", {}, h("td", {}, r.item), h("td", {}, h("code", {}, r.path)), h("td", {}, r.reason), h("td", {}, r.fix)))))));

// summary は、いまの様子が利用者にとって何を意味するかを 1 文で言う。
function summary(s) {
  let text = "";
  if (s.icon === "offline" && s.joined && !s.reading) {
    text = (s.queue > 0 ? `この PC の変更 ${s.queue} 件は、つながりしだい送ります。` : "この PC で変えた中身は、つながりしだい送ります。") + "ファイルはこれまでどおり使えます。";
  } else if (s.icon === "ok" && s.list.some((i) => i.stopped || i.waiting.length)) {
    text = "同期を待っているか、止めている項目があります。下の「同期する項目」で確かめられます。";
  } else if (s.icon === "ok" && s.placed > 0) {
    text = `この PC の ${s.placed} 件の${s.list.some((i) => i.kind === "folder" && i.locations.length) ? "設定ファイルとフォルダー" : "設定ファイル"}を、ほかの PC と同じ中身に保っています。`;
  } else if (s.icon === "ok" && s.items > 0) {
    text = "この PC での置き場所を指定すると、設定ファイルの同期が始まります。";
  }
  return text && h("p", { class: "say" }, text);
}

// notesView は、項目に起きていること。直すことがあるものは目立たせ、対象外のファイル（リンクなど）は件数だけを出して、押すと中身を出す。
// waitsAll は、項目のどの置き場所も、ほかの PC の最初の送信を待っているか。
const waitsAll = (it) => it.waiting.length > 0 && it.waiting.length === it.locations.length;
const stoppedTag = () => h("span", { class: "tag bad" }, "停止あり"); // 項目か、置き場所のどれかの同期を止めている
const waitTag = () => h("span", { class: "tag folder" }, "待っています");
// opened は、描き直しても開いたままにする、対象外のファイルの一覧（項目の名前 → 見せていた中身）。
function notesView(it, opened = new Map()) {
  const box = h("div", { class: "notes-box" });
  const show = (skipped, rest, wide) => {
    const groups = new Map(); // 置き場所と理由ごとに見出しを付ける（件数は項目ごと）
    for (const s of skipped) {
      const key = s.location + "\n" + s.reason;
      if (!groups.has(key)) groups.set(key, { root: s.location, why: s.reason, paths: [] });
      groups.get(key).paths.push(s.path);
    }
    const all = rest > 0 && h("button", { class: "quiet", onclick: async () => {
      all.disabled = true;
      try { await showAll(); } catch (e) { toast(e.message); all.disabled = false; }
    } }, `残り ${rest} 件を見る`);
    box.replaceChildren(
      it.notes.length ? h("ul", { class: "notes" }, it.notes.map((n) => h("li", {}, n))) : "",
      skipped.length ? h("details", { class: "skipped", open: wide || opened.has(it.name), ontoggle: (e) => { if (!e.target.open) opened.delete(it.name); else if (!opened.has(it.name)) opened.set(it.name, null); } }, h("summary", {}, `対象外のファイル（${skipped.length + rest} 件）`),
        h("div", { class: "reasons" + (wide ? " wide" : "") }, [...groups.values()].map((g) => h("div", {}, h("p", {}, g.why), it.locations.length > 1 && h("p", { class: "root" }, h("code", {}, g.root)), h("ul", {}, g.paths.map((x) => h("li", {}, h("code", {}, x))))))), all || "") : "");
  };
  const showAll = async () => {
    const full = (await call("item list", { all: true })).items.find((i) => i.name === it.name);
    if (!full) return;
    opened.set(it.name, full);
    show(full.skipped, full.rest, true);
  };
  const before = it.rest > 0 && opened.get(it.name); // すべてを見せていた：その中身を見せたまま、新しい中身を取り直す
  if (before) { show(before.skipped, before.rest, true); showAll().catch(() => {}); } else show(it.skipped, it.rest, false);
  return it.notes.length || it.skipped.length ? box : "";
}
const folderTag = (it) => it.kind === "folder" && h("span", { class: "tag folder" }, "フォルダー");

// waitingHere は、状態のページに出す、待っている置き場所と、待たずに始めるボタン。
function waitingHere(it, done) {
  const err = h("div", {});
  return it.waiting.length ? h("div", {}, waitingRows(it, err, done), err) : "";
}

const listCard = (list, ui) => h("section", { class: "card" },
  h("header", {}, h("h2", {}, "同期する項目"), h("button", { class: "quiet", onclick: () => go("items") }, "項目を編集する")),
  h("ul", { class: "list tight" }, list.map((it) => h("li", {}, h("div", { class: "pair" }, h("h3", { class: "named" }, it.name, folderTag(it)),
    it.locations.length ? h("div", {}, it.locations.map((l) => h("code", {}, l))) : h("span", { class: "sub small" }, "この PC では置き場所が未定"),
    it.pending ? pendingTag() : waitsAll(it) ? waitTag() : it.stopped ? stoppedTag() : it.locations.length ? "" : h("button", { class: "quiet", "aria-label": `${it.name} の置き場所を指定する`, onclick: () => go("items", { place: it.name }) }, "置き場所を指定する")),
    notesView(it, ui.opened), waitingHere(it, ui.done)))));
const pendingTag = () => h("button", { class: "tag wait", onclick: () => go("pending") }, "選び待ち");

function welcomeCard(s) {
  const step = (title, text) => h("li", {}, h("h3", {}, title), h("p", { class: "sub" }, text));
  return h("section", { class: "card welcome" },
    h("div", { class: "hero" }, stateIcon(s.icon), h("div", {}, h("h2", {}, "設定ファイルを、どの PC でも同じ中身に"),
      h("p", { class: "say" }, "1 台で直した設定ファイルが、1 分以内にほかの PC にも届きます。この PC は、まだ同期に加わっていません。"))),
    h("ol", { class: "how" },
      step("保管庫につなぐ", "自分の AWS の S3 バケットを使います。中身は、合言葉で暗号化してから送ります。"),
      step("この PC を加える", "ほかの PC の一覧に出る名前を付けます。"),
      step("ファイルかフォルダーを選ぶ", "同期したい設定ファイルやフォルダーの、この PC での置き場所を指定します。")),
    s.setUp && h("p", { class: "sub" }, `保管庫の設定は済んでいます（AWS プロファイル：${s.profile || noProfile(s)}）。次は、この PC に名前を付けて加えます。`),
    h("p", { class: "sub small" }, "用意するもの：S3 のバケットの名前とリージョン、この PC の AWS の認証情報、合言葉（2 台目からは、最初の PC で決めたもの）"),
    h("div", { class: "row" }, h("button", { class: "primary", onclick: () => go("settings") }, "この PC を同期に加える")));
}

function updateCard(s) {
  const u = s.update;
  return h("section", { class: "card" }, h("header", {}, h("h2", {}, "自動アップデート")),
    u.failed && note(`${u.failed} への入れ替えに失敗しました：${u.reason}`, "warn"),
    h("dl", { class: "facts" }, fact("今の版", u.version), fact("求める版（全 PC でそろえる版）", u.mark), fact("進み具合", u.failed && u.progress ? u.progress + "（前回は失敗）" : u.progress)),
    u.reason && !u.failed && h("p", { class: "sub" }, u.reason), u.note && h("p", { class: "sub" }, u.note));
}
const fact = (name, value, none = "未設定") => h("div", {}, h("dt", {}, name), h("dd", { class: value ? "" : "none" }, value || none));
const noProfile = (s) => s.setUp ? "指定なし（環境変数か default）" : "読めません";
const profileFact = (s) => fact("AWS プロファイル", s.profile, noProfile(s));

// discardButton は、読めない除外の記載を捨てる。失われるものを見せて、了承を得る。
function discardButton(item, file, err, done) {
  const b = h("button", { class: "quiet danger", "aria-label": `${item} の読めない除外の記載 ${file} を捨てる`, onclick: () => act(b, err, async () => {
    try {
      if (!await callSure("item discard-exclude", { name: item, file }, { title: "読めない除外の記載を捨てますか", yes: "捨てる", danger: true })) return;
    } catch (e) {
      return done(e.message); // 見せたときから変わっていることがある：理由を残して、今の記載を見せ直す
    }
    toast("読めない除外の記載を捨てました");
    await done();
  }) }, `記載 ${file} を捨てる`);
  return b;
}

const problemsCard = (problems, done) => h("section", { class: "card" }, h("header", {}, h("h2", {}, "直しが要る記載")),
  h("ul", { class: "list" }, problems.map((p) => h("li", {}, h("div", { class: "item-head" }, h("h3", {}, p.item || p.file), h("span", { class: "tag bad" }, p.title)),
    h("p", {}, p.reason), h("p", { class: "sub" }, p.remedy), p.discard && problemDiscard(p, done)))));
function problemDiscard(p, done) {
  const err = h("div", {});
  return h("div", {}, discardButton(p.item, p.discard, err, done), err);
}

// ---- 同期する項目 ----
// pathField は、置き場所の欄と、エクスプローラーの窓で選ぶボタン。
function pathField(attrs, kind = () => "file") {
  const input = h("input", { class: "mono", autocomplete: "off", spellcheck: "false", ...attrs });
  const hint = () => { input.placeholder = (kind() === "folder" ? view.folderExample : view.fileExample) || ""; };
  hint();
  const pick = h("button", { type: "button", onclick: async () => {
    pick.disabled = true;
    try { const p = await call("browse", { kind: kind() }); if (p) input.value = p; } catch (e) { toast(e.message); } finally { pick.disabled = false; input.focus(); }
  } }, "参照…");
  return { input, hint, el: h("div", { class: "pick" }, input, view.picker && pick) };
}

// 除外の書き方。端末の使い方と同じ例を出す。
const patternHelp = () => h("dl", { class: "patterns" }, [["*.log", "名前が .log で終わるもの（どの深さでも）"], ["projects/", "projects という名前のフォルダーの中すべて（どの深さでも）"], ["projects/**", "いちばん上の projects の中だけ"]]
  .map(([p, text]) => h("div", {}, h("dt", {}, h("code", {}, p)), h("dd", {}, text))));
const splitLines = (text) => text.split("\n").map((l) => l.trim()).filter(Boolean);

async function itemsPage(root, alive) {
  root.append(head("同期する項目", "項目は、名前を付けた 1 つの設定ファイルかフォルダーです。名前は全 PC で共通で、置き場所は PC ごとに決めます。"));
  if (params.hint) root.append(note(params.hint));
  const s = await call("status");
  if (!alive()) return;
  remember(s);
  if (!s.joined) root.append(note("この PC はまだ同期に加わっていません。項目と置き場所は先に決めておけて、加わると同期が始まります。"));

  const box = h("div", {}), notice = h("div", {}); // notice は、一覧を描き直しても残す案内
  const name = h("input", { id: "add-name", autocomplete: "off", spellcheck: "false", placeholder: "claude-md", required: true, maxlength: 100 });
  let kind = "";
  const path = pathField({ "aria-label": "この PC での置き場所" }, () => kind);
  const excludes = h("textarea", { id: "add-excludes", class: "mono", rows: 3, spellcheck: "false", placeholder: "projects/\n*.log" });
  const without = h("details", { hidden: true }, h("summary", {}, "除外を設定する（任意）"),
    h("div", { class: "field" }, h("label", { for: "add-excludes" }, "除外するもの（1 行に 1 つ）"), excludes, h("small", {}, "すべての PC で共通です。後からも変えられます。")), patternHelp());
  const whole = h("p", { class: "note", hidden: true }, "中のファイルをすべて送ります。認証情報など、送りたくないものがあれば、足す前に除外してください。");
  const pickKind = (k) => { kind = k; whole.hidden = without.hidden = k !== "folder"; path.hint(); };
  const radio = (k, title, text) => h("label", { class: "kind" }, h("input", { type: "radio", name: "kind", value: k, required: true, onchange: () => pickKind(k) }), h("span", {}, h("strong", {}, title), h("small", {}, text)));
  const kinds = h("fieldset", { class: "kinds" }, h("legend", {}, "同期するもの"),
    radio("file", "設定ファイル 1 つ", "CLAUDE.md など"), radio("folder", "フォルダー丸ごと", "中のファイルとサブフォルダーをすべて"));
  const button = h("button", { class: "primary", type: "submit" }, "足す");
  const form = h("form", {
    onsubmit: (e) => {
      e.preventDefault();
      act(button, box, async () => {
        const n = name.value.trim(), p = cleanPath(path.input.value);
        const added = await call("item add", { name: n, kind, path: p, excludes: kind === "folder" ? splitLines(excludes.value) : [] });
        form.reset();
        pickKind("");
        toast(`${n} を足しました`);
        notice.replaceChildren();
        if (added.refused) notice.replaceChildren(note(`${n} は一覧に足しました。置き場所は指定できていません：${added.refused}`, "warn"));
        else if (p) await compare([n], notice, added);
        told(notice, n, added);
        adding.hidden = true;
        list.classList.remove("adding");
        notice.scrollIntoView({ block: "nearest" });
        await draw();
      });
    },
  }, kinds, h("label", { class: "field" }, h("span", {}, "名前"), name, h("small", {}, "全 PC で共通の名前です。英数字と - _ . の 100 文字まで")),
    h("div", { class: "field" }, h("span", {}, "この PC での置き場所（後でも決められます）"), path.el), whole, without,
    h("div", { class: "row" }, button), box);
  const list = h("div", { class: "page" });
  const close = h("button", { class: "quiet", type: "button", onclick: () => { adding.hidden = true; list.classList.remove("adding"); } }, "閉じる");
  const adding = h("section", { class: "card", hidden: true }, h("header", {}, h("h2", {}, "項目を足す"), close), form);
  const openAdding = () => { adding.hidden = false; list.classList.add("adding"); adding.scrollIntoView({ block: "nearest" }); (form.querySelector("input[type=radio]:checked") || form.querySelector("input[type=radio]")).focus(); };
  root.append(notice, adding, list);

  const settled = async (why) => { // ほかの操作が済んだら、前の案内は消す。断られたら、理由を残して描き直す
    notice.replaceChildren(why ? note(why, "error") : "");
    if (why) notice.scrollIntoView({ block: "nearest" });
    await draw();
  };
  async function draw() {
    const v = await call("item list");
    if (!alive()) return;
    const on = v.items.filter((i) => i.state !== "removed"), off = v.items.filter((i) => i.state === "removed");
    if (!on.length) adding.hidden = false;
    close.hidden = !on.length;
    list.replaceChildren(
      v.problems.length ? problemsCard(v.problems, settled) : "",
      h("section", { class: "card" }, h("header", {}, h("h2", {}, `一覧（${on.length} 件）`), h("button", { class: "open-add", onclick: openAdding }, "項目を足す")),
        on.length ? h("ul", { class: "list" }, on.map((it) => itemRow(it, draw, notice, settled))) : empty("まだ項目がありません", h("p", {}, "上の欄で、同期したい設定ファイルかフォルダーに名前を付けて足してください。"))),
      off.length ? h("section", { class: "card" }, h("details", {}, h("summary", {}, `一覧から外した項目（${off.length} 件）`),
        h("ul", { class: "list" }, off.map((it) => {
          const err = h("div", {});
          const again = it.again.map((kind) => { // 前の版の PC が外したものは、種類が分からないことがある：選んで足す
            const b = h("button", { class: "quiet", onclick: () => act(b, err, async () => { const added = await call("item add", { name: it.name, kind }); toast(`${it.name} をもう一度足しました`); await settled(); told(notice, it.name, added); }) }, it.again.length > 1 ? `${kindName[kind]}としてもう一度足す` : "もう一度足す");
            return b;
          });
          return h("li", {}, h("div", { class: "item-head" }, h("h3", {}, it.name), folderTag(it), h("span", { class: "tag off" }, "外した"), h("span", { class: "end" }, again)),
            it.notes.length ? h("ul", { class: "notes" }, it.notes.map((n) => h("li", {}, n))) : "", placeRows(it, err, settled), err);
        })))) : "");
  }
  await draw();
}

const kindName = { file: "ファイル", folder: "フォルダー" };

// told は、項目を足した結果に添える、引き継いだ除外の案内を足す。
function told(box, name, result) {
  if (result.inherited && result.inherited.length) box.append(note(`${name} が前に使っていた除外を引き継ぎました：${result.inherited.join("、")}`));
}

// placeRows は、この PC での置き場所と、指定を外すボタン。
const placeRows = (it, err, redraw) => it.locations.map((l) => {
  const off = h("button", {
    class: "quiet", "aria-label": `置き場所 ${l} の指定を外す`, onclick: async () => {
      if (await confirmBox({ title: "置き場所の指定を外しますか", body: `${l}\n\nこの PC では、${it.kind === "folder" ? "このフォルダー" : "このファイル"}を同期しなくなります。ファイルは消えません。`, yes: "指定を外す" }))
        act(off, err, async () => { await call("item unset-location", { name: it.name, path: l }); toast("置き場所の指定を外しました"); await redraw(); });
    },
  }, h("span", { class: "wide" }, "この置き場所を"), "外す");
  return h("div", { class: "loc" }, h("code", {}, l), off);
});

function itemRow(it, redraw, notice, settled) {
  const err = h("div", {}), adding = h("form", { hidden: true });
  const path = pathField({ required: true, "aria-label": `${it.name} の置き場所` }, () => it.kind);
  const save = h("button", { class: "primary", type: "submit" }, "指定する");
  adding.append(h("div", { class: "row" }, h("div", { class: "grow" }, path.el), save));
  adding.addEventListener("submit", (e) => {
    e.preventDefault();
    act(save, err, async () => {
      const now = await call("item set-location", { name: it.name, path: cleanPath(path.input.value) });
      toast(`${it.name} の置き場所を指定しました`);
      if (now.state === "removed") notice.replaceChildren(note(`${it.name} は、ほかの PC で一覧から外されています。もう一度足すまで、同期しません。`, "warn"));
      else await compare([it.name], notice, now);
      told(notice, it.name, now);
      await redraw();
    });
  });
  const none = !it.locations.length;
  const more = h("button", { class: none ? "" : "quiet", onclick: () => { adding.hidden = !adding.hidden; if (!adding.hidden) path.input.focus(); } }, none ? "置き場所を指定する" : "置き場所を足す");
  const fixes = !it.fixable ? [] : (it.hint ? [it.hint] : ["file", "folder"]).map((kind) => { // 種類が分からなければ、選んで直す
    const b = h("button", { onclick: () => act(b, err, async () => { const added = await call("item add", { name: it.name, kind }); toast(`${it.name} の記載を直しました`); await settled(); told(notice, it.name, added); }) }, `${kindName[kind]}として正しい記載に直す`);
    return b;
  });
  const drop = h("button", {
    class: "quiet danger", onclick: async () => {
      if (await confirmBox({ title: `${it.name} を一覧から外しますか`, body: "すべての PC で、この項目の同期が止まります。どの PC のファイルも消えません。\n\n保管庫の中身は消え、前の版には戻せなくなります。", yes: "一覧から外す", danger: true }))
        act(drop, err, async () => { await call("item remove", { name: it.name }); toast(`${it.name} を一覧から外しました`); await settled(); });
    },
  }, "全 PC の一覧から外す");
  const del = h("button", { class: "quiet danger", "aria-label": `${it.name} の設定ファイルを全 PC から消す`, disabled: deleting.has(it.name), onclick: () => deleteFile(it, del, err, settled) }, deleting.has(it.name) ? "消しています" : "ファイルを消す");
  if (none && params.place === it.name) { adding.hidden = false; params.place = ""; setTimeout(() => path.input.focus()); }
  return h("li", {},
    h("div", { class: "item-head" }, h("h3", {}, it.name), folderTag(it),
      it.state === "invalid" ? h("span", { class: "tag bad" }, "記載の誤り") : it.pending ? pendingTag() : waitsAll(it) ? waitTag() : it.stopped ? stoppedTag() : it.locations.length ? h("span", { class: "tag" }, "同期する") : h("span", { class: "tag off" }, "置き場所が未定"),
      h("span", { class: "end" }, fixes, more, h("button", { class: "quiet", onclick: () => go("restore", { name: it.name }) }, "前の版"), del,
        h("details", { class: "more" }, h("summary", { "aria-label": `${it.name} のほかの操作`, title: "ほかの操作" }, "…"), drop))),
    it.locations.length ? placeRows(it, err, settled) : h("p", { class: "sub small" }, "この PC での置き場所を指定すると、この PC でも同期します。"),
    adding, notesView(it), waitingRows(it, err, settled), it.sealed.length > 0 && h("div", { class: "row" }, it.sealed.map((f) => discardButton(it.name, f, err, settled))),
    it.kind === "folder" && it.state === "listed" && excludesView(it, settled), err);
}

// waitingRows は、ほかの PC が最初の分を送り終えるのを、待たずに始めるボタン。
const waitingRows = (it, err, done) => it.waiting.map((w) => {
  const b = h("button", { "aria-label": `${w.location} を、待たずに始める`, onclick: () => act(b, err, async () => {
    try {
      if (!await callSure("start-now", { name: it.name, path: w.location }, { title: `${w.device} を待たずに始めますか`, yes: "待たずに始める" })) return;
    } catch (e) { return done(e.message); } // もう待っていないことがある：理由を残して、今の様子を見せ直す
    toast("いま届いている分と比べ始めました");
    await done();
  }) }, "待たずに始める");
  return h("div", { class: "note wait-first" }, h("p", {}, `${it.locations.length > 1 ? w.location + "：" : ""}${w.device} が最初の送信を終えるのを待っています。終わると自動で始まります。待たずに始めると、いま届いている分だけと比べます。`), b);
});

// excludesView は、フォルダーの項目の、同期しないファイルの一覧と、足す・外す操作。
function excludesView(it, done) {
  const err = h("div", {});
  const input = h("input", { class: "mono", required: true, autocomplete: "off", spellcheck: "false", placeholder: "*.log", "aria-label": `${it.name} で除外するもの` });
  const button = h("button", { type: "submit" }, "足す");
  const rows = it.excludes.map((p) => {
    const off = h("button", { class: "quiet", "aria-label": `除外 ${p} を外す`, onclick: async () => {
      if (await confirmBox({ title: "この除外を外しますか", body: `${p}\n\n当たっていたファイルを、また同期します。PC ごとに中身が違うときは、更新時刻の新しい方になります。`, yes: "外す" }))
        act(off, err, async () => { await call("item unexclude", { name: it.name, excludes: [p] }); toast(`除外 ${p} を外しました`); await done(); });
    } }, "外す");
    return h("div", { class: "loc" }, h("code", {}, p), off);
  });
  return h("details", { class: "excludes" }, h("summary", {}, it.excludes.length ? `除外の設定（${it.excludes.length} 件）` : "除外を設定する"),
    h("div", { class: "page" }, rows,
      h("form", { onsubmit: (e) => {
        e.preventDefault();
        act(button, err, async () => {
          const p = input.value.trim();
          if (!await callSure("item exclude", { name: it.name, excludes: [p] }, { title: `${p} を除外に足しますか`, yes: "除外に足す", danger: "count" })) return;
          toast(`除外 ${p} を足しました`);
          await done();
        });
      } }, h("div", { class: "field" }, h("span", {}, "除外するもの"), h("div", { class: "row" }, h("div", { class: "grow" }, input), button), h("small", {}, "すべての PC で共通です。"))), err, patternHelp()));
}

// compare は、置き場所の指定か参加の後に、共有の中身と比べ終わるのを待ち、違いがあれば選ぶページへ移る（30 秒まで）。
// result は、指定の結果に添える注意。ページを移るときは、移った先で見せる。
async function compare(names, box, result) {
  const mine = turn;
  box.replaceChildren(busy("共有の中身と比べています（長くても 30 秒）"));
  let rep;
  try { rep = await call("await", { names }); } catch (e) {
    if (mine === turn) box.replaceChildren(note("共有の中身と比べられませんでした：" + e.message, "error")); // 指定や参加は済んでいるので、続きは描き直す
    return false;
  }
  if (mine !== turn) return false;
  box.replaceChildren();
  if (!rep.joined) return true;
  if (rep.items.length) { go("pending", { rep, told: result && [names[0], result] }); return false; }
  if (rep.waiting.length) {
    box.replaceChildren(note([...rep.waiting.map((w) => (w.name ? w.name + "：" : "") + w.reason), rep.later].filter(Boolean).join("\n"), "warn"));
    return false;
  }
  // ブラウザーの画面では、常駐が止まっていることもあるので、同期を始めたとは言わない。
  if (names.length) toast(host ? "違うファイルはありません。同期を始めています" : "違うファイルはありません");
  return true;
}

// ---- 選び待ち ----
async function pendingPage(root, alive) {
  root.append(head("選び待ち", "どちらを使うかを選ぶまで、その項目の同期は止めておきます。"));
  const notice = h("div", {}), body = h("div", { class: "page" });
  if (params.told) told(notice, ...params.told);
  root.append(notice, body);
  let first = params.rep;
  async function draw(message) {
    if (!first) body.replaceChildren(busy("読み込んでいます"));
    let rep;
    try { rep = first || await call("pending"); } catch (e) {
      if (alive()) body.replaceChildren(note(e.message, "error"), h("div", { class: "row" }, h("button", { onclick: () => draw() }, "もう一度読み込む")));
      return;
    }
    first = null;
    if (!alive()) return;
    body.replaceChildren(message ? note(message, "warn") : "",
      rep.items.length ? "" : h("section", { class: "card" }, empty("選ぶものはありません", h("p", {}, "この PC のファイルが共有の中身と違うときに、ここに出ます。"))),
      ...rep.items.map((it) => pendingCard(it, draw)),
      rep.waiting.length ? h("section", { class: "card" }, h("h2", {}, "まだ比べていない項目"),
        h("ul", { class: "list" }, rep.waiting.map((w) => h("li", {}, w.name && h("h3", {}, w.name), h("p", { class: "sub" }, w.reason))))) : "",
      rep.later ? note(rep.later) : "");
    if (rep.items.length) call("shown", { names: rep.items.map((i) => i.name), tokens: Object.fromEntries(rep.items.map((i) => [i.name, i.token])) }).catch(() => {});
    remember(await call("status"));
    if (rep.items.some((i) => !i.shared.known)) watch();
  }
  // 共有の中身を見られない間は選べない。見られるようになったら、描き直して見せる。
  async function watch() {
    while (alive()) {
      await new Promise((r) => setTimeout(r, 3000));
      if (!alive() || stopped) return;
      try {
        const rep = await call("pending", { watch: true });
        if (!alive()) return;
        if (rep.items.every((i) => i.shared.known)) { first = rep; await draw(); return; }
      } catch { /* つながるまで待つ */ }
    }
  }
  await draw();
}

// chooser は、選ぶボタンの仕事。見せてから変わっていれば見せ直し、置き換えてよいかを尋ねられたら確かめる。
const chooser = (it, err, redraw) => (button, args, done) => act(button, err, async () => {
  for (let overwrite = false; ;) {
    try {
      await call("choose", { name: it.name, token: it.token, ...args, overwrite });
      toast(done);
      return redraw();
    } catch (e) {
      if (e.ask === "stale") return redraw(`${it.name}：${e.message}`);
      if (e.ask !== "overwrite" || overwrite) throw e;
      if (!await confirmBox({ title: "置き換えてよいですか", body: e.message, yes: "置き換える", danger: true })) return undefined;
      overwrite = true;
    }
  }
});

const notYet = "保管庫につながっていないので、共有の中身をまだ見られません。つながると、ここで選べるようになります。";
function pendingCard(it, redraw) {
  if (it.folder) return folderCard(it, redraw);
  const err = h("div", {});
  const choose = chooser(it, err, redraw);
  const known = it.shared.known;
  const newest = Math.max(...[...it.locals, it.shared].map((s) => s.exists && s.at ? Date.parse(s.at) : 0));
  const side = (s, who, label, args, what, then) => {
    const b = h("button", { class: "primary", disabled: !known, onclick: () => choose(b, args, `${it.name} は、${what}を使います`) }, label);
    const state = s.exists && s.at ? `更新 ${when(s.at)}${s.maker ? `（${s.maker} で作成）` : ""}` : s.state;
    return h("div", { class: "choice" }, h("div", { class: "who" }, h("i", { class: s.location ? "mine" : "ours", "aria-hidden": "true" }), who, known && s.exists && s.at && Date.parse(s.at) === newest && h("span", { class: "tag" }, "新しい")),
      h("code", {}, s.location || "保管庫"), h("p", { class: "sub small" }, state), h("p", { class: "small then" }, then), b);
  };
  return h("section", { class: "card" }, h("header", {}, h("h2", {}, it.name)), h("p", {}, it.why),
    !known && note(notYet, "warn"),
    h("div", { class: "choices" },
      it.locals.map((l) => side(l, "この PC", l.exists ? "この PC の中身を使う" : "ファイルが無いままにする", { location: l.location }, "この PC の中身",
        l.exists ? "ほかの PC のファイルが、この中身に置き換わります。" : "ほかの PC のファイルも消えます。")),
      side(it.shared, "共有の中身", "共有の中身を使う", { shared: true }, "共有の中身",
        it.shared.exists || !known ? "この PC のファイルが、共有の中身に置き換わります。" : "この PC のファイルが消えます。")),
    h("p", { class: "sub small" }, "使わなかった方の中身は、30 日間「前の版に戻す」から戻せます。"),
    err, it.locals.map((l) => compareView(l, it.shared, it.locals.length > 1)));
}

// folderCard は、フォルダーの項目の選び待ち。違うファイルを、まとめて 1 回で選ぶ。
function folderCard(it, redraw) {
  const f = it.folder, err = h("div", {}), choose = chooser(it, err, redraw), known = it.shared.known;
  const option = (title, sub, then, label, args, done) => {
    const b = h("button", { class: "primary", disabled: !known, onclick: () => choose(b, args, done) }, label);
    return h("div", { class: "choice" }, h("div", { class: "who" }, title), h("code", {}, sub), h("p", { class: "small then" }, then), b);
  };
  const states = (d) => {
    const all = [...d.locals.map((l) => [f.locations.length > 1 ? l.location : "この PC", l]), !f.noShared && ["共有", d.shared]].filter(Boolean);
    const newest = Math.max(...all.map(([, x]) => x.exists && x.at ? Date.parse(x.at) : 0));
    return all.map(([who, x]) => h("span", { class: "side-state" }, `${who}：${sideText(x)}`, x.exists && x.at && Date.parse(x.at) === newest && h("span", { class: "tag" }, "新しい")));
  };
  const allOf = f.differs.length > 1 ? `上の ${f.differs.length} 個すべてを` : "上のファイルを";
  const differs = f.differs.length > 0 && !f.differed && h("div", { class: "part" },
    h("h3", {}, `中身の違うファイル（${f.differs.length} 個）`),
    h("ul", { class: "files" }, f.differs.slice(0, maxFiles).map((d) => fileRow(it, d, states(d)))),
    f.differs.length > maxFiles && h("p", { class: "sub small" }, `ほか ${f.differs.length - maxFiles} 個`),
    h("div", { class: "choices four" },
      f.locations.map((l) => option([h("i", { class: "mine", "aria-hidden": "true" }), "この PC"], l, `${allOf}、この PC の中身にします。`, "この PC の中身を使う", { location: l }, `${it.name} の違うファイルは、この PC の中身を使います`)),
      !f.noShared && option([h("i", { class: "ours", "aria-hidden": "true" }), "共有の中身"], "保管庫にある中身", `${allOf}、共有の中身にします。`, "共有の中身を使う", { shared: true }, `${it.name} の違うファイルは、共有の中身を使います`)),
    h("p", { class: "sub small" }, "使わなかった方の中身は、30 日間「前の版に戻す」から戻せます。"));
  return h("section", { class: "card" }, h("header", {}, h("h2", { class: "named" }, it.name, h("span", { class: "tag folder" }, "フォルダー"))),
    h("p", {}, "この PC のフォルダーと、共有のフォルダーに違いがあります。片方にしか無かったファイルと、同じ中身のファイルは、選ばなくてもそのまま合わせます。"), !known && note(notYet, "warn"), differs, err);
}
const maxFiles = 200;
const sideText = (s) => s.exists && s.at ? `${when(s.at)}${s.maker ? `（${s.maker}）` : ""}` : s.state;

// fileRow は、違うファイル 1 つ。押すと中身の違いを読んで見せる。
function fileRow(it, d, states) {
  const box = h("div", {});
  let read = false;
  return h("li", {}, h("details", { ontoggle: async (e) => {
    if (!e.target.open || read) return;
    read = true;
    box.replaceChildren(busy("読み込んでいます"));
    try {
      const one = await call("pending file", { name: it.name, file: d.path });
      box.replaceChildren(...one.locals.map((l) => compareView(l, one.shared, one.locals.length > 1)));
    } catch (x) { read = false; box.replaceChildren(note(x.message, "error")); }
  } }, h("summary", {}, h("code", {}, d.path), h("span", { class: "sub small states" }, states)), box));
}

// cap は、多すぎる行を切り詰める（数万行を一度に並べると、画面が固まるため）。
const maxLines = 2000;
const cap = (lines) => lines.length > maxLines ? [...lines.slice(0, maxLines), `  （残りの ${lines.length - maxLines} 行は省きました）`] : lines;
const diffLines = (diff, title) => h("div", { class: "code", tabindex: 0, role: "region", "aria-label": title }, cap(diff.replace(/\n$/, "").split("\n").slice(2)).map((l, i) =>
  l.startsWith("@@") ? i > 0 && h("span", { class: "hunk" }, "…") // 行の番号は見せず、離れた所だけ印を出す
    : h("span", { class: l[0] === "+" ? "add" : l[0] === "-" ? "del" : "" }, h("i", {}, l[0] || " "), l.slice(1))));
const textLines = (text) => h("div", { class: "code", tabindex: 0 }, cap((text || "（空）").split("\n")).map((l) => h("span", {}, l || " ")));

function compareView(local, shared, named) {
  const title = named ? `違い：${local.location}` : "違い";
  if (local.binary || shared.binary) return h("p", { class: "sub small" }, "文字のファイルではないので、違いは表示できません。更新の時刻で選んでください。");
  if (local.diff) return h("details", { open: true }, h("summary", {}, title + "（青い − はこの PC だけ、橙の ＋ は共有だけの行）"), h("div", { class: "sides" }, diffLines(local.diff, title)));
  if (!shared.known) return h("details", {}, h("summary", {}, "この PC の中身"), textLines(local.text));
  return "";
}

// ---- 前の版に戻す ----
async function restorePage(root, alive) {
  root.append(head("前の版に戻す", "消した中身と、新しい方で上書きされた中身は、30 日間戻せます。"));
  const v = await call("item list");
  if (!alive()) return;
  const items = v.items.filter((i) => i.state !== "removed"), names = items.map((i) => i.name);
  const isFolder = (n) => items.some((i) => i.name === n && i.kind === "folder");
  if (!names.length) { root.append(h("section", { class: "card" }, empty("まだ項目がありません", h("button", { onclick: () => go("items") }, "同期する項目を足す")))); return; }
  const chosen = names.includes(params.name) ? params.name : names[0];
  const select = h("select", { onchange: () => draw() }, names.map((n) => h("option", { value: n, selected: n === chosen }, n)));
  const out = h("div", {}), err = h("div", {});
  const find = h("input", { class: "mono", type: "search", spellcheck: "false", placeholder: "名前の一部で絞り込む", oninput: () => filter() });
  const none = h("p", { class: "sub", hidden: true }, "当てはまるファイルはありません。");
  const finding = h("label", { class: "field", hidden: true }, h("span", {}, "ファイル"), find);
  root.append(h("section", { class: "card" }, h("div", { class: "two" }, h("label", { class: "field" }, h("span", {}, "項目"), select), finding), err, none, out));
  // filter は、フォルダーの中のファイルを、パスの一部で絞り込む。
  function filter() {
    const q = find.value.trim().toLowerCase();
    const rows = [...out.querySelectorAll("li.version")];
    for (const row of rows) row.hidden = !row.dataset.path.toLowerCase().includes(q);
    none.hidden = !rows.length || rows.some((row) => !row.hidden);
  }
  async function draw() {
    const name = select.value;
    let folder = isFolder(name);
    finding.hidden = !folder;
    none.hidden = true;
    out.replaceChildren(busy("読み込んでいます"));
    err.replaceChildren();
    let vs;
    try { vs = await call("versions", { name }); } catch (e) { out.replaceChildren(note(e.message, "error")); return; }
    if (!alive() || name !== select.value) return;
    if (!vs.length) { out.replaceChildren(empty("戻せる版はありません", h("p", {}, "消したか上書きされてから 30 日の間、ここに出ます。"))); return; }
    folder = folder || vs.some((b) => b.path); // 記載を読めないと種類が分からないので、版にファイルのパスがあるかでも見分ける
    finding.hidden = !folder;
    const rows = vs.map((b) => versionRow(b, name, folder));
    out.replaceChildren(folder ? h("ul", { class: "versions" }, rows) : h("div", { class: "scroll" }, h("table", {},
      h("thead", {}, h("tr", {}, ["種類", "消した・置き換わった時刻", "戻せる期限", "作った PC"].map((t) => h("th", { scope: "col" }, t)), h("th", { scope: "col", class: "num" }, "大きさ"), h("th", {}, ""))),
      h("tbody", {}, rows))));
    filter();
  }
  // versionRow は、前の版 1 つ。ファイルの項目では表の行、フォルダーの項目ではファイル名を頭にした 2 段の行にする。
  function versionRow(b, name, folder) {
        const back = h("button", {
          "aria-label": `${b.kind}（${when(b.at)}）に戻す`, onclick: async () => {
            if (await confirmBox({ title: `${folder ? b.path : name} をこの版に戻しますか`, body: `${b.kind}（${when(b.at)}、${b.maker} で作った中身）に、すべての PC で置き換えます。いまの中身も 30 日間は戻せます。`, yes: "この版に戻す" }))
              act(back, err, async () => { await call("restore", { name, version: b.id }); toast(`${folder ? b.path : name} を戻しました。ほかの PC にも届きます`); await draw(); });
          },
        }, "戻す");
        const all = folder && b.deleted && h("button", { class: "quiet", "aria-label": `一緒に消した分も戻す（${b.path}）`, onclick: () => act(all, err, async () => {
          const done = await callSure("restore", { name, version: b.id, together: true }, { title: "一緒に消したものをまとめて戻しますか", yes: "まとめて戻す" });
          if (!done) return;
          toast(`${done.files} 個のファイルを戻しました。ほかの PC にも届きます`);
          await draw();
        }) }, "一緒に消した分も戻す");
        // 中身は、押したときだけ見せる（ほかの人に見られる場所で開いても、いきなり中身が出ないように）。
        const seen = folder ? h("div", { class: "seen", hidden: true }, h("div", {})) : h("tr", { class: "seen", hidden: true }, h("td", { colspan: 6 }));
        const look = h("button", { class: "quiet", "aria-expanded": "false", "aria-label": `${b.kind}（${when(b.at)}）の中身を見る`, onclick: () => act(look, err, async () => {
          if (seen.hidden && !seen.dataset.read) {
            const c = await call("version", { name, version: b.id });
            add(seen.firstChild, [c.binary ? h("p", { class: "sub small" }, "文字のファイルではないので、中身は表示できません。")
              : c.same ? h("p", { class: "sub small" }, "いまの中身と同じです。")
                : [h("p", { class: "sub small" }, "この版に戻すと、赤い − の行が消え、緑の ＋ の行が入ります。"), diffLines(c.diff, "いまの中身との違い")]]);
            seen.dataset.read = "1";
          }
          seen.hidden = !seen.hidden;
          look.setAttribute("aria-expanded", String(!seen.hidden));
        }).then(() => { look.textContent = seen.hidden ? "中身を見る" : "閉じる"; }) }, "中身を見る");
        const ends = h("div", { class: "ends" }, look, all, back);
        if (folder) {
          const who = b.by ? (b.by === b.maker ? `${b.by} で消した` : `${b.by} で消した（${b.maker} で作った中身）`) : `${b.maker} で作った中身`;
          return h("li", { class: "version", "data-path": b.path }, h("div", { class: "what" }, h("code", {}, b.path), h("p", { class: "sub small" }, [b.kind, when(b.at), who].map((x) => h("span", {}, x))), h("p", { class: "sub small" }, [size(b.size), `期限 ${when(b.expires)}`].map((x) => h("span", {}, x)))), ends, seen);
        }
        return [h("tr", { class: "version" }, h("td", { class: "nowrap" }, b.kind), h("td", { class: "nowrap when" }, when(b.at)), h("td", { class: "nowrap", "data-name": "期限 " }, when(b.expires)), h("td", { "data-name": "作った PC " }, b.maker), h("td", { class: "num nowrap" }, size(b.size)), h("td", { class: "do" }, ends)), seen];
  }
  await draw();
}

// ---- PC ----
async function devicesPage(root, alive) {
  root.append(head("同期している PC", "この PC たちの設定ファイルとフォルダーが、同じ中身に保たれます。"));
  const err = h("div", {}), list = h("div", {}), more = h("div", {});
  root.append(h("section", { class: "card" }, err, list), more);
  async function draw() {
    list.replaceChildren(busy("読み込んでいます"));
    const s = await call("status");
    if (!alive()) return;
    remember(s);
    more.replaceChildren(s.joined ? anotherCard(s) : "");
    if (!s.joined) { list.replaceChildren(empty("この PC は同期に加わっていません", h("button", { class: "primary", onclick: () => go("settings") }, s.removed ? "もう一度加える" : "この PC を同期に加える"))); return; }
    let ds;
    try { ds = await call("devices"); } catch (e) { list.replaceChildren(note(e.message, "error")); ds = [{ name: s.device, self: true }]; }
    if (!alive()) return;
    ds.sort((a, b) => (b.self === true) - (a.self === true));
    list.append(h("ul", { class: "list" }, ds.map((d) => {
      const b = d.self
        ? h("button", { class: "quiet danger", onclick: () => leave(b, err, draw) }, "参加をやめる")
        : h("button", {
          class: "quiet danger", "aria-label": `${d.name} を外す`, onclick: async () => {
            if (await confirmBox({ title: `${d.name} を外しますか`, body: "その PC の同期が止まります。ファイルは消えません。もう一度使うには、その PC で加え直します。", yes: "外す", danger: true }))
              act(b, err, async () => { await call("remove-device", { name: d.name }); toast(`${d.name} を外しました`); await draw(); });
          },
        }, "外す");
      return h("li", {}, h("div", { class: "item-head" }, h("h3", {}, d.name), d.self && h("span", { class: "tag" }, "この PC"), h("span", { class: "end" }, b)),
        h("p", { class: "sub small" }, d.lastFull ? `最後にすべてを確かめた時刻：${when(d.lastFull)}` : "まだすべてを確かめ終えていません"));
    })));
    const busyNote = list.querySelector(".busy");
    if (busyNote) busyNote.remove();
  }
  await draw();
}

const anotherCard = (s) => h("section", { class: "card" }, h("h2", {}, "別の PC を加えるには"),
  h("ol", { class: "how" },
    h("li", {}, h("h3", {}, "tomonari を入れる"), h("p", { class: "sub" }, view.anotherPC)),
    h("li", {}, h("h3", {}, "同じ保管庫につなぐ"), h("p", { class: "sub" }, "設定のページに、下のバケットとリージョン、この PC と同じ合言葉を入れます。AWS プロファイルは、その PC にある、同じ AWS アカウントのものを指定します（名前は PC ごとに違ってかまいません）。")),
    h("li", {}, h("h3", {}, "名前を付けて加える"), h("p", { class: "sub" }, "項目ごとに、その PC での置き場所を指定すると、同期が始まります。"))),
  h("dl", { class: "facts" }, h("div", {}, h("dt", {}, "バケット"), h("dd", {}, h("code", {}, s.bucket))), h("div", {}, h("dt", {}, "リージョン"), h("dd", {}, h("code", {}, s.region)))));

// leave は、参加をやめる。送れない変更が残っていれば、件数を示してもう一度確かめる。
async function leave(button, err, redraw) {
  if (!await confirmBox({ title: "この PC の参加をやめますか", body: view.leaveBody, yes: "参加をやめる", danger: true })) return;
  await act(button, err, async () => {
    try { await call("leave"); } catch (e) {
      if (e.ask === "leave-offline") {
        if (!await confirmBox({ title: "保管庫につながっていません", body: `${e.message}。\n\nこの PC の同期は、すぐに止まります。`, yes: "参加をやめる", danger: true })) return;
        await call("leave", { yes: true });
        toast("参加をやめました");
        return redraw();
      }
      if (e.ask !== "queue") throw e;
      if (!await confirmBox({ title: `送り終えていない変更が ${e.count} 件あります`, body: "保管庫につながらないので、まだ送れていません。いま参加をやめると、この変更はほかの PC に届きません（この PC のファイルには残ります）。", yes: "変更を送らずにやめる", danger: true })) return;
      await call("leave", { yes: true });
    }
    toast("参加をやめました");
    await redraw();
  });
}

// ---- 設定 ----
async function settingsPage(root, alive) {
  const s = await call("status");
  if (!alive()) return;
  remember(s);
  root.append(head(s.joined ? "設定" : "この PC を同期に加える", s.joined ? "" : "保管庫（S3 のバケット）につないでから、この PC に名前を付けて加えます。"));
  root.append(...troubles(s));
  const vault = vaultCard(s, () => go("settings"));
  if (s.joined) {
    root.append(
      h("section", { class: "card" }, h("h2", {}, "この PC"), h("dl", { class: "facts pairs" }, fact("名前", s.device), profileFact(s), fact("バケット", s.bucket), fact("リージョン", s.region)),
        h("p", { class: "sub small" }, "参加をやめるには「同期している PC」のページを使います。別のバケットにつなぎ替えるときも、先に参加をやめてください。")),
      h("section", { class: "card" }, h("details", {}, h("summary", { class: "h2" }, "AWS プロファイルを変える・合言葉を入れ直す"), vault)));
  } else {
    root.append(h("div", { class: "steps" },
      h("section", { class: "card" }, h("header", {}, h("h2", {}, "1. 保管庫につなぐ"), s.setUp && h("span", { class: "tag" }, "済み")),
        !s.setUp && awsNote(),
        s.setUp ? h("div", { class: "page" }, h("p", { class: "sub" }, `${s.bucket}（${s.region}）`), h("p", { class: "sub" }, `AWS プロファイル：${s.profile || noProfile(s)}`), h("details", {}, h("summary", {}, "入れ直す"), vault)) : vault),
      joinCard(s)));
  }
  root.append(h("section", { class: "card" }, h("header", {}, h("h2", {}, "ログ"), logButton()), h("code", { class: "sub" }, s.log)));
}

function vaultCard(s, done) {
  const err = h("div", {});
  const text = (value, placeholder) => h("input", { value, placeholder, required: true, autocomplete: "off", spellcheck: "false" });
  const secret = () => h("input", { type: "password", required: true, autocomplete: "off", spellcheck: "false" });
  const bucket = text(s.bucket || "", "例：my-tomonari-bucket"), region = text(s.region || "", "例：ap-northeast-1"), pass = secret(), again = secret();
  const profile = text(s.profile || "", "例：work");
  profile.required = false;
  const fixed = s.joined && s.bucket && s.region; // 加わっている PC では、保管庫は変えられない（上の「この PC」に出している）
  const peek = h("button", { type: "button", class: "quiet", "aria-pressed": "false", onclick: () => {
    const show = pass.type === "password";
    pass.type = again.type = show ? "text" : "password";
    peek.textContent = show ? "隠す" : "表示する";
    peek.setAttribute("aria-pressed", String(show));
  } }, "表示する");
  pass.id = "passphrase";
  const more = h("label", { class: "field", hidden: true }, h("span", {}, "合言葉をもう一度"), again, h("small", {}, "この保管庫を初めて使うので、打ち間違いが無いかを確かめます"));
  again.required = false;
  const button = h("button", { class: s.setUp && !s.joined ? "" : "primary", type: "submit" }, s.setUp ? "つなぎ直す" : "つなぐ");
  const wipe = () => { pass.value = again.value = ""; pass.type = again.type = "password"; peek.textContent = "表示する"; peek.setAttribute("aria-pressed", "false"); };
  return h("form", {
    onsubmit: (e) => {
      e.preventDefault();
      act(button, err, async () => {
        button.textContent = "つないでいます…";
        try {
          await call("setup", { bucket: bucket.value.trim(), region: region.value.trim(), profile: profile.value.trim(), passphrase: pass.value, again: again.value });
        } catch (x) {
          if (x.ask === "again") { more.hidden = false; again.required = true; again.focus(); return; }
          wipe();
          x.message += "\n合言葉の欄は空にしました。直したら、もう一度入れてください。";
          throw x;
        }
        wipe();
        done();
        toast("保管庫につながりました");
      });
    },
  }, !fixed && h("div", { class: "two" }, h("label", { class: "field" }, h("span", {}, "バケット"), bucket), h("label", { class: "field" }, h("span", {}, "リージョン"), region)),
    h("label", { class: "field" }, h("span", {}, "AWS プロファイル（任意）"), profile, h("small", {}, "aws configure などで付けた、プロファイルの名前です。空なら、環境変数か default を使います。どの PC でも、同じ AWS アカウントのものを指定してください。", s.joined && !s.setUp && " 前に指定していた名前があれば、入れ直してください。")),
    h("div", { class: "field" }, h("label", { for: "passphrase" }, "合言葉"), h("div", { class: "pick" }, pass, peek), h("small", {}, s.joined && "プロファイルだけを変えるときも、合言葉を入れてください。", "どの PC でも同じ合言葉を使います。忘れると、保管庫の中身はだれにも読めません。")), more,
    err, h("div", { class: "row" }, button));
}

const awsNote = () => h("p", { class: "sub" }, "AWS の認証情報は、環境変数か、下で指定する AWS のプロファイルから読みます。まだ無ければ、先に端末の aws configure などで用意してください。アクセスキーは、ここでは入力しません。");

function joinCard(s) {
  const title = h("header", {}, h("h2", {}, "2. この PC を加える"));
  const removed = s.removed && note("この PC は、ほかの PC から外されました。もう一度使うには、加え直してください。", "warn");
  if (!s.setUp) return h("section", { class: "card later" }, title, removed, h("p", { class: "sub" }, "保管庫につながると、ここで PC に名前を付けて加えられます。"));
  const err = h("div", {});
  const name = h("input", { value: s.device || "", required: true, autocomplete: "off", spellcheck: "false" });
  const button = h("button", { class: "primary", type: "submit" }, "同期に加える");
  return h("section", { class: "card" }, title, removed,
    h("form", {
      onsubmit: (e) => {
        e.preventDefault();
        act(button, err, async () => {
          await call("join", { name: name.value.trim() });
          toast("この PC を同期に加えました");
          const mine = turn;
          if (!await compare([], err)) {
            if (mine === turn) go("items", { hint: "この PC を同期に加えました。\n" + err.textContent }); // 比べ終わっていない：案内を引き継ぐ
            return;
          }
          const now = await call("status");
          if (now.placed > 0) go("status", { toast: "この PC を同期に加えました" });
          else go("items", { hint: "同期に加わりました。次に、この PC での置き場所を指定してください。" });
        });
      },
    }, h("label", { class: "field" }, h("span", {}, "この PC の名前"), name, h("small", {}, "ほかの PC の一覧に出る名前です。")),
      err, h("div", { class: "row" }, button)));
}

// 最初に、画面の種類を聞く。ブラウザーの画面は、gui-serve に届くまで聞き直す。
if (!host) document.body.classList.add("browser");
const ready = (async () => {
  for (;;) {
    try { view = await call("screen"); return; } catch (e) {
      document.querySelector("#main .page")?.replaceChildren(note(e.message, "error"));
      if (host || stopped) return;
      await sleep(2000);
    }
  }
})();

// ブラウザーの画面は、どのページを開いていても、実行ファイルが置き換わったことに 5 秒以内に気づく。
if (!host) (async () => {
  while (!stopped) {
    await sleep(3000);
    try { await call("screen"); } catch { /* 届かないことは、各ページが示す */ }
  }
  document.getElementById("dialog").close();
  document.getElementById("main").replaceChildren(h("div", { class: "page" }, note(stopped.message, "error")));
})();

window.addEventListener("hashchange", () => go(location.hash.slice(1)));
go(location.hash.slice(1) || "status");
