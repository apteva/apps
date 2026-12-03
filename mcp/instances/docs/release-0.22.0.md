# Instances 0.22.0

Three Home widgets show machines at a glance.

## Machines

Every registered machine with a health dot, CPU, memory and disk bars and
uptime, problems first. Full size adds load and network. Header counts: total,
online, offline, needing attention and being removed. Settings: only machines
that need attention, and how many to show at half size.

## Machine incidents

Machines that are offline, in error or not reporting metrics, then CPU spikes
from every machine: reason, CPU peak (and busiest core for core spikes),
duration or "ongoing", and the top process. The count covers the whole window
(default 24 hours).

## Machine trend

CPU average, CPU peak, busiest core and memory for one machine over 1 h, 24 h
or 7 d, with averages and time spent over 80% CPU. A machine picker and range
buttons are in the widget; settings give the defaults.

## Behind them

- `GET /api/instances-summary` and `GET /api/instances-incidents` read what the
  collectors already stored: no SSH per request.
- History has a `passive=1` option so a pinned chart does not keep a machine on
  fast sampling.
- Health: error, offline, pending, then critical (95%) or warning (80%) CPU,
  memory or disk. Ongoing whole-machine CPU spikes and failing or stale
  collectors warn; single-core spikes do not. Samples older than 2 minutes are
  not checked against thresholds.
- Disk is the fullest real data volume: snap images, `/dev`, boot partitions
  and macOS system and simulator volumes are skipped, and macOS uses
  `/System/Volumes/Data`.
- Widget links open the Instances page on that machine (`instance_id`),
  expanded.
