package main

// Operator-only transfer. This is intentionally outside MCP and HTTP. The
// caller needs filesystem access to the project database and a trusted digest.
import (
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const transferFormat = "paper-transfer/1"

type bookHeader struct {
	State  hedgeBook
	Report *string
	Count  int
}
type transferManifest struct {
	Schema, Source string
	Books          []bookHeader
}
type transferEvent struct {
	At    int64
	Event string
}

func transferCLI(argv []string) error {
	f := flag.NewFlagSet("paper-transfer", flag.ContinueOnError)
	mode := f.String("action", "", "export, freeze, stage, restage, verify, activate or thaw")
	path := f.String("db", "", "existing Trading SQLite file")
	pid := f.String("project", "", "project owning the selected books")
	file := f.String("file", "", "private gzip bundle")
	books := f.String("books", "", "comma-separated book@revision selections for export or freeze")
	digest := f.String("sha256", "", "trusted SHA-256 for all reads")
	if err := f.Parse(argv); err != nil {
		return err
	}
	if f.NArg() != 0 || *path == "" || *pid == "" || *file == "" {
		return errors.New("db, project and file required")
	}
	abs, err := filepath.Abs(*path)
	if err != nil {
		return err
	}
	uri := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=rw&_pragma=busy_timeout(15000)&_txlock=immediate"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if *mode == "freeze" || *mode == "export" {
		if *books == "" || *digest != "" {
			return errors.New("select books and a new file")
		}
		out, err := os.OpenFile(*file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer out.Close()
		sum := sha256.New()
		err = exportPaper(db, *pid, *books, *mode == "freeze", io.MultiWriter(out, sum), out.Sync)
		if err != nil {
			return err
		}
		fmt.Printf("%x\n", sum.Sum(nil))
		return nil
	}
	if *books != "" || len(*digest) != 64 {
		return errors.New("use the trusted sha256 and no book selection")
	}
	in, err := os.Open(*file)
	if err != nil {
		return err
	}
	defer in.Close()
	if err = applyPaper(db, *pid, *mode, in, *digest); err != nil {
		return err
	}
	fmt.Println(*mode, "committed")
	return nil
}

func transferState(tx *sql.Tx, pid, id string) (bookHeader, error) {
	var h bookHeader
	var raw, status string
	var rev int64
	if err := tx.QueryRow("SELECT state,report,status,revision FROM hedge_books WHERE project=? AND book=?", pid, id).Scan(&raw, &h.Report, &status, &rev); err != nil {
		return h, err
	}
	if err := decodeTransfer([]byte(raw), &h.State); err != nil {
		return h, err
	}
	if h.State.Book != id || h.State.Status != status || h.State.Revision != rev {
		return h, errors.New("inconsistent book row")
	}
	err := tx.QueryRow("SELECT count(*) FROM hedge_events WHERE project=? AND book=?", pid, id).Scan(&h.Count)
	return h, err
}

func decodeTransfer(data []byte, out any) error {
	d := json.NewDecoder(strings.NewReader(string(data)))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("extra transfer data")
	}
	return nil
}

func checkHeader(h bookHeader) error {
	b := h.State
	if !hedgeName.MatchString(b.Book) || b.Model != hedgeModel || b.Revision < 1 || b.Start.IsZero() || b.Start.Unix()%14400 != 0 || h.Count < 0 || h.Count > 1000000 {
		return errors.New("invalid paper header")
	}
	if !(b.Mode == "forward" && b.Status == "frozen" || b.Mode == "history" && b.Status == "completed" && b.Last.Equal(b.End)) {
		return errors.New("require frozen forward or completed history")
	}
	if err := b.Spec.validateExecution(); err != nil {
		return err
	}
	if h.Count == 0 && (!b.Last.IsZero() || b.Fills != 0 || len(b.Qty) > 0 || b.Hash != "") || h.Count > 0 && (b.Last.IsZero() || len(b.Hash) != 64) {
		return errors.New("missing paper history")
	}
	if h.Report != nil {
		var r struct {
			Schema string `json:"schema"`
			Hash   string `json:"source_sha256"`
		}
		if b.Mode != "history" || json.Unmarshal([]byte(*h.Report), &r) != nil || r.Schema != "paper-paths/1" || r.Hash != b.Hash {
			return errors.New("report does not match history")
		}
	}
	return nil
}

// Revision changes invalidate work captured before the lock, including stale
// target uploads. Unlike pause/resume, the schedule and pending orders survive.
func transitionPaper(tx *sql.Tx, pid string, b *hedgeBook, to string) error {
	prior := b.Status
	b.Status = to
	b.Revision++
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	res, err := tx.Exec("UPDATE hedge_books SET status=?,revision=?,state=? WHERE project=? AND book=? AND revision=? AND status=?", to, b.Revision, string(raw), pid, b.Book, b.Revision-1, prior)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.New("paper book changed during handoff")
	}
	return nil
}

func exportPaper(db *sql.DB, pid, selection string, freeze bool, out io.Writer, syncFile func() error) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	m := transferManifest{Schema: transferFormat, Source: pid}
	seen := map[string]bool{}
	for _, item := range strings.Split(selection, ",") {
		id, value, _ := strings.Cut(item, "@")
		rev, err := strconv.ParseInt(value, 10, 64)
		if err != nil || seen[id] || len(seen) >= 100 {
			return errors.New("use unique book@revision selections (max 100)")
		}
		seen[id] = true
		h, err := transferState(tx, pid, id)
		if err != nil {
			return err
		}
		b := &h.State
		if b.Revision != rev {
			return fmt.Errorf("%s changed, reload revision", id)
		}
		if freeze {
			if b.Mode != "forward" || b.Status != "active" {
				return errors.New("only active forward books can freeze")
			}
			if err = transitionPaper(tx, pid, b, "frozen"); err != nil {
				return err
			}
		}
		if err = checkHeader(h); err != nil {
			return err
		}
		if len(m.Books) > 0 && b.Mode != m.Books[0].State.Mode {
			return errors.New("transfer histories separately from forward books")
		}
		m.Books = append(m.Books, h)
	}
	z, _ := gzip.NewWriterLevel(out, gzip.BestSpeed)
	enc := json.NewEncoder(z)
	if err = enc.Encode(m); err != nil {
		return err
	}
	for _, h := range m.Books {
		rows, err := tx.Query("SELECT at,event FROM hedge_events WHERE project=? AND book=? ORDER BY at", pid, h.State.Book)
		if err != nil {
			return err
		}
		err = checkTape(h, func(row *transferEvent) error {
			if !rows.Next() {
				return errors.New("incomplete export")
			}
			if err := rows.Scan(&row.At, &row.Event); err != nil {
				return err
			}
			return enc.Encode(row)
		})
		rows.Close()
		if err != nil {
			return err
		}
		if err = rows.Err(); err != nil {
			return err
		}
	}
	if err = z.Close(); err != nil {
		return err
	}
	if err = syncFile(); err != nil {
		return err
	}
	return tx.Commit()
}

func applyPaper(db *sql.DB, pid, action string, in io.Reader, expected string) error {
	switch action {
	case "stage", "restage", "verify", "activate", "thaw":
	default:
		return errors.New("invalid transfer action")
	}
	sum := sha256.New()
	z, err := gzip.NewReader(io.TeeReader(in, sum))
	if err != nil {
		return err
	}
	defer z.Close()
	scan := bufio.NewScanner(z)
	scan.Buffer(make([]byte, 64<<10), 64<<20)
	var m transferManifest
	if !scan.Scan() || decodeTransfer(scan.Bytes(), &m) != nil || m.Schema != transferFormat || m.Source == "" || len(m.Books) < 1 || len(m.Books) > 100 {
		return errors.New("invalid transfer manifest")
	}
	if action == "thaw" && m.Source != pid {
		return errors.New("thaw requires original project")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	seen := map[string]bool{}
	for _, h := range m.Books {
		if err = checkHeader(h); err != nil {
			return err
		}
		b := &h.State
		if seen[b.Book] {
			return errors.New("duplicate book")
		}
		seen[b.Book] = true
		if b.Mode == "forward" && action != "thaw" {
			b.Status = "staged"
		}
		if b.Mode == "history" && (action == "activate" || action == "thaw") {
			return errors.New("only transfer forward books together for activation")
		}
		existing := h.Count
		if action == "stage" {
			existing = 0
			raw, err := json.Marshal(b)
			if err != nil {
				return err
			}
			if _, err = tx.Exec("INSERT INTO hedge_books(project,book,revision,status,state,report) VALUES(?,?,?,?,?,?)", pid, b.Book, b.Revision, b.Status, string(raw), h.Report); err != nil {
				return fmt.Errorf("stage %s: %w", b.Book, err)
			}
		} else {
			actual, err := transferState(tx, pid, b.Book)
			if err != nil {
				return err
			}
			if action == "restage" {
				// Recovery only. Keep the entire locked prefix and accept a newer
				// checkpoint from the same timeline after the other writer froze.
				prev := actual.State
				if b.Mode != "forward" || prev.Mode != "forward" || prev.Status != "frozen" || !prev.Start.Equal(b.Start) || hedgeDigest(prev.Spec) != hedgeDigest(b.Spec) || actual.Count > h.Count || b.Revision <= prev.Revision || actual.Report != nil {
					return errors.New("recovery requires an older frozen copy of this book")
				}
				existing = actual.Count
				raw, err := json.Marshal(b)
				if err != nil {
					return err
				}
				if _, err = tx.Exec("UPDATE hedge_books SET status='staged',revision=?,state=? WHERE project=? AND book=?", b.Revision, string(raw), pid, b.Book); err != nil {
					return err
				}
			} else if hedgeDigest(actual) != hedgeDigest(h) {
				return fmt.Errorf("checkpoint mismatch for %s", b.Book)
			}
		}
		if err = transferTape(tx, pid, h, scan, existing); err != nil {
			return fmt.Errorf("%s: %w", b.Book, err)
		}
		if action == "activate" || action == "thaw" {
			if err = transitionPaper(tx, pid, b, "active"); err != nil {
				return err
			}
		}
	}
	if scan.Scan() || scan.Err() != nil || fmt.Sprintf("%x", sum.Sum(nil)) != expected {
		return errors.New("bad bundle checksum or trailing data")
	}
	return tx.Commit()
}

func transferTape(tx *sql.Tx, pid string, h bookHeader, scan *bufio.Scanner, existing int) error {
	insert, err := tx.Prepare("INSERT INTO hedge_events(project,book,at,event) VALUES(?,?,?,?)")
	if err != nil {
		return err
	}
	defer insert.Close()
	lookup, err := tx.Prepare("SELECT event FROM hedge_events WHERE project=? AND book=? AND at=?")
	if err != nil {
		return err
	}
	defer lookup.Close()
	return checkTape(h, func(row *transferEvent) error {
		if !scan.Scan() || decodeTransfer(scan.Bytes(), row) != nil {
			return errors.New("invalid event record")
		}
		if existing > 0 {
			existing--
			var raw string
			if err := lookup.QueryRow(pid, h.State.Book, row.At).Scan(&raw); err != nil || raw != row.Event {
				return errors.New("stored paper event mismatch")
			}
			return nil
		}
		_, err := insert.Exec(pid, h.State.Book, row.At, row.Event)
		return err
	})
}

func checkTape(h bookHeader, next func(*transferEvent) error) error {
	b := h.State
	var last time.Time
	var equity float64
	fills := 0
	known := map[string]bool{}
	position := map[string]float64{}
	for _, g := range b.Spec.Groups {
		for _, l := range g.Legs {
			known[l.key()] = true
		}
	}
	for i := 0; i < h.Count; i++ {
		var row transferEvent
		var e hedgeEvent
		if err := next(&row); err != nil {
			return err
		}
		if decodeTransfer([]byte(row.Event), &e) != nil {
			return errors.New("invalid event record")
		}
		at := e.Frame.At
		if at.Unix() != row.At || at.Unix()%14400 != 0 || !at.Equal(b.Start.Add(time.Duration(i)*hedgeInterval)) {
			return errors.New("non-contiguous market history")
		}
		for _, f := range e.Fills {
			if !known[f.Instrument] || f.Price <= 0 {
				return errors.New("invalid market fill")
			}
			position[f.Instrument] += f.Qty
			fills++
		}
		last, equity = at, e.Equity

	}
	if !last.Equal(b.Last) || fills != b.Fills || h.Count > 0 && equity != b.Equity {
		return errors.New("history does not match checkpoint")
	}
	for k, q := range b.Qty {
		if !known[k] {
			return errors.New("unknown position")
		}
		position[k] -= q
	}
	for _, q := range position {
		if math.Abs(q) > 1e-6 {
			return errors.New("position does not match fills")
		}
	}
	return nil
}
