package render

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func FuzzDefaultRenderer(f *testing.F) {
	f.Add([]byte(`{"kind":"kb-entry","schema_version":1,"id":"kb_01arz3ndektsv4rrffq69g5fav","type":"test-note","slug":"sample","title":"Title","content":{"body":"text","command":"echo hi","references":["a","b"],"cvss":1.5,"verified":true},"tags":["x"],"keys":{},"links":[]}`))
	f.Add([]byte(`{"kind":"kb-entry","title":"","content":{"body":null,"references":[1,2,3]}}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		var entry domain.Entry
		if err := json.Unmarshal(data, &entry); err != nil {
			return
		}
		engine := New()
		world := domain.NewMapWorld()
		for _, format := range []string{"markdown", "text"} {
			out, p := engine.Render(context.Background(), world, testType(), []*domain.Entry{&entry}, format)
			if p.HasErrors() {
				if out != "" {
					t.Fatalf("error returned partial output")
				}
				continue
			}
			if len(out) > DefaultMaxOutput {
				t.Fatalf("default renderer output %d bytes exceeds the cap", len(out))
			}
		}
	})
}
