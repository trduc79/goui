// The Radar page: reads the hub API with the token the server put in the page.
// Everything is inserted as text (esc) - node names are metadata, not HTML.
"use strict";

const tok = document.querySelector("meta[name=radar-token]").content;
const $ = (s) => document.querySelector(s);
const esc = (s) =>
  String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
let commitETag = "";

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
    const r = await fetch("/api/radar/config/commitments", { headers: { "X-Radar-Token": tok } });
    const cf = await r.json();
    if (!r.ok) throw new Error(cf.error || r.status + " " + r.statusText);
    commitETag = r.headers.get("ETag") || "";
    $("#commitJSON").value = JSON.stringify({ ...cf, commitments: cf.commitments || [] }, null, 2);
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
  if (tab === "timeline") await loadHistory();
  if (tab === "review") {
    const list = (await api("/api/radar/suggestions?pending=1")) || [];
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
    const list = (await api("/api/radar/alerts")) || [];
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

$("#commitSave").onclick = async () => {
  const reason = $("#commitReason").value.trim();
  if (!reason) {
    $("#status").textContent = "A reason is required before saving commitments.";
    return;
  }
  try {
    const value = JSON.parse($("#commitJSON").value);
    if (!value || !Array.isArray(value.commitments)) throw new Error("Expected an object with a commitments array.");
    await api("/api/radar/config/commitments", {
      method: "POST",
      headers: { "If-Match": commitETag },
      body: JSON.stringify({ value, reason }),
    });
    $("#commitReason").value = "";
    await load("reports");
  } catch (e) {
    $("#status").textContent = e.message;
  }
};

async function loadHistory() {
  const q = new URLSearchParams({ limit: "50" });
  const node = $("#historyNode").value.trim();
  if (node) q.set("node", node);
  const at = $("#historyAt").value;
  if (at) q.set("at", new Date(at).toISOString());
  const rep = await api("/api/radar/history?" + q.toString());
  const runs = (rep.runs || []).map((r) =>
    `<article class="card"><h4>${esc(r.node)} · ${esc(r.status)}</h4><p>${esc(r.start)}${r.end && !r.end.startsWith("0001-") ? " → " + esc(r.end) : ""}</p></article>`);
  const updates = (rep.updates || []).map((u) =>
    `<article class="card"><h4>${esc(u.ds)} · ${esc(u.period)}</h4><p>arrived ${esc(u.t)} · seen ${esc(u.seen)} · ${esc(u.how)}${u.probe ? " · probe " + esc(u.probe) : ""}</p></article>`);
  $("#historyOut").innerHTML = `<h3>Runs</h3>${runs.join("") || "<p>No runs.</p>"}<h3>Dataset updates</h3>${updates.join("") || "<p>No updates.</p>"}`;
}

$("#historyGo").onclick = () => loadHistory().catch((e) => ($("#status").textContent = e.message));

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
  incidents = (await api("/api/radar/incidents")) || [];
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

let mapRequest = 0;

async function flowAt(node, at) {
  const base = "?node=" + encodeURIComponent(node) + at;
  const [up, down] = await Promise.all([
    api("/api/radar/map/lineage" + base + "&dir=up"),
    api("/api/radar/map/lineage" + base + "&dir=down"),
  ]);
  return { up: up || [], down: down || [] };
}

// The lineage response is transitive. Depth-one queries supply the real
// connections among the visible nodes without inventing root-to-leaf edges.
async function flowEdges(nodes, at) {
  const visible = new Set(nodes);
  const edges = [];
  for (let i = 0; i < nodes.length; i += 8) {
    const batch = await Promise.all(nodes.slice(i, i + 8).map(async (from) => {
      const down = await api("/api/radar/map/lineage?node=" + encodeURIComponent(from) + at + "&dir=down&depth=1");
      return (down || []).filter((to) => visible.has(to)).map((to) => ({ from, to }));
    }));
    edges.push(...batch.flat());
  }
  return edges;
}

function flowNodes(node, up, down, cap) {
  const nodes = [node], seen = new Set(nodes);
  for (let i = 0; nodes.length < cap && (i < up.length || i < down.length); i++) {
    for (const k of [up[i], down[i]]) {
      if (k !== undefined && !seen.has(k) && nodes.length < cap) {
        seen.add(k);
        nodes.push(k);
      }
    }
  }
  return nodes;
}

$("#mapGo").onclick = async () => {
  const request = ++mapRequest;
  const n = $("#mapNode").value.trim();
  if (!n) return;
  try {
    const v = $("#mapAt").value;
    const at = v ? "&at=" + encodeURIComponent(new Date(v).toISOString()) : "";
    let { up, down } = await flowAt(n, at);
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
    const cap = 60;
    const nodesA = flowNodes(n, up, down, cap);
    let nodes = nodesA;
    let truncated = new Set([n, ...up, ...down]).size > cap;
    let changed = null, edgeChanges = null;
    const b = $("#mapAtB").value;
    let edges;
    if (b) {
      const atB = "&at=" + encodeURIComponent(new Date(b).toISOString());
      let { up: upB, down: downB } = await flowAt(n, atB);
      if (grp) {
        const groups = await api("/api/radar/config/groups");
        const members = (groups[grp] && groups[grp].members) || [];
        const keep = (k) => k === n || inGroup(k, members);
        upB = upB.filter(keep);
        downB = downB.filter(keep);
      }
      const A = new Set([...up, ...down]);
      const B = new Set([...upB, ...downB]);
      changed = new Map();
      for (const k of B) if (!A.has(k)) changed.set(k, "new");
      for (const k of A) if (!B.has(k)) changed.set(k, "gone");
      const nodesB = flowNodes(n, upB, downB, cap);
      nodes = flowNodes(n, nodesA.slice(1), nodesB.slice(1), cap);
      truncated = new Set([n, ...up, ...down, ...upB, ...downB]).size > cap;
      const visible = new Set(nodes);
      const [edgesA, edgesB] = await Promise.all([
        flowEdges(nodesA.filter((k) => visible.has(k)), at),
        flowEdges(nodesB.filter((k) => visible.has(k)), atB),
      ]);
      edges = [...edgesA];
      const key = (e) => JSON.stringify([e.from, e.to]);
      const aKeys = new Set(edgesA.map(key)), bKeys = new Set(edgesB.map(key));
      edgeChanges = new Map();
      for (const e of edgesB) if (!aKeys.has(key(e))) edgeChanges.set(key(e), "new");
      for (const e of edgesA) if (!bKeys.has(key(e))) edgeChanges.set(key(e), "gone");
      edges.push(...edgesB.filter((e) => !aKeys.has(key(e))));
    } else {
      edges = await flowEdges(nodes, at);
    }
    if (request !== mapRequest) return;
    $("#mapOut").innerHTML =
      svgFlow(n, nodes, edges, up, down, changed, edgeChanges) +
      `<p class="note">${up.length} upstream · ${down.length} downstream · ${edges.length} visible edges${truncated ? " · showing up to " + cap + " nodes" : ""}${at ? " · as of " + esc(new Date(v).toLocaleString()) : ""}${changed ? " · " + changed.size + " nodes changed, " + edgeChanges.size + " edges changed" : ""}</p>`;
  } catch (e) {
    if (request === mapRequest) $("#status").textContent = e.message;
  }
};

function inGroup(k, members) {
  return members.some((m) => (m.endsWith("*") ? k.startsWith(m.slice(0, -1)) : k === m));
}

function svgFlow(node, nodes, edges, up, down, changed, edgeChanges) {
  const bw = 190, bh = 28, gapX = 90, gapY = 12, pad = 20, head = 26;
  const rank = new Map([[node, 0]]);
  const neighbors = (k, upstream) => edges
    .filter((e) => (upstream ? e.to : e.from) === k)
    .map((e) => upstream ? e.from : e.to);
  for (const upstream of [true, false]) {
    let level = [node];
    for (let d = 1; level.length && d <= nodes.length; d++) {
      const next = [];
      for (const k of level) {
        for (const v of neighbors(k, upstream)) {
          if (!rank.has(v)) {
            rank.set(v, upstream ? -d : d);
            next.push(v);
          }
        }
      }
      level = next;
    }
  }
  const upstream = new Set(up);
  for (const k of nodes) if (!rank.has(k)) rank.set(k, upstream.has(k) ? -1 : 1);
  const min = Math.min(...rank.values()), max = Math.max(...rank.values());
  const cols = Array.from({ length: max - min + 1 }, () => []);
  for (const k of nodes) cols[rank.get(k) - min].push(k);
  for (const c of cols) c.sort();
  const maxRows = Math.max(...cols.map((c) => c.length), 1);
  const w = cols.length * bw + (cols.length - 1) * gapX + 2 * pad;
  const h = head + maxRows * (bh + gapY) + pad;
  const pos = new Map();
  cols.forEach((c, ci) => c.forEach((k, i) => pos.set(k, { x: pad + ci * (bw + gapX), y: head + i * (bh + gapY) })));
  let g = `<svg viewBox="0 0 ${w} ${h}" width="${w}" role="img" aria-label="directed lineage of ${esc(node)}">`;
  g += `<defs><marker id="ah" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="6" markerHeight="6" orient="auto"><path d="M0,0 L8,4 L0,8 z" fill="currentColor"/></marker></defs>`;
  cols.forEach((_, i) => {
    const d = i + min;
    g += `<text class="lbl" x="${pad + i * (bw + gapX)}" y="15">${d < 0 ? "Upstream " + -d : d > 0 ? "Downstream " + d : "Selected"}</text>`;
  });
  for (const e of edges) {
    const a = pos.get(e.from), b = pos.get(e.to);
    if (!a || !b) continue;
    const forward = b.x > a.x, same = b.x === a.x;
    const x1 = a.x + (forward || same ? bw : 0), x2 = b.x + (forward ? 0 : bw);
    const y1 = a.y + bh / 2, y2 = b.y + bh / 2;
    const bend = same ? x1 + gapX / 2 : (x1 + x2) / 2;
    const path = e.from === e.to
      ? `M${x1} ${y1} C${bend} ${y1 - bh}, ${bend} ${y1 + bh}, ${x2} ${y2}`
      : `M${x1} ${y1} C${bend} ${y1}, ${bend} ${y2}, ${x2} ${y2}`;
    const cls = edgeChanges && edgeChanges.get(JSON.stringify([e.from, e.to])) || "";
    g += `<path class="arrow ${cls}" d="${path}" marker-end="url(#ah)"><title>${esc(e.from)} → ${esc(e.to)}</title></path>`;
  }
  for (const k of nodes) {
    const p = pos.get(k);
    const cls = changed && changed.get(k) ? changed.get(k) : "";
    g += `<g class="n ${cls}"><title>${esc(k)}</title><rect class="box" x="${p.x}" y="${p.y}" width="${bw}" height="${bh}" rx="5"/><text x="${p.x + 8}" y="${p.y + 18}">${esc(k.length > 29 ? k.slice(0, 28) + "…" : k)}</text></g>`;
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
