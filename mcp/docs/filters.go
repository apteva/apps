package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/types"
)

// digitorus uses Go's ascii85 decoder, which expects the caller to remove
// PDF's ~> terminator. Use parsed stream boundaries, never a global replace.
// Equal-width whitespace preserves xref offsets and indirect lengths.
func prepareASCII85(body []byte) []byte {
	if !bytes.Contains(body, []byte("ASCII85Decode")) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	doc, err := pdfcpu.ReadWithContext(ctx, bytes.NewReader(body), &model.Configuration{Reader15: true, ValidationMode: model.ValidationRelaxed})
	if err != nil || doc.Encrypt != nil {
		return nil
	}
	var copyPDF []byte
	for _, entry := range doc.Table {
		if entry == nil || entry.Free {
			continue
		}
		s, ok := entry.Object.(types.StreamDict)
		if !ok || len(s.FilterPipeline) == 0 || s.FilterPipeline[0].Name != "ASCII85Decode" || s.StreamLength == nil {
			continue
		}
		start, n := s.StreamOffset, *s.StreamLength
		if start < 0 || n < 2 || start > int64(len(body))-n {
			continue
		}
		raw := bytes.TrimRight(body[start:start+n], "\x00\t\n\f\r ")
		if !bytes.HasSuffix(raw, []byte("~>")) {
			continue
		}
		if copyPDF == nil {
			copyPDF = bytes.Clone(body)
		}
		end := start + int64(len(raw))
		copy(copyPDF[end-2:end], "  ")
	}
	return copyPDF
}

type limitedText struct{ bytes.Buffer }

func (b *limitedText) Write(p []byte) (int, error) {
	if b.Len()+len(p) > 16<<20 {
		return 0, errors.New("PDF text exceeds 16 MiB")
	}
	return b.Buffer.Write(p)
}

func popplerText(body []byte, count int) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "pdftotext", "-enc", "UTF-8", "-l", fmt.Sprint(maxExtractPages+1), "-", "-")
	cmd.Stdin = bytes.NewReader(body)
	var out limitedText
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	text := out.String()
	if !strings.HasSuffix(text, "\f") {
		return nil, errors.New("incomplete pdftotext output")
	}
	pages := strings.Split(strings.TrimSuffix(text, "\f"), "\f")
	if len(pages) > maxExtractPages || (count > 0 && len(pages) != count) {
		return nil, errors.New("unexpected pdftotext page count")
	}
	for i := range pages {
		pages[i] = strings.TrimSpace(pages[i])
	}
	return pages, nil
}
