# Database 0.20.1

Fixes two problems that stopped engine components from working in 0.20.0.

## Calls to engine components

Database now requests the `platform.apps.call` permission, which the platform requires before Database can call its own engine components. Without it, `db_engines_list` reported every component unavailable with `missing permission: platform.apps.call`. Upgrading from 0.20.0 asks to approve the new permission.

## Engine component builds

The platform builds an engine component from a sparse checkout of its entry directory, `mcp/database/enginehost`. In 0.20.0 that module reached the engine through `replace ../`, outside the checkout, so the build failed. The `engine` and `hosting` packages now live inside `enginehost`, as the module `github.com/apteva/apps/mcp/database/enginehost`. Database requires it through a local `replace`. No code or data format changes.

## Tested

Local Database with `engine-1` deployed through Instances on a separate small Linux host: a 1,000-row AptevaDB database moved there in 3.0 s and back in 2.4 s. Reads, writes, the watch stream and cursors issued before the move all worked on both sides. Forwarded calls over the tunnel took about 92 ms at the median against about 30 ms for local calls.
