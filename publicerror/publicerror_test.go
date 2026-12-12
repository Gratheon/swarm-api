package publicerror

import (
	"errors"
	"fmt"
	"testing"
)

func TestNewAndErrorf(t *testing.T) {
	if got := New("hive not found").Error(); got != "hive not found" {
		t.Fatalf("got %q", got)
	}
	if got := Errorf("limit %s (%d)", "free", 2).Error(); got != "limit free (2)" {
		t.Fatalf("got %q", got)
	}
}

func TestErrorsAsThroughWrapping(t *testing.T) {
	wrapped := fmt.Errorf("resolver: %w", New("safe"))
	var pe *Error
	if !errors.As(wrapped, &pe) || pe.Error() != "safe" {
		t.Fatalf("errors.As failed: %v", wrapped)
	}
	if errors.As(errors.New("db down"), &pe) {
		t.Fatal("plain error must not match")
	}
}
