# Instances 0.21.1

Reverse tunnels work on servers whose SSH configuration already admits the
tunnel account.

## The fix

Registering a reverse-tunnel machine checks that the server's sshd will accept
`apteva-tunnel`. Before 0.21.1 that check refused whenever `AllowUsers` or
`AllowGroups` had any value, and read only the first entry: `sshd -T` prints
one line per entry, so with

```
AllowUsers root@83.44.223.181 apteva-tunnel@83.44.223.181
```

it saw `root@83.44.223.181` and refused, though the tunnel account is allowed.

Now every entry is read and checked the way sshd checks logins:

- `DenyUsers`, `AllowUsers`, `DenyGroups`, `AllowGroups`; all must pass.
- Users are matched on the part before `@`, groups against
  `id -Gn apteva-tunnel`, with `*` and `?` wildcards. sshd has no `!` negation
  here, so neither does the check.
- A deny entry that names the account is refused, even one limited to a host.
- When `AllowUsers` only admits `apteva-tunnel@<host>`, registration goes ahead
  and `instance_register` returns `authorization.tunnel_source_note`: machines
  must reach the server from that address, or their tunnel is refused.

The refusal message now names the setting that blocks the account.
