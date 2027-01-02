-- Match dbInvoiceSearch's default panel order, including undated rows last.
CREATE INDEX ix_billing_invoice_due ON invoices(
    project_id,
    CASE WHEN due_date IS NULL OR due_date = '' THEN 1 ELSE 0 END,
    julianday(due_date) DESC, julianday(created_at) DESC, id DESC
) WHERE deleted_at IS NULL;
