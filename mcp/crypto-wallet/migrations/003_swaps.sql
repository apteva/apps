-- 0.2.0: ETH/USDC swaps through Uniswap v3. Off for every wallet until a
-- person turns them on, and every swap waits for a person's approval.
ALTER TABLE policies ADD COLUMN swaps_enabled INTEGER NOT NULL DEFAULT 0;
ALTER TABLE proposals ADD COLUMN kind TEXT NOT NULL DEFAULT 'transfer';
ALTER TABLE proposals ADD COLUMN out_token TEXT NOT NULL DEFAULT '';
ALTER TABLE proposals ADD COLUMN out_quote_base TEXT NOT NULL DEFAULT '';
ALTER TABLE proposals ADD COLUMN out_min_base TEXT NOT NULL DEFAULT '';
ALTER TABLE proposals ADD COLUMN pool_fee INTEGER NOT NULL DEFAULT 0;
ALTER TABLE proposals ADD COLUMN expires_at TEXT NOT NULL DEFAULT '';
