-- Schema v1. Times are unix nanoseconds in UTC, kept as BIGINT so that they
-- come back exactly as the engine wrote them.

-- A rule as its owner posted it, plus the kind derived from its condition.
CREATE TABLE rules (
    rule_id    TEXT   PRIMARY KEY,
    user_id    TEXT   NOT NULL,
    name       TEXT   NOT NULL,
    symbols    JSONB  NOT NULL, -- array of strings
    condition  JSONB  NOT NULL, -- condition tree
    kind       TEXT   NOT NULL CHECK (kind IN ('stream', 'daily')),
    created_at BIGINT NOT NULL
);
CREATE INDEX rules_by_user ON rules (user_id, created_at);

-- Whether a rule's condition was true the last time it was evaluated for a
-- symbol. An alert fires only when this goes from false to true.
CREATE TABLE rule_state (
    rule_id TEXT    NOT NULL,
    symbol  TEXT    NOT NULL,
    active  BOOLEAN NOT NULL,
    PRIMARY KEY (rule_id, symbol)
);

-- One row per alert, written in the same transaction as the rule_state change
-- that caused it: that is what keeps an alert exactly-once across a restart.
-- dedupe_key is set where the alert has a natural key of its own (a daily
-- candle, a news item) and is NULL for tick alerts.
CREATE TABLE alerts (
    seq          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    alert_id     TEXT   NOT NULL UNIQUE,
    user_id      TEXT   NOT NULL,
    rule_id      TEXT   NOT NULL,
    symbol       TEXT   NOT NULL,
    triggered_at BIGINT NOT NULL, -- time of the tick or candle
    detected_at  BIGINT NOT NULL, -- server clock when the engine saw it
    vals         JSONB  NOT NULL, -- "values" in the API, which is a reserved word in SQL
    dedupe_key   TEXT   UNIQUE
);
CREATE INDEX alerts_by_user ON alerts (user_id, detected_at, seq);

-- Per-symbol stream state that has to survive a restart: the last tick, and
-- the open candles and indicator snapshots built from the ticks before it.
CREATE TABLE symbol_state (
    symbol     TEXT             PRIMARY KEY,
    last_ts    BIGINT           NOT NULL,
    last_price DOUBLE PRECISION NOT NULL,
    state      JSONB            NOT NULL
);

-- Twelve Data responses by request key, "no data" answers included, so that
-- asking the same question again costs no API credit.
CREATE TABLE td_cache (
    key        TEXT    PRIMARY KEY,
    fetched_at BIGINT  NOT NULL,
    status     INTEGER NOT NULL, -- HTTP status of the response
    body       BYTEA   NOT NULL
);
