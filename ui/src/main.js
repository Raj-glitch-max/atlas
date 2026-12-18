// Entry point for the Atlas landing page. Dependency-free vanilla JS:
// mounts the interactive hero-mesh canvas, drives the Delegation Engine card,
// handles inertia scrolling + bidirectional reveals, wires the verify console,
// and probes /health for live vs. local simulation mode.
import "./styles.css";
import { METRICS, LAB } from "./data.js";
import { initVerify, runVerify, enableLive, setOffline } from "./verify.js";
import { createApi } from "./api.js";
import { createHeroMesh } from "./hero-mesh.js";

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
      <svg class="spk" viewBox="0 0 200 32" preserveAspectRatio="none"><path d="${sparkP(m[4], 200, 28)}" fill="none" stroke="${flat ? "#334155" : "#38bdf8"}" stroke-width="1.5"/>${flat ? "" : `<circle cx="200" cy="${last}" r="2.4" fill="#38bdf8"/>`}</svg></div>`;
  }).join("");
}

function fillLab() {
  const el = $("#labGrid");
  if (!el) return;
  el.innerHTML = LAB.map((l, i) => `<div class="card card-pad feat reveal" style="--reveal-delay:${(i % 3) * 60}ms">
    <div style="color:var(--fg);font-family:var(--mono);font-size:13px">${l[0]}</div>
    <p style="margin:8px 0 16px;font-size:13px">${l[1]}</p>
    ${l[2] === "green" ? '<span class="tag good">● GREEN</span>' : '<span class="tag">○ AWAITING HOST</span>'}</div>`).join("");
}

/* ---------- nav ---------- */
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

/* ---------- hero live delegation engine ---------- */
const CAP_STATES = {
  valid: {
    byte: "a9f3",
    mutated: false,
    revokedId: false,
    verdictCls: "pass",
    verdictOnline: "PASS · verified offline in 38 µs",
    verdictPartitioned: "PASS · issuer unreachable, verified locally (0 egress)",
    checks: {
      sig: ["pass", "✓", "valid"],
      scope: ["pass", "✓", "matched"],
      expiry: ["pass", "✓", "120.0s TTL"],
      rev: ["pass", "✓", "clear"],
    },
  },
  tampered: {
    byte: "ff00",
    mutated: true,
    revokedId: false,
    verdictCls: "reject",
    verdictOnline: "REJECT · ES256 signature mismatch",
    verdictPartitioned: "REJECT · ES256 signature mismatch",
    checks: {
      sig: ["fail", "✕", "mismatch"],
      scope: ["pass", "✓", "matched"],
      expiry: ["pass", "✓", "120.0s TTL"],
      rev: ["pass", "✓", "clear"],
    },
  },
  revoked: {
    byte: "a9f3",
    mutated: false,
    revokedId: true,
    verdictCls: "reject",
    verdictOnline: "REJECT · instance revoked in snapshot",
    verdictPartitioned: "REJECT · instance revoked in snapshot",
    checks: {
      sig: ["pass", "✓", "valid"],
      scope: ["pass", "✓", "matched"],
      expiry: ["pass", "✓", "120.0s TTL"],
      rev: ["fail", "✕", "revoked"],
    },
  },
};

function initHeroEngine(mesh) {
  const card = $("#engineCard");
  const pills = $$("[data-cap-state]");
  const killBtn = $("#killIssuerBtn");
  const verdict = $("#capVerdict");
  const verdictText = $("#capVerdictText");
  const jwsByte = $("#jwsByte");
  const tokenId = $("#capTokenId");
  const ttlEl = $("#capTtl");
  const issuerWire = $("#issuerWire");
  const partBadge = $("#partBadge");
  const verifyWire = $("#verifyWire");
  const verifierBox = $("#verifierBox");
  const verifierSub = $("#verifierSub");
  const packet = $("#jwsPacket");
  const packetHalo = $("#jwsPacketHalo");
  if (!card || !pills.length || !verdict || !verdictText) return;

  let mode = "valid";
  let partitioned = false;
  let ttl = 120.0;
  let scanTimers = [];

  const clearScans = () => {
    scanTimers.forEach((id) => clearTimeout(id));
    scanTimers = [];
    $$(".cap-chk").forEach((r) => r.classList.remove("scanning"));
  };

  const renderVerdict = () => {
    const st = CAP_STATES[mode];
    const isAlert = mode !== "valid";
    verdict.className = `cap-verdict ${st.verdictCls} mono`;
    verdictText.textContent = partitioned ? st.verdictPartitioned : st.verdictOnline;
    card.classList.toggle("is-alert", isAlert);
    mesh.setAlert(isAlert);
    if (verifyWire) verifyWire.classList.toggle("alert", isAlert);
    if (verifierBox) verifierBox.setAttribute("stroke", isAlert ? "rgba(251,113,133,0.5)" : "rgba(52,211,153,0.45)");
    if (verifierSub) {
      verifierSub.textContent = isAlert ? "orders-svc · denied" : "orders-svc · local";
      verifierSub.setAttribute("fill", isAlert ? "#fb7185" : "#34d399");
    }
  };

  const applyChecks = (animate) => {
    clearScans();
    const st = CAP_STATES[mode];
    if (jwsByte) {
      jwsByte.textContent = st.byte;
      jwsByte.classList.toggle("mutated", st.mutated);
    }
    if (tokenId) tokenId.classList.toggle("revoked", st.revokedId);

    const keys = ["sig", "scope", "expiry", "rev"];
    if (!animate || reduce) {
      keys.forEach((k) => {
        const row = $(`[data-chk="${k}"]`);
        const [cls, icon, label] = st.checks[k];
        if (!row) return;
        row.className = `cap-chk ${cls}`;
        $(".chk-ic", row).textContent = icon;
        $(".chk-st", row).textContent = k === "expiry" ? `${ttl.toFixed(1)}s TTL` : label;
      });
      renderVerdict();
      return;
    }

    keys.forEach((k, idx) => {
      const row = $(`[data-chk="${k}"]`);
      if (!row) return;
      scanTimers.push(setTimeout(() => {
        $$(".cap-chk").forEach((r) => r.classList.remove("scanning"));
        row.classList.add("scanning");
        const [cls, icon, label] = st.checks[k];
        row.className = `cap-chk scanning ${cls}`;
        $(".chk-ic", row).textContent = icon;
        $(".chk-st", row).textContent = k === "expiry" ? `${ttl.toFixed(1)}s TTL` : label;
      }, idx * 45));
    });
    scanTimers.push(setTimeout(() => {
      $$(".cap-chk").forEach((r) => r.classList.remove("scanning"));
      renderVerdict();
    }, 180));
  };

  pills.forEach((btn) => {
    btn.addEventListener("click", () => {
      const next = btn.dataset.capState;
      if (!CAP_STATES[next] || next === mode) return;
      mode = next;
      pills.forEach((p) => {
        const active = p === btn;
        p.classList.toggle("active", active);
        p.setAttribute("aria-pressed", String(active));
      });
      applyChecks(true);
    });
  });

  if (killBtn) {
    killBtn.addEventListener("click", () => {
      partitioned = !partitioned;
      killBtn.classList.toggle("active", partitioned);
      killBtn.setAttribute("aria-pressed", String(partitioned));
      if (issuerWire) issuerWire.classList.toggle("partitioned", partitioned);
      if (partBadge) partBadge.setAttribute("opacity", partitioned ? "1" : "0");
      renderVerdict();
    });
  }

  // Live ticking TTL countdown (every 100ms in Valid mode)
  if (!reduce && ttlEl) {
    setInterval(() => {
      if (mode !== "valid") return;
      ttl = ttl <= 0.2 ? 120.0 : +(ttl - 0.1).toFixed(1);
      const formatted = `${ttl.toFixed(1)}s`;
      ttlEl.textContent = formatted;
      const expSt = $('[data-chk="expiry"] .chk-st');
      if (expSt) expSt.textContent = `${formatted} TTL`;
    }, 100);
  }

  // Continuous SVG JWS packet dot along DELEGATE (330) -> VERIFIER (414)
  if (packet && packetHalo) {
    let prog = 0;
    let last = 0;
    let pktVisible = true;
    const stepPacket = (ts) => {
      if (!pktVisible || reduce) return;
      const dt = last ? Math.min(0.05, (ts - last) / 1000) : 0.016;
      last = ts;
      const isAlert = mode !== "valid";
      prog = (prog + dt * (isAlert ? 0.95 : 0.8)) % 1;

      let x;
      if (!isAlert) {
        x = 330 + prog * 84;
      } else {
        // Approach shield at x=406, then rebound slightly on reject
        x = prog < 0.72 ? 330 + (prog / 0.72) * 76 : 406 - ((prog - 0.72) / 0.28) * 18;
      }
      const color = isAlert ? "#fb7185" : prog > 0.78 ? "#34d399" : "#38bdf8";
      const halo = isAlert
        ? "rgba(251,113,133,0.28)"
        : prog > 0.78
          ? "rgba(52,211,153,0.26)"
          : "rgba(56,189,248,0.24)";
      packet.setAttribute("cx", x.toFixed(1));
      packet.setAttribute("fill", color);
      packetHalo.setAttribute("cx", x.toFixed(1));
      packetHalo.setAttribute("fill", halo);
      requestAnimationFrame(stepPacket);
    };

    if ("IntersectionObserver" in window) {
      const pIO = new IntersectionObserver((entries) => {
        const was = pktVisible;
        pktVisible = entries[0]?.isIntersecting ?? true;
        if (pktVisible && !was && !reduce) {
          last = 0;
          requestAnimationFrame(stepPacket);
        }
      }, { threshold: 0.02 });
      pIO.observe(card);
    }
    if (!reduce) requestAnimationFrame(stepPacket);
  }
}

/* ---------- copy quickstart ---------- */
function initCopyQuickstart() {
  const btn = $("#copyQuickstart");
  const code = $("#quickstartCode");
  if (!btn || !code) return;
  btn.addEventListener("click", async () => {
    const lines = $$(".qs-line", code).map((el) => el.textContent.trim());
    const text = lines.length ? lines.join("\n") : code.textContent.trim();
    try {
      await navigator.clipboard.writeText(text);
      btn.textContent = "Copied ✓";
      btn.classList.add("copied");
      setTimeout(() => { btn.textContent = "Copy"; btn.classList.remove("copied"); }, 1500);
    } catch {
      btn.textContent = "Select & copy";
      setTimeout(() => { btn.textContent = "Copy"; }, 1500);
    }
  });
}

/* ---------- inertia scroll, progress rail, nav indicator, reveals, count-up ---------- */
function animateCount(el) {
  const to = parseFloat(el.dataset.to);
  if (isNaN(to) || reduce) return;
  const start = performance.now();
  const dur = 950;
  function step(now) {
    const k = Math.min(1, (now - start) / dur);
    const eased = 1 - Math.pow(1 - k, 3);
    el.textContent = String(Math.round(to * eased));
    if (k < 1) requestAnimationFrame(step);
    else el.textContent = String(to);
  }
  requestAnimationFrame(step);
}

function initScrollEffects(probePromise) {
  if (reduce) {
    $$(".reveal").forEach((el) => el.classList.add("is-visible"));
    return;
  }

  // Top scroll-progress rail
  const prog = document.createElement("div");
  prog.id = "progress";
  document.body.appendChild(prog);

  const updateScrollVisuals = (y) => {
    const max = document.documentElement.scrollHeight - innerHeight;
    prog.style.transform = `scaleX(${max > 0 ? Math.min(1, Math.max(0, y / max)) : 0})`;
  };

  // Weighted inertia wheel & anchor scroller (zero deps)
  let targetY = scrollY;
  let currentY = scrollY;
  let wheelActive = false;

  const maxScroll = () => Math.max(0, document.documentElement.scrollHeight - innerHeight);

  const canInnerScroll = (el, dy) => {
    while (el && el !== document.body && el !== document.documentElement) {
      const st = getComputedStyle(el);
      if ((st.overflowY === "auto" || st.overflowY === "scroll") && el.scrollHeight > el.clientHeight) {
        if (dy < 0 && el.scrollTop > 0) return true;
        if (dy > 0 && el.scrollTop + el.clientHeight < el.scrollHeight - 1) return true;
      }
      el = el.parentElement;
    }
    return false;
  };

  const stepScroll = () => {
    const diff = targetY - currentY;
    if (Math.abs(diff) < 0.45) {
      currentY = targetY;
      window.scrollTo(0, currentY);
      updateScrollVisuals(currentY);
      wheelActive = false;
      return;
    }
    currentY += diff * 0.11;
    window.scrollTo(0, currentY);
    updateScrollVisuals(currentY);
    requestAnimationFrame(stepScroll);
  };

  const scrollToSmooth = (y) => {
    targetY = Math.min(maxScroll(), Math.max(0, y));
    if (!wheelActive) {
      currentY = scrollY;
      wheelActive = true;
      requestAnimationFrame(stepScroll);
    }
  };

  document.documentElement.classList.add("smooth-js");
  addEventListener("wheel", (e) => {
    if (e.ctrlKey || e.metaKey || e.defaultPrevented) return;
    if (e.deltaY === 0 || Math.abs(e.deltaX) > Math.abs(e.deltaY)) return;
    if (document.documentElement.classList.contains("mnav-lock")) return;
    if (canInnerScroll(e.target, e.deltaY)) return;
    e.preventDefault();
    const mult = e.deltaMode === 1 ? 32 : e.deltaMode === 2 ? innerHeight * 0.85 : 1;
    if (!wheelActive) currentY = scrollY;
    targetY = Math.min(maxScroll(), Math.max(0, (wheelActive ? targetY : scrollY) + e.deltaY * mult));
    if (!wheelActive) {
      wheelActive = true;
      requestAnimationFrame(stepScroll);
    }
  }, { passive: false });

  addEventListener("scroll", () => {
    if (!wheelActive) {
      currentY = scrollY;
      targetY = scrollY;
      updateScrollVisuals(scrollY);
    }
  }, { passive: true });
  addEventListener("resize", () => {
    if (!wheelActive) updateScrollVisuals(scrollY);
  }, { passive: true });
  updateScrollVisuals(scrollY);

  // Subtle cursor spotlight, card pointer-tracking glow, and magnetic CTAs
  if (matchMedia("(pointer:fine)").matches) {
    const spot = document.createElement("div");
    spot.id = "spot";
    document.body.appendChild(spot);
    let sx = 0, sy = 0, spotQueued = false;
    addEventListener("pointermove", (e) => {
      sx = e.clientX; sy = e.clientY;
      if (!spotQueued) {
        spotQueued = true;
        requestAnimationFrame(() => {
          spot.style.setProperty("--mx", sx + "px");
          spot.style.setProperty("--my", sy + "px");
          spotQueued = false;
        });
      }
    }, { passive: true });
    requestAnimationFrame(() => spot.classList.add("on"));

    $$(".card").forEach((card) => {
      card.addEventListener("pointermove", (e) => {
        const r = card.getBoundingClientRect();
        card.style.setProperty("--cx", ((e.clientX - r.left) / r.width * 100) + "%");
        card.style.setProperty("--cy", ((e.clientY - r.top) / r.height * 100) + "%");
      }, { passive: true });
    });

    $$(".cta-btn.primary").forEach((btn) => {
      let mx = 0, my = 0, tx = 0, ty = 0, mraf = 0;
      const tick = () => {
        mx += (tx - mx) * 0.16;
        my += (ty - my) * 0.16;
        btn.style.transform = `translate3d(${mx.toFixed(2)}px, ${my.toFixed(2)}px, 0)`;
        if (Math.abs(tx - mx) > 0.08 || Math.abs(ty - my) > 0.08) {
          mraf = requestAnimationFrame(tick);
        } else {
          btn.style.transform = tx === 0 && ty === 0 ? "" : `translate3d(${tx}px, ${ty}px, 0)`;
          mraf = 0;
        }
      };
      btn.addEventListener("pointermove", (e) => {
        const r = btn.getBoundingClientRect();
        tx = ((e.clientX - (r.left + r.width / 2)) / r.width) * 10;
        ty = ((e.clientY - (r.top + r.height / 2)) / r.height) * 6;
        if (!mraf) mraf = requestAnimationFrame(tick);
      });
      btn.addEventListener("pointerleave", () => {
        tx = 0; ty = 0;
        if (!mraf) mraf = requestAnimationFrame(tick);
      });
    });
  }

  // Offset-aware anchor smooth-scroll using the inertia scroller
  $$('a[href^="#"]').forEach((a) => {
    a.addEventListener("click", (e) => {
      const id = a.getAttribute("href");
      if (!id || id.length < 2) return;
      const target = document.querySelector(id);
      if (!target) return;
      e.preventDefault();
      scrollToSmooth(target.getBoundingClientRect().top + scrollY - 64);
    });
  });

  // Active section nav + gliding indicator
  const navLinks = $(".nav .links");
  const navInd = navLinks ? Object.assign(document.createElement("span"), { className: "nav-ind" }) : null;
  if (navLinks && navInd) navLinks.appendChild(navInd);
  let activeLink = null;
  const moveInd = (a) => {
    if (!navInd || !a) return;
    navInd.style.transform = `translateX(${a.offsetLeft}px)`;
    navInd.style.width = a.offsetWidth + "px";
    navInd.style.opacity = "1";
  };

  if ("IntersectionObserver" in window) {
    const anchorLinks = $$('.nav .links a[href^="#"]');
    const linkBySec = new Map();
    anchorLinks.forEach((a) => {
      const href = a.getAttribute("href");
      if (!href || href.length < 2) return;
      const sec = document.querySelector(href);
      if (sec) linkBySec.set(sec, a);
    });
    const navIO = new IntersectionObserver((entries) => {
      for (const entry of entries) {
        if (entry.isIntersecting) {
          const a = linkBySec.get(entry.target);
          if (a) {
            anchorLinks.forEach((x) => x.classList.remove("active"));
            a.classList.add("active");
            activeLink = a;
            moveInd(a);
          }
        }
      }
    }, { rootMargin: "-35% 0px -50% 0px" });
    linkBySec.forEach((_, sec) => navIO.observe(sec));
    addEventListener("resize", () => moveInd(activeLink), { passive: true });

    // Two-observer bidirectional reveal hysteresis (never unobserve!)
    const onEnter = (entries) => {
      for (const entry of entries) {
        if (!entry.isIntersecting) continue;
        const el = entry.target;
        const wasVisible = el.classList.contains("is-visible");
        el.classList.add("is-visible");
        if (!wasVisible && el.id === "metrics") {
          $$(".metric .n[data-to]", el).forEach(animateCount);
        }
      }
    };

    const enterIO = new IntersectionObserver(onEnter, {
      threshold: 0.12,
      rootMargin: "0px 0px -6% 0px",
    });
    const tallEnterIO = new IntersectionObserver(onEnter, {
      threshold: 0.04,
      rootMargin: "0px 0px -4% 0px",
    });
    const exitIO = new IntersectionObserver((entries) => {
      for (const entry of entries) {
        if (entry.isIntersecting) continue;
        const el = entry.target;
        el.classList.remove("is-visible");
        el.dataset.revealFrom = entry.boundingClientRect.top > 0 ? "bottom" : "top";
        if (el.id === "metrics") {
          $$(".metric .n[data-to]", el).forEach((n) => { n.textContent = "0"; });
        }
      }
    }, { threshold: 0 });

    const vh = innerHeight || 800;
    $$(".reveal").forEach((el) => {
      el.dataset.revealFrom = "bottom";
      if (el.offsetHeight > vh * 0.72) {
        tallEnterIO.observe(el);
      } else {
        enterIO.observe(el);
      }
      exitIO.observe(el);
    });

    const cns = $("#verify .console");
    if (cns) {
      const cnsIO = new IntersectionObserver(async (entries) => {
        if (entries[0]?.isIntersecting) {
          cnsIO.disconnect();
          if (probePromise) await probePromise;
          setTimeout(runVerify, 280);
        }
      }, { threshold: 0.25 });
      cnsIO.observe(cns);
    }
  } else {
    $$(".reveal").forEach((el) => el.classList.add("is-visible"));
  }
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
  if (!reduce) document.documentElement.classList.add("anim");
  fillMetrics();
  fillLab();
  initVerify();
  initNav();
  initMobileNav();
  const mesh = createHeroMesh($("#hero-mesh"), $(".hero"));
  initHeroEngine(mesh);
  initCopyQuickstart();
  const probePromise = probeServer();
  initScrollEffects(probePromise);
  requestAnimationFrame(() => document.body.classList.add("ready"));
}

if (document.readyState === "loading") {
  document.addEventListener("DOMContentLoaded", init);
} else {
  init();
}
