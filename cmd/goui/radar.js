// The Radar page: reads the hub API with the token the server put in the page.
// Everything is inserted as text (esc) - node names are metadata, not HTML.
"use strict";

const tok = document.querySelector("meta[name=radar-token]").content;
const $ = (s) => document.querySelector(s);
const esc = (s) =>
  String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));

async function api(path, opts = {}) {
  const r = await fetch(path, {
    ...opts,
    headers: { "X-Radar-Token": tok, "Content-Type": "application/json", ...(opts.headers || {}) },
  });
  const body = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(body.error || r.status + " " + r.statusText);
  return body;
}

function show(tab) {
  document.querySelectorAll("#tabs button").forEach((b) => b.classList.toggle("on", b.dataset.tab === tab));
  document.querySelectorAll("main section").forEach((s) => (s.hidden = s.id !== tab));
  load(tab).catch((e) => ($("#status").textContent = e.message));
}

async function load(tab) {
  $("#status").textContent = "";
  if (tab === "today") {
    await loadIssues();
    const list = incidents;
    $("#incidents").innerHTML = list.length
      ? list
          .map(
            (i) => `<article class="card ${esc(i.state)}">
        <h3>#${esc(i.id)} ${esc(i.cat)} <small>${esc(i.state)}${i.impact ? " · impact " + esc(i.impact) : ""}</small></h3>
        <p>${esc(i.root)}</p>
        ${(i.notes || [])
          .map((n) => `<p class="note">${esc(n.at)} · ${esc(n.who)} · ${esc(n.kind)} ${esc(n.text)}</p>`)
          .join("")}
      </article>`,
          )
          .join("")
      : "<p>No incidents.</p>";
  }
  if (tab === "reports") {
    const cf = await api("/api/radar/config/commitments");
    const tb = $("#commits tbody");
    tb.textContent = "";
    for (const c of cf.commitments || []) {
      const tr = document.createElement("tr");
      for (const v of [c.id, c.ds, c.every, c.by || "", c.tier || ""]) {
        const td = document.createElement("td");
        td.textContent = v;
        tr.appendChild(td);
      }
      tb.appendChild(tr);
    }
  }
  if (tab === "review") {
    const list = await api("/api/radar/suggestions?pending=1");
    const box = $("#suggestions");
    box.innerHTML = list.length
      ? list
          .map(
            (s) => `<article class="card">
        <h3>${esc(s.kind)} ${esc(s.id)} <small>${esc(s.conf || "")}</small></h3>
        <p>${s.edge ? esc(s.edge.from + " → " + s.edge.to + " (" + s.edge.kind + ")") : ""}</p>
        <p class="note">${esc(s.why)}</p>
        <p><button data-decide="${esc(s.id)}:accept">Accept</button> <button data-decide="${esc(s.id)}:reject">Reject</button></p>
      </article>`,
          )
          .join("")
      : "<p>Nothing to review.</p>";
    box.querySelectorAll("[data-decide]").forEach((b) => {
      b.onclick = async () => {
        const [id, op] = b.dataset.decide.split(":");
        const reason = prompt(`Why ${op} ${id}?`) || "";
        try {
          await api("/api/radar/suggestions/" + encodeURIComponent(id) + "/" + op, { method: "POST", body: JSON.stringify({ reason }) });
          load("review");
        } catch (e) {
          $("#status").textContent = e.message;
        }
      };
    });
  }
  if (tab === "columns") {
    const ds = $("#colDS").value.trim();
    const rep = await api("/api/radar/map/columns" + (ds ? "?ds=" + encodeURIComponent(ds) : ""));
    const tb = $("#colTable tbody");
    tb.textContent = "";
    for (const c of rep.columns || []) {
      const tr = document.createElement("tr");
      for (const v of [c.id, c.ds, c.kind]) {
        const td = document.createElement("td");
        td.textContent = v;
        tr.appendChild(td);
      }
      tr.onclick = () => trace(c.id);
      tb.appendChild(tr);
    }
    $("#colTrace").textContent = (rep.columns || []).length + " columns, " + (rep.edges || []).length + " edges (click one to trace it)";
  }
  if (tab === "brief") {
    const rep = await api("/api/radar/brief");
    $("#briefText").textContent = rep.brief;
  }
  if (tab === "alerts") {
    const list = await api("/api/radar/alerts");
    $("#alertList").innerHTML = list.length
      ? list
          .map(
            (a) => `<article class="card ${esc(a.kind)}">
        <h3>${esc(a.kind)} <small>${esc(a.at)} · ${esc(a.tier || "")}</small></h3>
        <p>${esc(a.text)}</p>
      </article>`,
          )
          .join("")
      : "<p>No alerts.</p>";
  }
  if (tab === "warnings") {
    const rep = await api("/api/radar/warnings");
    const card = (w) => `<article class="card ${esc(w.kind)}">
        <h3>${esc(w.kind)} <small>${esc(w.node)}${w.at ? " · " + esc(w.at) : ""}</small></h3>
        ${w.detail ? `<p>${esc(w.detail)}</p>` : ""}
      </article>`;
    const all = [...(rep.runtime || []), ...(rep.volume || [])];
    $("#warningList").innerHTML = all.length ? all.map(card).join("") : "<p>No warnings.</p>";
  }
}

// trace shows one column's upstream and downstream.
async function trace(id) {
  try {
    const rep = await api("/api/radar/map/columns?id=" + encodeURIComponent(id));
    $("#colTrace").innerHTML = `<h4>${esc(id)}</h4>
      <p>upstream: ${esc((rep.upstream || []).join(" ← ") || "none")}</p>
      <p>downstream: ${esc((rep.downstream || []).join(" → ") || "none")}</p>`;
  } catch (e) {
    $("#status").textContent = e.message;
  }
}

document.querySelectorAll("#tabs button").forEach((b) => (b.onclick = () => show(b.dataset.tab)));

$("#mapNow").onclick = () => {
  $("#mapAt").value = "";
  link();
  if ($("#mapNode").value.trim()) $("#mapGo").click();
};

// ---- time travel: as-of value, stepping, play and the issues strip ----

let playTimer = null;
let incidents = [];

const atDate = () => {
  const v = $("#mapAt").value;
  return v ? new Date(v) : new Date();
};

function setAt(d) {
  const pad = (n) => String(n).padStart(2, "0");
  $("#mapAt").value = `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

// link keeps the address bar shareable: ?tab=&node=&at=
function link() {
  const q = new URLSearchParams();
  q.set("tab", document.querySelector("#tabs button.on").dataset.tab);
  if ($("#mapNode").value.trim()) q.set("node", $("#mapNode").value.trim());
  if ($("#mapAt").value) q.set("at", new Date($("#mapAt").value).toISOString());
  history.replaceState(null, "", "?" + q.toString());
}

function shift(deltaMs) {
  setAt(new Date(atDate().getTime() + deltaMs));
  link();
  if ($("#mapNode").value.trim()) $("#mapGo").click();
}

for (const [id, ms] of [["stepBack5", -5], ["stepBack60", -60], ["stepBackDay", -1440], ["stepFwd5", 5], ["stepFwd60", 60], ["stepFwdDay", 1440]]) {
  $("#" + id).onclick = () => shift(ms * 60000);
}

$("#play").onclick = () => {
  if (playTimer) {
    clearInterval(playTimer);
    playTimer = null;
    $("#play").textContent = "▶ play";
    return;
  }
  $("#play").textContent = "❚❚ pause";
  playTimer = setInterval(() => shift(5 * 60000), 1000); // 1 s = 5 min
};

// loadIssues draws one mark per incident over the time it was open; a click
// jumps the map to that moment.
async function loadIssues() {
  incidents = await api("/api/radar/incidents");
  const strip = $("#issues");
  strip.textContent = "";
  if (!incidents.length) return;
  const at = (i) => new Date(i.first);
  const end = (i) => (new Date(i.last) > at(i) ? new Date(i.last) : new Date(at(i).getTime() + 300000));
  const t0 = Math.min(...incidents.map((i) => at(i).getTime()));
  const t1 = Math.max(...incidents.map((i) => end(i).getTime()), t0 + 3600000);
  for (const inc of incidents) {
    const mark = document.createElement("span");
    mark.className = "mark" + (inc.state === "open" ? " bad" : "");
    mark.style.left = ((at(inc).getTime() - t0) / (t1 - t0)) * 100 + "%";
    mark.style.width = Math.max(0.5, ((end(inc).getTime() - at(inc).getTime()) / (t1 - t0)) * 100) + "%";
    mark.title = `#${inc.id} ${inc.cat || ""} ${inc.state}`;
    mark.onclick = () => {
      setAt(at(inc));
      if (inc.root) $("#mapNode").value = inc.root;
      show("map");
      link();
      if ($("#mapNode").value.trim()) $("#mapGo").click();
    };
    strip.appendChild(mark);
  }
}

$("#mapGo").onclick = async () => {
  const n = $("#mapNode").value.trim();
  if (!n) return;
  try {
    const v = $("#mapAt").value;
    const at = v ? "&at=" + encodeURIComponent(new Date(v).toISOString()) : "";
    const base = "?node=" + encodeURIComponent(n) + at;
    let [up, down] = await Promise.all([
      api("/api/radar/map/lineage" + base + "&dir=up"),
      api("/api/radar/map/lineage" + base + "&dir=down"),
    ]);
    // Group lens: keep only the boxes that match one of the group's members.
    const grp = $("#mapGroup").value;
    if (grp) {
      const groups = await api("/api/radar/config/groups");
      const members = (groups[grp] && groups[grp].members) || [];
      const keep = (k) => k === n || inGroup(k, members);
      up = up.filter(keep);
      down = down.filter(keep);
    }
    // A/B compare: what appeared (new) or disappeared (gone) since A.
    let changed = null;
    const b = $("#mapAtB").value;
    if (b) {
      const atB = "&at=" + encodeURIComponent(new Date(b).toISOString());
      const [upB, downB] = await Promise.all([
        api("/api/radar/map/lineage?node=" + encodeURIComponent(n) + atB + "&dir=up"),
        api("/api/radar/map/lineage?node=" + encodeURIComponent(n) + atB + "&dir=down"),
      ]);
      const A = new Set([...up, ...down]);
      const B = new Set([...upB, ...downB]);
      changed = new Map();
      for (const k of B) if (!A.has(k)) changed.set(k, "new");
      for (const k of A) if (!B.has(k)) changed.set(k, "gone");
    }
    $("#mapOut").innerHTML =
      svgLayered(n, up, down, changed) +
      `<p class="note">${up.length} upstream · ${down.length} downstream${at ? " · as of " + esc(new Date(v).toLocaleString()) : ""}${changed ? " · " + changed.size + " changed" : ""}</p>`;
  } catch (e) {
    $("#status").textContent = e.message;
  }
};

// The plan's layers, left to right.
const LAYERS = ["Sources", "Raw", "Staging", "Curated", "Semantic", "Reports"];

// layerOf guesses a map node's layer from its key (the hub knows the real one).
function layerOf(k) {
  if (/^(api|file):/.test(k)) return 0;
  if (/^blob:/.test(k)) return 1;
  if (/^delta:/.test(k)) return 3;
  if (/^sql:/.test(k)) return /(^|[/.])stg\./.test(k) ? 2 : 3;
  if (/^pbi:model:/.test(k)) return 4;
  if (/^pbi:(report|dashboard|ws):/.test(k)) return 5;
  if (/^adf:/.test(k)) return 2;
  return 3;
}

function inGroup(k, members) {
  return members.some((m) => (m.endsWith("*") ? k.startsWith(m.slice(0, -1)) : k === m));
}

// svgLayered draws every box in its layer's column, with an arrow from each
// upstream box to the node and from the node to each downstream box.
function svgLayered(node, up, down, changed) {
  const cap = 60;
  const all = [...new Set([...up, node, ...down])].slice(0, cap);
  const cols = LAYERS.map(() => []);
  for (const k of all) cols[layerOf(k)].push(k);
  for (const c of cols) c.sort();
  const bw = 170, bh = 26, gapX = 30, gapY = 8, pad = 20, head = 22;
  const maxRows = Math.max(...cols.map((c) => c.length), 1);
  const w = LAYERS.length * bw + (LAYERS.length - 1) * gapX + 2 * pad;
  const h = head + maxRows * (bh + gapY) + pad;
  const pos = {};
  cols.forEach((c, ci) => c.forEach((k, i) => (pos[k] = { x: pad + ci * (bw + gapX), y: head + i * (bh + gapY) })));
  const Y = (k) => pos[k].y + bh / 2;
  const line = (a, b) => {
    const x1 = pos[a].x + bw, y1 = Y(a), x2 = pos[b].x, y2 = Y(b);
    if (x2 <= x1) return "";
    return `<line class="arrow" x1="${x1}" y1="${y1}" x2="${x2}" y2="${y2}" marker-end="url(#ah)"/>`;
  };
  let g = `<svg viewBox="0 0 ${w} ${h}" width="100%" role="img" aria-label="layered lineage">`;
  g += `<defs><marker id="ah" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="6" markerHeight="6" orient="auto"><path d="M0,0 L8,4 L0,8 z" fill="currentColor"/></marker></defs>`;
  LAYERS.forEach((l, i) => (g += `<text class="lbl" x="${pad + i * (bw + gapX)}" y="14">${esc(l)}</text>`));
  for (const u of up) if (pos[u]) g += line(u, node);
  for (const d of down) if (pos[d]) g += line(node, d);
  for (const k of all) {
    const p = pos[k];
    const cls = changed && changed.get(k) ? changed.get(k) : "";
    g += `<g class="n ${cls}"><rect class="box" x="${p.x}" y="${p.y}" width="${bw}" height="${bh}" rx="5"/><text x="${p.x + 8}" y="${p.y + 17}">${esc(k.length > 26 ? k.slice(0, 25) + "…" : k)}</text></g>`;
  }
  return g + "</svg>";
}

// loadGroups fills the group lens from the hub's config.
async function loadGroups() {
  try {
    const groups = await api("/api/radar/config/groups");
    const sel = $("#mapGroup");
    for (const name of Object.keys(groups || {}).sort()) {
      const o = document.createElement("option");
      o.value = name;
      o.textContent = name;
      sel.appendChild(o);
    }
  } catch (e) {
    /* no groups yet: the lens stays empty */
  }
}

// svgMap draws three columns: upstream, the node, downstream. Edges are drawn
// from every box of a column to every box of the next (the list is transitive).
function svgMap(node, up, down) {
  const cap = 8;
  const U = up.slice(0, cap).reverse();
  const D = down.slice(0, cap);
  const cols = [U, [node], D];
  const bw = 190, bh = 28, gapX = 80, gapY = 10, pad = 12;
  const rows = Math.max(U.length, 1, D.length);
  const h = rows * (bh + gapY) - gapY + 2 * pad;
  const w = cols.length * bw + (cols.length - 1) * gapX + 2 * pad;
  const X = (i) => pad + i * (bw + gapX);
  const Y = (i, n) => pad + ((rows - n) * (bh + gapY)) / 2 + i * (bh + gapY);
  const mid = (arr, i) => Y(i, arr.length) + bh / 2;
  const label = (k) => (k.length > 28 ? k.slice(0, 27) + "…" : k);
  let g = `<svg viewBox="0 0 ${w} ${h}" width="100%" role="img" aria-label="lineage of ${esc(node)}">`;
  g += `<defs><marker id="ah" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="6" markerHeight="6" orient="auto"><path d="M0,0 L8,4 L0,8 z" fill="currentColor"/></marker></defs>`;
  for (let ci = 0; ci < 2; ci++) {
    cols[ci].forEach((_, fi) =>
      cols[ci + 1].forEach((_, ti) => {
        g += `<line class="arrow" x1="${X(ci) + bw}" y1="${mid(cols[ci], fi)}" x2="${X(ci + 1)}" y2="${mid(cols[ci + 1], ti)}" marker-end="url(#ah)"/>`;
      }),
    );
  }
  cols.forEach((arr, ci) =>
    arr.forEach((k, i) => {
      const y = Y(i, arr.length);
      g += `<g><rect class="box" x="${X(ci)}" y="${y}" width="${bw}" height="${bh}" rx="5"/><text x="${X(ci) + 8}" y="${y + 18}">${esc(label(k))}</text></g>`;
    }),
  );
  return g + "</svg>";
}

$("#etaGo").onclick = async () => {
  const n = $("#etaTarget").value.trim();
  if (!n) return;
  try {
    const due = $("#etaDue").value.trim();
    const rep = await api("/api/radar/eta?target=" + encodeURIComponent(n) + (due ? "&due=" + encodeURIComponent(due) : ""));
    $("#etaOut").innerHTML = `<p>ETA ${esc(rep.eta || "unknown")}${rep.slack ? " · slack " + esc(rep.slack) : ""}</p>
      <h4>critical path</h4><p>${esc((rep.critical_path || []).join(" → "))}</p>`;
  } catch (e) {
    $("#status").textContent = e.message;
  }
};

// boot restores a deep link: ?tab=&node=&at=
(function boot() {
  const q = new URLSearchParams(location.search);
  if (q.get("node")) $("#mapNode").value = q.get("node");
  if (q.get("at")) {
    const d = new Date(q.get("at"));
    if (!isNaN(d)) setAt(d);
  }
  show(q.get("tab") || "today");
  loadGroups();
  if ($("#mapNode").value.trim()) $("#mapGo").click();
})();
