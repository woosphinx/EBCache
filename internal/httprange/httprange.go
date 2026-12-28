// Package httprange implements RFC 9110 single byte-range parsing and
// Content-Range formatting shared by the proxy and prefetcher.
package httprange

import (
	"fmt"
	"strconv"
	"strings"
)

// Spec is a parsed Range header. Only a single "bytes=" range is cacheable;
// multi-range and unknown units are reported so the caller can pass through.
type Spec struct {
	Present   bool
	UnitBytes bool
	Valid     bool
	Multi     bool

	HasStart bool
	HasEnd   bool
	HasSuff  bool
	Start    int64
	End      int64
	Suffix   int64
}

// Parse parses a Range header value. An empty header returns the zero Spec.
func Parse(h string) Spec {
	h = strings.TrimSpace(h)
	if h == "" {
		return Spec{}
	}
	s := Spec{Present: true}
	eq := strings.IndexByte(h, '=')
	if eq <= 0 {
		return s
	}
	if !strings.EqualFold(strings.TrimSpace(h[:eq]), "bytes") {
		return s
	}
	s.UnitBytes = true
	rest := strings.TrimSpace(h[eq+1:])
	if rest == "" {
		return s
	}
	if strings.Contains(rest, ",") {
		s.Multi = true
		return s
	}
	dash := strings.IndexByte(rest, '-')
	if dash < 0 || strings.IndexByte(rest[dash+1:], '-') >= 0 {
		return s
	}
	a := strings.TrimSpace(rest[:dash])
	b := strings.TrimSpace(rest[dash+1:])
	if a == "" {
		if b == "" {
			return s
		}
		n, err := strconv.ParseInt(b, 10, 64)
		if err != nil || n < 0 {
			return s
		}
		s.HasSuff = true
		s.Suffix = n
		s.Valid = true
		return s
	}
	start, err := strconv.ParseInt(a, 10, 64)
	if err != nil || start < 0 {
		return s
	}
	s.HasStart = true
	s.Start = start
	if b == "" {
		s.Valid = true
		return s
	}
	end, err := strconv.ParseInt(b, 10, 64)
	if err != nil || end < 0 || end < start {
		return s
	}
	s.HasEnd = true
	s.End = end
	s.Valid = true
	return s
}

// Resolve maps the spec onto an entity with known total length. ok=false means
// the range is unsatisfiable (HTTP 416); the caller should not guess.
func (s Spec) Resolve(total int64) (start, end int64, ok bool) {
	if !s.Present || !s.Valid || s.Multi || !s.UnitBytes || total <= 0 {
		return 0, 0, false
	}
	if s.HasSuff {
		if s.Suffix == 0 {
			return 0, 0, false
		}
		if s.Suffix >= total {
			return 0, total - 1, true
		}
		return total - s.Suffix, total - 1, true
	}
	if !s.HasStart || s.Start >= total {
		return 0, 0, false
	}
	if s.HasEnd {
		if s.End < s.Start {
			return 0, 0, false
		}
		if s.End >= total {
			s.End = total - 1
		}
		return s.Start, s.End, true
	}
	return s.Start, total - 1, true
}

// ParseContentRange parses "bytes start-end/total". For "bytes */total" it
// returns start=-1,end=-1,total,ok=true.
func ParseContentRange(h string) (start, end, total int64, ok bool) {
	h = strings.TrimSpace(h)
	if len(h) < 6 || !strings.EqualFold(h[:6], "bytes ") {
		return 0, 0, 0, false
	}
	rest := strings.TrimSpace(h[6:])
	slash := strings.LastIndexByte(rest, '/')
	if slash < 0 {
		return 0, 0, 0, false
	}
	rng := strings.TrimSpace(rest[:slash])
	tot := strings.TrimSpace(rest[slash+1:])
	if tot == "*" {
		return 0, 0, 0, false
	}
	t, err := strconv.ParseInt(tot, 10, 64)
	if err != nil || t <= 0 {
		return 0, 0, 0, false
	}
	if rng == "*" {
		return -1, -1, t, true
	}
	dash := strings.IndexByte(rng, '-')
	if dash <= 0 || strings.IndexByte(rng[dash+1:], '-') >= 0 {
		return 0, 0, 0, false
	}
	a, err1 := strconv.ParseInt(strings.TrimSpace(rng[:dash]), 10, 64)
	b, err2 := strconv.ParseInt(strings.TrimSpace(rng[dash+1:]), 10, 64)
	if err1 != nil || err2 != nil || a < 0 || b < a || b >= t {
		return 0, 0, 0, false
	}
	return a, b, t, true
}

func FormatContentRange(start, end, total int64) string {
	return fmt.Sprintf("bytes %d-%d/%d", start, end, total)
}
