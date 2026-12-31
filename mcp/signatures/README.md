# Signatures

Electronic signatures for PDFs stored in Apteva Storage, with a digitally
sealed completed PDF.

## Review and completion in v0.7.0

Choose **Review final PDF** to see a server-rendered copy before confirming.
Use **Back to fields** to edit it. The review includes saved signatures and
the current signer's entries. Later signatures, completion times and seal
details remain pending. A review does not consume the link or upload files.

Typed signatures use bundled Marck Script. The renderer fits the ink inside
the field and falls back to Go Regular for characters missing from the script
font. Drawings keep their aspect ratio and transparency. The fonts cover
Latin, Greek and Cyrillic. See the licenses in `fonts/`.

Two app settings initialize each new draft. The sender can override either
in the dashboard or via the create and update tools until the envelope is sent.

| Setting | Default | Effect |
| --- | --- | --- |
| `append_certificate` | false | Add certificate pages before sealing |
| `separate_certificate` | true | Save a private PDF with the sealed agreement's SHA-256 |

The original remains in Storage. The completed agreement is always sealed
and the audit JSON is always private. The envelope exposes the signed file,
certificate and audit IDs alongside its Documents ID. Retrieve them with
`signatures_envelopes_list` filtered by `docs_document_id` or download them
from the envelope. Documents is optional. Migration 006 keeps the previous
append policy for requests already sent and never regenerates prior files.

## Signing workflow

- Creates one-document envelopes from a Storage PDF — picked or uploaded
  straight from the dashboard panel.
- Supports signers and approvers who sign in parallel (same `signing_order`,
  like DocuSign) or in sequence (since v0.4).
- Visual field placement: the panel renders the PDF (vendored pdf.js) and
  fields are dragged/resized on the page; coordinates stay normalized 0–1.
- The signing page renders the document with each recipient's field boxes
  overlaid at their real positions; typed values preview live in the box.
- Signature fields offer Type or Draw; drawn signatures submit as PNG data
  URLs and are stamped as images into the completed PDF.
- Places typed signature, initials, date, text, and checkbox values on the PDF.
- Activates secure, recipient-specific signing links (`?project_id=` is part
  of the link — anonymous no_auth routing resolves the install from it).
- Sends invitations and reminders when the optional Messaging app is bound.
- Saves the completed PDF and JSON audit summary back to Storage; drawn
  signatures are recorded in the audit JSON as their SHA-256, not raw bytes.
- Preserves source and completed SHA-256 hashes and an append-only audit trail.
- Since v0.3: seals the completed PDF with a digital certification signature
  (see below) and can verify any Storage PDF's seal (`signatures_seal_verify`).

Storage is the only required app. Messaging is optional. Manual mode returns a
link only through the explicit, permission-gated
`signatures_recipient_link_create` tool or the dashboard's **Copy link**
action.

## Lifecycle

```text
draft -> sent -> completed
             -> declined | voided | expired
```

Recipients with the same `signing_order` form one round and sign in parallel:
each gets its own link at once, and the next round starts when all of them have
finished. Distinct orders must run 1, 2, 3… Only recipients in the current
round can have an active link. Generating a new link revokes that recipient's
previous one.

## Local development

```bash
GOWORK=off go test -p 1 ./...
GOWORK=off go build -p 1 .
```

These commands use the pinned SDK in `go.mod`. Install Poppler to run the
text extraction, pixel comparison and drawing transparency tests.

## Saved layouts (v0.5)

A layout stores signer roles (label, role, signing order — equal orders sign
together) and every field's page position. `signatures_envelopes_create` with
`layout: "<slug>"` and `recipients: [{name, email?}, …]` (one per role, in role
order; missing names fall back to the role label) creates a draft with
recipients and fields already placed, ready to send. Save a layout with
`signatures_layouts_save`, or from a hand-placed draft with
`signatures_layouts_save_from_envelope` (**Save as layout** in the panel); pick
it under **New envelope → Layout**. Positions are normalized page coordinates,
so a layout fits any PDF rendered from the same template.

## Reading agreements and Docs templates (v0.6)

Every envelope's agreement is readable as text. `signatures_envelopes_read
{envelope_id, page?, copy?}` returns the document page by page, so an agent
answers "when does the revenue share start?" with one call — it should never
open the PDF in a browser. `signatures_envelopes_get` is details only.

The Documents app (`docs` ≥ 0.5.0, optional) is the document store:

- Creating an envelope from a Storage PDF registers it with Docs
  (`docs_import_pdf`) and stores `docs_document_id` on the envelope.
- `signatures_envelopes_create {template, data, recipients}` renders a Docs
  template and places a field for every `data-sign-field` marker in it, with
  `recipients[i]` as signer `i+1`, so no coordinates are needed:

  ```html
  <span data-sign-field="signature" data-sign-role="2" data-sign-label="Creator signature"></span>
  ```

- `signatures_envelopes_link_document {envelope_id, document_id?}` links an
  existing envelope (any status). A given document must be for the exact same
  PDF bytes (sha256), so the text an agent reads is the text being signed.

Without Docs, Signatures extracts the text itself and caches it in
`envelope_texts`. Scanned PDFs without a text layer return a note instead of
text. The panel shows the same text under **Document text**.

## Digital seal (v0.3)

After the last recipient finishes, the stamped document and any included certificate
pages are sealed with one invisible **certification signature**
(`adbe.pkcs7.detached`, SHA-256, DocMDP "no changes allowed") that covers every
byte of the file. Acrobat shows it in the signature panel as "Certified by …";
editing or re-saving the PDF in any tool invalidates it. Like DocuSign's
envelope seal, the signature belongs to this install, not to each signer — the
signers' marks and the audit trail are what the seal protects.

Which certificate signs:

- **`seal_certificate` configured** — a base64 PKCS#12 (`.p12`/`.pfx`, password
  in `seal_certificate_password`) or PEM bundle with private key and chain. With
  a document-signing certificate from a CA on the Adobe Approved Trust List
  (AATL), Acrobat shows the seal as valid and trusted with no setup.
- **Nothing configured** — a self-signed RSA-3072 certificate is generated once
  per install and stored in the app DB. The seal is just as tamper-evident, but
  Acrobat reports the signer identity as unknown until the certificate
  (**Document seal → Download certificate** in the panel, or
  `/seal/certificate.cer`) is added under Preferences → Signatures →
  Identities & Trusted Certificates.

`timestamp_url` (RFC 3161, e.g. `http://timestamp.digicert.com`) embeds a
trusted signing time so the seal stays verifiable after the certificate
expires.

`signatures_seal_verify(file_id)` reports whether a PDF is sealed, whether the
signature is intact *and* reaches the end of the file (an appended incremental
update counts as tampering), and whether this install's seal made it.

## Assurance boundary

The signers' marks are a simple electronic-signature workflow; the seal adds
tamper evidence for the completed file. The completion page and audit JSON are
evidence, not a qualified certificate. This release does not claim AES, QES,
PAdES baseline profiles (it uses the `adbe.pkcs7.detached` sub-filter),
notarization, identity verification, or legal validity for every transaction
or jurisdiction.

Automatic scheduled reminders, provider
adapters, and long-term-validation (DSS/LTV) data are later additions.
