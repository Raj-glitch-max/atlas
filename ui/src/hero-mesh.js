// Full-bleed "Cryptographic Bus" 2D canvas for the hero backdrop.
// Zero dependencies: HiDPI scaled, offscreen-paused via IntersectionObserver,
// and static under prefers-reduced-motion.

const CELL = 48;

export function createHeroMesh(canvas, heroEl) {
  if (!canvas || !heroEl) return { setAlert() {} };
  const ctx = canvas.getContext("2d");
  if (!ctx) return { setAlert() {} };

  const reduce = matchMedia("(prefers-reduced-motion: reduce)").matches;
  const finePointer = matchMedia("(pointer: fine)").matches;

  let W = 0;
  let H = 0;
  let dpr = 1;
  let cols = 0;
  let rows = 0;
  let running = false;
  let visible = true;
  let rafId = 0;
  let alertMode = false;

  const pointer = { x: -9999, y: -9999, active: false };
  const pulses = [];
  const packets = [];

  const randInt = (n) => Math.floor(Math.random() * n);

  function spawnPacket(p) {
    if (cols < 2 || rows < 2) return p || {};
    const horizontal = Math.random() < 0.55;
    const dir = Math.random() < 0.5 ? 1 : -1;
    const gx = randInt(cols);
    const gy = randInt(rows);
    const item = p || {};
    item.x = gx * CELL;
    item.y = gy * CELL;
    item.vx = horizontal ? dir : 0;
    item.vy = horizontal ? 0 : dir;
    item.speed = 1.15 + Math.random() * 1.1; // px/frame normalized to 60fps
    item.len = 28 + Math.random() * 32;      // 28-60px trail
    item.stepsLeft = 1 + randInt(4);
    item.tone = Math.random() < 0.65 ? "cyan" : "emerald";
    return item;
  }

  function resize() {
    dpr = Math.min(window.devicePixelRatio || 1, 2);
    W = heroEl.clientWidth || window.innerWidth;
    H = heroEl.clientHeight || window.innerHeight;
    canvas.width = Math.max(1, Math.floor(W * dpr));
    canvas.height = Math.max(1, Math.floor(H * dpr));
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    cols = Math.max(2, Math.ceil(W / CELL) + 1);
    rows = Math.max(2, Math.ceil(H / CELL) + 1);
    if (!packets.length) {
      for (let i = 0; i < 12; i++) packets.push(spawnPacket());
    }
    if (reduce) drawStatic();
  }

  function drawGridAndSpot() {
    // 1. Base architectural 48px orthogonal grid
    ctx.strokeStyle = "rgba(255, 255, 255, 0.035)";
    ctx.lineWidth = 1;
    ctx.beginPath();
    for (let x = 0; x <= W; x += CELL) {
      const px = x + 0.5;
      ctx.moveTo(px, 0);
      ctx.lineTo(px, H);
    }
    for (let y = 0; y <= H; y += CELL) {
      const py = y + 0.5;
      ctx.moveTo(0, py);
      ctx.lineTo(W, py);
    }
    ctx.stroke();

    // 2. Select crosshair '+' markers
    ctx.strokeStyle = "rgba(255, 255, 255, 0.09)";
    ctx.beginPath();
    for (let gx = 1; gx < cols; gx += 2) {
      for (let gy = 1; gy < rows; gy += 2) {
        const cx = gx * CELL + 0.5;
        const cy = gy * CELL + 0.5;
        ctx.moveTo(cx - 3, cy);
        ctx.lineTo(cx + 3, cy);
        ctx.moveTo(cx, cy - 3);
        ctx.lineTo(cx, cy + 3);
      }
    }
    ctx.stroke();

    // 3. Interactive cursor spotlight (~220px radius in #38bdf8, max ~0.22)
    if (pointer.active && finePointer) {
      const R = 220;
      const g = ctx.createRadialGradient(pointer.x, pointer.y, 0, pointer.x, pointer.y, R);
      g.addColorStop(0, alertMode ? "rgba(251, 113, 133, 0.20)" : "rgba(56, 189, 248, 0.22)");
      g.addColorStop(0.55, alertMode ? "rgba(251, 113, 133, 0.07)" : "rgba(56, 189, 248, 0.08)");
      g.addColorStop(1, "rgba(0, 0, 0, 0)");

      ctx.save();
      ctx.strokeStyle = g;
      ctx.lineWidth = 1;
      ctx.beginPath();
      const xStart = Math.max(0, Math.floor((pointer.x - R) / CELL) * CELL);
      const xEnd = Math.min(W, Math.ceil((pointer.x + R) / CELL) * CELL);
      const yStart = Math.max(0, Math.floor((pointer.y - R) / CELL) * CELL);
      const yEnd = Math.min(H, Math.ceil((pointer.y + R) / CELL) * CELL);
      for (let x = xStart; x <= xEnd; x += CELL) {
        ctx.moveTo(x + 0.5, yStart);
        ctx.lineTo(x + 0.5, yEnd);
      }
      for (let y = yStart; y <= yEnd; y += CELL) {
        ctx.moveTo(xStart, y + 0.5);
        ctx.lineTo(xEnd, y + 0.5);
      }
      ctx.stroke();

      // Highlight crosshair nodes near pointer
      const rgb = alertMode ? "251, 113, 133" : "56, 189, 248";
      for (let gx = Math.max(0, Math.floor((pointer.x - R) / CELL)); gx <= Math.min(cols, Math.ceil((pointer.x + R) / CELL)); gx++) {
        for (let gy = Math.max(0, Math.floor((pointer.y - R) / CELL)); gy <= Math.min(rows, Math.ceil((pointer.y + R) / CELL)); gy++) {
          if ((gx + gy) % 2 !== 0) continue;
          const nx = gx * CELL + 0.5;
          const ny = gy * CELL + 0.5;
          const dist = Math.hypot(nx - pointer.x, ny - pointer.y);
          if (dist < R) {
            const a = (1 - dist / R) * 0.22;
            ctx.strokeStyle = `rgba(${rgb}, ${a.toFixed(3)})`;
            ctx.beginPath();
            ctx.moveTo(nx - 4, ny);
            ctx.lineTo(nx + 4, ny);
            ctx.moveTo(nx, ny - 4);
            ctx.lineTo(nx, ny + 4);
            ctx.stroke();
          }
        }
      }
      ctx.restore();
    }
  }

  function drawStatic() {
    ctx.clearRect(0, 0, W, H);
    drawGridAndSpot();
  }

  let lastTs = 0;
  function frame(ts) {
    if (!running) return;
    rafId = requestAnimationFrame(frame);
    const dt = lastTs ? Math.min(2.5, (ts - lastTs) / 16.67) : 1;
    lastTs = ts;

    ctx.clearRect(0, 0, W, H);
    drawGridAndSpot();

    // Update & render capability packets
    for (const p of packets) {
      const prevX = p.x;
      const prevY = p.y;
      p.x += p.vx * p.speed * dt;
      p.y += p.vy * p.speed * dt;

      // Respawn if off-canvas
      if (p.x < -CELL || p.x > W + CELL || p.y < -CELL || p.y > H + CELL) {
        spawnPacket(p);
        continue;
      }

      // Check intersection crossing for 90-degree turn + node pulse
      const crossedX = p.vx !== 0 && Math.floor(prevX / CELL) !== Math.floor(p.x / CELL);
      const crossedY = p.vy !== 0 && Math.floor(prevY / CELL) !== Math.floor(p.y / CELL);
      if (crossedX || crossedY) {
        p.stepsLeft--;
        if (p.stepsLeft <= 0) {
          const snapX = Math.round(p.x / CELL) * CELL;
          const snapY = Math.round(p.y / CELL) * CELL;
          p.x = snapX;
          p.y = snapY;
          if (p.vx !== 0) {
            p.vx = 0;
            p.vy = Math.random() < 0.5 ? 1 : -1;
          } else {
            p.vy = 0;
            p.vx = Math.random() < 0.5 ? 1 : -1;
          }
          p.stepsLeft = 1 + randInt(4);
          if (pulses.length < 24) {
            pulses.push({ x: snapX + 0.5, y: snapY + 0.5, r: 2, life: 1 });
          }
        }
      }

      const rgb = alertMode
        ? "251, 113, 133"
        : p.tone === "emerald"
          ? "52, 211, 153"
          : "56, 189, 248";

      const tx = p.x - p.vx * p.len;
      const ty = p.y - p.vy * p.len;
      const grad = ctx.createLinearGradient(tx, ty, p.x, p.y);
      grad.addColorStop(0, `rgba(${rgb}, 0)`);
      grad.addColorStop(0.65, `rgba(${rgb}, 0.35)`);
      grad.addColorStop(1, `rgba(${rgb}, 0.88)`);

      ctx.strokeStyle = grad;
      ctx.lineWidth = 1.6;
      ctx.beginPath();
      ctx.moveTo(tx + 0.5, ty + 0.5);
      ctx.lineTo(p.x + 0.5, p.y + 0.5);
      ctx.stroke();

      ctx.fillStyle = `rgba(${rgb}, 0.95)`;
      ctx.beginPath();
      ctx.arc(p.x + 0.5, p.y + 0.5, 1.8, 0, Math.PI * 2);
      ctx.fill();
    }

    // Expanding ring pulses at intersections
    const pulseRGB = alertMode ? "251, 113, 133" : "56, 189, 248";
    for (let i = pulses.length - 1; i >= 0; i--) {
      const ring = pulses[i];
      ring.r += 0.42 * dt;
      ring.life -= 0.03 * dt;
      if (ring.life <= 0) {
        pulses.splice(i, 1);
        continue;
      }
      ctx.strokeStyle = `rgba(${pulseRGB}, ${(ring.life * 0.34).toFixed(3)})`;
      ctx.lineWidth = 1;
      ctx.beginPath();
      ctx.arc(ring.x, ring.y, ring.r, 0, Math.PI * 2);
      ctx.stroke();
    }
  }

  function start() {
    if (reduce || running || !visible) return;
    running = true;
    lastTs = 0;
    rafId = requestAnimationFrame(frame);
  }

  function stop() {
    if (!running) return;
    running = false;
    cancelAnimationFrame(rafId);
  }

  if (finePointer) {
    heroEl.addEventListener("pointermove", (e) => {
      const rect = heroEl.getBoundingClientRect();
      pointer.x = e.clientX - rect.left;
      pointer.y = e.clientY - rect.top;
      pointer.active = true;
      if (reduce) drawStatic();
    }, { passive: true });
    heroEl.addEventListener("pointerleave", () => {
      pointer.active = false;
      if (reduce) drawStatic();
    });
  }

  if ("IntersectionObserver" in window) {
    const io = new IntersectionObserver((entries) => {
      visible = entries[0]?.isIntersecting ?? true;
      if (visible) start();
      else stop();
    }, { threshold: 0.02 });
    io.observe(heroEl);
  }

  window.addEventListener("resize", resize, { passive: true });
  resize();
  if (!reduce) start();

  return {
    setAlert(isAlert) {
      alertMode = Boolean(isAlert);
      if (reduce) drawStatic();
    },
  };
}
