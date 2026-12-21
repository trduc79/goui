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

$("#mapGo").onclick = async () => {
  const n = $("#mapNode").value.trim();
  if (!n) return;
  try {
    const q = "?node=" + encodeURIComponent(n);
    const [up, down] = await Promise.all([
      api("/api/radar/map/lineage" + q + "&dir=up"),
      api("/api/radar/map/lineage" + q + "&dir=down"),
    ]);
    const list = (a) => "<ul>" + (a.length ? a.map((x) => `<li>${esc(x)}</li>`).join("") : "<li>none</li>") + "</ul>";
    $("#mapOut").innerHTML = `<h3>${esc(n)}</h3><h4>upstream (where it comes from)</h4>${list(up)}<h4>downstream (what it feeds)</h4>${list(down)}`;
  } catch (e) {
    $("#status").textContent = e.message;
  }
};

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
