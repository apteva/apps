import { fmtMoney, owed } from "./money";
// BillCard — bills' chat-attachment component. Mirrors billing's
// InvoiceCard. Status pill colours align with the panel's tone map.

import { useCard } from "./events";
import { AppCardHeader, Card, DataList } from "@apteva/ui-kit";

interface BillMeta {
  id: number;
  vendor_id: number;
  vendor_invoice_number?: string;
  status: "received" | "approved" | "scheduled" | "paid" | "disputed" | "void";
  provider: "local" | "mercury" | "wise" | "bill_dot_com";
  currency: string;
  total_cents: number;
  amount_paid_cents: number;
  credit_minor?: number;
  source_key?: string;
  documents?: { file_id: number; label: string }[];
  due_date?: string;
  category?: string;
}

interface Props {
  bill_id: number;
  projectId?: string;
  preview?: boolean;
}

const previewSample: BillMeta = {
  id: 0,
  vendor_id: 0,
  vendor_invoice_number: "VENDOR-INV-2026-0123",
  status: "approved",
  provider: "local",
  currency: "USD",
  total_cents: 280000,
  amount_paid_cents: 0,
  due_date: new Date(Date.now() + 21 * 86400_000).toISOString(),
  category: "software",
};

const STATUS_TONE: Record<BillMeta["status"], string> = {
  received: "bg-yellow-500/15 text-yellow-500",
  approved: "bg-accent/15 text-accent",
  scheduled: "bg-cyan-500/15 text-cyan-500",
  paid: "bg-green-500/15 text-green-500",
  disputed: "bg-orange-500/15 text-orange-500",
  void: "bg-text-dim/15 text-text-dim line-through",
};

function fmtDate(s?: string): string {
  if (!s) return "";
  try {
    return new Date(s).toLocaleDateString();
  } catch {
    return s;
  }
}

export default function BillCard({ bill_id, projectId, preview }: Props) {
  const { value: meta, missing } = useCard<BillMeta>(
    "bill",
    bill_id,
    projectId,
    preview ? previewSample : undefined,
  );
  if (missing) {
    return (
      <Card>
        <AppCardHeader title="Bill unavailable" subtitle={`#${bill_id}`} />
      </Card>
    );
  }
  if (!meta) {
    return (
      <Card>
        <AppCardHeader title="Loading bill…" subtitle={`#${bill_id}`} />
      </Card>
    );
  }

  const remaining = owed(meta);
  const title = meta.vendor_invoice_number || `Bill #${meta.id}`;
  const subtitle = (
    <span className="flex items-center gap-2">
      <span
        className={`text-[10px] px-1.5 py-0.5 rounded ${STATUS_TONE[meta.status]}`}
      >
        {meta.status}
      </span>
      <span className="text-[10px] uppercase text-text-dim">
        {meta.provider}
      </span>
      {meta.due_date && (
        <span className="text-[11px] text-text-muted">
          due {fmtDate(meta.due_date)}
        </span>
      )}
    </span>
  );

  return (
    <Card>
      <AppCardHeader
        title={title}
        subtitle={subtitle}
        right={
          <div className="text-right">
            <div className="text-sm text-text font-medium">
              {fmtMoney(meta.total_cents, meta.currency)}
            </div>
            {(meta.amount_paid_cents > 0 || !!meta.credit_minor) &&
              meta.status !== "paid" && (
                <div className="text-[11px] text-text-muted">
                  {fmtMoney(Math.max(0, remaining), meta.currency)} owed
                </div>
              )}
          </div>
        }
      />
      <DataList
        items={[
          { label: "Vendor", value: `#${meta.vendor_id}` },
          { label: "Currency", value: meta.currency },
          {
            label: "Paid",
            value: fmtMoney(meta.amount_paid_cents, meta.currency),
          },
          ...(meta.category
            ? [{ label: "Category", value: meta.category }]
            : []),
        ]}
      />
    </Card>
  );
}
