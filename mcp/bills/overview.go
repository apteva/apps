package main

import (
	"database/sql"
	"time"
)

type dueItem struct {
	ID        int64  `json:"id"`
	Day       string `json:"day"`
	Vendor    string `json:"vendor"`
	Amount    int64  `json:"amount"`
	Scheduled bool   `json:"scheduled"`
}
type overview struct {
	Outstanding int64            `json:"outstanding"`
	Overdue     int64            `json:"overdue"`
	Week        int64            `json:"week"`
	Paid        int64            `json:"paid"`
	Upcoming    []dueItem        `json:"upcoming"`
	Vendors     map[string]int64 `json:"vendors"`
	Categories  map[string]int64 `json:"categories"`
}

// UTC calendar dates, Monday through Sunday. Payment activity is grouped
// by cash date, independently of the invoice-month chart.
func weekBounds(now time.Time) (string, string) {
	now = now.UTC()
	return now.Format(time.DateOnly), now.AddDate(0, 0, 7-(int(now.Weekday())+6)%7).Format(time.DateOnly)
}

func dbOverview(db *sql.DB, pid string, now time.Time) (map[string]*overview, error) {
	out := map[string]*overview{}
	bucket := func(cur string) *overview {
		if out[cur] == nil {
			out[cur] = &overview{Vendors: map[string]int64{}, Categories: map[string]int64{}, Upcoming: []dueItem{}}
		}
		return out[cur]
	}
	today, end := weekBounds(now)
	rows, err := db.Query(`WITH open AS MATERIALIZED (
 SELECT b.id,upper(b.currency) cur, v.name vendor,date(b.due_date) due,
 CASE WHEN b.status='scheduled' THEN date(b.scheduled_for) END scheduled,`+unpaidBalanceSQL+` amount
 FROM bills b JOIN vendors v ON v.id=b.vendor_id
 WHERE b.project_id=? AND b.deleted_at IS NULL AND b.status IN `+statsUnpaidStatuses+`
 ), upcoming AS (
 SELECT *,coalesce(scheduled,due) day,row_number() OVER(PARTITION BY cur ORDER BY coalesce(scheduled,due),id) rank
 FROM open WHERE amount>0 AND coalesce(scheduled,due)>=?
 )
 SELECT cur,0,'','',0,sum(amount),sum(iif(due<?,amount,0)),sum(iif(due>=? AND due<?,amount,0))
 FROM open WHERE amount>0 GROUP BY cur
 UNION ALL SELECT cur,id,day,vendor,scheduled IS NOT NULL,amount,0,0 FROM upcoming WHERE rank<=6 ORDER BY 1,3,2`, pid, today, today, today, end)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var cur string
		var item dueItem
		var overdue, week int64
		if err := rows.Scan(&cur, &item.ID, &item.Day, &item.Vendor, &item.Scheduled, &item.Amount, &overdue, &week); err != nil {
			return nil, err
		}
		o := bucket(cur)
		if item.ID == 0 {
			o.Outstanding = item.Amount
			o.Overdue = overdue
			o.Week = week
		} else {
			o.Upcoming = append(o.Upcoming, item)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_, start, _ := statsMonthKeys(now, 1)
	cash, err := db.Query(`SELECT upper(p.currency),coalesce(v.name,'Unknown'),coalesce(nullif(b.category,''),'Uncategorized'),sum(p.amount_cents)
 FROM bill_payments p LEFT JOIN vendors v ON v.id=p.vendor_id LEFT JOIN bills b ON b.id=p.bill_id
 WHERE p.project_id=? AND julianday(p.sent_at)>=julianday(?) AND julianday(p.sent_at)<=julianday(?)
 GROUP BY 1,2,3`, pid, start.Format(time.RFC3339), now.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	defer cash.Close()
	for cash.Next() {
		var cur, vendor, category string
		var amount int64
		if err := cash.Scan(&cur, &vendor, &category, &amount); err != nil {
			return nil, err
		}
		o := bucket(cur)
		o.Paid += amount
		o.Vendors[vendor] += amount
		o.Categories[category] += amount
	}
	return out, cash.Err()
}

func billOrder(sort string, ascending bool) string {
	columns := map[string]string{"invoice": "bills.vendor_invoice_number COLLATE NOCASE", "vendor": "vendors.name COLLATE NOCASE", "due": "date(bills.due_date)", "status": "bills.status", "balance": billBalanceSQL}
	if column, ok := columns[sort]; ok {
		dir := " DESC"
		if ascending {
			dir = " ASC"
		}
		prefix := ""
		if sort == "due" {
			prefix = "date(bills.due_date) IS NULL, "
		}
		if sort == "balance" {
			prefix = "bills.currency, "
		}
		return prefix + column + dir + ", bills.id" + dir
	}
	return "CASE WHEN NULLIF(bills.vendor_invoice_date, '') IS NULL THEN 1 ELSE 0 END, bills.vendor_invoice_date DESC, bills.created_at DESC, bills.id DESC"
}
