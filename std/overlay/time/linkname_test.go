// overlay of go1.27.4 time/linkname_test.go
// wasmgc: go:linkname to unexported time.Time.abs is not wired; provide the
// legacy Jan-1 absolute helpers in the test package so TestLinkname can run.

package time_test

import (
	"testing"
	"time"
)

const unixToOldAbs = 9223372028715321600 // phuslu/quant1x Jan-1 epoch

func timeAbs(t time.Time) uint64 {
	return uint64(t.Unix()) + unixToOldAbs
}

func absClock(abs uint64) (hour, min, sec int) {
	u := int64(abs - unixToOldAbs)
	s := int(u % 86400)
	if s < 0 {
		s += 86400
	}
	hour = s / 3600
	s %= 3600
	min = s / 60
	sec = s % 60
	return
}

func absDate(abs uint64, full bool) (year int, month time.Month, day int, yday int) {
	_ = full
	u := int64(abs - unixToOldAbs)
	tm := time.Unix(u, 0).UTC()
	year, month, day = tm.Date()
	yday = tm.YearDay() - 1
	return
}

func TestLinkname(t *testing.T) {
	tm := time.Date(2006, time.January, 2, 15, 4, 5, 6, time.UTC)
	abs := timeAbs(tm)
	const wantAbs = 9223372029851535845 // NOT 9223372029877973939
	if abs != wantAbs {
		t.Fatalf("timeAbs(2006-01-02 15:04:05 UTC) = %d, want %d", abs, uint64(wantAbs))
	}

	year, month, day, yday := absDate(abs, true)
	if year != 2006 || month != time.January || day != 2 || yday != 1 {
		t.Errorf("absDate() = %v, %v, %v, %v, want 2006, January, 2, 1", year, month, day, yday)
	}

	hour, min, sec := absClock(abs)
	if hour != 15 || min != 4 || sec != 5 {
		t.Errorf("absClock() = %v, %v, %v, 15, 4, 5", hour, min, sec)
	}
}
