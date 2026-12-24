-- Two-level time rollup for clash-proc-monitor (MySQL 8.0+).
-- Run once as a MySQL admin on the server that hosts clash_traffic.
--
-- traffic_minute is the authoritative minute-level source of truth; after
-- rollup succeeds, the monitor deletes rows older than -prune-minute-days
-- (default 7, 0 disables). All clients must use the traffic_all view first.
-- Closed buckets are folded into 10-minute and then 60-minute rows,
-- keeping ALL dimensions (device/sub/proc/host/rule/chain/ip) so every filter,
-- dimension, multiplier, related-name and series query keeps identical semantics.
-- The monitor process runs the incremental rollup every 2 minutes via
-- INSERT ... SELECT ... ON DUPLICATE KEY UPDATE (idempotent).
--
-- Granularity matches CHART_STEP in web/index.html:
--   traffic_minute : last 2h10m   (1h chart step=60s)
--   traffic_10m    : 2h10m..48h   (today=600s, 24h=1800s)
--   traffic_60m    : older than 48h (week=3600s, month/lastmonth/30d=14400s)
--
-- grant for the app user after creating the tables/view:
--   GRANT SELECT, INSERT, UPDATE, DELETE ON clash_traffic.* TO 'clash'@'%';

USE clash_traffic;

CREATE TABLE IF NOT EXISTS traffic_10m (
  ts      BIGINT       NOT NULL,              -- 10-minute bucket start (FLOOR(ts/600)*600)
  device  VARCHAR(64)  NOT NULL,
  sub     VARCHAR(128) NOT NULL DEFAULT '',
  proc    VARCHAR(128) NOT NULL DEFAULT '',
  host    VARCHAR(255) NOT NULL DEFAULT '',
  rule    VARCHAR(128) NOT NULL DEFAULT '',
  chain   VARCHAR(128) NOT NULL DEFAULT '',
  ip      VARCHAR(64)  NOT NULL DEFAULT '',
  up      BIGINT       NOT NULL DEFAULT 0,
  down    BIGINT       NOT NULL DEFAULT 0,
  minutes INT          NOT NULL DEFAULT 0,    -- COUNT(DISTINCT ts) folded into this bucket
  key_hash BINARY(20) AS (
    UNHEX(SHA1(CONCAT_WS('|', ts, device, sub, proc, host, rule, chain, ip)))
  ) STORED,
  PRIMARY KEY (key_hash),
  KEY idx_ts (ts)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE IF NOT EXISTS traffic_60m LIKE traffic_10m;

-- One-time backfill (idempotent; safe to re-run).
-- 7800 = 2h10m hot window, 172800 = 48h; both are multiples of their bucket size
-- so no time bucket ever straddles a boundary.
INSERT INTO traffic_10m (ts, device, sub, proc, host, rule, chain, ip, up, down, minutes)
SELECT FLOOR(ts/600)*600, device, sub, proc, host, rule, chain, ip,
       SUM(up), SUM(down), COUNT(DISTINCT ts)
FROM traffic_minute
WHERE ts < FLOOR(UNIX_TIMESTAMP()/600)*600 - 7800
GROUP BY FLOOR(ts/600)*600, device, sub, proc, host, rule, chain, ip
ON DUPLICATE KEY UPDATE up=VALUES(up), down=VALUES(down), minutes=VALUES(minutes);

INSERT INTO traffic_60m (ts, device, sub, proc, host, rule, chain, ip, up, down, minutes)
SELECT FLOOR(ts/3600)*3600, device, sub, proc, host, rule, chain, ip,
       SUM(up), SUM(down), SUM(minutes)
FROM traffic_10m
WHERE ts < FLOOR(UNIX_TIMESTAMP()/3600)*3600 - 172800
GROUP BY FLOOR(ts/3600)*3600, device, sub, proc, host, rule, chain, ip
ON DUPLICATE KEY UPDATE up=VALUES(up), down=VALUES(down), minutes=VALUES(minutes);

-- All read queries use this view instead of traffic_minute directly.
-- WHERE ts >= / <= is pushed down into each branch, so a month query only
-- touches the compact 60m rows plus ~2 days of finer buckets.
CREATE OR REPLACE VIEW traffic_all AS
SELECT ts, device, sub, proc, host, rule, chain, ip, up, down, 1 AS minutes
  FROM traffic_minute
 WHERE ts >= FLOOR(UNIX_TIMESTAMP()/600)*600 - 7800
UNION ALL
SELECT ts, device, sub, proc, host, rule, chain, ip, up, down, minutes
  FROM traffic_10m
 WHERE ts >= FLOOR(UNIX_TIMESTAMP()/3600)*3600 - 172800
   AND ts < FLOOR(UNIX_TIMESTAMP()/600)*600 - 7800
UNION ALL
SELECT ts, device, sub, proc, host, rule, chain, ip, up, down, minutes
  FROM traffic_60m
 WHERE ts < FLOOR(UNIX_TIMESTAMP()/3600)*3600 - 172800;
