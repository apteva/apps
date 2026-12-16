-- Pin accepted Gigs uploads while waiting for the explicit indexer.
ALTER TABLE media ADD COLUMN gig_delivery_sha256 TEXT;
