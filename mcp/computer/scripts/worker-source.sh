#!/bin/sh
# Server sparse-checks out only runtime.source.entry. Package the worker with
# Computer's actual module and drivers at release time, without maintaining a
# second copy on main. Prints a root tree for git commit-tree and the worker tag.
set -eu
cd "$(git rev-parse --show-toplevel)"
source=$(git rev-parse --verify "${1:-HEAD}^{commit}")
base=mcp/computer
worker=$(git ls-tree "$source:$base/worker")
shared=$(git ls-tree "$source:$base" -- go.mod go.sum internal)
tree=$(printf '%s\n%s\n' "$worker" "$shared" | git mktree)
for name in worker computer mcp; do
  tree=$(printf '040000 tree %s\t%s\n' "$tree" "$name" | git mktree)
done
printf '%s\n' "$tree"
