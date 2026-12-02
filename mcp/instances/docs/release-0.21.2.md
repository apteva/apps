# Instances 0.21.2

Reverse tunnels work on servers that block single addresses with `DenyUsers`.

## The fix

0.21.1 refused a reverse-tunnel registration whenever a `DenyUsers` entry
matched `apteva-tunnel`, even one limited to a host. A server that blocks one
known-bad address, such as

```
DenyUsers *@188.241.241.250
```

refused every tunnel, though the entry only blocks machines connecting from
that address.

Now a host part limits the entry, the same way it does for `AllowUsers`:

- `DenyUsers apteva-tunnel`, `DenyUsers *` and `DenyUsers *@*` still refuse.
- `DenyUsers <user>@<host>` that matches the account (any host part other than
  `*`, including wildcards and CIDR) goes ahead with a note:
  "DenyUsers blocks the apteva-tunnel account from 188.241.241.250: machines
  can't connect from there."
- When both allow and deny entries give notes, `instance_register` returns them
  together in `authorization.tunnel_source_note`.
- `AllowUsers apteva-tunnel@*` counts as admitting the account from everywhere
  (no note).

`DenyGroups` and `AllowGroups` have no host part and are unchanged.
