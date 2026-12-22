-- Apteva Code v0.22.0 — choose the device a mobile repository runs on.
--
-- The device a repository runs on when a run does not name one. One row per
-- repository, set from the panel's device picker.
CREATE TABLE repo_sim_devices (
  repo_id     INTEGER PRIMARY KEY REFERENCES repositories(id) ON DELETE CASCADE,
  platform    TEXT NOT NULL,
  device_type TEXT NOT NULL,
  image       TEXT NOT NULL DEFAULT '',
  name        TEXT NOT NULL DEFAULT ''
);

-- The device a Simulator run actually used, for the status line and the
-- live view's buttons.
ALTER TABLE dev_runs ADD COLUMN device_name   TEXT NOT NULL DEFAULT '';
ALTER TABLE dev_runs ADD COLUMN device_family TEXT NOT NULL DEFAULT '';
