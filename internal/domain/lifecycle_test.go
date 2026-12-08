package domain

import (
	"encoding/json"
	"testing"
	"time"
)

func TestLifecycleStatusFollowsDates(t *testing.T) {
	now := time.Date(2026, 12, 8, 23, 30, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		rec  Lifecycle
		want string
	}{
		{"support ended", Lifecycle{Status: "supported", EndOfSale: "2017-08-25", EndOfSupport: "2022-08-31"}, "end_of_life"},
		{"support ended yesterday", Lifecycle{Status: "end_of_sale", EndOfSupport: "2026-12-07"}, "end_of_life"},
		{"last day of support", Lifecycle{Status: "supported", EndOfSupport: "2026-12-08"}, "supported"},
		{"sale ended, support runs on", Lifecycle{Status: "supported", EndOfSale: "2022-10-31", EndOfSupport: "2027-10-31"}, "end_of_sale"},
		{"sale ended, no support date", Lifecycle{Status: "supported", EndOfSale: "2018-06-04"}, "end_of_sale"},
		{"last day of sale", Lifecycle{Status: "supported", EndOfSale: "2026-12-08", EndOfSupport: "2031-12-08"}, "supported"},
		{"only future dates", Lifecycle{Status: "announced", EndOfSale: "2027-03-22", EndOfSupport: "2032-03-21"}, "announced"},
		{"no dates keeps the source's word", Lifecycle{Status: "legacy"}, "legacy"},
		{"nothing known", Lifecycle{}, "unknown"},
	} {
		if got := c.rec.StatusOn(now); got != c.want {
			t.Errorf("%s: status = %q, want %q", c.name, got, c.want)
		}
	}
	// The date is UTC's, whatever zone the clock is in.
	east := time.Date(2026, 12, 9, 3, 0, 0, 0, time.FixedZone("east", 5*3600))
	rec := Lifecycle{Status: "supported", EndOfSupport: "2026-12-08"}
	if got := rec.StatusOn(east); got != "supported" {
		t.Errorf("status at %s = %q, want supported: it is still the 8th in UTC", east, got)
	}
}

func TestLifecycleKeepsUnknownMembers(t *testing.T) {
	in := `{"kind":"kb-lifecycle","schema_version":1,"query":"SW-100","match":"exact","vendor":"example","product_id":"SW-100","status":"unknown","source":{"name":"eol.network","url":"https://eol.network/example"},"fetched_at":"2026-11-28T12:00:00Z","x-team":{"keep":true}}`
	var rec Lifecycle
	if err := json.Unmarshal([]byte(in), &rec); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != in {
		t.Fatalf("round trip changed the record\n got %s\nwant %s", out, in)
	}
}
