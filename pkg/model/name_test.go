package model

import (
	"errors"
	"testing"
)

func TestValidateName(t *testing.T) {
	for _, name := range []string{"", "bucket", "device:west", "a-b_c.d", "a*"} {
		if err := ValidateName(name); err != nil {
			t.Errorf("ValidateName(%q) = %v, want nil", name, err)
		}
	}
	for _, name := range []string{"/", "a/b", "a/K/x", "trailing/"} {
		if err := ValidateName(name); !errors.Is(err, ErrInvalidName) {
			t.Errorf("ValidateName(%q) = %v, want ErrInvalidName", name, err)
		}
	}
}
