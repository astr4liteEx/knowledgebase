package version

import "testing"

func TestGet(t *testing.T) {
	if got := Get(); got != Value {
		t.Fatalf("Get() = %q, want Value %q", got, Value)
	}
	if Get() == "" {
		t.Fatal("Get() is empty")
	}
}
