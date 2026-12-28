-- Paused public SSH keeps its port, limits and firewall rule, but Instances
-- does not listen on the port until it is resumed.
ALTER TABLE reverse_tunnels ADD COLUMN public_paused INTEGER NOT NULL DEFAULT 0;
