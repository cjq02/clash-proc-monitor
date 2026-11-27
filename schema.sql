-- Schema for clash-proc-monitor (MySQL 8.0+)
--
--   mysql -uroot -p < schema.sql
--
-- The agent writes one row per (minute, device, sub, process, host, rule, chain, ip)
-- and upserts it on every flush, so re-flushing the same bucket overwrites instead
-- of double counting.

CREATE DATABASE IF NOT EXISTS clash_traffic
  CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;

CREATE USER IF NOT EXISTS 'clash'@'%' IDENTIFIED BY 'change-me';
GRANT SELECT, INSERT, UPDATE, DELETE ON clash_traffic.* TO 'clash'@'%';
FLUSH PRIVILEGES;

USE clash_traffic;

CREATE TABLE IF NOT EXISTS traffic_minute (
  ts      BIGINT       NOT NULL,              -- unix minute (seconds, aligned)
  device  VARCHAR(64)  NOT NULL,              -- which machine reported it
  sub     VARCHAR(128) NOT NULL DEFAULT '',   -- active subscription (Clash Verge profile name)
  proc    VARCHAR(128) NOT NULL DEFAULT '',   -- process that opened the connection
  host    VARCHAR(255) NOT NULL DEFAULT '',
  rule    VARCHAR(128) NOT NULL DEFAULT '',
  chain   VARCHAR(128) NOT NULL DEFAULT '',   -- 'DIRECT' or the outbound node
  ip      VARCHAR(64)  NOT NULL DEFAULT '',
  up      BIGINT       NOT NULL DEFAULT 0,
  down    BIGINT       NOT NULL DEFAULT 0,
  key_hash BINARY(20) AS (
    UNHEX(SHA1(CONCAT_WS('|', ts, device, sub, proc, host, rule, chain, ip)))
  ) STORED,
  PRIMARY KEY (key_hash),
  KEY idx_ts (ts),
  KEY idx_ts_device (ts, device),
  KEY idx_ts_sub (ts, sub),
  KEY idx_ts_proc (ts, proc)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
