// Atlas operator console — a live view of trust state (metrics, delegations,
// audit, graph) against the real atlas-server, with issue + revoke actions and
// auto-refresh. Degrades to a "start the server" panel when offline.
import "./styles.css";
import { createApi } from "./api.js";

const $ = (s, r = document) => r.querySelector(s);
const api = createApi();
let timer = null;

function el(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined && text !== null) node.textContent = String(text);
  return node;
}

function setConn(ok, stats, err) {
  const conn = $("#conn");
  conn.replaceChildren();
  if (ok) {
    conn.appendChild(el("span", "dot ok"));
    conn.appendChild(document.createTextNode("Live Server · " + (stats && stats.trustDomain ? stats.trustDomain : "atlas-server")));
    $("#offline").hidden = true;
    $("#livewrap").hidden = false;
    return;
  }

  conn.appendChild(el("span", "dot warn"));
  const status = err && typeof err.status === "number" ? err.status : 0;
  if (status === 401) {
    conn.appendChild(document.createTextNode("Unauthorized (HTTP 401) — set localStorage.atlasApiKey"));
  } else if (status === 429) {
    conn.appendChild(document.createTextNode("Rate limited (HTTP 429) — retrying…"));
    return;
  } else if (status >= 500) {
    conn.appendChild(document.createTextNode(`Server error (HTTP ${status}) — retrying…`));
  } else {
    conn.appendChild(document.createTextNode("Local Simulation Mode — server unreachable"));
  }
  $("#offline").hidden = false;
  $("#livewrap").hidden = true;
}

function renderStats(s) {
  $("#td").textContent = s.trustDomain || "—";
  $("#rr").textContent = s.revocationR || "—";
  const cards = [
    ["Delegations", s.delegations ?? 0, ""],
    ["Verifications", s.verified ?? 0, `${s.accept ?? 0} accept · ${s.reject ?? 0} reject`],
    ["Revocations", s.revoked ?? 0, ""],
    ["Snapshot age", (s.snapshotAgeSecond || 0).toFixed(1), "sec · bound by R"],
  ];
  const nodes = cards.map(([label, val, detail]) => {
    const m = el("div", "metric");
    m.appendChild(el("div", "l", label));
    m.appendChild(el("div", "v", val));
    m.appendChild(el("div", "d", detail));
    return m;
  });
  $("#stats").replaceChildren(...nodes);
}

function makePill(revoked) {
  const pill = el("span", revoked ? "pill reject" : "pill accept");
  pill.appendChild(el("span", "pd"));
  pill.appendChild(document.createTextNode(revoked ? "REVOKED" : "ACTIVE"));
  return pill;
}

function leaf(id) {
  const s = String(id || "");
  const i = s.lastIndexOf("/");
  return i >= 0 ? s.slice(i + 1) : s;
}

function short(s) {
  const str = String(s || "");
  return str.length > 14 ? str.slice(0, 14) + "…" : str;
}

function renderDelegations(ds) {
  const body = $("#delBody");
  body.replaceChildren();
  if (!ds || !ds.length) {
    const tr = document.createElement("tr");
    const td = el("td", "sub", "no delegations yet — issue one above");
    td.colSpan = 6;
    td.style.padding = "18px";
    tr.appendChild(td);
    body.appendChild(tr);
    return;
  }

  for (const d of ds) {
    const tr = document.createElement("tr");
    tr.appendChild(el("td", "mono", short(d.instance)));
    tr.appendChild(el("td", "mono sub", leaf(d.principal)));
    tr.appendChild(el("td", "mono", leaf(d.delegate)));
    tr.appendChild(el("td", "sub", (d.scope || []).join(", ")));

    const pillTd = document.createElement("td");
    pillTd.appendChild(makePill(Boolean(d.revoked)));
    tr.appendChild(pillTd);

    const actTd = document.createElement("td");
    if (!d.revoked) {
      const btn = el("button", "revbtn", "✗");
      btn.type = "button";
      btn.title = "revoke";
      btn.addEventListener("click", async () => {
        btn.disabled = true;
        try {
          await api.revoke(d.instance);
        } catch (e) {
          flash("revoke failed: " + e.message, true);
        }
        tick();
      });
      actTd.appendChild(btn);
    }
    tr.appendChild(actTd);
    body.appendChild(tr);
  }
}

function renderAudit(evs) {
  $("#auditCount").textContent = evs ? evs.length + " events" : "";
  const container = $("#audit");
  container.replaceChildren();
  if (!evs || !evs.length) {
    const empty = el("div", "sub", "no events yet");
    empty.style.padding = "14px";
    container.appendChild(empty);
    return;
  }
  for (const e of evs) {
    const subject = e.delegate ? leaf(e.delegate) : (e.instance ? short(e.instance) : "");
    const detail = e.decision || e.detail || "";
    const cls = e.decision === "accept" ? "good" : (e.decision === "reject" ? "bad" : "");
    const t = String(e.time || "").slice(11, 19);

    const row = el("div", "arow");
    row.appendChild(el("span", "at", t));
    row.appendChild(el("span", "atype mono", e.type || ""));
    row.appendChild(el("span", "asub mono", subject));
    row.appendChild(el("span", cls ? `adet ${cls}` : "adet", detail));
    container.appendChild(row);
  }
}

function renderGraph(g) {
  const svg = $("#cgraph");
  const W = svg.clientWidth || 800, H = 240;
  svg.setAttribute("viewBox", `0 0 ${W} ${H}`);
  const NS = "http://www.w3.org/2000/svg";
  const svgEl = (t, a) => {
    const e = document.createElementNS(NS, t);
    for (const k in a) e.setAttribute(k, a[k]);
    return e;
  };
  svg.replaceChildren();
  if (!g.edges || !g.edges.length) {
    const empty = svgEl("text", { x: W / 2, y: H / 2, "text-anchor": "middle", fill: "#5A626F", "font-family": "Geist Mono,monospace", "font-size": 12 });
    empty.textContent = "empty graph";
    svg.appendChild(empty);
    return;
  }
  const principals = [...new Set(g.edges.map((e) => e.from))];
  const delegates = [...new Set(g.edges.map((e) => e.to))];
  const posL = {}, posR = {};
  principals.forEach((p, i) => posL[p] = { x: W * 0.18, y: (H / (principals.length + 1)) * (i + 1) });
  delegates.forEach((d, i) => posR[d] = { x: W * 0.82, y: (H / (delegates.length + 1)) * (i + 1) });
  g.edges.forEach((e) => {
    const a = posL[e.from], b = posR[e.to];
    const col = e.revoked ? "#FB7185" : "#7DD3FC";
    const path = svgEl("path", { d: `M ${a.x} ${a.y} C ${(a.x + b.x) / 2} ${a.y}, ${(a.x + b.x) / 2} ${b.y}, ${b.x} ${b.y}`, fill: "none", stroke: col, "stroke-width": 1.4, "stroke-opacity": e.revoked ? .5 : .7, "stroke-dasharray": e.revoked ? "4 4" : "none" });
    svg.appendChild(path);
  });
  const node = (p, label, tint) => {
    svg.appendChild(svgEl("circle", { cx: p.x, cy: p.y, r: 5, fill: tint }));
    const t = svgEl("text", { x: p.x, y: p.y - 12, "text-anchor": "middle", fill: "#C3CAD6", "font-family": "Geist Mono,monospace", "font-size": 11 });
    t.textContent = label;
    svg.appendChild(t);
  };
  principals.forEach((p) => node(posL[p], leaf(p), "#7DD3FC"));
  delegates.forEach((d) => node(posR[d], leaf(d), "#AEB9CC"));
}

function flash(msg, err) {
  const box = $("#issueMsg");
  box.textContent = msg;
  box.className = "form-msg" + (err ? " err" : " ok");
  setTimeout(() => { box.textContent = ""; }, 4000);
}

async function tick() {
  try {
    const [stats, dels, aud, g] = await Promise.all([api.stats(), api.delegations(), api.audit(30), api.graph()]);
    setConn(true, stats);
    renderStats(stats);
    renderDelegations(dels.delegations);
    renderAudit(aud.events);
    renderGraph(g);
  } catch (err) {
    setConn(false, null, err);
  }
}

$("#issueForm").addEventListener("submit", async (e) => {
  e.preventDefault();
  const f = new FormData(e.target);
  const scope = String(f.get("scope")).split(",").map((s) => s.trim()).filter(Boolean);
  try {
    const r = await api.issue({ principal: f.get("principal"), delegate: f.get("delegate"), scope, ttlSeconds: Number(f.get("ttl")) });
    flash("issued " + r.instance);
  } catch (err) {
    flash(err.message, true);
  }
  tick();
});

tick();
timer = setInterval(tick, 3000);
document.addEventListener("visibilitychange", () => {
  if (document.hidden) clearInterval(timer);
  else { tick(); timer = setInterval(tick, 3000); }
});
