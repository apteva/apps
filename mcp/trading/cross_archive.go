package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// A retired contract can still have public settlement history while klines
// returns -1121. Only use the exchange's own monthly files, never a user URL.
// Feed the validated rows back through the normal candle checks.
func (h hedgeFeed) archiveCandles(ctx context.Context, symbol string, fs []hedgeFrame) ([][]json.RawMessage, error) {
	start := fs[0].At.Add(-hedgeInterval).UTC()
	stop := fs[len(fs)-1].At
	var rows [][]json.RawMessage
	var inactive bool
	for month := time.Date(start.Year(), start.Month(), 1, 0, 0, 0, 0, time.UTC); month.Before(stop); month = month.AddDate(0, 1, 0) {
		url := fmt.Sprintf("https://data.binance.vision/data/futures/um/monthly/klines/%s/4h/%s-4h-%s.zip", symbol, symbol, month.Format("2006-01"))
		raw, err := publicGET(ctx, h.client, "public archive", url, 2<<20, nil)
		if err != nil {
			// Months after a zero-volume tail may have no archive at all.
			if inactive && strings.HasPrefix(err.Error(), "public archive HTTP 404:") {
				continue
			}
			return nil, err
		}
		part, err := decodeArchive(raw, month)
		if err != nil {
			return nil, fmt.Errorf("%s archive %s: %w", symbol, month.Format("2006-01"), err)
		}
		for _, row := range part {
			var at int64
			var volume string
			if json.Unmarshal(row[0], &at) != nil || json.Unmarshal(row[5], &volume) != nil {
				return nil, errors.New("invalid archived candle")
			}
			if at < start.UnixMilli() || at >= stop.UnixMilli() {
				continue
			}
			v, e := strconv.ParseFloat(volume, 64)
			inactive = e == nil && v == 0
			rows = append(rows, row)
		}
	}
	return rows, nil
}
func decodeArchive(raw []byte, month time.Time) ([][]json.RawMessage, error) {
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(z.File) != 1 || z.File[0].UncompressedSize64 > 2<<20 {
		return nil, errors.New("invalid monthly zip")
	}
	f, err := z.File[0].Open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := csv.NewReader(io.LimitReader(f, 2<<20))
	var rows [][]json.RawMessage
	for {
		fields, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil || len(fields) < 8 || len(rows) >= 186 {
			return nil, errors.New("invalid monthly CSV")
		}
		if len(rows) == 0 && fields[0] == "open_time" {
			continue
		}
		at, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil || at < month.UnixMilli() || at >= month.AddDate(0, 1, 0).UnixMilli() {
			return nil, errors.New("wrong month in archived data")
		}
		row := make([]json.RawMessage, 8)
		row[0] = json.RawMessage(fields[0])
		row[6] = json.RawMessage(fields[6])
		for _, j := range []int{4, 5, 7} {
			row[j], _ = json.Marshal(fields[j])
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		return nil, errors.New("empty archive")
	}
	return rows, nil
}
