// The page for one plan: what the game needs, the takes it has, and the queue.
(function () {
"use strict";
const game = document.getElementById("plan").dataset.game, api = "/api/plan/" + encodeURIComponent(game);
let state = null, tab = 0, filter = "", show = "review", jobs = [], want = {}, current = "", stale = false;
const seen = new Set();   // entries stay listed after a decision, until the view changes
const fresh = new Set();  // takes that arrived while the page was open and have not been played
const freshKey = {};      // the same, by the file a play button names
const forms = {}, opened = new Set();   // typed requests and open <details>, kept across redraws
const byId = id => document.getElementById(id), player = byId("player");
const $ = (tag, attrs = {}, ...kids) => {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "value" || k === "checked") el[k] = v;
    else if (v === true) el.setAttribute(k, "");
    else if (v !== false && v != null) el.setAttribute(k, v);
  }
  el.append(...kids.flat().filter(k => k != null && k !== false));
  return el;
};
let sayTimer = null;
function say(text, bad, stay) {   // news clears itself; errors and work in progress stay
  clearTimeout(sayTimer);
  byId("msg").textContent = text; byId("msg").className = bad ? "error" : "muted";
  if (!bad && !stay) sayTimer = setTimeout(() => (byId("msg").textContent = ""), 6000);
}
async function call(path, body) {
  const res = await fetch(path, body ? { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) } : {});
  const data = await res.json();
  if (!res.ok) throw new Error(data.error.message + (data.error.hints ? " (" + data.error.hints.slice(0, 2).join("; ") + ")" : ""));
  return data;
}
const attempt = async (text, fn) => { say(text, false, true); try { say(await fn() || ""); } catch (err) { say(err.message, true); } };
const length = s => s < 90 ? `${Math.round(s)} s` : `${Math.round(s / 60)} min`;
const usable = t => t.status === "candidate" || t.status === "keep";
const busy = () => jobs.filter(j => j.status === "queued" || j.status === "running");

// One player for the page, so the list can redraw while something plays.
function play(file, label) {
  if (fresh.delete(freshKey[file])) document.querySelector(`[data-new="${CSS.escape(file)}"]`)?.remove();
  if (current === file && !player.paused) return player.pause();
  if (current !== file) { player.src = file; current = file; byId("now").textContent = label; }
  player.play();
}
for (const ev of ["play", "pause", "ended"]) player.addEventListener(ev, markPlaying);
function markPlaying() {
  for (const b of document.querySelectorAll("button[data-file]")) {
    const on = b.dataset.file === current && !player.paused;
    b.classList.toggle("playing", on); b.textContent = on ? "❚❚" : "▶";
  }
}
const playButton = (file, label) => $("button", { "data-file": file, "aria-label": "Play " + label, onclick: () => play(file, label) }, "▶");

function fold(key, title, ...kids) {
  return $("details", { open: opened.has(key), ontoggle: ev => ev.target.open ? opened.add(key) : opened.delete(key) },
    $("summary", {}, title), ...kids);
}

async function load() {
  state = await call(api);
  byId("where").textContent = "Takes are in " + state.takes;
  draw();
}
// Redrawing would take the cursor out of a field, so wait until it is left.
const typing = () => byId("list").contains(document.activeElement) && /INPUT|TEXTAREA/.test(document.activeElement.tagName);
const refresh = () => { if (typing()) stale = true; else { stale = false; return load(); } };
byId("list").addEventListener("focusout", () => setTimeout(() => stale && refresh(), 200));

function draw() { drawTabs(); drawQueue(); drawList(); }

// Each entry shows its own jobs. Rows are reused, so their spinners keep turning.
const rows = new Map();
function jobRow(job, ahead) {
  let row = rows.get(job.job);
  if (!row || row.status !== job.status) {
    const icon = { running: $("span", { class: "spinner" }), queued: "⏳", failed: "✗", done: "✓" }[job.status];
    row = { status: job.status, text: $("span") };
    row.el = $("div", { class: "job " + job.status }, icon, $("strong", {}, `take ${job.take}`), row.text);
    rows.set(job.job, row);
  }
  row.text.textContent = {
    running: `generating… ${job.seconds} s` + (job.hint ? ` (${job.hint})` : ""),
    queued: ahead ? `waiting, ${ahead} ahead of it` : "waiting to start",
    failed: `failed: ${job.error}` + (job.hint ? ` (${job.hint})` : ""),
    done: "ready. Click outside the text field to show it.",
  }[job.status];
  return row.el;
}
function drawJobs() {
  const waiting = jobs.filter(j => j.status === "queued");
  for (const slot of document.querySelectorAll("[data-jobs]")) {
    const mine = jobs.filter(j => j.kind + "/" + j.id === slot.dataset.jobs), last = mine.at(-1);
    const entry = state.groups.flatMap(g => g.entries.map(e => [g.kind + "/" + e.id, e])).find(([k]) => k === slot.dataset.jobs)[1];
    const shown = mine.filter(j => j.status === "queued" || j.status === "running" || (j.status === "failed" && j === last)
      || (j.status === "done" && stale && !entry.takes.some(t => t.take === j.take)));
    const els = shown.map(j => jobRow(j, waiting.indexOf(j)));
    if (els.length !== slot.children.length || els.some((el, i) => el !== slot.children[i])) slot.replaceChildren(...els);
    slot.closest("section").classList.toggle("busy", shown.some(j => j.status === "running"));
  }
  const left = busy().length;
  document.title = (left ? `⏳ ${left} · ` : "") + state.title + " · mediagen";
}

function drawTabs() {
  const waiting = g => g.entries.reduce((n, e) => n + e.takes.filter(t => t.status === "candidate").length, 0);
  const active = g => busy().filter(j => j.kind === g.kind).length;
  const views = [["review", "with unreviewed takes"], ["unfilled", "with nothing kept"], ["all", "everything"]];
  byId("tabs").replaceChildren(
    ...state.groups.map((g, i) => $("button", { class: i === tab ? "on" : "", onclick: () => { tab = i; draw(); } }, `${g.title} · ${waiting(g)} to review` + (active(g) ? ` · ${active(g)} generating` : ""))),
    $("input", { type: "search", placeholder: "filter by name", "aria-label": "Filter by name", value: filter, oninput: ev => { filter = ev.target.value.toLowerCase(); drawList(); } }),
    $("select", { "aria-label": "Entries to show", onchange: ev => { show = ev.target.value; drawList(); } },
      views.map(([v, label]) => $("option", { value: v, selected: v === show }, "show " + label))));
}

function needed(g, takes) {
  const pending = busy();
  return g.entries.map(e => ({ e, n: Math.max(0, takes - e.takes.filter(usable).length
    - pending.filter(j => j.kind === g.kind && j.id === e.id).length) })).filter(x => x.n);
}

function drawQueue() {
  const g = state.groups[tab], takes = want[g.kind] ||= 1, todo = needed(g, takes);
  const n = todo.reduce((a, x) => a + x.n, 0), secs = todo.reduce((a, x) => a + x.n * x.e.seconds, 0);
  const left = busy(), running = left.filter(j => j.status === "running"), failed = jobs.filter(j => j.status === "failed");
  const stopped = jobs.filter(j => j.status === "cancelled").length;
  byId("queue").replaceChildren(
    $("div", { class: "row" }, $("label", {}, `Give every ${g.title.toLowerCase()} entry at least `,
        $("input", { type: "number", min: 1, max: 10, value: takes, onchange: ev => { want[g.kind] = Math.max(1, +ev.target.value || 1); drawQueue(); } }), " usable take(s)"),
      $("button", { class: "primary", disabled: !n, onclick: () => fill(g, takes, n, secs) }, n ? `Generate ${n} (${length(secs)} of audio)`.replace(" (0 s of audio)", "") : "Nothing missing")),
    jobs.length ? $("div", { class: "row" },
      $("progress", { max: jobs.length, value: jobs.length - left.length, "aria-label": "Takes generated" }),
      $("span", {}, `${jobs.filter(j => j.status === "done").length} done, ${left.length} to go` + (failed.length ? `, ${failed.length} failed` : "") + (stopped ? `, ${stopped} cancelled` : "")),
      left.length > running.length ? $("button", { onclick: () => attempt("", async () => (await call(api + "/cancel", {})).summary) }, "Cancel what hasn't started") : null) : "",
    // Always one line, so the buttons below do not move as takes finish.
    jobs.length ? $("div", { class: "muted running" }, running.map(j => `${j.id} take ${j.take}, ${j.seconds} s` + (j.hint ? ` (${j.hint})` : "")).join(" · ") || "Idle") : "",
    ...failed.slice(-3).map(j => $("div", { class: "error" }, `${j.id} take ${j.take}: ${j.error}` + (j.hint ? ` (${j.hint})` : ""))));
}

function fill(g, takes, n, secs) {
  if (confirm(`Generate ${n} take(s)${secs ? `, ${length(secs)} of audio` : ""}? This spends credits.`))
    attempt("queueing…", async () => { const r = await call(api + "/fill", { kind: g.kind, takes }); poll(); return r.summary; });
}

let view = "";
function drawList() {
  const g = state.groups[tab];
  if (view !== (view = [tab, show, filter].join())) seen.clear();
  const shown = g.entries.filter(e => (e.id + " " + (e.category || "")).toLowerCase().includes(filter) &&
    (show === "all" || seen.has(e.id) || busy().some(j => j.kind === g.kind && j.id === e.id) || (show === "unfilled" ? !e.takes.some(t => t.status === "keep") : e.takes.some(t => t.status === "candidate"))));
  for (const e of shown) seen.add(e.id);
  byId("list").replaceChildren(...(shown.length ? shown.map(e => entry(g, e)) :
    [$("p", { class: "muted" }, "Nothing to show. Choose “show everything”, or generate some takes above.")]));
  markPlaying();
  drawJobs();
}

function entry(g, e) {
  const order = { candidate: 0, keep: 1, reject: 2, replaced: 3 };
  const takes = [...e.takes].sort((a, b) => order[a.status] - order[b.status] || b.rating - a.rating || b.take - a.take);
  return $("section", {}, $("h2", {}, e.id),
    $("div", { class: "muted" }, [e.category, e.detail].filter(Boolean).join(" · ")),
    e.note && $("div", { class: "muted" }, "Note: " + e.note),
    $("div", { class: "row" }, $("span", { class: "muted" }, "In the game now:"),
      e.playing.length ? e.playing.map(f => $("span", {}, playButton(`/plan/${encodeURIComponent(game)}/playing?file=${encodeURIComponent(f)}`, f), " ", $("span", { class: "muted" }, f))) : "nothing"),
    $("div", { "data-jobs": g.kind + "/" + e.id }), takes.map(t => take(g, e, t)), generator(g, e));
}

function take(g, e, t) {
  const set = changes => attempt(changes.status === "keep" || "start" in changes ? "importing…" : "saving…", async () => {
    const r = await call("/api/call/library_update", { id: t.id, ...changes }); await load(); return (r.notes || ["saved"]).join(" "); });
  const file = "/file/" + t.id, label = t.take ? `take ${t.take}` : t.name, image = t.mime_type.startsWith("image/");
  const key = freshKey[file] = `${g.kind}/${e.id}/${t.take}`;
  return $("div", { class: "take " + t.status },
    $("div", { class: "row" }, image ? $("a", { href: file }, $("img", { src: "/thumb/" + t.id, alt: label, loading: "lazy" })) : playButton(file, `${e.id} ${label}`),
      $("strong", {}, $("a", { href: "/item/" + t.id, title: "everything about this take" }, label)),
      fresh.has(key) && $("span", { class: "pill new", "data-new": file }, "new"),
      $("span", { class: "seg" }, ["candidate", "keep", "reject"].map(s => $("button", { class: (t.status === s ? "on " : "") + s,
        "aria-pressed": String(t.status === s), title: s === "candidate" ? "not reviewed" : s, onclick: () => t.status !== s && set({ status: s }) },
        { candidate: "?", keep: "✓ keep", reject: "✗ reject" }[s]))),
      $("span", { class: "stars" }, [1, 2, 3, 4, 5].map(n => $("button", { class: n <= t.rating ? "on" : "", "aria-label": `${n} star(s)`,
        onclick: () => set({ rating: n === t.rating ? 0 : n }) }, "★"))),
      g.start && [$("label", { class: "muted", title: "seconds into the take where the loop begins" }, "loop starts at ",
          $("input", { type: "number", step: "0.01", min: "0", value: t.start, onchange: ev => set({ start: +ev.target.value }) })),
        $("button", { title: "use the player's position", onclick: () => current === file ? set({ start: player.currentTime }) : say("play this take first, then pause where the loop should begin", true) }, "use playhead")],
      t.file && $("span", { class: "pill" }, "→ " + t.file)),
    fold(t.id, "settings used" + (t.created ? " · " + t.created.slice(0, 16).replace("T", " ") : ""),
      $("dl", {}, Object.entries(t.request || {}).flatMap(([k, v]) => [$("dt", {}, k), $("dd", {}, typeof v === "object" ? JSON.stringify(v) : String(v))])),
      t.request ? $("button", { onclick: () => { forms[e.id] = { ...t.request }; opened.add("gen " + g.kind + e.id); drawList(); } }, "Use these settings for the next take") : "not recorded"));
}

// The form is the request itself, so any field mediagen takes can be in it.
function generator(g, e) {
  const req = { ...e.request, ...forms[e.id] };
  const set = (k, v) => { (forms[e.id] ||= { ...e.request })[k] = v; };
  const field = ([k, v]) => {
    if (typeof v === "boolean") return $("label", {}, $("input", { type: "checkbox", checked: v, onchange: ev => set(k, ev.target.checked) }), " " + k);
    if (typeof v === "number") return $("label", {}, k + " ", $("input", { type: "number", step: "any", value: v, oninput: ev => set(k, ev.target.valueAsNumber) }));
    if (typeof v !== "string") return null;
    return $("label", {}, k + " ", k === "prompt" || k === "text" ? $("textarea", { value: v, oninput: ev => set(k, ev.target.value) }) : $("input", { value: v, size: 30, oninput: ev => set(k, ev.target.value) }));
  };
  const all = Object.entries(req), long = ([k]) => k === "prompt" || k === "text";
  const body = () => ({ kind: g.kind, id: e.id, request: { ...e.request, ...forms[e.id] } });
  return fold("gen " + g.kind + e.id, "Generate another", all.filter(long).map(field),
    $("div", { class: "row" }, all.filter(f => !long(f)).map(field)),
    $("div", { class: "bar" },
      $("button", { class: "primary", onclick: () => attempt("queueing…", async () => { const r = await call(api + "/generate", body()); poll(); return r.summary; }) }, "Generate one take"),
      $("button", { onclick: () => attempt("saving…", async () => { const r = await call(api + "/request", body()); delete forms[e.id]; await load(); return r.summary; }) }, "Save as this entry's settings"),
      $("button", { onclick: () => { delete forms[e.id]; drawList(); } }, "Reset")));
}

let timer = null, polled = false;
async function poll() {
  clearTimeout(timer);
  try {
    const before = new Map(jobs.map(j => [j.job, j.status]));
    jobs = (await call(api + "/jobs")).jobs;
    const changed = jobs.filter(j => polled && before.get(j.job) !== j.status);
    const done = changed.filter(j => j.status === "done"), failed = changed.filter(j => j.status === "failed");
    for (const j of done) fresh.add(`${j.kind}/${j.id}/${j.take}`);
    if (done.length || (stale && !typing())) await refresh();
    else if (changed.length || !polled) typing() ? drawTabs() : draw();
    drawJobs();
    if (failed.length) say(`${failed.at(-1).id} take ${failed.at(-1).take} failed`, true);
    else if (done.length) say(`✓ ${done.map(j => `${j.id} take ${j.take}`).join(", ")} ready`);
    polled = true;
    if (!byId("queue").contains(document.activeElement) || document.activeElement.tagName !== "INPUT") drawQueue();
  } catch (err) { say("mediagen is not answering: " + err.message, true); }
  timer = setTimeout(poll, busy().length ? 1000 : 5000);
}
load().then(poll).catch(err => say(err.message, true));
})();
