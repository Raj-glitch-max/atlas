// Entry point for the Atlas landing page. Dependency-free vanilla JS:
// renders static metrics/lab data, wires the interactive verify console,
// checks /health for live vs. local simulation mode, and handles mobile nav
// and progressive reveal-on-scroll.
import "./styles.css";
import { METRICS, LAB } from "./data.js";
import { initVerify, enableLive, setOffline } from "./verify.js";
import { createApi } from "./api.js";

const $ = (s, r = document) => r.querySelector(s);
const $$ = (s, r = document) => [...r.querySelectorAll(s)];
const reduce = matchMedia("(prefers-reduced-motion: reduce)").matches;

/* ---------- static content ---------- */
function sparkP(v, w, h) {
  const mn = Math.min(...v), mx = Math.max(...v), r = (mx - mn) || 1;
  return v.map((x, i) => `${i ? "L" : "M"} ${(i / (v.length - 1)) * w} ${h - ((x - mn) / r) * (h - 5) - 2}`).join(" ");
}

function fillMetrics() {
  const el = $("#metrics");
  if (!el) return;
  el.innerHTML = METRICS.map((m) => {
    const flat = Math.min(...m[4]) === Math.max(...m[4]);
    const mn = Math.min(...m[4]), mx = Math.max(...m[4]);
    const last = 32 - ((m[4][m[4].length - 1] - mn) / ((mx - mn) || 1)) * 28 - 2;
    return `<div class="metric"><div class="l">${m[0]}</div><div class="v"><span class="n" data-to="${m[1]}">${m[1]}</span><span class="u"> ${m[2]}</span></div><div class="d">${m[3]}</div>
      <svg class="spk" viewBox="0 0 200 32" preserveAspectRatio="none"><path d="${sparkP(m[4], 200, 28)}" fill="none" stroke="${flat ? "#39404b" : "#7DD3FC"}" stroke-width="1.5"/>${flat ? "" : `<circle cx="200" cy="${last}" r="2.4" fill="#7DD3FC"/>`}</svg></div>`;
  }).join("");
}

function fillLab() {
  const el = $("#labGrid");
  if (!el) return;
  el.innerHTML = LAB.map((l) => `<div class="card card-pad feat">
    <div style="color:var(--fg);font-family:var(--mono);font-size:13px">${l[0]}</div>
    <p style="margin:8px 0 16px;font-size:13px">${l[1]}</p>
    ${l[2] === "green" ? '<span class="tag good">● GREEN</span>' : '<span class="tag">○ AWAITING HOST</span>'}</div>`).join("");
}

/* ---------- nav + smooth anchors ---------- */
function initNav() {
  const nav = $("#nav");
  if (!nav) return;
  const on = () => nav.classList.toggle("stuck", scrollY > 24);
  on();
  addEventListener("scroll", on, { passive: true });
}

function initMobileNav() {
  const btn = $("#mbtn"), ov = $("#mnav");
  if (!btn || !ov) return;
  const links = $$("a", ov);
  const open = () => {
    ov.hidden = false;
    requestAnimationFrame(() => ov.classList.add("open"));
    btn.classList.add("x");
    btn.setAttribute("aria-expanded", "true");
    document.documentElement.classList.add("mnav-lock");
  };
  const close = () => {
    if (ov.hidden) return;
    ov.classList.remove("open");
    btn.classList.remove("x");
    btn.setAttribute("aria-expanded", "false");
    document.documentElement.classList.remove("mnav-lock");
    setTimeout(() => { ov.hidden = true; }, 260);
  };
  btn.addEventListener("click", () => (btn.classList.contains("x") ? close() : open()));
  ov.addEventListener("click", (e) => { if (e.target.closest("a")) close(); });
  addEventListener("keydown", (e) => {
    if (ov.hidden) return;
    if (e.key === "Escape") { close(); btn.focus(); }
    else if (e.key === "Tab") {
      const f = [btn, ...links], first = f[0], last = f[f.length - 1];
      if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus(); }
      else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
    }
  });
  addEventListener("resize", () => { if (innerWidth > 820) close(); });
}

/* ---------- hero capability verification card ---------- */
const CAP_STATES = {
  valid: {
    cls: "pass",
    text: "PASS — signature + scope verified offline",
  },
  tampered: {
    cls: "reject",
    text: "REJECT — signature mismatch",
  },
  revoked: {
    cls: "reject",
    text: "REJECT — revoked in snapshot",
  },
};

function initHeroCard() {
  const pills = $$("[data-cap-state]");
  const verdict = $("#capVerdict");
  const verdictText = $("#capVerdictText");
  if (!pills.length || !verdict || !verdictText) return;

  pills.forEach((btn) => {
    btn.addEventListener("click", () => {
      const state = CAP_STATES[btn.dataset.capState];
      if (!state) return;
      pills.forEach((p) => {
        const active = p === btn;
        p.classList.toggle("active", active);
        p.setAttribute("aria-pressed", String(active));
      });
      verdict.className = `cap-verdict ${state.cls} mono`;
      verdictText.textContent = state.text;
    });
  });
}

/* ---------- copy quickstart ---------- */
function initCopyQuickstart() {
  const btn = $("#copyQuickstart");
  const code = $("#quickstartCode");
  if (!btn || !code) return;
  btn.addEventListener("click", async () => {
    const text = code.textContent.trim();
    try {
      await navigator.clipboard.writeText(text);
      const prev = btn.textContent;
      btn.textContent = "Copied";
      btn.classList.add("copied");
      setTimeout(() => { btn.textContent = prev; btn.classList.remove("copied"); }, 1600);
    } catch {
      btn.textContent = "Select & copy";
      setTimeout(() => { btn.textContent = "Copy"; }, 1600);
    }
  });
}

/* ---------- reveal-on-scroll (native IntersectionObserver) ---------- */
function initReveals() {
  const els = $$(".reveal");
  if (reduce || !("IntersectionObserver" in window)) {
    els.forEach((el) => el.classList.add("in"));
    return;
  }
  document.documentElement.classList.add("anim");
  const io = new IntersectionObserver((entries) => {
    for (const entry of entries) {
      if (entry.isIntersecting) {
        entry.target.classList.add("in");
        io.unobserve(entry.target);
      }
    }
  }, { threshold: 0.08, rootMargin: "0px 0px -40px 0px" });
  els.forEach((el) => io.observe(el));
}

/* ---------- live server probe ---------- */
async function probeServer() {
  try {
    const api = createApi();
    const h = await api.health();
    if (h.ok) {
      const v = await api.version().catch(() => null);
      enableLive(api, v);
      return;
    }
  } catch { /* fall through to offline banner */ }
  setOffline();
}

/* ---------- init ---------- */
function init() {
  document.body.classList.add("ready");
  fillMetrics();
  fillLab();
  initVerify();
  initNav();
  initMobileNav();
  initHeroCard();
  initCopyQuickstart();
  initReveals();
  probeServer();
}

if (document.readyState === "loading") {
  document.addEventListener("DOMContentLoaded", init);
} else {
  init();
}
