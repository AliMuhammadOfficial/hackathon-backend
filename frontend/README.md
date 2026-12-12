# Alert engine: frontend

One page for traders: create a rule, see what is active, see what has fired. Vite, React, TypeScript,
Tailwind and shadcn/ui, with charts through shadcn's chart component (Recharts).

It talks to the backend only through the HTTP API in the brief, at the same origin. Nothing here is
imported by the backend and nothing from the backend is imported here.

## Run

```sh
pnpm install
pnpm dev        # page on http://localhost:5173, API calls forwarded to http://localhost:8080
pnpm dev:mock   # same page with an in-memory stand-in for the API, no backend needed
pnpm test       # unit tests
pnpm lint
pnpm build      # type check and production build into dist/
```

`BACKEND_URL` changes where `pnpm dev` forwards the API calls.

## Image

`Dockerfile` builds the page and serves it with Caddy. `Caddyfile` serves `/`, `/index.html`,
`/favicon.svg` and `/assets/*` from the build and passes every other path to the backend, so the
API keeps the paths the brief fixes and there is one public address.

| Variable | Default | Meaning |
| --- | --- | --- |
| `SITE_ADDRESS` | `:80` | Caddy site address. A host name turns on automatic HTTPS. |
| `BACKEND_UPSTREAM` | `backend:8080` | Where the API lives. |

While the backend restarts, requests are held for up to 30 seconds and then answered, instead of
failing with `502`.

## Layout

```text
src/api/         types of the API, the fetch client, polling hooks
src/features/    rules (builder, list, backtest), alerts (feed), charts, status (summary tiles)
src/components/  shared frame (panel) and shadcn/ui primitives (ui/)
src/lib/         time and number formatting
mock/            the stand-in API for `pnpm dev:mock`; never part of a build
```

The rule builder edits the API's own JSON (`src/features/rules/condition.ts`), so what is shown
is what is sent. The page never calls `/eval/ticks`.
