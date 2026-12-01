-- Rewrite every payments.received_at to RFC3339 UTC.
--
-- Older versions stored some values as "2025-12-12 07:15:44.703+00" (which
-- SQLite's julianday() cannot read, so /stats skipped those payments) and a
-- few with a space and no offset (taken as UTC). Values already in RFC3339
-- with "Z" are left alone; values with another offset are converted to UTC.
-- A two-digit offset gets ":00" appended so julianday() can read it.
UPDATE payments
   SET received_at = replace(strftime('%Y-%m-%dT%H:%M:%fZ',
         CASE WHEN received_at GLOB '*[+-][0-9][0-9]' THEN received_at || ':00' ELSE received_at END),
         '.000Z', 'Z')
 WHERE received_at NOT GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9]*Z'
   AND strftime('%Y-%m-%dT%H:%M:%fZ',
         CASE WHEN received_at GLOB '*[+-][0-9][0-9]' THEN received_at || ':00' ELSE received_at END) IS NOT NULL;

-- Payment events already in the outbox carry received_at as a string copy.
-- Bring those copies in line, so event history and any redelivery send the
-- readable form. Event ids and every other field stay unchanged.
UPDATE billing_outbox
   SET payload = json_set(payload, '$.received_at',
         (SELECT p.received_at FROM payments p WHERE p.id = json_extract(billing_outbox.payload, '$.payment_id')))
 WHERE json_extract(payload, '$.payment_id') IS NOT NULL
   AND EXISTS (SELECT 1 FROM payments p
                WHERE p.id = json_extract(billing_outbox.payload, '$.payment_id')
                  AND p.received_at IS NOT json_extract(billing_outbox.payload, '$.received_at'));
