package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
)

// marshalJSON encodes v without HTML escaping and without the trailing
// newline encoding/json.Encoder adds. Canonical bytes are UTF-8 with no
// insignificant whitespace; control characters are still escaped by the
// encoder, as JSON requires.
func marshalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// decodeAny decodes one JSON value with numbers kept as json.Number, so a
// decode/encode round trip does not rewrite 1.0 as 1. Trailing values are
// refused.
func decodeAny(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if err := expectEOF(dec); err != nil {
		return nil, err
	}
	return v, nil
}

func expectEOF(dec *json.Decoder) error {
	var extra any
	err := dec.Decode(&extra)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err == nil {
		return errors.New("trailing JSON value")
	}
	return err
}

// canonicalizeJSON decodes one JSON value and re-encodes it with object keys
// sorted and numbers preserved as written. It is used for extension members
// and type definitions, whose canonical form has no documented member order.
func canonicalizeJSON(data []byte) ([]byte, error) {
	v, err := decodeAny(data)
	if err != nil {
		return nil, err
	}
	return marshalJSON(v)
}

// extraFrom splits a decoded object into the members not named in known. The
// returned map preserves unknown members byte for byte until the record is
// encoded again.
func extraFrom(data []byte, known []string) (map[string]json.RawMessage, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	for _, name := range known {
		delete(raw, name)
	}
	if len(raw) == 0 {
		return nil, nil
	}
	return raw, nil
}

// marshalRecord encodes a struct with Extra members appended in sorted order.
// v must be an alias type without a MarshalJSON method, or its output would
// include Extra twice. The known members keep the struct's order; extension
// members follow them, which is the canonical top-level rule in
// .design/03-domain-model.md.
func marshalRecord(v any, extra map[string]json.RawMessage) ([]byte, error) {
	base, err := marshalJSON(v)
	if err != nil {
		return nil, err
	}
	if len(extra) == 0 {
		return base, nil
	}
	if len(base) == 0 || base[len(base)-1] != '}' {
		return nil, fmt.Errorf("record encoding is not an object")
	}
	if !bytes.HasSuffix(base, []byte("{}")) {
		base = base[:len(base)-1]
		base = append(base, ',')
	} else {
		base = base[:len(base)-1]
	}
	names := sortedKeys(extra)
	for i, name := range names {
		if i > 0 {
			base = append(base, ',')
		}
		key, err := marshalJSON(name)
		if err != nil {
			return nil, err
		}
		value, err := canonicalizeJSON(extra[name])
		if err != nil {
			return nil, fmt.Errorf("extension member %q: %w", name, err)
		}
		base = append(base, key...)
		base = append(base, ':')
		base = append(base, value...)
	}
	base = append(base, '}')
	return base, nil
}

func sortedKeys[T any](m map[string]T) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
