-- Keep invoice-less rows last without sorting every page in memory.
DROP INDEX IF EXISTS ix_bills_invoice_date;
CREATE INDEX ix_bills_invoice_date ON bills(project_id,
  CASE WHEN NULLIF(vendor_invoice_date, '') IS NULL THEN 1 ELSE 0 END,
  vendor_invoice_date DESC, created_at DESC, id DESC) WHERE deleted_at IS NULL;

CREATE INDEX ix_bill_payments_history ON bill_payments(
  project_id, COALESCE(julianday(sent_at),julianday(created_at)), id)
  WHERE bill_id IS NOT NULL AND amount_cents > 0;
CREATE INDEX ix_bill_adjustments_history ON bill_adjustments(project_id,julianday(created_at),id);
