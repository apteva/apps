# Instances 0.24.0

For Macs rented to customers who have `sudo`.

- **Pause public SSH**: `instance_public_ssh_pause(id, paused)` and `POST
  /api/instances/<id>/public-ssh/pause` cut and restore access without
  contacting the machine. Port, limits and firewall rule are kept, and a
  restart stays paused. The panel shows "Paused" and a Resume button.
  [Details](macos-and-reverse-tunnels.md#pause-and-resume).
- **Command input**: `instance_run_command` and `/run` accept `stdin`, up to
  64 KiB of text, so a secret stays out of the command line. Agents cannot use
  it, because the platform records their tool inputs.
- **Connection limit**: `max_connections` counts each customer once. It counted
  both ends of a connection, so the default of 10 allowed about 5. Machines
  with public SSH already on now accept up to their full configured limit.
- A failed "turn off" no longer reopens the port after a restart.
- Turning public SSH on for one machine no longer delays changes to others.

## Upgrade

Migration 017 adds `public_paused` to `reverse_tunnels`. Nothing is paused by
the upgrade. Live public SSH sessions drop when Instances restarts, as before.

Apps that read `public_ssh.enabled` must also check `public_ssh.paused`.
