package lifecycle

import (
	"errors"
	"strings"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func TestParseQuery(t *testing.T) {
	for _, c := range []struct {
		text, vendor string
		want         Query
	}{
		{"WS-C2960X-48FPD-L", "", Query{Text: "WS-C2960X-48FPD-L"}},
		{"  FortiGate \t 60E\n", "", Query{Text: "FortiGate 60E"}},
		{"PA-220", "Palo Alto", Query{Text: "PA-220", Vendor: "paloalto"}},
		{"DIR-850L", "D-Link", Query{Text: "DIR-850L", Vendor: "dlink"}},
		{"IP Speaker", "2N", Query{Text: "IP Speaker", Vendor: "2n"}},
		{"ISR4331/K9", " ", Query{Text: "ISR4331/K9"}},
		{strings.Repeat("x", MaxQueryChars), "", Query{Text: strings.Repeat("x", MaxQueryChars)}},
	} {
		if got, err := ParseQuery(c.text, c.vendor); err != nil || got != c.want {
			t.Errorf("ParseQuery(%q, %q) = %+v, %v; want %+v", c.text, c.vendor, got, err, c.want)
		}
	}
	for _, c := range []struct{ name, text, vendor string }{
		{"empty", "", ""},
		{"blank", " \t ", ""},
		{"one letter", "a", ""},
		{"only punctuation", "--//--", ""},
		{"too long", strings.Repeat("x", MaxQueryChars+1), ""},
		{"control character", "PA-220\x1b[31m", ""},
		{"bidirectional control", "PA-\u202e220", ""},
		{"not UTF-8", "PA-\xff220", ""},
		{"vendor without a name", "PA-220", "!!"},
		{"vendor too long", "PA-220", strings.Repeat("v", maxVendorChars+1)},
	} {
		_, err := ParseQuery(c.text, c.vendor)
		var input *InputError
		if !errors.As(err, &input) {
			t.Errorf("%s: ParseQuery = %v, want an InputError", c.name, err)
		}
	}
}

// The wrong column of an inventory must not reach a third party, and real
// model names must not be mistaken for one.
func TestParseQueryRefusesAddresses(t *testing.T) {
	for _, text := range []string{
		"192.0.2.10", "192.0.2.0/24", "192.0.2.10:443", "2001:db8::1", "[2001:db8::1]:22",
		"00:00:5e:00:53:01", "00-00-5e-00-53-01", "0000.5e00.5301",
		"sw01.corp.example.test", "SW01.EXAMPLE.TEST.", "sw01.local", "example.com",
		"https://sw01.example.test/", "admin@example.test",
		"WS-C2960X-48FPD-L 192.0.2.10", "core switch sw01.example.test",
	} {
		_, err := ParseQuery(text, "")
		var input *InputError
		if !errors.As(err, &input) {
			t.Errorf("%q was accepted", text)
			continue
		}
		if strings.Contains(err.Error(), text) {
			t.Errorf("the refusal repeats %q", text)
		}
	}
	for _, text := range []string{
		"WS-C2960X-48FPD-L", "ISR4331/K9", "FortiGate 60E", "GL.iNet GL-AR750S", "PAN-2.5IN-HDD-2TB-PAIR",
		"CAB-STK-E-0.5M", "PANORAMA-PLUGIN-ACI-3.0.1", "802.11ac AP", "7050", "XTM 1520-RP",
		"VxRack-System-FLEX-with-Dell-14G-PowerEdge-Nodes-R640-&-R740XD", "Firebox-II+",
	} {
		if _, err := ParseQuery(text, ""); err != nil {
			t.Errorf("%q was refused: %v", text, err)
		}
	}
}

func product(vendor, name, id string) domain.Lifecycle {
	return domain.Lifecycle{Vendor: vendor, VendorName: name, ProductID: id}
}

func TestExactPicksTheProductNamed(t *testing.T) {
	cisco := func(id string) domain.Lifecycle { return product("cisco", "Cisco", id) }
	switches := []domain.Lifecycle{
		cisco("WS-C2960X-48FPD-L"), cisco("WS-C2960X-48FPDL++"), cisco("WS-C2960X-48FPD-LB"), cisco("NAL-2960X-48FPD-L"),
	}
	kits := []domain.Lifecycle{cisco("ASA5505-FIPS-KIT"), cisco("ASA5505-FIPS-KIT="), cisco("ASA5505-K8")}
	firewalls := []domain.Lifecycle{
		product("paloalto", "Palo Alto", "PA-500"), product("paloalto", "Palo Alto", "PA-5020"),
	}
	for _, c := range []struct {
		query   string
		records []domain.Lifecycle
		want    []string
	}{
		{"WS-C2960X-48FPD-L", switches, []string{"WS-C2960X-48FPD-L"}},
		{"ws-c2960x-48fpd-l", switches, []string{"WS-C2960X-48FPD-L"}},
		{"WS-C2960X-48FPD-L=", switches, []string{"WS-C2960X-48FPD-L"}},
		{"ws c2960x 48fpd l", switches, []string{"WS-C2960X-48FPD-L"}},
		{"Cisco WS-C2960X-48FPD-L", switches, []string{"WS-C2960X-48FPD-L"}},
		{"WS-C2960X-48FPDL++", switches, []string{"WS-C2960X-48FPDL++"}},
		{"ASA5505-FIPS-KIT", kits, []string{"ASA5505-FIPS-KIT"}},
		{"ASA5505-FIPS-KIT=", kits, []string{"ASA5505-FIPS-KIT="}},
		{"ASA5505", kits, nil},
		{"PA-500", firewalls, []string{"PA-500"}},
		{"palo alto pa-500", firewalls, []string{"PA-500"}},
		{"paloalto PA-500", firewalls, []string{"PA-500"}},
		{"paloaltoPA-500", firewalls, nil},
		{"FortiGate 60E", []domain.Lifecycle{product("fortinet", "Fortinet", "FortiGate-60E")}, []string{"FortiGate-60E"}},
		{"ISR4331-K9", []domain.Lifecycle{cisco("ISR4331/K9")}, []string{"ISR4331/K9"}},
		// The trap that makes this matter: another product, with its own dates.
		{"UAP-AC-PRO", []domain.Lifecycle{product("ubiquiti", "Ubiquiti", "UAP-AC-IW-PRO")}, nil},
		// Two vendors can use one product ID, and both are what was asked.
		{"AP300", []domain.Lifecycle{product("one", "One", "AP300"), product("two", "Two", "AP300")}, []string{"AP300", "AP300"}},
		{"cisco", []domain.Lifecycle{cisco("--")}, nil},
	} {
		var got []string
		for _, rec := range exact(c.query, c.records) {
			got = append(got, rec.ProductID)
		}
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("exact(%q) = %v, want %v", c.query, got, c.want)
		}
	}
}
