import { fmtMoney, type Totals } from "./money";
// VendorCard — bills' vendor chat-attachment. Mirrors billing's
// CustomerCard but shows AP-side metrics: lifetime spend +
// outstanding owed.

import { useCard } from "./events";
import { AppCardHeader, Card, DataList } from "@apteva/ui-kit";

interface Vendor {
  id: number;
  name: string;
  email?: string;
  phone?: string;
  currency?: string;
  default_payment_method?: string;
  default_payment_terms_days?: number;
  w9_received_at?: string;
}

interface ContextPayload {
  vendor: Vendor;
  open_bills?: Array<{ id: number }>;
  lifetime?: Totals;
}

interface Props {
  vendor_id: number;
  projectId?: string;
  preview?: boolean;
}

const previewSample: ContextPayload = {
  vendor: {
    id: 0,
    name: "AWS",
    email: "billing@aws.amazon.com",
    currency: "USD",
    default_payment_method: "ach",
    default_payment_terms_days: 30,
    w9_received_at: "2025-01-15T00:00:00Z",
  },
  open_bills: [{ id: 1 }],
  lifetime: {
    bill_count: 12,
    billed_cents: 1850000,
    paid_cents: 1700000,
    outstanding_cents: 150000,
  },
};

export default function VendorCard({ vendor_id, projectId, preview }: Props) {
  const { value: data, missing } = useCard<ContextPayload>(
    "vendor",
    vendor_id,
    projectId,
    preview ? previewSample : undefined,
  );
  if (missing) {
    return (
      <Card>
        <AppCardHeader title="Vendor unavailable" subtitle={`#${vendor_id}`} />
      </Card>
    );
  }
  if (!data) {
    return (
      <Card>
        <AppCardHeader title="Loading vendor…" subtitle={`#${vendor_id}`} />
      </Card>
    );
  }

  const v = data.vendor;

  const totals: Totals = data.lifetime || {};
  const openCount = data.open_bills?.length || 0;

  const subtitle = (
    <span className="flex items-center gap-2 text-text-muted">
      <span>{v.email || "—"}</span>
      {v.default_payment_terms_days && (
        <span>· Net {v.default_payment_terms_days}</span>
      )}
      {!v.w9_received_at && (
        <span className="text-[10px] px-1 rounded bg-yellow-500/15 text-yellow-500">
          no W-9
        </span>
      )}
    </span>
  );

  return (
    <Card>
      <AppCardHeader
        title={v.name}
        subtitle={subtitle}
        right={
          openCount > 0 ? (
            <span className="text-[11px] px-1.5 py-0.5 rounded bg-accent/15 text-accent">
              {openCount} open
            </span>
          ) : undefined
        }
      />
      {(totals.by_currency?.length ? totals.by_currency : [totals]).map(
        (lt) => {
          const currency = lt.currency || v.currency || "USD";
          return (
            <div key={currency}>
              <strong>{currency}</strong>
              <DataList
                items={[
                  {
                    label: "Lifetime billed",
                    value: fmtMoney(Number(lt.billed_cents || 0), currency),
                  },
                  {
                    label: "Paid",
                    value: fmtMoney(Number(lt.paid_cents || 0), currency),
                  },
                  {
                    label: "Owed",
                    value: fmtMoney(
                      Number(lt.outstanding_cents || 0),
                      currency,
                    ),
                  },
                  {
                    label: "Bills",
                    value: String(lt.bill_count || 0),
                  },
                ]}
              />
            </div>
          );
        },
      )}
    </Card>
  );
}
