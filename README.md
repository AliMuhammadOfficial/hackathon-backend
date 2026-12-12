# Alert engine

Users post rules; the engine checks them against live Twelve Data prices, the candles it builds from
those prices, daily candles and fundamentals, and records one alert each time a rule becomes true.
Built for the Twelve Data backend hackathon of 12 December 2026. The task is in
[docs/brief.md](docs/brief.md).

Public URL: <https://td.quantlixtech.com>. The page is at `/` and the API on the same origin, for
example <https://td.quantlixtech.com/openapi.json>.

- `backend/`: the engine. Go 1.27, one binary (`alertengine serve`), PostgreSQL 17.
- `frontend/`: the page for traders, served at `/` next to the API.
- `GET /openapi.json` describes every endpoint and the rule schema for people and agents. The document
  is `backend/app/platform/httpx/openapi.json`; a test fails when a route is missing from it.

## Run it

With Docker:

```sh
cp .env.example .env            # set TD_API_KEY; set POSTGRES_PASSWORD before the first start
docker compose up -d --build    # page and API on http://localhost
```

- Other ports: `HTTP_PORT=8088 HTTPS_PORT=8443 docker compose up -d --build`.
- HTTPS: set `SITE_ADDRESS` in `.env` to the public host name. Caddy then gets a certificate itself.
- Deploy to a VM that has Docker: set `DEPLOY_HOST=user@host` in `.env`, then `scripts/deploy.sh all`
  (or `backend`, or `frontend`). Volumes are never touched.
- A Twelve Data key allows few WebSocket connections. Run one engine per key with the stream on, and
  start any other stack with `STREAM_ENABLED=false`.

The backend alone, against the compose database:

```sh
docker compose up -d db
cd backend
set -a; . ../.env; set +a       # TD_API_KEY
export DATABASE_URL="postgres://engine:${POSTGRES_PASSWORD:-engine}@localhost:${DB_PORT:-5432}/engine?sslmode=disable"
go run . serve                  # API on :8080; the schema is applied at start
```

Settings are flags of `serve` or environment variables; a flag wins.

| Variable | Default | Meaning |
| --- | --- | --- |
| `DATABASE_URL` | none, required | PostgreSQL URL |
| `TD_API_KEY` | none, required | Twelve Data key. It travels only in request headers. |
| `ADDR` | `:8080` | HTTP listen address |
| `CREDITS_PER_MINUTE` | `610` | REST credits the engine may spend in one clock minute |
| `STREAM_ENABLED` | `true` | Keep the Twelve Data WebSocket open |
| `WS_MAX_SYMBOLS` | `500` | Most symbols subscribed at once |

Checks:

```sh
sh backend/scripts/check.sh                 # gofmt, go vet, golangci-lint (default settings), go test -race, in Docker
python evals/run_evals.py --cases evals/public_cases.json --url http://localhost
scripts/restart_check.sh http://localhost   # stream evals, kill -9, relaunch, after-restart evals
cd backend && go run . loadtest --url http://localhost   # 5,000 rules and 100,000 eval ticks, checked against a reference
```

## Choices the brief leaves open

- `POST /eval/ticks` is public, as the brief asks: no token. It takes ticks of `EVAL:` symbols only, so
  nobody can feed a price into a live symbol.
- A rule that mixes a stream interval with a `1day` indicator or a `field` is refused with `400` and a
  reason. The two halves live on different clocks, and a rule that silently used a stale daily value on
  every tick would be worse than no rule.
- `price` goes with either kind: the latest tick in a stream rule, the daily close in a daily rule.
- An indicator with several lines takes `output`. Without it the rule uses the first line of the API
  response: `macd` for `macd`, `upper_band` for `bbands`. An unknown `output` is a `400` that lists the
  lines the indicator has.
- A stream rule fires when its condition goes from false to true. A rule that is already true when it
  is created fires on its first tick.
- Intervals on the stream: `1min`, `5min`, `15min`, `30min`, `1h`. Daily rules: `1day`. Anything else
  is a `400`.

## Levels

Checked on 12 December 2026, after the organisers' last change to the brief (`POST /eval/ticks`
without a token). "Public" is a check against <https://td.quantlixtech.com>; the other checks ran against
the same compose stack on a laptop. Each line says what the check was.

| Level | State | Check |
| --- | --- | --- |
| 1 Daily data | passes, public | public evals at 13:53 UTC: validation 8/8, CRUD 5/5, daily 13/13 |
| 2 Stream | passes, public | public evals at 13:53 UTC: stream 9/9 on live WebSocket prices; eval ticks with no token checked by our own script |
| 3 Restart | passes on the laptop | `scripts/restart_check.sh`: restart 3/3 after `kill -9`. Not run on the public host: it kills the live backend |
| 4 Indicators on the stream | passes our own checks, public | see below; the public evals have no case for it |
| 5 Stream at scale | passes our own check on the laptop | load test, see below |
| 6 Fundamentals | passes, public | public evals at 13:53 UTC: fundamentals 3/3 |
| 7 Instruments under load | not done | the credit gate, the `429` wait and the durable cache exist; a daily worker, batching and priorities do not |
| 8 News and earnings | not done | earnings fields work through `field`; news rules do not exist |
| 9 UI | built | see [Frontend](#frontend) |

Level 4. The six indicators are checked against rows the API returned (`backend/app/indicator/seed_test.go`)
and, with `go test -tags live ./app/indicator/`, against the API itself on 1,000 candles of `BTC/USD`:
all six stay within 0.5%. Over HTTP, an eval-tick run with `kill -9` in the middle gives the same eleven
indicator values and the same crossings as a reference, and a rule on `sma(1min, 5)` of `BTC/USD` carried
the mean of the five closed candles before its tick. The eval-tick run (without the kill) and the live
`BTC/USD` check also passed against the public URL at 14:01 UTC.

Level 5. `alertengine loadtest` creates 300 users with 5,000 rules over 1,000 symbols, posts 100,000
ticks and compares every alert with its own evaluation of the same rules: 35,316 expected, 35,316
received, none missing, none extra in the last run, and no miss in the four runs before it. On a laptop
a request of 1,000 ticks took 64 to 144 ms at the median and 0.35 to 0.7 s at worst, depending on what
else the laptop was doing, and the heap stayed under 15 MiB. The reference shares the engine's evaluator, so the
run proves routing, state and ordering under load, not the meaning of the operators; the unit tests and
the public evals cover that.

## How rules are found for a tick

`rule.Index` (`backend/app/rule/index.go`) holds the stream rules in memory in a map from symbol to
its rules. A tick looks up its own symbol and evaluates only those rules. Daily rules are never in the
index. The index is filled from PostgreSQL at start and changed in the same critical section as the
database write of a create or delete, so it never differs from the table.

Indicators follow the same idea. A series of candles exists per symbol and interval only while a rule
reads it, and a closing candle updates only the indicators of that pair. Rules that use the same
indicator with the same parameters share one instance.

The WebSocket subscription is the set of live (non-`EVAL:`) symbols in the index, up to `WS_MAX_SYMBOLS`;
symbols past that limit wait for a free slot and are counted in `GET /stats` as `stream.waiting`. A symbol
is subscribed when its first rule arrives and released when its last rule goes.

## How duplicate alerts are prevented

- **One alert per crossing.** `rule_state` holds, per rule and symbol, whether the condition was true at
  the last tick. An alert fires only when it goes from false to true (`rule.Transition`). While it stays
  true nothing fires; once it is false the rule is armed again.
- **One transaction per batch.** Every tick, from the WebSocket or from `POST /eval/ticks`, goes through
  `stream.Service.Process`. The alerts of a batch, the new `rule_state`, the last tick of each symbol and
  the indicator states are written in one PostgreSQL transaction. After `kill -9` the engine loads that
  state and continues from the last committed batch: a rule that had fired is still marked as fired.
- **Memory never runs ahead of the database.** If a batch cannot be saved the engine stops, and the
  restart begins from the last commit.
- **One batch at a time.** The engine mutex orders ticks, rule creation and rule deletion, so two ticks
  of one symbol are never evaluated at once.
- **Old ticks.** A WebSocket tick older than the last one of its symbol is skipped; an eval tick older
  than the last one is refused with `400` and nothing of its request is applied.
- **Deleted rules.** Deleting a rule removes its state, and when it was the last rule of a symbol also
  the symbol's last tick, so a rule created later cannot cross from a stale price.

## How credits are spent

Every REST call goes through one client (`backend/app/twelvedata/client.go`) with one gate.

- **Limit.** At most `CREDITS_PER_MINUTE` calls start in one clock minute. A call that finds the minute
  spent waits for the next minute. The API's `Api-Credits-Left` header corrects the count, which also
  covers another program on the same key.
- **`429`.** The minute is marked as spent for every caller. The refused call waits until two seconds
  into the next minute and is tried once more. Nothing retries right away.
- **Cache.** Every answer of the daily path, "no data" answers included, is kept in memory and in the
  `td_cache` table until the next 00:00 UTC. The same backtest again, also after a restart, costs nothing.
- **What costs credits.**
  - A backtest: one `/time_series` call per symbol, one call per indicator and symbol, and one call per
    fundamentals endpoint and symbol. Operands that ask the same question share the answer.
  - A live indicator: one `/time_series` call of 1,000 candles per symbol and interval when the first
    rule on it is created, and again after each reconnect of the socket. While the API has not yet
    published the last closed candle the call is repeated every 5 seconds, at most 8 times. A failed call
    is retried after 30 seconds, doubling up to 15 minutes; rules on that indicator wait meanwhile.
  - A chart: `GET /candles` makes at most one call per symbol and interval per minute.
  - Prices come over the WebSocket and cost no credits. `EVAL:` symbols are never sent to Twelve Data.
- **Seeing it.** `GET /stats` shows the limit, the credits used this minute and the last 30 minutes.

## Where to extend

| To add | Change |
| --- | --- |
| An operator | one entry in `operators`, `backend/app/rule/eval.go`, and the operator enum in `openapi.json` |
| An operand | one entry in `operandParsers`, `backend/app/rule/parse.go`, and its value in the source that can supply it: `tickSource` in `backend/app/stream/service.go`, `source` in `backend/app/daily/walk.go`. Also `ParseCondition` in `parse.go`, which decides from the operand's kind whether the rule is daily or stream; `daily.Service.load` in `backend/app/daily/service.go`, which fetches the data of a daily operand; and the operand schema in `openapi.json` |
| A stream indicator | one entry in `registry`, `backend/app/indicator/indicator.go`: parameters, outputs, constructor. Validation, candles and persistence read the registry. |
| A stream interval | one entry in `StreamIntervals`, `backend/app/rule/model.go`, and the interval enum in `openapi.json` |
| A daily indicator | nothing: any Twelve Data indicator works by name with its API parameters. Its output names are in `backend/app/rule/indicators.json`. |
| A fundamentals field | nothing: `{"field": "<endpoint>.<path>"}` reads any number in the answer of any symbol endpoint, for example `statistics.valuations_metrics.trailing_pe` or `earnings.earnings.0.eps_actual` |
| A source of ticks | call `stream.Service.Process`; the WebSocket worker and `POST /eval/ticks` are its two callers |
| An endpoint | a controller in its domain package, registered in `backend/cmd/serve.go` and described in `openapi.json` |

## Frontend

- The page is in `frontend/`: one page built with Vite, React, TypeScript, Tailwind, shadcn components
  and Recharts. It calls only the API of the brief on its own origin, so there is no CORS code and no
  token in the browser.
- With the compose stack the page is built into its own image (`frontend/Dockerfile`) and served at `/`
  next to the API.
- Local development against a running engine:
  `cd frontend && pnpm install && BACKEND_URL=http://localhost:8088 pnpm dev`. The dev server forwards
  `/users`, `/stats`, `/candles` and `/healthz` to the engine.
- Without an engine: `pnpm dev:mock` answers the API from memory and marks the page "Mock data".
- New rule: templates, a symbol picker with suggestions and free text, a condition tree (all/any groups,
  price, number, indicator and fundamentals operands), a plain-English preview, the rule JSON, and the
  engine's `400` reason beside the form. Enter creates the rule.
- Active rules: kind, symbols, condition in plain English, alert count and last fired, with backtest,
  copy into the builder and delete.
- Alerts: polls `/alerts?since=` every 2 seconds, newest first, a toast per alert, filters by rule and
  symbol.
- Charts: price of the selected rule with its level and a marker per alert; the backtest as daily closes
  with trigger markers; alerts in the last hour by rule; API credits per minute against the limit; ticks
  per second. Summary tiles show active rules, alerts fired, stream state and credits.
- `/stats` and `/candles` are optional for the page: when one answers 404 its tiles or charts are left
  out and the rest works.
- Checks: `pnpm exec tsc -b`, `pnpm lint`, `pnpm test` and `pnpm build`. The create, alert, backtest,
  reload and delete flow was run in headless Chrome against the real engine with no console errors, at
  desktop width and at 360 px.

More in [frontend/README.md](frontend/README.md).

## Layout

```text
backend/
  main.go              no logic: it runs the cobra root command
  cmd/                 commands: serve, loadtest
  app/rule/            rule model, parser, evaluator, index, rules API
  app/stream/          Process, candles and indicators on ticks, WebSocket worker, POST /eval/ticks
  app/indicator/       incremental sma, ema, rsi, macd, bbands, roc
  app/daily/           daily candles, API indicators, fundamentals, backtest, GET /candles
  app/alert/           alert storage and GET /users/{user_id}/alerts
  app/stats/           GET /stats
  app/twelvedata/      REST client with the credit gate, WebSocket client
  app/platform/        config (settings), httpx (router, errors, OpenAPI), store (PostgreSQL, migrations)
frontend/              the page
evals/                 the organisers' public cases and runner
scripts/               deploy.sh, restart_check.sh
docs/brief.md          the task
TASKS.md               the build checklist with the check notes
```

## Known limits

- Symbols match exactly as written: `BTC/USD`, not `btc/usd`.
- Live prices arrive with timestamps floored to the minute. `triggered_at` of a live alert is therefore
  the start of its minute, and `detected_at` can be up to 60 seconds later whatever the engine does.
- `detected_at` is the server clock, raised to the tick's time when a tick is stamped up to 5 seconds
  ahead of it, so that it is never before `triggered_at`. Within one request it never runs backwards,
  so the alerts of a request list in the order they fired. Across requests an alert can still carry a
  `detected_at` a few seconds before that of an alert saved earlier: a client that moves `since`
  forward should step back 5 seconds and drop repeats by `alert_id`, as the page does.
- A symbol is at most 128 bytes, in a rule and in a posted tick; a longer one is a `400`.
- The parameters of a `1day` indicator are not checked when the rule is created: the API computes those
  indicators and knows their ranges. A value the API refuses, such as `time_period: -5`, gives a rule
  that is accepted and never fires in `backtest`.
- The engine keeps the last tick of at most 100,000 symbols. A symbol that a rule watches is always
  kept; past that number a symbol that no rule watches is not, and loses only its order check across
  requests. `POST /eval/ticks` is public, and this is what stops it from growing the engine for ever.
- Daily rules are evaluated by `backtest` only. Nothing evaluates them in the background at the daily
  close; that belongs to level 7.
- The engine builds its candles on multiples of the interval in UTC. That is the API's grid for crypto
  and forex and for stocks up to 30 minutes; the API starts the hourly candles of US stocks on the half
  hour, so `1h` indicators on stocks can differ from it.
- A live indicator starts from 1,000 candles of history, so a period above 1,000 has no value until
  ticks have built the rest.
- One engine process: the engine mutex and the single WebSocket connection assume it.
