# Database 0.23.1

AptevaDB alpha.27 limits the work performed under the database lock during
checkpoint relocation and cache eviction. Indexed reads can acquire their
snapshots between batches. Local and separately hosted AptevaDB engines use
the same library version.

Existing AptevaDB databases and backups keep file format 10 and require no
migration.
