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
    const list = await api("/api/radar/incidents");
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
}

document.querySelectorAll("#tabs button").forEach((b) => (b.onclick = () => show(b.dataset.tab)));

$("#mapNow").onclick = () => {
  $("#mapAt").value = "";
};

$("#mapGo").onclick = async () => {
  const n = $("#mapNode").value.trim();
  if (!n) return;
  try {
    const v = $("#mapAt").value;
    const at = v ? "&at=" + encodeURIComponent(new Date(v).toISOString()) : "";
    const q = "?node=" + encodeURIComponent(n) + at;
    const [up, down] = await Promise.all([
      api("/api/radar/map/lineage" + q + "&dir=up"),
      api("/api/radar/map/lineage" + q + "&dir=down"),
    ]);
    $("#mapOut").innerHTML =
      svgMap(n, up, down) +
      `<p class="note">${up.length} upstream · ${down.length} downstream${at ? " · as of " + esc(new Date(v).toLocaleString()) : ""}</p>`;
  } catch (e) {
    $("#status").textContent = e.message;
  }
};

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

show("today");
