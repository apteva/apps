-- References classify an existing ledger movement. They never add booked cash.
CREATE TABLE settlement_refs (
    txn_id INTEGER NOT NULL REFERENCES transactions(id) ON DELETE CASCADE,
    source_digest TEXT NOT NULL PRIMARY KEY
);
CREATE INDEX settlement_by_txn ON settlement_refs(txn_id);
ALTER TABLE transactions ADD COLUMN settlement_kind TEXT NOT NULL DEFAULT ''
 CHECK(settlement_kind IN ('','income','expense'));
ALTER TABLE transactions ADD COLUMN processor_fee INTEGER NOT NULL DEFAULT 0 CHECK(processor_fee>=0);
CREATE INDEX txn_time_cursor ON transactions(posted_at DESC,id DESC);
CREATE INDEX txn_account_cursor ON transactions(account_id,posted_at DESC,id DESC);
ALTER TABLE transactions ADD COLUMN fee_for_trade INTEGER REFERENCES transactions(id) ON DELETE CASCADE;
CREATE INDEX txn_trade_fee ON transactions(fee_for_trade) WHERE fee_for_trade IS NOT NULL;
