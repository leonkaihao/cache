package glob

import "testing"

// Expected results were checked against Redis 7 SSCAN ... MATCH.
func TestMatch(t *testing.T) {
	tests := []struct {
		pattern, s string
		want       bool
	}{
		{"*", "", true},
		{"*", "a/b", true},
		{"**", "", false},
		{"a*", "a/b/c", true},
		{"*/c", "a/b/c", true},
		{"a?c", "abc", true},
		{"a?c", "a/c", true},
		{"a?c", "ac", false},
		{"a[bc]d", "acd", true},
		{"a[^bc]d", "acd", false},
		{"a[^bc]d", "axd", true},
		{"[a-c]", "b", true},
		{"[c-a]", "b", true},
		{"[a-c]", "d", false},
		{"a\\*", "a*", true},
		{"a\\*", "ab", false},
		{"[\\]]", "]", true},
		{"[ab", "a", true},
		{"[ab", "b", true},
		{"[]", "]", false},
		{"\\", "\\", true},
		{"a*b*c", "a/x/b/y/c", true},
		{"a*b*c", "a/x/b/y", false},
		{"key", "key", true},
		{"key", "keys", false},
	}
	for _, tt := range tests {
		if got := Match(tt.pattern, tt.s); got != tt.want {
			t.Errorf("Match(%q, %q) = %v, want %v", tt.pattern, tt.s, got, tt.want)
		}
	}
}

func TestMatchAbusivePattern(t *testing.T) {
	p := ""
	for i := 0; i < 50; i++ {
		p += "a*"
	}
	s := ""
	for i := 0; i < 100; i++ {
		s += "a"
	}
	if Match(p+"b", s) {
		t.Fatal("unexpected match")
	}
}

func TestEscape(t *testing.T) {
	for _, s := range []string{"", "plain", "a*", "a?b", "[x]", "a\\b", "*?[]\\", "B@n*/K/"} {
		p := Escape(s)
		if !Match(p, s) {
			t.Errorf("Escape(%q) = %q does not match itself", s, p)
		}
		if s != "" && Match(p, s+"x") {
			t.Errorf("Escape(%q) = %q matches %q", s, p, s+"x")
		}
		if !Match(p+"*", s+"/rest") {
			t.Errorf("Escape(%q)+* = %q does not match a key under it", s, p+"*")
		}
	}
	if Match(Escape("a*")+"*", "ab/x") {
		t.Error(`Escape("a*")+"*" matched "ab/x"`)
	}
	if Match(Escape("a?")+"*", "ab/x") {
		t.Error(`Escape("a?")+"*" matched "ab/x"`)
	}
}
