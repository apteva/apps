# Instances 0.21.0

Change 1 of the large-data move spec ("Instances: moving apps with large
data"): apps with tens of GB of data can move through the existing archive
path. Moves still stop the app for the whole copy; the live-copy path (Change
2) is separate work with the Server.

## Larger moves

- The snapshot size ceiling is now 1 TiB, the Server's own state-transfer
  maximum (it was 16 GiB). The default stays 8 GiB, so nothing changes until an
  operator raises the limits.
- Raise both `native_snapshot_max_state_bytes` and
  `native_snapshot_max_archive_bytes`: the archive is checked against the
  second.
- New setting `native_snapshot_max_entries` (environment
  `APTEVA_NATIVE_SNAPSHOT_MAX_ENTRIES`): default 100,000, at most 1,000,000.
  It is advertised in `state_transfer` and `snapshot_limits`.

## Refused before the app stops

The Server checks free space before it stops the source, using the
`state_available_bytes` that `inspect` and `inspect-target` report. Instances
now caps that figure by its own archive cache's free space, minus the 256 MiB
reserve. A cache too small for the archive refuses the move while the app is
still running, instead of failing after the stop.

When Instances and the Server's snapshot cache share a disk (an app moving off
the Server's host), each side's check counts only its own archive copy: leave
room for both.

## Upgrading

No migration. Settings apply when Instances restarts, and the Server picks up
new limits when the backend's capabilities are refreshed.
