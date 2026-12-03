// The page's data, written by qm: the coordinator pane's mailbox (SESSION:PANE-ID) and the questions.
// It is JSON inside a script element of type application/json, read with JSON.parse, and every text
// from it reaches the page through textContent: no question text ever becomes markup or code.
var D = JSON.parse(document.getElementById("qm-data").textContent);
var COORD = D.coord, QS = D.questions, COLLECTED = Date.parse(D.collected) || 0;
var S = { cur: 0, pick: {}, note: {}, noteOpen: {}, done: {}, sent: {}, filter: "", sending: null, status: null, err: null };
var ICONS = {
  check: '<svg viewBox="0 0 16 16"><path d="M3 8.5l3.2 3.2L13 5"/></svg>',
  search: '<svg viewBox="0 0 16 16"><circle cx="7" cy="7" r="4.2"/><path d="M10.2 10.2L13.5 13.5"/></svg>'
};
var E = {}, rowKey = null, prevKey = null;

// What the owner typed or chose survives a reload of the page (qm reloads it after every change to the
// list): the page's own storage, keyed by question id, with the selected question and the focused field.
var STORE = "qm-questions";
function byID(id) { for (var i = 0; i < QS.length; i++) if (QS[i].id === id) return QS[i]; return null; }
function keep(m) { var o = {}, k; for (k in m) if (m[k] != null && byID(k)) o[k] = m[k]; return o; }
function restore() {
  var r = null;
  try { r = JSON.parse(localStorage.getItem(STORE)); } catch (e) { r = null; }
  QS.forEach(function (q) { if (q.done) S.done[q.id] = q.done; });
  if (!r || typeof r !== "object") return null;
  S.pick = keep(r.pick); S.note = keep(r.note); S.noteOpen = keep(r.noteOpen); S.sent = keep(r.sent);
  // Sent from this page, not yet taken by qm: still shown as answered, so it is not answered twice.
  // Once qm has read the mailbox after the send (D.collected) and the question is still open, qm did
  // not take it (it refused it), and it can be answered again.
  for (var id in S.sent) {
    var q = byID(id), x = S.sent[id];
    if (!q || q.done) continue;
    if (COLLECTED > (+x.at || 0)) {
      delete S.sent[id];
      S.err = { id: id, text: "Sent, but qm did not take it. In a terminal: " + terminal(q, x.choice, x.note) };
    } else S.done[id] = x;
  }
  S.filter = typeof r.filter === "string" ? r.filter : "";
  return r;
}
function save() {
  var q = current(), a = document.activeElement, n = document.getElementById("note");
  try {
    localStorage.setItem(STORE, JSON.stringify({ pick: S.pick, note: S.note, noteOpen: S.noteOpen, sent: S.sent, filter: S.filter,
      cur: q ? q.id : null, focus: a && a.id ? a.id : null, caret: n && a === n ? n.selectionStart : null }));
  } catch (e) { /* no storage: the page still works, it only forgets on a reload */ }
}

function h(tag, attrs) {
  var e = document.createElement(tag), k, v, i, c;
  if (attrs) for (k in attrs) { v = attrs[k]; if (v == null || v === false) continue;
    if (k === "class") e.className = v; else if (k === "text") e.textContent = v;
    else if (k.slice(0, 2) === "on") e.addEventListener(k.slice(2), v); else e.setAttribute(k, v === true ? "" : v); }
  for (i = 2; i < arguments.length; i++) { c = arguments[i]; if (c == null || c === false) continue;
    (Array.isArray(c) ? c : [c]).forEach(function (x) { if (x != null && x !== false) e.appendChild(typeof x === "string" ? document.createTextNode(x) : x); }); }
  return e;
}
function icon(name, cls) { var s = h("span", { class: cls || "ico", "aria-hidden": "true" }); s.innerHTML = ICONS[name]; return s; }
function age(q) {
  var m = Math.floor((Date.now() - Date.parse(q.created)) / 60000);
  if (!(m >= 1)) return "now";
  if (m < 60) return m + " min";
  if (m < 48 * 60) return Math.floor(m / 60) + " h";
  return Math.floor(m / 1440) + " days";
}
function visible() { var f = S.filter.trim().toLowerCase(); return QS.filter(function (q) { return !f || (q.title + " " + q.ref + " " + q.ctx).toLowerCase().indexOf(f) >= 0; }); }
function current() { var v = visible(); if (!v.length) return null; S.cur = Math.max(0, Math.min(v.length - 1, S.cur)); return v[S.cur]; }
function noteOnly(q) { return !q.opts.length; }
function primary(q) {
  if (S.sending === q.id) return { label: "Sending…", disabled: true };
  if (noteOnly(q)) return { label: "Send the note", disabled: !(S.note[q.id] || "").trim() };
  if (S.pick[q.id] != null) return { label: "Answer", disabled: false };
  if (q.rec != null) return { label: "Accept the coordinator's pick", disabled: false };
  return { label: "Choose an option", disabled: true };
}
function answerText(q, d) { return d.choice >= 0 ? q.opts[d.choice] : "with a note"; }

function build() {
  E.count = h("span", { class: "count" });
  E.status = h("span", { class: "status", role: "status", "aria-live": "polite" });
  E.filter = h("input", { id: "filter", type: "search", placeholder: "Filter questions", "aria-label": "Filter questions", autocomplete: "off", spellcheck: "false" });
  E.filter.value = S.filter;
  E.filter.addEventListener("input", function () { S.filter = E.filter.value; S.cur = 0; sync(true); });
  E.rows = h("ul", { id: "rows", class: "rows", role: "listbox", tabindex: "0", "aria-label": "Open questions" });
  E.emptyTitle = h("b"); E.emptyText = h("span");
  E.empty = h("div", { class: "empty" }, E.emptyTitle, E.emptyText);
  E.preview = h("section", { class: "preview", "aria-label": "Selected question" });
  E.keys = h("div");
  document.getElementById("app").appendChild(h("main", { class: "wrap" },
    h("header", { class: "top" }, h("h1", { text: "Questions" }), E.count, E.status),
    h("label", { class: "filter" }, icon("search"), E.filter), E.rows, E.empty, E.preview, h("footer", { class: "keys" }, E.keys)));
  document.addEventListener("focusin", function () { syncKeys(); save(); });
  document.addEventListener("focusout", function () { setTimeout(syncKeys, 0); });
}

function syncRows(moved) {
  var v = visible(), key = v.map(function (q) { return q.id; }).join("|"), q = current();
  if (key !== rowKey) {
    rowKey = key; E.rows.textContent = "";
    v.forEach(function (x) {
      var li = h("li", { class: "row", role: "option", id: "row-" + x.id, onclick: function () { S.cur = visible().indexOf(x); S.status = null; sync(true); } },
        h("span", { class: "mark" }), h("span", { class: "title", text: x.title }), h("span", { class: "side" }));
      E.rows.appendChild(li);
    });
  }
  E.rows.hidden = !v.length; E.empty.hidden = !!v.length;
  if (!QS.length) { E.emptyTitle.textContent = "No open questions."; E.emptyText.textContent = "The coordinator's questions to you appear here."; }
  else { E.emptyTitle.textContent = "No question matches."; E.emptyText.textContent = "Press Esc in the filter to clear it and see all of them."; }
  v.forEach(function (x) {
    var li = document.getElementById("row-" + x.id), done = S.done[x.id], sel = x === q, st = (done ? "d" : "o") + (x.blocking ? "b" : "");
    li.setAttribute("aria-selected", sel ? "true" : "false"); li.classList.toggle("done", !!done);
    if (li.dataset.st !== st) {
      li.dataset.st = st;
      var m = li.children[0], side = li.children[2];
      m.className = "mark" + (x.blocking && !done ? " blocking" : ""); m.textContent = "";
      if (done) m.innerHTML = ICONS.check; else m.appendChild(h("i"));
      m.title = done ? "Answered" : x.blocking ? "Blocks work" : "Waiting for you";
      side.textContent = "";
      if (done) side.appendChild(h("span", { text: "answered" }));
      else {
        if (x.blocking) side.appendChild(h("span", { class: "blocks", text: "blocks work" }));
        if (x.opts.length) side.appendChild(x.rec != null ? h("span", { class: "pick", text: "has a pick" }) : h("span", { text: "no pick yet" }));
        side.appendChild(h("span", { text: age(x) }));
      }
    }
  });
  if (q) { E.rows.setAttribute("aria-activedescendant", "row-" + q.id); if (moved) { var c = document.getElementById("row-" + q.id); if (c.scrollIntoView) c.scrollIntoView({ block: "nearest" }); } }
  else E.rows.removeAttribute("aria-activedescendant");
}

function syncPreview() {
  var q = current();
  E.preview.hidden = !q; if (!q) { prevKey = null; return; }
  var done = S.done[q.id], noteOpen = S.noteOpen[q.id] || noteOnly(q), key = q.id + (done ? ":done" : "") + (noteOpen ? ":note" : "");
  if (key !== prevKey) {
    prevKey = key; E.preview.textContent = "";
    var a = age(q), metaLine = h("div", { class: "meta" }, h("span", { class: "mono", text: q.ref }), h("span", { text: a === "now" ? "asked just now" : "waiting " + a }),
      q.blocking ? h("span", { class: "blocks", text: q.blocks ? "blocks " + q.blocks : "blocks work" }) : q.blocks ? h("span", { text: "for " + q.blocks }) : null,
      q.link ? (q.link.href ? h("a", { id: "link", href: q.link.href, text: q.link.label }) : h("span", { text: q.link.label })) : null);
    E.preview.appendChild(h("h2", { text: q.title })); E.preview.appendChild(metaLine);
    if (q.ctx) E.preview.appendChild(h("p", { class: "ctx", text: q.ctx }));
    if (done) {
      E.preview.appendChild(h("p", { class: "answered" }, icon("check"), h("span", { text: "Answered: " + answerText(q, done) + (done.note && done.choice >= 0 ? " With your note." : "") })));
      E.opts = E.go = E.err = null;
    } else {
      E.opts = noteOnly(q) ? null : h("div", { id: "opts", class: "opts", role: "radiogroup", tabindex: "0", "aria-label": "Options" }, q.opts.map(function (o, i) {
        return h("div", { class: "opt", role: "radio", id: "opt-" + i, onclick: function () { choose(q, i); } },
          h("span", { class: "radio" }),
          h("span", { class: "txt" }, o, i === q.rec ? h("span", { class: "why" }, h("b", { class: "pick", text: "Coordinator's pick" }), q.why ? "  " + q.why : null) : null),
          h("kbd", { text: String(i + 1) }));
      }));
      if (E.opts) E.preview.appendChild(E.opts);
      if (noteOpen) {
        var ta = h("textarea", { id: "note", "aria-label": "Note for the coordinator", placeholder: noteOnly(q) ? "Your answer for the coordinator" : "A note for the coordinator" });
        ta.value = S.note[q.id] || "";
        ta.addEventListener("input", function () { S.note[q.id] = ta.value; S.err = null; sync(); });
        E.preview.appendChild(ta);
      }
      E.go = h("button", { id: "answer", class: "btn-primary", type: "button", onclick: function () { answer(q); } });
      E.preview.appendChild(h("div", { class: "actions" }, E.go,
        noteOpen ? null : h("button", { id: "add-note", class: "btn-quiet", type: "button", onclick: function () { openNote(q); } }, "Add a note")));
      E.err = h("p", { class: "err", role: "alert" }); E.preview.appendChild(E.err);
    }
  }
  if (E.opts) {
    var act = S.pick[q.id] != null ? S.pick[q.id] : 0;
    Array.prototype.forEach.call(E.opts.children, function (o, i) { o.setAttribute("aria-checked", S.pick[q.id] === i ? "true" : "false"); o.classList.toggle("act", i === act); });
    E.opts.setAttribute("aria-activedescendant", "opt-" + act);
  }
  if (E.go) {
    var p = primary(q); E.go.textContent = p.label; E.go.disabled = p.disabled;
    var er = S.err && S.err.id === q.id ? S.err.text : ""; E.err.textContent = er; E.err.hidden = !er;
  }
}

function syncKeys() {
  var q = current(), a = document.activeElement, id = a && a.id, list;
  var btn = a && a.tagName === "BUTTON" ? a.textContent : null;
  if (id === "note") list = [[["⌘", "↵"], "send"], [["esc"], "leave the note"]];
  else if (!q) list = [[["esc"], "clear the filter"]];
  else if (id === "filter") list = [[["↓"], "to the list"], [["esc"], S.filter ? "clear the filter" : "leave the filter"]];
  else if (S.done[q.id]) list = [[["↑", "↓"], "question"], [["/"], "filter"]];
  else if (noteOnly(q)) list = [[["↑", "↓"], "question"], [["N"], "write the answer"], [["/"], "filter"]];
  else list = [[["↑", "↓"], "question"], [["1", "–", String(q.opts.length)], "choose"], [["←", "→"], "step"],
    [["↵"], btn ? btn.charAt(0).toLowerCase() + btn.slice(1) : S.pick[q.id] != null ? "answer" : q.rec != null ? "accept the pick" : "answer, once chosen"], [["N"], "note"], [["/"], "filter"]];
  if (q && q.link && q.link.href && id !== "note" && id !== "filter") list.push([["O"], "open the link"]);
  E.keys.textContent = "";
  list.forEach(function (k) { E.keys.appendChild(h("span", null, k[0].map(function (x) { return x === "–" ? "–" : h("kbd", { text: x }); }), k[1])); });
}

function sync(moved) {
  var n = QS.filter(function (q) { return !S.done[q.id]; }).length;
  E.count.textContent = n === 0 ? "none open" : n + " open";
  E.status.textContent = S.status ? S.status.text : "";
  syncRows(moved); syncPreview(); syncKeys(); save();
}
function choose(q, i) { if (S.done[q.id] || S.sending) return; S.pick[q.id] = S.pick[q.id] === i ? null : i; S.status = null; S.err = null; sync(); }
function openNote(q) { if (S.done[q.id]) return; S.noteOpen[q.id] = true; sync(); var n = document.getElementById("note"); if (n) n.focus(); }
function move(d) { var v = visible(); if (!v.length) return; S.cur = Math.max(0, Math.min(v.length - 1, S.cur + d)); S.status = null; sync(true); }
function send(body) {
  if (typeof agterm === "undefined") return Promise.reject(new Error("this page cannot reach agterm"));
  if (!COORD) return Promise.reject(new Error("the coordinator is not in agterm, so this page has nowhere to send"));
  return agterm.request("msg.send", { args: { body: body, recipients: [COORD] } }).then(function (r) {
    // agterm answers a mailbox it could not fill (full, unknown pane) in "rejected", not as an error.
    var res = r && r.result ? r.result : r, rej = res && res.rejected, del = res && res.delivered;
    if (rej && rej.length) throw new Error("agterm did not deliver it (" + (rej[0].reason || "rejected") + ")");
    if (Array.isArray(del) && del.indexOf(COORD) < 0) throw new Error("agterm did not deliver it");
    return r;
  });
}
// The command that answers from a terminal. The note goes in single quotes, which sh and fish both read
// literally, only when it holds no single quote, backslash or line break; else the command says where it goes.
function terminal(q, c, note) {
  var cmd = "qm answer " + q.id + (c >= 0 ? " --choice " + (c + 1) : "");
  if (!note) return cmd + (c >= 0 ? "" : " --note '…'");
  if (/['\\\r\n]/.test(note)) return cmd + " --note, followed by your note quoted for your shell";
  return cmd + " --note '" + note + "'";
}
function bytes(s) { return typeof TextEncoder !== "undefined" ? new TextEncoder().encode(s).length : unescape(encodeURIComponent(s)).length; }
function answer(q) {
  if (!q || S.done[q.id] || S.sending) return;
  var note = (S.note[q.id] || "").trim(), c = -1;
  if (D.note_max && bytes(note) > D.note_max) { S.err = { id: q.id, text: "The note is too long: shorten it to " + D.note_max + " bytes." }; sync(); return; }
  if (noteOnly(q)) {
    if (!note) { S.err = { id: q.id, text: "Write the answer first: press N." }; sync(); return; }
  } else {
    c = S.pick[q.id] != null ? S.pick[q.id] : q.rec;
    if (c == null) { S.err = { id: q.id, text: "Choose an option first: press its number." }; sync(); return; }
  }
  S.sending = q.id; S.status = null; S.err = null; sync();
  send(JSON.stringify({ kind: "qm-answer", project: D.project, question: q.id, choice: c + 1, note: note })).then(function () {
    S.sending = null; S.done[q.id] = S.sent[q.id] = { choice: c, note: note, at: Date.now() };
    S.status = { text: "Sent " + q.ref + ": " + answerText(q, S.done[q.id]) };
    var v = visible(), i; for (i = 0; i < v.length; i++) if (!S.done[v[i].id]) { S.cur = i; break; }
    sync(true); E.rows.focus({ preventScroll: true });
  }, function (e) {
    S.sending = null;
    S.err = { id: q.id, text: "Not sent: " + (e && e.message || e) + ". In a terminal: " + terminal(q, c, note) };
    sync();
  });
}

document.addEventListener("keydown", function (e) {
  var t = e.target, tag = t && t.tagName, q = current();
  if (e.key === "Enter" && e.repeat) { e.preventDefault(); return; }
  if ((tag === "BUTTON" || tag === "A") && (e.key === "Enter" || e.key === " ")) return; // the focused control acts for itself
  if (tag === "TEXTAREA") {
    if (e.key === "Escape") { E.opts ? E.opts.focus() : E.rows.focus(); e.preventDefault(); }
    else if (e.key === "Enter" && e.metaKey) { answer(q); e.preventDefault(); }
    return;
  }
  if (tag === "INPUT") {
    if (e.key === "Escape") { if (S.filter) { S.filter = E.filter.value = ""; S.cur = 0; sync(true); } else E.rows.focus(); e.preventDefault(); }
    else if (e.key === "ArrowDown" || e.key === "Enter") { E.rows.focus(); e.preventDefault(); }
    return;
  }
  if (e.metaKey || e.ctrlKey || e.altKey) return;
  if (e.key === "ArrowDown" || e.key === "j") { move(1); e.preventDefault(); }
  else if (e.key === "ArrowUp" || e.key === "k") { move(-1); e.preventDefault(); }
  else if (e.key === "/") { E.filter.focus(); e.preventDefault(); }
  else if (!q) return;
  else if ((e.key === "o" || e.key === "O") && q.link && q.link.href) { document.getElementById("link").click(); e.preventDefault(); }
  else if (S.done[q.id]) return;
  else if (/^[1-9]$/.test(e.key) && +e.key <= q.opts.length) { choose(q, +e.key - 1); e.preventDefault(); }
  else if ((e.key === "ArrowRight" || e.key === "ArrowLeft") && q.opts.length) {
    var n = q.opts.length, c = S.pick[q.id] == null ? (e.key === "ArrowRight" ? -1 : n) : S.pick[q.id];
    S.pick[q.id] = (c + (e.key === "ArrowRight" ? 1 : -1) + n) % n; S.status = null; sync(); e.preventDefault(); }
  else if (e.key === "Enter") { answer(q); e.preventDefault(); }
  else if (e.key === "n" || e.key === "N") { openNote(q); e.preventDefault(); }
});

var R = restore();
build();
if (R && R.cur) { var vi = visible().map(function (q) { return q.id; }).indexOf(R.cur); if (vi >= 0) S.cur = vi; }
sync(true);
// Focus goes back where it was only on the same question; else to the list, so a key meant for a control
// that is gone acts on nothing it was not meant for.
if (R && R.focus) {
  var cq = current(), f = document.getElementById(R.focus);
  if (f && (R.focus === "filter" || R.focus === "rows" || (cq && cq.id === R.cur))) {
    f.focus({ preventScroll: true });
    if (R.focus === "note" && typeof R.caret === "number") f.selectionStart = f.selectionEnd = R.caret;
  } else E.rows.focus({ preventScroll: true });
}
