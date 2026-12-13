# Telephony 0.38.1

## Choose a carrier account when buying a number

In **Numbers → Find a number**, select the carrier account and choose Voice, Voice + SMS or SMS. The account ID distinguishes multiple connections to the same provider. A single connected account is selected automatically.

Search, address lookup, regulatory requirements and compliance profiles follow the selected account. Review shows the provider and connection ID before purchase. Switching accounts clears old quotes and ignores late search responses.

## API and compatibility

The MCP tool `telephony_numbers_search` and HTTP endpoint `POST /numbers/search` accept an optional `carrier_connection_id`. Use the connection IDs in `telephony_numbers_connected` → `provider_statuses`. Omitting the ID retains the default carrier. Address, identity and compliance tools accept the same option.

Purchase and reconciliation use the account stored on the original quote. Changing the default leaves the quote valid until expiry if that account remains bound. An unbound account or a changed provider blocks new orders. Confirmation tokens, duplicate protection and inventory reconciliation remain in place.

No database migration or default carrier change is required. The sidecar uses app-sdk v0.131.1.

## Verification

Simulated accounts cover a Twilio default, two Telnyx accounts, confirmation replay, uncertain purchases and binding changes. Browser tests cover account switching, delayed responses, single-account search and confirmation. No live number purchase is part of validation.
