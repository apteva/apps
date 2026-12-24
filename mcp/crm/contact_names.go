package main

import (
	"context"
	"database/sql"
	"io"
	"mime"
	"net/mail"
	"strings"

	sdk "github.com/apteva/app-sdk"
	"golang.org/x/net/html/charset"
)

// Mail headers carry non-ASCII names as RFC 2047 encoded words
// ("=?utf-8?q?Pinterest?="). Contacts keep the readable name.

var nameDecoder = mime.WordDecoder{CharsetReader: func(label string, input io.Reader) (io.Reader, error) {
	return charset.NewReaderLabel(label, input)
}}

// decodeHeaderName decodes the encoded words in a name. A name it cannot
// decode comes back unchanged.
func decodeHeaderName(name string) string {
	if !strings.Contains(name, "=?") {
		return name
	}
	decoded, err := nameDecoder.DecodeHeader(name)
	if err != nil {
		return name
	}
	decoded = strings.Join(strings.Fields(strings.ToValidUTF8(decoded, "")), " ")
	if decoded == "" {
		return name
	}
	return decoded
}

func parseFromName(addr string, headers map[string]any) string {
	parser := mail.AddressParser{WordDecoder: &nameDecoder}
	from := ""
	for key, value := range headers {
		if strings.EqualFold(key, "From") {
			from, _ = value.(string)
		}
	}
	for _, raw := range []string{from, addr} {
		if raw == "" {
			continue
		}
		if a, err := parser.Parse(raw); err == nil && a.Name != "" {
			return decodeHeaderName(a.Name)
		}
	}
	return addr
}

const encodedNameCleanupLimit = 5000

// decodeStoredNames repairs contacts stored with an encoded name before
// 0.13.0. It runs once, in the background after start, and touches only names
// that still hold an encoded word; crm_cleanups remembers it is done.
func decodeStoredNames(cancel context.Context, ctx *sdk.AppCtx) error {
	db := ctx.AppDB()
	var after int64
	var done bool
	err := db.QueryRow(`SELECT last_id, done FROM crm_cleanups WHERE name='encoded_contact_names'`).Scan(&after, &done)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if done {
		return nil
	}
	type stored struct {
		id                   int64
		display, first, last string
	}
	// The scan stays on the read pool; only contacts to repair take the writer.
	rows, err := ctx.AppReadDB().QueryContext(cancel, `SELECT id, COALESCE(display_name,''), COALESCE(first_name,''), COALESCE(last_name,'') FROM contacts
		WHERE id>? AND (display_name LIKE '%=?%?=%' OR first_name LIKE '%=?%?=%' OR last_name LIKE '%=?%?=%')
		ORDER BY id LIMIT ?`, after, encodedNameCleanupLimit)
	if err != nil {
		return err
	}
	batch := []stored{}
	for rows.Next() {
		var c stored
		if err := rows.Scan(&c.id, &c.display, &c.first, &c.last); err != nil {
			rows.Close()
			return err
		}
		batch = append(batch, c)
	}
	if err := closeRows(rows); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	fixed := 0
	for _, c := range batch {
		after = c.id
		display, first, last := decodeHeaderName(c.display), decodeHeaderName(c.first), decodeHeaderName(c.last)
		if display == c.display && first == c.first && last == c.last {
			continue
		}
		// Matching the old values keeps an edit made since the read.
		res, err := tx.Exec(`UPDATE contacts SET display_name=?, first_name=?, last_name=? WHERE id=?
			AND COALESCE(display_name,'')=? AND COALESCE(first_name,'')=? AND COALESCE(last_name,'')=?`,
			nullStr(display), nullStr(first), nullStr(last), c.id, c.display, c.first, c.last)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			fixed++
		}
	}
	if _, err := tx.Exec(`INSERT INTO crm_cleanups(name,last_id,done) VALUES('encoded_contact_names',?,?)
		ON CONFLICT(name) DO UPDATE SET last_id=excluded.last_id, done=excluded.done, updated_at=CURRENT_TIMESTAMP`,
		after, len(batch) < encodedNameCleanupLimit); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if fixed > 0 {
		ctx.Logger().Info("crm decoded contact names", "contacts", fixed)
	}
	return nil
}

// publicMailDomains host personal mailboxes for anyone, so two addresses on
// one of them are not a sign of the same person or company.
var publicMailDomains = map[string]bool{}

func init() {
	for _, domain := range strings.Fields(`
		gmail.com googlemail.com outlook.com hotmail.com hotmail.fr hotmail.co.uk hotmail.it hotmail.es hotmail.de
		live.com live.fr live.co.uk live.nl msn.com outlook.fr outlook.de outlook.es outlook.it
		yahoo.com yahoo.fr yahoo.co.uk yahoo.de yahoo.es yahoo.it yahoo.ca yahoo.co.in yahoo.co.jp yahoo.com.br ymail.com rocketmail.com
		icloud.com me.com mac.com aol.com proton.me protonmail.com protonmail.ch pm.me
		gmx.com gmx.de gmx.net gmx.fr gmx.at gmx.ch web.de t-online.de freenet.de mail.com mail.ru yandex.com yandex.ru
		orange.fr wanadoo.fr free.fr sfr.fr laposte.net bbox.fr neuf.fr numericable.fr
		libero.it virgilio.it tiscali.it alice.it terra.es telefonica.net uol.com.br bol.com.br
		comcast.net verizon.net att.net sbcglobal.net bellsouth.net cox.net charter.net
		btinternet.com sky.com virginmedia.com talktalk.net bigpond.com telus.net rogers.com shaw.ca
		bluewin.ch skynet.be telenet.be ziggo.nl kpnmail.nl wp.pl o2.pl onet.pl interia.pl seznam.cz centrum.cz
		qq.com 163.com 126.com sina.com naver.com daum.net hanmail.net rediffmail.com
		zoho.com zohomail.com fastmail.com fastmail.fm hey.com tutanota.com tuta.io hushmail.com duck.com privaterelay.appleid.com`) {
		publicMailDomains[domain] = true
	}
}

func publicMailDomain(domain string) bool {
	return publicMailDomains[strings.ToLower(strings.TrimSpace(domain))]
}
