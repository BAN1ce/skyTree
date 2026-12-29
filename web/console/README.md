# SkyTree Console

Read-only operations console for a SkyTree broker: sessions, subscriptions,
delivery, retained messages, will-delay tasks, and cluster state. It consumes
the broker's existing `/api/v1/console/*` and `/api/v1/cluster/*` endpoints and
is served by the broker under `/console`.

Stack: React 19 + Vite + Ant Design + TanStack Query + react-router + i18next
(zh default / en).

## Develop

```bash
npm install
npm run dev   # http://localhost:5175/console/
```

The dev server proxies `/api`, `/metrics`, and `/health` to the broker at
`http://localhost:9526`. Point it elsewhere with `VITE_BROKER_URL`.

Sign in with the broker's `console.username` / `console.password` credentials
(sent as HTTP Basic Auth on every request).

## Build

```bash
npm run build   # emits to ./dist
```

The broker serves `dist/index.html` and `dist/assets/*` at `/console`. Start the
broker from the repository root so the relative path `web/console/dist`
resolves.

## Scripts

- `npm run dev` — Vite dev server with API proxy
- `npm run build` — type-check (`tsc -b`) and production build
- `npm run lint` — oxlint
- `npm run preview` — preview the production build
