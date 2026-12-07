package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Long procedure instructions are kept as named blocks: a line holding only
// [block_key] starts a block that runs to the next such line. Text before the
// first block is the preamble. Agents read and edit one block at a time, so a
// one-rule change never resends the rest of the procedure.
const preambleBlock = "preamble"

var blockHeader = regexp.MustCompile(`^\[([A-Za-z0-9_.-]{1,120})\][ \t]*$`)

type InstructionBlock struct {
	Key  string `json:"key"`
	Text string `json:"text"`
}

type InstructionBlockOutline struct {
	Key       string `json:"key"`
	Chars     int    `json:"chars"`
	FirstLine string `json:"first_line,omitempty"`
}

func splitInstructionBlocks(text string) []InstructionBlock {
	blocks := []InstructionBlock{{Key: preambleBlock}}
	var body []string
	flush := func() {
		blocks[len(blocks)-1].Text = strings.Trim(strings.Join(body, "\n"), "\n")
		body = nil
	}
	for _, line := range strings.Split(text, "\n") {
		if m := blockHeader.FindStringSubmatch(strings.TrimRight(line, "\r")); m != nil {
			flush()
			blocks = append(blocks, InstructionBlock{Key: m[1]})
			continue
		}
		body = append(body, line)
	}
	flush()
	return blocks
}

func joinInstructionBlocks(blocks []InstructionBlock) string {
	parts := []string{}
	for _, b := range blocks {
		if b.Key == preambleBlock {
			if b.Text != "" {
				parts = append(parts, b.Text)
			}
			continue
		}
		parts = append(parts, "["+b.Key+"]\n"+b.Text)
	}
	return strings.Join(parts, "\n\n")
}

func instructionOutline(text string) []InstructionBlockOutline {
	out := []InstructionBlockOutline{}
	for _, b := range splitInstructionBlocks(text) {
		if b.Key == preambleBlock && b.Text == "" {
			continue
		}
		first, _, _ := strings.Cut(b.Text, "\n")
		if len(first) > 160 {
			first = first[:160] + "…"
		}
		out = append(out, InstructionBlockOutline{Key: b.Key, Chars: len(b.Text), FirstLine: first})
	}
	return out
}

func instructionBlock(text, key string) (InstructionBlock, error) {
	for _, b := range splitInstructionBlocks(text) {
		if b.Key == key {
			return b, nil
		}
	}
	return InstructionBlock{}, fmt.Errorf("instruction block %s not found; read the outline for exact keys", key)
}

func instructionBlocksSchema() map[string]any {
	key := textField("Exact block key, as in the outline; preamble is the text before the first block")
	text := textField("Full block text, without its [key] line")
	add := object([]string{"key", "text"}, map[string]any{"key": key, "text": text, "after": textField("Optional existing block key to insert after; default is the end")})
	update := object([]string{"key", "text"}, map[string]any{"key": key, "text": text})
	return object([]string{}, map[string]any{
		"add":    map[string]any{"type": "array", "maxItems": 50, "items": add},
		"update": map[string]any{"type": "array", "maxItems": 50, "items": update},
		"remove": map[string]any{"type": "array", "maxItems": 50, "items": key},
	})
}

// patchInstructionBlocks applies add/update/remove by block key. Untouched
// blocks keep their exact text.
func patchInstructionBlocks(text string, raw json.RawMessage) (string, CollectionPatchReceipt, error) {
	receipt := CollectionPatchReceipt{}
	var ops struct {
		Add []struct {
			Key   string `json:"key"`
			Text  string `json:"text"`
			After string `json:"after"`
		} `json:"add"`
		Update []InstructionBlock `json:"update"`
		Remove []string           `json:"remove"`
	}
	if err := strictJSON(raw, &ops); err != nil {
		return "", receipt, errors.New("instruction_blocks must be an object with add, update or remove")
	}
	if len(ops.Add)+len(ops.Update)+len(ops.Remove) == 0 {
		return "", receipt, errors.New("instruction_blocks needs at least one change")
	}
	blocks := splitInstructionBlocks(text)
	index := func(key string) int {
		for i, b := range blocks {
			if b.Key == key {
				return i
			}
		}
		return -1
	}
	seen := map[string]bool{}
	use := func(key string) error {
		if key == "" || seen[key] {
			return errors.New("each block key must be nonempty and used only once")
		}
		seen[key] = true
		return nil
	}
	checkText := func(key, body string) error {
		for _, line := range strings.Split(body, "\n") {
			if blockHeader.MatchString(strings.TrimRight(line, "\r")) {
				return fmt.Errorf("block %s: text contains a [key] line; add each block separately", key)
			}
		}
		return nil
	}
	for _, u := range ops.Update {
		if err := use(u.Key); err != nil {
			return "", receipt, err
		}
		i := index(u.Key)
		if i < 0 {
			return "", receipt, fmt.Errorf("instruction block %s not found; read the outline for exact keys", u.Key)
		}
		if err := checkText(u.Key, u.Text); err != nil {
			return "", receipt, err
		}
		blocks[i].Text = strings.Trim(u.Text, "\n")
		receipt.Updated = append(receipt.Updated, u.Key)
	}
	for _, x := range ops.Add {
		if err := use(x.Key); err != nil {
			return "", receipt, err
		}
		if !blockHeader.MatchString("["+x.Key+"]") || x.Key == preambleBlock {
			return "", receipt, fmt.Errorf("block key %s must be 1-120 letters, digits, _ . or - and not preamble", x.Key)
		}
		if index(x.Key) >= 0 {
			return "", receipt, fmt.Errorf("instruction block %s already exists; use update", x.Key)
		}
		if err := checkText(x.Key, x.Text); err != nil {
			return "", receipt, err
		}
		at := len(blocks)
		if x.After != "" {
			i := index(x.After)
			if i < 0 {
				return "", receipt, fmt.Errorf("after: instruction block %s not found", x.After)
			}
			at = i + 1
		}
		b := InstructionBlock{Key: x.Key, Text: strings.Trim(x.Text, "\n")}
		blocks = append(blocks[:at], append([]InstructionBlock{b}, blocks[at:]...)...)
		receipt.Added = append(receipt.Added, x.Key)
	}
	for _, key := range ops.Remove {
		if err := use(key); err != nil {
			return "", receipt, err
		}
		i := index(key)
		if i < 0 {
			return "", receipt, fmt.Errorf("instruction block %s not found", key)
		}
		if key == preambleBlock {
			blocks[i].Text = ""
		} else {
			blocks = append(blocks[:i], blocks[i+1:]...)
		}
		receipt.Removed = append(receipt.Removed, key)
	}
	return joinInstructionBlocks(blocks), receipt, nil
}

func strictJSON(raw []byte, out any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	return decoder.Decode(out)
}
