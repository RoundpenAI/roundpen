package sysagent

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

// Decode tool inputs once. Go struct decoding otherwise merges duplicate
// fields, while the JSON object shown to the approver keeps the last value.
func toolArguments(raw []byte) (map[string]any, error) {
	if !json.Valid(raw) {
		return nil, errors.New("expected JSON")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return nil, errors.New("expected an object")
	}
	out := make(map[string]any)
	seen := make(map[string]bool)
	for d.More() {
		tok, err := d.Token()
		if err != nil {
			return nil, err
		}
		key := tok.(string)
		folded := strings.ToLower(key)
		if seen[folded] {
			return nil, errors.New("duplicate tool argument")
		}
		seen[folded] = true
		var v any
		if err := d.Decode(&v); err != nil {
			return nil, err
		}
		out[key] = v
	}
	return out, nil
}
