// Package glob matches strings against Redis glob-style patterns, as used by
// the Redis KEYS, SCAN and SSCAN MATCH option, so the memory backend accepts
// the same patterns as the Redis backend.
//
// Supported syntax: '*' (any sequence, including '/'), '?' (any single
// byte), '[abc]', '[^abc]', '[a-z]' and '\' to escape the next character.
// Matching is byte-wise and never fails: malformed patterns are interpreted
// the way Redis interprets them.
package glob

// Escape returns a pattern that matches exactly s, by backslash-escaping
// the characters Match treats specially.
func Escape(s string) string {
	var b []byte
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '*', '?', '[', ']', '\\':
			if b == nil {
				b = make([]byte, 0, len(s)+8)
				b = append(b, s[:i]...)
			}
			b = append(b, '\\')
		}
		if b != nil {
			b = append(b, s[i])
		}
	}
	if b == nil {
		return s
	}
	return string(b)
}

// Match reports whether s matches the Redis glob pattern.
func Match(pattern, s string) bool {
	// SCAN/SSCAN skip matching for exactly "*", so it also matches "".
	if pattern == "*" {
		return true
	}
	skipLonger := false
	return match(pattern, s, &skipLonger, 0)
}

// match is a port of stringmatchlen_impl from Redis' util.c.
func match(p, s string, skipLonger *bool, nesting int) bool {
	// Protection against abusive patterns, as in Redis.
	if nesting > 1000 {
		return false
	}
	for len(p) > 0 && len(s) > 0 {
		switch p[0] {
		case '*':
			for len(p) > 1 && p[1] == '*' {
				p = p[1:]
			}
			if len(p) == 1 {
				return true
			}
			for len(s) > 0 {
				if match(p[1:], s, skipLonger, nesting+1) {
					return true
				}
				if *skipLonger {
					return false
				}
				s = s[1:]
			}
			// No suffix of s matched the rest of the pattern, so no
			// longer suffix tried by an enclosing '*' can match either.
			*skipLonger = true
			return false
		case '?':
			s = s[1:]
		case '[':
			p = p[1:]
			not := len(p) > 0 && p[0] == '^'
			if not {
				p = p[1:]
			}
			matched := false
			c := s[0]
			for {
				if len(p) == 0 {
					// Unterminated class: step back so the shared
					// advance below consumes the last character.
					p = " "
					break
				}
				if p[0] == '\\' && len(p) >= 2 {
					p = p[1:]
					if p[0] == c {
						matched = true
					}
				} else if p[0] == ']' {
					break
				} else if len(p) >= 3 && p[1] == '-' {
					start, end := p[0], p[2]
					if start > end {
						start, end = end, start
					}
					p = p[2:]
					if c >= start && c <= end {
						matched = true
					}
				} else if p[0] == c {
					matched = true
				}
				p = p[1:]
			}
			if not {
				matched = !matched
			}
			if !matched {
				return false
			}
			s = s[1:]
		case '\\':
			if len(p) >= 2 {
				p = p[1:]
			}
			fallthrough
		default:
			if p[0] != s[0] {
				return false
			}
			s = s[1:]
		}
		p = p[1:]
		if len(s) == 0 {
			for len(p) > 0 && p[0] == '*' {
				p = p[1:]
			}
			break
		}
	}
	return len(p) == 0 && len(s) == 0
}
