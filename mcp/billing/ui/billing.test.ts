import {expect, test} from "bun:test";
import {hundredths, lineValues, previewTotals, fmtDate, overdue, type Invoice} from "./shared";

test("unit cents are rounded before quantity and blank tax uses the configured default", () => {
    const item = {description:"Service", quantity:"0.5", unit_price:"0.29", tax_rate:""};
    expect(previewTotals([item], 1000)).toEqual({subtotal:15,taxTotal:2,total:17});
    expect(lineValues(item,1000)).toEqual({quantity:0.5,unit_price_cents:29,tax_rate_bps:1000});
    expect(previewTotals([{...item,tax_rate:"0"}],1000).total).toBe(15);
    expect(previewTotals([{...item,unit_price:"-0.29"}],1000).total).toBe(-17);
    expect(hundredths("1.15")).toBe(115);
    expect(() => hundredths("1.129")).toThrow();
});
test("date-only values remain calendar dates and overdue starts next UTC day", () => {
    const inv = {due_date:"2026-01-02",status:"open",total_cents:1000,amount_paid_cents:200} as Invoice;
    expect(fmtDate(inv.due_date)).toBe(new Date(2026,0,2).toLocaleDateString());
    expect(overdue(inv,new Date("2026-01-02T23:59:59Z"))).toBe(false);
    expect(overdue(inv,new Date("2026-01-03T00:00:00Z"))).toBe(true);
    expect(overdue({...inv,amount_paid_cents:1000},new Date("2026-01-04"))).toBe(false);
});
