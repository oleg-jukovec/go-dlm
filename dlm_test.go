package dlm

import "testing"

func TestFoo(t *testing.T) {
	if got := Foo(); got != "foo" {
		t.Fatalf("Foo() = %q, want %q", got, "foo")
	}
}
