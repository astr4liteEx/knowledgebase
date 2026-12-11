package render

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"text/template"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// funcMap is the complete custom function set for renderers and emits. It is
// deliberately small and side-effect free (ADR 0009): no environment, file,
// network, process, reflection or random functions are registered.
func funcMap() template.FuncMap {
	return template.FuncMap{
		"toJSON":  toJSON,
		"join":    join,
		"quote":   strconv.Quote,
		"default": defaultValue,
		"indent":  indent,
		"upper":   strings.ToUpper,
		"lower":   strings.ToLower,
		"trim":    strings.TrimSpace,
		"replace": func(old, new, s string) string { return strings.ReplaceAll(s, old, new) },
		"slug":    domain.Slugify,
		"heading": heading,
		"code":    code,
		"extras":  extras,
	}
}

// extras projects an entry view's x-* extras into a two-part object:
// {"entry": {...}, "content": {...}}. Only x-* members are copied, nested
// JSON is kept as decoded values, and the used-field control marker is left
// out. An entry with no extras gives an empty map, so a template can use
// {{ with extras .entry }} to add the member only when needed.
func extras(v any) map[string]any {
	entry, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	out := map[string]any{}
	if top, ok := entry["extra"].(map[string]any); ok {
		if only := onlyExtras(top); len(only) > 0 {
			out["entry"] = only
		}
	}
	if content, ok := entry["content"].(map[string]any); ok {
		if only := onlyExtras(content); len(only) > 0 {
			out["content"] = only
		}
	}
	return out
}

func onlyExtras(values map[string]any) map[string]any {
	out := map[string]any{}
	for name, value := range values {
		if strings.HasPrefix(name, "x-") && name != domain.UsedFieldsMember {
			out[name] = value
		}
	}
	return out
}

func toJSON(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

func join(list any, sep string) (string, error) {
	if list == nil {
		return "", nil
	}
	if values, ok := list.([]string); ok {
		return strings.Join(values, sep), nil
	}
	rv := reflect.ValueOf(list)
	if rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array {
		return "", fmt.Errorf("join expects a list, got %T", list)
	}
	parts := make([]string, rv.Len())
	for i := 0; i < rv.Len(); i++ {
		parts[i] = fmt.Sprint(rv.Index(i).Interface())
	}
	return strings.Join(parts, sep), nil
}

func defaultValue(fallback, v any) any {
	if isEmpty(v) {
		return fallback
	}
	return v
}

func isEmpty(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Array, reflect.Map, reflect.Slice, reflect.String:
		return rv.Len() == 0
	case reflect.Bool:
		return !rv.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int() == 0
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return rv.Uint() == 0
	case reflect.Float32, reflect.Float64:
		return rv.Float() == 0
	case reflect.Interface, reflect.Pointer:
		return rv.IsNil()
	default:
		return false
	}
}

func indent(n int, s string) string {
	if s == "" {
		return ""
	}
	pad := strings.Repeat(" ", n)
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = pad + lines[i]
	}
	return strings.Join(lines, "\n")
}

func heading(level int, s string) string {
	if level < 1 {
		level = 1
	}
	if level > 6 {
		level = 6
	}
	return strings.Repeat("#", level) + " " + s
}

func code(lang, body string) string {
	var b strings.Builder
	b.WriteString("```")
	b.WriteString(lang)
	b.WriteByte('\n')
	b.WriteString(strings.TrimSuffix(body, "\n"))
	b.WriteString("\n```")
	return b.String()
}
