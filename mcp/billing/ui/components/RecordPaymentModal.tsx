import {Dialog} from "./Dialog";
import {useCallback,useEffect,useMemo,useRef,useState} from "react";
import {type Invoice} from "../shared";
import {hundredths} from "../shared";
import {ModalCloseButton} from "./ModalCloseButton";
import {fmtMoney} from "../shared";

export function RecordPaymentModal({ invoice, onConfirm, onClose, refund }: {
    invoice: Invoice;
    refund: boolean;
    onConfirm: (amountCents: number, method: string, notes: string, receivedAt: string, key: string) => Promise<void>;
    onClose: () => void;
}) {
    const outstandingCents = Math.max(0, invoice.total_cents - invoice.amount_paid_cents);
    const outstandingDecimal = ((refund ? invoice.amount_paid_cents : outstandingCents) / 100).toFixed(2);
    const [receivedAt, setReceivedAt] = useState("");
    const [amount, setAmount] = useState(outstandingDecimal);
    const [method, setMethod] = useState("wire");
    const [notes, setNotes] = useState("");
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState("");
    const [key] = useState(() => "manual-" + crypto.randomUUID());
    const [confirmed, setConfirmed] = useState(false);
    const submitting = useRef(false);
    let cents = 0;
    try { cents = hundredths(amount); } catch { /* Show the validation message on submit. */ }
    const excess = !refund && cents > outstandingCents;
    const label = refund ? "Record refund" : "Record payment";
    const submit = async () => {
        if (submitting.current) return;
        setError("");
        if (cents <= 0) return setError("Enter a positive amount with at most two decimal places.");
        if (refund && cents > invoice.amount_paid_cents) return setError("Refund exceeds the amount paid.");
        if (excess && !confirmed) return setError("Confirm the overpayment credit first.");
        submitting.current = true;
        setBusy(true);
        try {
            await onConfirm(refund ? -cents : cents, method, notes.trim(), receivedAt, key);
            onClose();
        }
        catch (err) {
            setError((err as Error).message);
        }
        finally {
            submitting.current = false;
            setBusy(false);
        }
    };
    return (<Dialog onClose={() => !busy && onClose()}>
      <div className="bg-bg border border-border rounded-lg w-full" style={{ maxWidth: "480px" }} onClick={(e) => e.stopPropagation()}>
        <header className="p-4 border-b border-border flex items-center justify-between">
          <h2 className="text-text font-semibold">{label}</h2>
          <ModalCloseButton onClose={() => !busy && onClose()}/>
        </header>
        <div className="p-4 space-y-3 text-sm">
          <div className="flex items-center justify-between text-text-muted">
            <span>{invoice.number || `#${invoice.id}`}</span>
            <span>
              {refund ? " Refundable " : " Outstanding "}
              <span className="text-text">
                {fmtMoney(refund ? invoice.amount_paid_cents : outstandingCents, invoice.currency)}
              </span>
            </span>
          </div>

          <label>Received at (leave blank for now)<input type="datetime-local" value={receivedAt} onChange={e => setReceivedAt(e.target.value)} className="block bg-bg-input border border-border p-1"/></label>
 <div className="grid grid-cols-2 gap-3">
            <div>
              <label className="block text-xs uppercase tracking-wide text-text-dim mb-1">
                Amount ({invoice.currency})
              </label>
              <input type="number" step="0.01" value={amount} aria-label="Amount" onChange={(e) => {setAmount(e.target.value); setConfirmed(false);}} className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm" autoFocus/>
              <p className="text-xs text-text-dim mt-1">
                {refund ? "Records a completed refund only. No funds will be sent." : "Record money already received."}
              </p>
            </div>
            <div>
              <label className="block text-xs uppercase tracking-wide text-text-dim mb-1">
                Method
              </label>
              <select value={method} onChange={(e) => setMethod(e.target.value)} className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm">
                <option value="wire">Wire</option>
                <option value="cash">Cash</option>
                <option value="check">Check</option>
                <option value="other">Other</option>
              </select>
            </div>
          </div>

          <div>
            <label className="block text-xs uppercase tracking-wide text-text-dim mb-1">
              Notes (optional)
            </label>
            <textarea value={notes} onChange={(e) => setNotes(e.target.value)} rows={2} placeholder="Transaction reference, payer name, …" className="w-full bg-bg-input border border-border rounded px-2 py-1 text-sm"/>
          </div>
        </div>
        {excess && <label className="block p-4 text-sm"><input type="checkbox" checked={confirmed} onChange={e => setConfirmed(e.target.checked)}/> Confirm {fmtMoney(cents - outstandingCents, invoice.currency)} overpayment credit</label>}
        {error && (<div role="alert" className="px-4 pb-2 text-sm text-red">{error}</div>)}
        <footer className="p-4 border-t border-border flex items-center justify-end gap-2">
          <button type="button" onClick={() => !busy && onClose()} disabled={busy} className="px-3 py-1 text-sm border border-border rounded hover:bg-bg-input">
            Cancel
          </button>
          <button type="button" onClick={submit} disabled={busy} className="px-3 py-1 text-sm border border-accent text-accent rounded hover:bg-accent hover:text-bg disabled:opacity-50">
            {busy ? "Recording…" : label}
          </button>
        </footer>
      </div>
    </Dialog>);
}
