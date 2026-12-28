package httprange

import "testing"

func TestParseAndResolve(t *testing.T) {
	cases := []struct {
		h     string
		total int64
		start int64
		end   int64
		ok    bool
		valid bool
		multi bool
	}{
		{"", 100, 0, 0, false, false, false},
		{"bytes=0-", 100, 0, 99, true, true, false},
		{"bytes=1000-", 5000, 1000, 4999, true, true, false},
		{"bytes=1000-2000", 5000, 1000, 2000, true, true, false},
		{"bytes=-1024", 5000, 3976, 4999, true, true, false},
		{"bytes=-99999", 5000, 0, 4999, true, true, false},
		{"bytes=5000-", 5000, 0, 0, false, true, false},
		{"bytes=2000-1000", 5000, 0, 0, false, false, false},
		{"bytes=0-1,5-6", 5000, 0, 0, false, false, true},
		{"items=0-1", 5000, 0, 0, false, false, false},
		{"bytes=0-99999", 5000, 0, 4999, true, true, false},
		{"bytes=-0", 5000, 0, 0, false, true, false},
	}
	for _, c := range cases {
		s := Parse(c.h)
		if s.Valid != c.valid || s.Multi != c.multi {
			t.Errorf("Parse(%q) valid=%v multi=%v, want valid=%v multi=%v", c.h, s.Valid, s.Multi, c.valid, c.multi)
		}
		a, b, ok := s.Resolve(c.total)
		if ok != c.ok || (ok && (a != c.start || b != c.end)) {
			t.Errorf("Resolve(%q,%d)=%d,%d,%v want %d,%d,%v", c.h, c.total, a, b, ok, c.start, c.end, c.ok)
		}
	}
}

func TestContentRange(t *testing.T) {
	a, b, tot, ok := ParseContentRange("bytes 0-0/12345")
	if !ok || a != 0 || b != 0 || tot != 12345 {
		t.Fatalf("got %d %d %d %v", a, b, tot, ok)
	}
	a, b, tot, ok = ParseContentRange("bytes */12345")
	if !ok || a != -1 || b != -1 || tot != 12345 {
		t.Fatalf("star: got %d %d %d %v", a, b, tot, ok)
	}
	if _, _, _, ok := ParseContentRange("bytes 10-5/100"); ok {
		t.Fatal("invalid range accepted")
	}
	if _, _, _, ok := ParseContentRange("bytes 0-100/100"); ok {
		t.Fatal("out-of-bounds range accepted")
	}
	if FormatContentRange(1, 2, 3) != "bytes 1-2/3" {
		t.Fatal("bad format")
	}
}
