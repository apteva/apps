# Changelog

## v0.5.0

- Prepare commercial evidence, local email checks and CRM context within the qualification crawl.
- Rotate approved searches with saved progress, backoff, shared search scopes and source budgets.
- Add compact reads and verified, AI-reviewed batch acceptance and deferral to the existing tools.
- Show commercial evidence, review targets and provider errors in the panel. Discard stale lead details.

## v0.4.5

- Start qualification from the lead's website when `source_url` is on another domain (a directory or listing), instead of crawling that page as the company site.
- Keep the website and company domain a lead was created with (import, manual); only web-search leads still follow a redirect to a new domain.

## v0.4.4

- Prioritize published Restaurant structured-data emails whose entity URL matches the extracted page, ahead of generic hotel reservation links in shared footers.
- Preserve hotel-page contacts and exclude unrelated restaurant entities from the priority.

## v0.4.3

- Preserve email occurrence context so flattened page scans and mailto links cannot reintroduce vendor or recruitment addresses rejected from page text.
- Exclude developer and photographer credits while keeping published business mailboxes and recruiting-industry business contacts.

## v0.4.2

- Crawl public HTML first, stop at suitable contacts, deduplicate destinations, and reuse rendered fallback sessions.
- Add bounded parallel qualification, target lead stopping, and new-only discovery while preserving Places business identity.
- Exclude recruitment mailboxes and prioritize restaurant contacts over hotel reception.
- Require Web 0.2.11 and pin app-sdk v0.97.0.

## v0.4.1

- Include rendered contact footers and retain email and phone links through Web and Computer.
- Prioritize French contact, reservation and legal pages; skip legal follow-ups after finding an email.
- Accept business-specific parent-company mailboxes with first-party evidence while filtering unrelated agency, press and privacy contacts.
- Retry transient extraction failures once within the crawl budget and retry the certified www hostname without disabling TLS checks.
- Automate one public HTML source check when rendering provides no usable email, preserving source URLs and artifacts.
- Preserve named contact mailboxes and exclude mailto/tel links from website crawling.
- Require Web 0.2.10 and its Computer 0.7.94 dependency.

## v0.4.0

- Reuse the optional Google Places connector for structured business discovery with bounded field masks and request limits.
- Save business listing details, attribution, and retrieval time alongside prospects; preserve distinct Place IDs for branches.
- Add `prospecting_run`, saved progress, resume/retry, and a supervised worker for discovery, qualification, and optional automatic CRM handoff.
- Add Places connection settings, source/area controls, qualification options, CRM thresholds/lists, and per-prospect run outcomes.
- Preserve explicit operator corrections during qualification, prevent cross-source duplicates, and attach evidence URLs to CRM qualification notes.
- Pin app-sdk v0.96.0.

## v0.3.0

- Add CRM-backed one-to-one email, SMS, and WhatsApp outreach without a direct Messaging dependency.
- Keep leads in the active Prospecting queue when outreach starts while linking a duplicate-safe CRM contact.
- Read verified sender availability, CRM conversations and activity, WhatsApp reply-window state, and approved templates through CRM.
- Require an explicit confirmation for every real external send and use idempotency keys to prevent duplicate delivery.
- Add an in-place composer and CRM activity timeline to the lead qualification workspace.
- Continue to exclude Telephony, campaigns, and automatic outreach.

## v0.2.12

- Make the queue/detail and Discover layouts independent of dashboard-generated Tailwind utilities.
- Ensure the qualification workspace consumes every remaining desktop column instead of leaving a blank third column.
- Cap the lead selector at a useful desktop width and give the remaining space to qualification.

## v0.2.11

- Use the full desktop width across Overview, Discover, Leads, and Settings.
- Replace the broken stacked lead detail layout with a working queue on the left and qualification workspace on the right.
- Hide rejected leads by default while keeping them available through an explicit status filter.
- Consolidate manual creation and CSV/JSON import into one Add leads side panel.
- Normalize the app header, tab spacing, content padding, and lead terminology.

## v0.2.10

- Add an explicitly confirmed operation to permanently purge rejected candidates and their Prospecting evidence from the current project.
- Preserve ready, deferred, accepted, and other non-rejected candidates during cleanup.

## v0.2.9

- Make Web and CRM optional installation dependencies.
- Add standalone manual creation with automatic profile setup.
- Add bulk CSV/JSON import and portable CSV/JSON export.
- Expose connected capabilities and gate integration-only actions with clear messages.
- Update the panel for standalone seeding, exploration, and sharing.

## v0.2.8

- Treat `Website`, `Homepage`, and `Official Website` as generic search/page titles.
- Replace those labels with first-party site identity metadata, a meaningful page title, or the domain brand during qualification.

## v0.2.7

- Extract structured-data phones only from explicit `telephone`, `phone`, `phoneNumber`, or `contactPhone` fields.
- Ignore numeric fragments in structured-data image URLs, analytics identifiers, hashes, and unrelated metadata.

## v0.2.6

- Rebuild previously website-derived email and phone fields during requalification instead of preserving stale extraction output.
- Normalize valid pre-existing email values on an initial qualification pass.
- Require phone labels to be near unformatted digit sequences, preventing a distant `contact` word in minified page text from legitimizing tracking IDs.
- Continue accepting semantically typed `tel:` and structured-data phones plus visibly formatted phone numbers.

## v0.2.5

- Accept extracted email addresses only when they match the target's domain or a recognized public mailbox provider.
- Repair collapsed contact text such as a phone number concatenated before an `info@` mailbox, while rejecting long numeric local parts.
- Require formatting or semantic contact context before treating plain digits as a phone number.
- Filter additional directories, suppliers, hosted schedulers, PDF documents, email-list vendors, and staging domains during discovery.
- Clear previously extracted malformed or third-party email addresses during requalification.

## v0.2.4

- Reject non-phone tracking identifiers when qualifying United States targets; retain only valid 10-digit US numbers or 11-digit numbers beginning with country code `1`.
- Clear previously extracted invalid phones during requalification.
- Preserve useful discovery company names when a contact page exposes an unrelated person or heading as its site name.
- Normalize generic contact-page search titles back to the company domain brand.

## v0.2.3

- Reject marketplaces and downloadable form-template results during discovery.
- Normalize Google result labels into company names instead of page titles or displayed URLs.
- Traverse contact, team, about, and homepage links across up to five first-party pages.
- Extract and rank emails and phone numbers from links, visible text, metadata, structured data,
  obfuscated email text, and unlabeled footer contact blocks.
- Make repeated batch qualification advance through unenriched candidates by default.

## v0.2.2

- Pin source installs to the immutable `prospecting/v0.2.2` release tag.

## v0.2.1

- Strip bullet-separated marketing taglines from extracted company names.

## v0.2.0

- Add Google-to-DuckDuckGo discovery fallback when a provider blocks a search.
- Automatically suppress known directories, social networks, community sites,
  job boards, and obvious provider content during discovery.
- Add bounded, deterministic first-party website qualification without an AI
  model, for one candidate or batches of up to 25.
- Extract normalized company identity, email, phone, location, decision-maker,
  approximate team size, and location count from site content and metadata.
- Detect evidence-backed automation opportunities such as appointment intake,
  reminders, insurance administration, front-desk coordination, missed calls,
  messaging, financing, and multi-location routing.
- Add explicit eligible/review/ineligible classification, qualification
  explanations, new scores, evidence, UI actions, and overview counters.

## v0.1.0

- Add project-scoped target profiles and bounded Web discovery runs.
- Add company-first candidates with editable decision-maker details.
- Add explainable fit and confidence scoring.
- Add cited Web research evidence and exclusions.
- Add idempotent accepted-candidate handoff to CRM.
- Add Overview, Discover, Candidates, and Settings panel surfaces.
