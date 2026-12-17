# Atlas — site & operator console (Vite + Vanilla JS/CSS)

Lightweight dark product site and operator console for the Atlas delegation primitive. Zero runtime JS dependencies — built with Vite, vanilla JavaScript, CSS, and bundled Geist fonts (OFL).

## Run

```bash
cd ui
npm install        # first time only (vite devDependency)
npm run dev        # → http://127.0.0.1:5173/
```

Build / preview the production bundle:

```bash
npm run build      # → dist/
npm run preview    # serves dist/ at http://127.0.0.1:4173/
```

## Structure

```text
src/
  main.js      landing page entry point, metrics/lab rendering, /health probe
  styles.css   design system (Geist scale, CSS grid hero, console styles)
  data.js      shared content (metrics, lab, stages)
  verify.js    2D verify console + accept / partition simulation and live mode
  api.js       HTTP client for atlas-server (X-Atlas-Session + optional Bearer key)
  console.js   operator console (/console.html)
public/fonts/  Geist · Geist Mono · Geist Pixel (.woff2, OFL)
```

## Live mode vs. Local Simulation Mode

On load, the UI probes `/health`:

```bash
# terminal 1 — the backend in sandbox mode
go run ./cmd/atlas-server -sandbox -allow-origin http://127.0.0.1:5173

# terminal 2 — the site
cd ui && npm run dev                 # → http://127.0.0.1:5173/
```

- When `/health` responds `200`, the console badge displays **Live Server · `<trustDomain>`** and "Run verification" / "Revoke under partition" hit the real `atlas-server` engine.
- When `atlas-server` is unreachable, the UI shows an explicit **Local Simulation Mode — server unreachable** banner and badge. Point at a different server with `localStorage.atlasApi = "http://host:port"`.

## Operator console

`/console.html` provides a live operator surface: metrics, a delegations table with one-click revoke, an issue form, the audit log, and the trust graph — auto-refreshing every 3s. For a production server guarded with `-api-key`, set `localStorage.atlasApiKey` in the browser console.
