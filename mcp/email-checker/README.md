# Email Checker

Use `email_check` for one Internet email address. Enter a bare mailbox such as
`Sales+tag@example.org`. The app preserves case and quoting in the local part
and converts internationalized domain names to ASCII for lookup. Display names,
address lists, IP literals and local-only host names are outside its scope.

## Reading a result

| Question | Field to use |
| --- | --- |
| Did the address pass syntax checks? | `syntax_ok` |
| Did DNS find a mail host with a usable address? | `routable` |
| Did a mailbox check give a positive result without conflicting evidence? | `mailbox_verified` |
| How should an automation respond? | `verdict`, `recommendation` and `mailbox_status` |

For a strict positive filter, require `mailbox_verified: true` and
`recommendation: send`. A positive result still cannot guarantee delivery.
The legacy `valid` flag can be true after routing checks alone, for catch-all
domains and when a server blocks probing. A false value can reflect a timeout
or an unresolved risk. Never use that flag alone to suppress or approve mail.

- `run_smtp_probe` means the domain passed local checks and the mailbox is untested.
- `allow` lets callers retain an unverified address. A catch-all server can accept
  any recipient. A blocked probe gives no evidence about that recipient.
- `retry` covers transient problems. Retrying an external provider can cost credits.
- `review` covers conflicting or inconclusive evidence and possible typos.
- `do_not_send` includes invalid syntax, unroutable domains, consistent mailbox
  rejection and disposable-address policy. Check the reasons for the distinction.

## Running checks

The dashboard uses form-encoded POST to `/check` so the address stays out of
the URL. GET with query parameters remains available for existing clients.
Use `email`, optional `smtp=true` and optional `timeout_seconds` (default 5,
maximum 60). DNS has a separate three-second budget. All SMTP attempts share
one window, including the random control address. The checker never issues
SMTP DATA.

The default mode uses local validation and DNS. To use a connected provider,
choose its slug and optionally its `connection_id`, or specify `provider=auto`
for the bound default. A provider call shares the address with that provider
and may consume credits. The checker never retries a paid call automatically.
Use `email_verification_providers` or GET `/providers` for discovery.

## Provider fallback

For a single optional provider call after an inconclusive local check, select
a connected provider and enable SMTP in the dashboard. Leave the fallback
checkbox selected. The equivalent `email_check` arguments are

```json
{"email":"user@example.org","smtp":true,"provider":"auto","provider_mode":"fallback"}
```

Replace the example address with an authorized test mailbox. The example
domain publishes Null MX, so the example itself skips the provider.
Supply a specific provider slug and connection ID to choose a binding.

Fallback handles a DNS failure, SMTP block, timeout, temporary error or
inconclusive control. It skips confirmed acceptance and rejection, domain
failures, disposable addresses, suspected typos, catch-alls and conflicts.
The result preserves all SMTP attempts. Check `provider.checked` to see
whether a call was attempted. If the binding is unavailable, the result
stays unverified and includes a provider error.

For compatibility, API calls that select a provider without `provider_mode`
use `always`. This checks every address that passes the initial local gate.
Omitting the provider keeps checks local.

## Deployment checks

1. Test a known mail domain with SMTP off. If several known domains return
   `dns_error`, check whether the deployment resolver supports MX and A/AAAA
   queries. An operator can select an approved DNS-over-TLS resolver with
   `EMAIL_CHECKER_DNS_TLS=host:port` at process startup. This replaces the
   system resolver for mail queries. No external resolver is selected by default.
2. On an authorized test domain, compare a known mailbox with an absent one.
   Direct SMTP needs outbound TCP port 25. Set `EMAIL_CHECKER_SMTP_HELO` to an
   operator-controlled hostname and `EMAIL_CHECKER_SMTP_FROM` to the approved
   envelope sender if required. The default reverse path is empty. If SMTP
   probes are blocked, leave results unverified or choose a bound provider.
3. Check that the dashboard is using the intended installation. Confirm provider
   bindings before enabling paid checks.

## Regression tests

From this directory, run `GOWORK=off go test -race ./...` and
`GOWORK=off go vet ./...`. From the Apps repository root, with the Bun
dependencies installed, run `bun test mcp/email-checker/ui/EmailCheckerPanel.test.tsx`
and `bun run scripts/build-panels.ts --app email-checker`. The tests use
controlled DNS, SMTP and provider responses without sending mail or spending credits.
