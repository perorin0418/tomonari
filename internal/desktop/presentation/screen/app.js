// tomonari の画面。中身は実行ファイルに埋め込まれていて、ネットからは何も読まない。
// 操作はすべて window.chrome.webview を通して実行ファイルに頼み、受け付けるかどうかは実行ファイルの側が決める。
"use strict";

// ---- 実行ファイルとのやり取り ----
const host = window.chrome && window.chrome.webview;
const waiting = new Map();
let lastID = 0;

class Refused extends Error {
  constructor(reply) { super(reply.error || "できませんでした"); this.ask = reply.ask; this.count = reply.count || 0; this.data = reply.data; }
}

function call(op, args) {
  return new Promise((ok, ng) => {
    if (!host) { ng(new Error("この画面は、タスクトレイの tomonari から開いてください")); return; }
    const id = ++lastID;
    waiting.set(id, { ok, ng });
    host.postMessage(JSON.stringify({ id, op, args: args || {} }));
  });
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
  const box = document.getElementById("toasts");
  while (box.children.length > 1) box.firstChild.remove(); // 積み重ねて中身を隠さない
  box.append(t);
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
        h("button", { type: "button", onclick: () => close(false), autofocus: true }, "続けない"),
        h("button", { type: "button", class: danger ? "danger primary" : "primary", onclick: () => close(true) }, yes)));
    d.oncancel = (e) => { e.preventDefault(); close(false); };
    d.showModal();
  });
}

// act は、ボタンの仕事をする間だけ押せなくし、断られた理由を box に出す。
async function act(button, box, work) {
  const label = button.textContent;
  button.disabled = true;
  box.replaceChildren();
  try { return await work(); } catch (e) { box.replaceChildren(note(e.message, "error")); return undefined; }
  finally { button.disabled = false; button.textContent = label; }
}

// cleanPath は、エクスプローラーの「パスのコピー」が付ける引用符と、前後の空白を取る。
const cleanPath = (s) => s.trim().replace(/^"(.*)"$/, "$1");

// ---- ページの切り替え ----
const pages = {
  status: { title: "状態", icon: line("M3 10h3l2.5-6 4 12L15 10h2"), draw: statusPage },
  items: { title: "同期する項目", icon: line("M4 5h12M4 10h12M4 15h8"), draw: itemsPage },
  pending: { title: "選び待ち", icon: line("M10 17v-6L4.5 5M10 11l5.5-6M4 9V4.5h4.5M16 9V4.5h-4.5"), draw: pendingPage },
  restore: { title: "前の版に戻す", icon: line("M4 10a6 6 0 1 0 2-4.5M4 3v3.5h3.5M10 7v3.5l2.5 1.5"), draw: restorePage },
  devices: { title: "PC", icon: line("M3 4h14v9H3zM7 16.5h6M10 13v3.5"), draw: devicesPage },
  settings: { title: "設定", icon: line("M4 6h7M15 6h1M4 14h1M9 14h7M13 4v4M7 12v4"), draw: settingsPage },
};
let page = "", params = {}, turn = 0, pendingCount = 0;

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
  main.replaceChildren(root);
  main.scrollTop = 0;
  main.focus({ preventScroll: true });
  const alive = () => mine === turn;
  pages[key].draw(root, alive).catch((e) => { if (alive()) root.append(note(e.message, "error")); });
}
const head = (title, lead) => h("header", {}, h("h1", {}, title), lead && h("p", { class: "lead" }, lead));

function remember(s) {
  if (s.pending !== pendingCount) { pendingCount = s.pending; drawNav(); }
  document.getElementById("foot").textContent = s.joined ? `この PC：${s.device}` : "この PC は加わっていません";
}

// ---- 状態 ----
async function statusPage(root, alive) {
  root.append(head("状態"));
  const body = h("div", { class: "page" });
  root.append(body);
  let shown = "";
  while (alive()) {
    try {
      const s = await call("status");
      if (!alive()) return;
      remember(s);
      const now = JSON.stringify(s);
      if (now !== shown) { shown = now; body.replaceChildren(...statusCards(s)); }
    } catch (e) {
      if (!alive()) return;
      shown = "";
      body.replaceChildren(note(e.message, "error"));
      if (!host) return;
    }
    await new Promise((r) => setTimeout(r, 2000));
  }
}

function statusCards(s) {
  const next = [];
  if (!s.joined) next.push(h("button", { class: "primary", onclick: () => go("settings") }, s.removed ? "もう一度加える" : "この PC を同期に加える"));
  else if (s.pending > 0) next.push(h("button", { class: "primary", onclick: () => go("pending") }, `どちらを使うか選ぶ（${s.pending} 件）`));
  else if (s.items === 0) next.push(h("button", { class: "primary", onclick: () => go("items") }, "同期する項目を足す"));
  const log = h("button", { onclick: () => call("log").catch((e) => toast(e.message)) }, "ログを開く");
  const u = s.update;
  const cards = [
    h("section", { class: "card" },
      h("div", { class: "hero" }, stateIcon(s.icon),
        h("div", {}, h("h2", {}, s.title), h("ul", {}, s.lines.filter((l) => l !== s.title).map((l) => h("li", {}, l))), h("div", { class: "row" }, next, log)))),
  ];
  if (s.problems.length) cards.push(problemsCard(s.problems));
  if (s.joined) {
    cards.push(h("section", { class: "card" }, h("dl", { class: "facts" },
      fact("この PC の名前", s.device), fact("同期する項目", `${s.items} 件`), fact("送り待ち", `${s.queue} 件`),
      fact("全体を突き合わせた時刻", s.lastFull ? when(s.lastFull) : "まだ"))));
  }
  cards.push(h("section", { class: "card" }, h("header", {}, h("h2", {}, "自動アップデート")),
    u.failed && note(`${u.failed} への入れ替えに失敗しました：${u.reason}`, "warn"),
    h("dl", { class: "facts" }, fact("今の版", u.version || "—"), s.joined && fact("求める版", u.mark || "—"), s.joined && fact("進み具合", u.progress || "—")),
    u.reason && !u.failed && h("p", { class: "sub" }, u.reason), u.note && h("p", { class: "sub" }, u.note)));
  return cards;
}
const fact = (name, value) => h("div", {}, h("dt", {}, name), h("dd", {}, value));

const problemsCard = (problems) => h("section", { class: "card" }, h("header", {}, h("h2", {}, "直しが要る記載")),
  h("ul", { class: "list" }, problems.map((p) => h("li", {}, h("div", { class: "item-head" }, h("h3", {}, p.item || p.file), h("span", { class: "tag bad" }, p.title)),
    h("p", {}, p.reason), h("p", { class: "sub" }, p.remedy)))));

// ---- 同期する項目 ----
async function itemsPage(root, alive) {
  root.append(head("同期する項目", "項目は、名前を付けた 1 つの設定ファイルです。名前は全 PC で共通で、置き場所は PC ごとに決めます。"));
  const s = await call("status");
  if (!alive()) return;
  remember(s);
  if (!s.joined) root.append(note("この PC はまだ同期に加わっていません。項目と置き場所は先に決めておけて、加わると同期が始まります。"));

  const box = h("div", {});
  const name = h("input", { id: "add-name", autocomplete: "off", spellcheck: "false", placeholder: "claude-md", required: true, maxlength: 100 });
  const path = h("input", { class: "mono", autocomplete: "off", spellcheck: "false", placeholder: "C:\\Users\\you\\.claude\\CLAUDE.md" });
  const button = h("button", { class: "primary", type: "submit" }, "足す");
  root.append(h("section", { class: "card" }, h("h2", {}, "項目を足す"), h("form", {
    onsubmit: (e) => {
      e.preventDefault();
      act(button, box, async () => {
        const n = name.value.trim(), p = cleanPath(path.value);
        await call("item add", { name: n, path: p });
        name.value = path.value = "";
        toast(`${n} を足しました`);
        if (p) await compare([n], box);
        await draw();
      });
    },
  }, h("div", { class: "two" },
    h("label", { class: "field" }, h("span", {}, "名前"), name, h("small", {}, "英数字と - _ . の 100 文字まで")),
    h("label", { class: "field" }, h("span", {}, "この PC での置き場所（後でも決められます）"), path, h("small", {}, "エクスプローラーでファイルを右クリックし、「パスのコピー」で写せます"))),
    h("div", { class: "row" }, button), box)));
  const list = h("div", { class: "page" });
  root.append(list);

  async function draw() {
    const v = await call("item list");
    if (!alive()) return;
    const on = v.items.filter((i) => i.state !== "removed"), off = v.items.filter((i) => i.state === "removed");
    list.replaceChildren(
      v.problems.length ? problemsCard(v.problems) : "",
      h("section", { class: "card" }, h("header", {}, h("h2", {}, "一覧"), h("span", { class: "sub" }, `${on.length} 件`)),
        on.length ? h("ul", { class: "list" }, on.map((it) => itemRow(it, draw))) : empty("まだ項目がありません", h("p", {}, "上の欄で、同期したい設定ファイルに名前を付けて足してください。"))),
      off.length ? h("section", { class: "card" }, h("details", {}, h("summary", {}, `一覧から外した項目（${off.length} 件）`),
        h("ul", { class: "list" }, off.map((it) => {
          const err = h("div", {});
          const again = h("button", { class: "quiet", onclick: () => act(again, err, async () => { await call("item add", { name: it.name }); toast(`${it.name} をもう一度足しました`); await draw(); }) }, "もう一度足す");
          return h("li", {}, h("div", { class: "item-head" }, h("h3", {}, it.name), h("span", { class: "tag off" }, "外した"), h("span", { class: "end" }, again)), err);
        })))) : "");
  }
  await draw();
}

function itemRow(it, redraw) {
  const err = h("div", {}), adding = h("form", { hidden: true });
  const path = h("input", { class: "mono", autocomplete: "off", spellcheck: "false", required: true, placeholder: "C:\\Users\\you\\.claude\\CLAUDE.md", "aria-label": `${it.name} の置き場所` });
  const save = h("button", { class: "primary", type: "submit" }, "指定する");
  adding.append(h("div", { class: "row" }, h("div", { class: "grow" }, path), save));
  adding.addEventListener("submit", (e) => {
    e.preventDefault();
    act(save, err, async () => {
      await call("item set-location", { name: it.name, path: cleanPath(path.value) });
      toast(`${it.name} の置き場所を指定しました`);
      await compare([it.name], err);
      await redraw();
    });
  });
  const more = h("button", { class: "quiet", onclick: () => { adding.hidden = !adding.hidden; if (!adding.hidden) path.focus(); } }, "置き場所を足す");
  const drop = h("button", {
    class: "quiet danger", onclick: async () => {
      if (await confirmBox({ title: `${it.name} を一覧から外しますか`, body: "すべての PC で、この項目の同期が止まります。どの PC のファイルも消えません。", yes: "一覧から外す", danger: true }))
        act(drop, err, async () => { await call("item remove", { name: it.name }); toast(`${it.name} を一覧から外しました`); await redraw(); });
    },
  }, "一覧から外す");
  return h("li", {},
    h("div", { class: "item-head" }, h("h3", {}, it.name),
      it.state === "invalid" ? h("span", { class: "tag bad" }, "記載の誤り") : it.locations.length ? h("span", { class: "tag" }, "同期する") : h("span", { class: "tag off" }, "置き場所が未定"),
      h("span", { class: "end" }, more, h("button", { class: "quiet", onclick: () => go("restore", { name: it.name }) }, "前の版"), drop)),
    it.locations.length ? it.locations.map((l) => {
      const off = h("button", {
        class: "quiet", "aria-label": `置き場所 ${l} の指定を外す`, onclick: async () => {
          if (await confirmBox({ title: "置き場所の指定を外しますか", body: `${l}\n\nこの PC では、このファイルを同期しなくなります。ファイルは消えません。`, yes: "指定を外す" }))
            act(off, err, async () => { await call("item unset-location", { name: it.name, path: l }); toast("置き場所の指定を外しました"); await redraw(); });
        },
      }, "外す");
      return h("div", { class: "loc" }, h("code", {}, l), off);
    }) : h("p", { class: "sub small" }, "この PC での置き場所を指定すると、この PC でも同期します。"),
    adding, err);
}

// compare は、置き場所の指定か参加の後に、共有の中身と比べ終わるのを待ち、違いがあれば選ぶページへ移る（30 秒まで）。
async function compare(names, box) {
  const s = await call("status");
  if (!s.joined) return true;
  const mine = turn;
  box.replaceChildren(busy("共有の中身と比べています（長くても 30 秒）"));
  const rep = await call("await", { names });
  if (mine !== turn) return false;
  box.replaceChildren();
  if (rep.items.length) { go("pending", { rep }); return false; }
  if (rep.waiting.length) {
    box.replaceChildren(note([...rep.waiting.map((w) => (w.name ? w.name + "：" : "") + w.reason), rep.later].filter(Boolean).join("\n"), "warn"));
    return false;
  }
  toast("違うファイルはありません。同期を始めています");
  return true;
}

// ---- 選び待ち ----
async function pendingPage(root, alive) {
  root.append(head("選び待ち", "この PC のファイルが、共有の中身と違います。どちらを使うかを選ぶまで、その項目は止めておきます。"));
  const body = h("div", { class: "page" });
  root.append(body);
  let first = params.rep;
  async function draw(message) {
    if (!first) body.replaceChildren(busy("読み込んでいます"));
    const rep = first || await call("pending");
    first = null;
    if (!alive()) return;
    body.replaceChildren(message ? note(message, "warn") : "",
      rep.items.length ? "" : h("section", { class: "card" }, empty("選ぶものはありません", h("p", {}, "この PC のファイルが共有の中身と違うときに、ここに出ます。"))),
      ...rep.items.map((it) => pendingCard(it, draw)),
      rep.waiting.length ? h("section", { class: "card" }, h("h2", {}, "まだ比べていない項目"),
        h("ul", { class: "list" }, rep.waiting.map((w) => h("li", {}, w.name && h("h3", {}, w.name), h("p", { class: "sub" }, w.reason))))) : "",
      rep.later ? note(rep.later) : "");
    if (rep.items.length) call("shown", { names: rep.items.map((i) => i.name) }).catch(() => {});
    remember(await call("status"));
  }
  await draw();
}

function pendingCard(it, redraw) {
  const err = h("div", {});
  const choose = (button, args, what) => act(button, err, async () => {
    for (let overwrite = false; ;) {
      try {
        await call("choose", { name: it.name, token: it.token, ...args, overwrite });
        toast(`${it.name} は、${what}を使います`);
        return redraw();
      } catch (e) {
        if (e.ask === "stale") return redraw(`${it.name}：${e.message}`);
        if (e.ask !== "overwrite" || overwrite) throw e;
        if (!await confirmBox({ title: "置き換えてよいですか", body: e.message, yes: "置き換える", danger: true })) return undefined;
        overwrite = true;
      }
    }
  });
  const side = (s, who, label, args, what) => {
    const b = h("button", { class: "primary", onclick: () => choose(b, args, what) }, label);
    return h("div", { class: "choice" }, h("div", { class: "who" }, who), s.location && h("code", {}, s.location),
      h("p", { class: "sub small" }, s.state), b);
  };
  return h("section", { class: "card" }, h("header", {}, h("h2", {}, it.name)), h("p", {}, it.why),
    h("div", { class: "choices" },
      it.locals.map((l) => side(l, "この PC", l.exists ? "この PC の中身を使う" : "ファイルが無いままにする", { location: l.location }, "この PC の中身")),
      side(it.shared, "共有の中身", "共有の中身を使う", { shared: true }, "共有の中身")),
    err, it.locals.map((l) => compareView(l, it.shared, it.locals.length > 1)));
}

function compareView(local, shared, named) {
  const title = named ? `違い：${local.location}` : "違い";
  if (local.diff) {
    return h("details", { open: true }, h("summary", {}, title + "（赤い − はこの PC だけ、緑の ＋ は共有だけの行）"),
      h("div", { class: "code", tabindex: 0, role: "region", "aria-label": title }, local.diff.replace(/\n$/, "").split("\n").slice(2).map((l, i) =>
        l.startsWith("@@") ? i > 0 && h("span", { class: "hunk" }, "…") // 行の番号は見せず、離れた所だけ印を出す
          : h("span", { class: l[0] === "+" ? "add" : l[0] === "-" ? "del" : "" }, h("i", {}, l[0] || " "), l.slice(1)))));
  }
  if (local.binary || shared.binary) return h("p", { class: "sub small" }, "文字のファイルではないので、違いは表示できません。更新の時刻と大きさで選んでください。");
  if (!shared.known) return h("details", {}, h("summary", {}, "この PC の中身"), h("div", { class: "code", tabindex: 0 }, (local.text || "（空）").split("\n").map((l) => h("span", {}, l || " "))));
  return "";
}

// ---- 前の版に戻す ----
async function restorePage(root, alive) {
  root.append(head("前の版に戻す", "消した中身と、新しい方で上書きされた中身は、30 日間戻せます。"));
  const v = await call("item list");
  if (!alive()) return;
  const names = v.items.filter((i) => i.state !== "removed").map((i) => i.name);
  if (!names.length) { root.append(h("section", { class: "card" }, empty("まだ項目がありません", h("button", { onclick: () => go("items") }, "同期する項目を足す")))); return; }
  const chosen = names.includes(params.name) ? params.name : names[0];
  const select = h("select", { onchange: () => draw() }, names.map((n) => h("option", { value: n, selected: n === chosen }, n)));
  const out = h("div", {}), err = h("div", {});
  root.append(h("section", { class: "card" }, h("label", { class: "field" }, h("span", {}, "項目"), select), err, out));
  async function draw() {
    const name = select.value;
    out.replaceChildren(busy("読み込んでいます"));
    err.replaceChildren();
    let vs;
    try { vs = await call("versions", { name }); } catch (e) { out.replaceChildren(note(e.message, "error")); return; }
    if (!alive() || name !== select.value) return;
    if (!vs.length) { out.replaceChildren(empty("戻せる版はありません", h("p", {}, "消したか上書きされてから 30 日の間、ここに出ます。"))); return; }
    out.replaceChildren(h("div", { class: "scroll" }, h("table", {},
      h("thead", {}, h("tr", {}, ["種類", "時刻", "戻せる期限", "作った PC"].map((t) => h("th", { scope: "col" }, t)), h("th", { scope: "col", class: "num" }, "大きさ"), h("th", {}, ""))),
      h("tbody", {}, vs.map((b) => {
        const back = h("button", {
          "aria-label": `${b.kind}（${when(b.at)}）に戻す`, onclick: async () => {
            if (await confirmBox({ title: `${name} をこの版に戻しますか`, body: `${b.kind}（${when(b.at)}、${b.maker} で作った中身）に、すべての PC で置き換えます。いまの中身も 30 日間は戻せます。`, yes: "この版に戻す" }))
              act(back, err, async () => { await call("restore", { name, version: b.id }); toast(`${name} を戻しました。ほかの PC にも届きます`); await draw(); });
          },
        }, "戻す");
        return h("tr", {}, h("td", {}, b.kind), h("td", { class: "nowrap" }, when(b.at)), h("td", { class: "nowrap" }, when(b.expires)), h("td", {}, b.maker), h("td", { class: "num nowrap" }, size(b.size)), h("td", {}, back));
      })))));
  }
  await draw();
}

// ---- PC ----
async function devicesPage(root, alive) {
  root.append(head("PC", "同期に加わっている PC です。"));
  const err = h("div", {}), list = h("div", {});
  root.append(h("section", { class: "card" }, err, list));
  async function draw() {
    list.replaceChildren(busy("読み込んでいます"));
    const s = await call("status");
    if (!alive()) return;
    remember(s);
    if (!s.joined) { list.replaceChildren(empty("この PC は同期に加わっていません", h("button", { class: "primary", onclick: () => go("settings") }, s.removed ? "もう一度加える" : "この PC を同期に加える"))); return; }
    let ds;
    try { ds = await call("devices"); } catch (e) { list.replaceChildren(note(e.message, "error")); ds = [{ name: s.device, self: true }]; }
    if (!alive()) return;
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
        h("p", { class: "sub small" }, d.lastFull ? `最後に全体を突き合わせた時刻：${when(d.lastFull)}` : "まだ全体を突き合わせていません"));
    })));
    const busyNote = list.querySelector(".busy");
    if (busyNote) busyNote.remove();
  }
  await draw();
}

// leave は、参加をやめる。送れない変更が残っていれば、件数を示してもう一度確かめる。
async function leave(button, err, redraw) {
  if (!await confirmBox({ title: "この PC の参加をやめますか", body: "この PC の同期と自動アップデートが止まります。ファイルは消えません。タスクトレイのアイコンは残り、いつでも加え直せます。", yes: "参加をやめる", danger: true })) return;
  await act(button, err, async () => {
    try { await call("leave"); } catch (e) {
      if (e.ask !== "queue") throw e;
      if (!await confirmBox({ title: `送り終えていない変更が ${e.count} 件あります`, body: "いま参加をやめると、この変更はほかの PC に届きません（この PC のファイルには残ります）。", yes: "変更を送らずにやめる", danger: true })) return;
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
  const vault = vaultCard(s, () => go("settings"));
  if (s.joined) {
    root.append(
      h("section", { class: "card" }, h("h2", {}, "この PC"), h("dl", { class: "facts" }, fact("名前", s.device), fact("バケット", s.bucket), fact("リージョン", s.region)),
        h("p", { class: "sub small" }, "参加をやめるには「PC」のページを使います。")),
      h("section", { class: "card" }, h("details", {}, h("summary", {}, "保管庫の設定を入れ直す"), vault)));
  } else {
    root.append(h("div", { class: "steps" },
      h("section", { class: "card" }, h("header", {}, h("h2", {}, "1. 保管庫につなぐ"), s.setUp && h("span", { class: "tag" }, "済み")),
        s.setUp ? h("div", { class: "page" }, h("p", { class: "sub" }, `${s.bucket}（${s.region}）`), h("details", {}, h("summary", {}, "入れ直す"), vault)) : vault),
      joinCard(s)));
  }
  root.append(h("section", { class: "card" }, h("header", {}, h("h2", {}, "ログ"), h("button", { onclick: () => call("log").catch((e) => toast(e.message)) }, "ログを開く")), h("code", { class: "sub" }, s.log)));
}

function vaultCard(s, done) {
  const err = h("div", {});
  const text = (value, placeholder) => h("input", { value, placeholder, required: true, autocomplete: "off", spellcheck: "false" });
  const secret = () => h("input", { type: "password", required: true, autocomplete: "off", spellcheck: "false" });
  const bucket = text(s.bucket || "", "my-tomonari-bucket"), region = text(s.region || "", "ap-northeast-1"), pass = secret(), again = secret();
  const more = h("label", { class: "field", hidden: true }, h("span", {}, "合言葉をもう一度"), again, h("small", {}, "この保管庫を初めて使うので、打ち間違いが無いかを確かめます"));
  again.required = false;
  const button = h("button", { class: "primary", type: "submit" }, "つなぐ");
  const wipe = () => { pass.value = again.value = ""; };
  return h("form", {
    onsubmit: (e) => {
      e.preventDefault();
      act(button, err, async () => {
        button.textContent = "つないでいます…";
        try {
          await call("setup", { bucket: bucket.value.trim(), region: region.value.trim(), passphrase: pass.value, again: again.value });
        } catch (x) {
          if (x.ask === "again") { more.hidden = false; again.required = true; again.focus(); return; }
          wipe();
          throw x;
        }
        wipe();
        toast("保管庫につながりました");
        done();
      });
    },
  }, h("div", { class: "two" }, h("label", { class: "field" }, h("span", {}, "バケット"), bucket), h("label", { class: "field" }, h("span", {}, "リージョン"), region)),
    h("label", { class: "field" }, h("span", {}, "合言葉"), pass, h("small", {}, "どの PC でも同じ合言葉を使います。忘れると、保管庫の中身はだれにも読めません。")), more,
    h("p", { class: "sub small" }, "AWS の認証情報は、環境変数か AWS のプロファイルから読みます。ここでは入力しません。"),
    err, h("div", { class: "row" }, button));
}

function joinCard(s) {
  const err = h("div", {});
  const name = h("input", { value: s.device || "", required: true, autocomplete: "off", spellcheck: "false", disabled: !s.setUp });
  const button = h("button", { class: "primary", type: "submit", disabled: !s.setUp }, "同期に加える");
  return h("section", { class: "card" }, h("header", {}, h("h2", {}, "2. この PC を加える")),
    s.removed && note("この PC は、ほかの PC から外されました。もう一度使うには、加え直してください。", "warn"),
    h("form", {
      onsubmit: (e) => {
        e.preventDefault();
        act(button, err, async () => {
          await call("join", { name: name.value.trim() });
          toast("この PC を同期に加えました");
          if (await compare([], err)) go("status");
        });
      },
    }, h("label", { class: "field" }, h("span", {}, "この PC の名前"), name, h("small", {}, s.setUp ? "ほかの PC の一覧に出る名前です。" : "先に、保管庫につないでください。")),
      err, h("div", { class: "row" }, button)));
}

window.addEventListener("hashchange", () => go(location.hash.slice(1)));
go(location.hash.slice(1) || "status");
