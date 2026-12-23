// Host zone tables for environments without TZif files (the browser).
// Offsets and transitions come from the host, one UTC year at a time.
// Abbreviations are the host's short names and may differ from Go's
// zoneinfo abbreviations.
//
// IsDST is derived from Intl long names plus whether the year has a returning
// offset toggle. That matches host Go for zones such as Europe/Paris,
// America/New_York, and Europe/Istanbul. Europe/Dublin's summer period is
// named "Irish Standard Time" in Intl; the returning-toggle rule still yields
// the same IsDST as Go for common years, but IANA's historical negative-DST
// bit is not exposed by Intl — import time/tzdata when exact IANA DST bits
// are required.

package time

import (
	"errors"
	"runtime"
)

// embeddedZip is set by time/tzdata via RegisterEmbeddedTZData.
var embeddedZip []byte

// RegisterEmbeddedTZData records the zoneinfo zip embedded by time/tzdata.
// The rewrite cannot use the upstream go:linkname registration.
func RegisterEmbeddedTZData(zip []byte) {
	embeddedZip = zip
}

func loadEmbeddedTZData(name string) (*Location, error) {
	if len(embeddedZip) == 0 {
		return nil, errNoZoneFile
	}
	data, err := tzifFromZipBytes(embeddedZip, name, "time/tzdata")
	if err != nil {
		return nil, err
	}
	return LoadLocationFromTZData(name, data)
}

// hostZonesOnly reports whether LoadLocation should skip files and tzdata
// and use only the host Intl table. Set WASMGC_HOST_TZ to any non-empty
// value (used by tests that exercise the Intl fallback on Node).
func hostZonesOnly() bool {
	v, ok := runtime.Getenv("WASMGC_HOST_TZ")
	return ok && v != ""
}

func loadHostLocation(name string) (*Location, bool) {
	sec, _ := runtime.Walltime()
	year := unixUTCYear(sec)
	dump, ok := runtime.HostZoneYear(name, int32(year))
	if !ok || dump == "" {
		return nil, false
	}
	locName, err := mergeHostZoneYear(nil, name, year, dump)
	if err != nil {
		return nil, false
	}
	return locName, true
}

func (l *Location) hostYearLoaded(year int) bool {
	for _, y := range l.hostYears {
		if y == year {
			return true
		}
	}
	return false
}

func (l *Location) markHostYear(year int) {
	if !l.hostYearLoaded(year) {
		l.hostYears = append(l.hostYears, year)
	}
}

func (l *Location) ensureHostYear(year int) {
	if l.hostName == "" {
		return
	}
	loaded := false
	// Adjacent years cover lookups near Jan 1 / Dec 31.
	for _, y := range [...]int{year - 1, year, year + 1} {
		if l.hostYearLoaded(y) {
			continue
		}
		dump, ok := runtime.HostZoneYear(l.hostName, int32(y))
		if !ok || dump == "" {
			l.markHostYear(y) // avoid retrying a miss
			continue
		}
		if _, err := mergeHostZoneYear(l, l.hostName, y, dump); err != nil {
			l.markHostYear(y)
			continue
		}
		loaded = true
	}
	if loaded {
		l.cacheStart = 0
		l.cacheEnd = 0
		l.cacheZone = nil
	}
}

// mergeHostZoneYear parses one host year dump into l (or a new Location when
// l is nil) and marks the year loaded. Format matches zoneYearText:
// first line is the IANA name; later lines are "<unix> <offset> <0|1> <abbr>".
func mergeHostZoneYear(l *Location, want string, year int, dump string) (*Location, error) {
	line, rest, ok := cutLine(dump)
	if !ok || line == "" {
		return nil, errBadData
	}
	if l == nil {
		name := want
		if name == "" {
			name = line
		}
		l = &Location{name: name, hostName: name}
	} else if l.hostYearLoaded(year) {
		return l, nil
	}

	rows := 0
	for rest != "" {
		var row string
		row, rest, _ = cutLine(rest)
		if row == "" {
			continue
		}
		when, offset, dst, abbr, ok := parseHostTransition(row)
		if !ok {
			return nil, errBadData
		}
		idx := findZone(l.zone, abbr, offset, dst)
		if idx < 0 {
			if len(l.zone) >= 256 {
				return nil, errors.New("time: too many host zone transitions")
			}
			l.zone = append(l.zone, zone{name: abbr, offset: offset, isDST: dst})
			idx = len(l.zone) - 1
		}
		i := 0
		for i < len(l.tx) && l.tx[i].when < when {
			i++
		}
		if i < len(l.tx) && l.tx[i].when == when {
			l.tx[i].index = uint8(idx)
		} else {
			l.tx = append(l.tx, zoneTrans{})
			copy(l.tx[i+1:], l.tx[i:])
			l.tx[i] = zoneTrans{when: when, index: uint8(idx)}
		}
		rows++
	}
	if rows == 0 || len(l.zone) == 0 {
		return nil, errBadData
	}
	l.markHostYear(year)
	return l, nil
}

func unixUTCYear(sec int64) int {
	// Civil year without a Location. Absolute days since 1970-01-01.
	const day = int64(86400)
	days := sec / day
	if sec%day < 0 {
		days--
	}
	// Proleptic Gregorian (same as time.absDate's civilFromDays).
	z := days + 719468
	era := z / 146097
	if z < 0 {
		era = (z - 146096) / 146097
	}
	doe := z - era*146097
	yoe := (doe - doe/1460 + doe/36524 - doe/146096) / 365
	y := int(yoe) + int(era)*400
	doy := doe - (365*yoe + yoe/4 - yoe/100)
	mp := (5*doy + 2) / 153
	if mp+3 > 12 {
		y++
	}
	return y
}

func cutLine(s string) (line, rest string, ok bool) {
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			return s[:i], s[i+1:], true
		}
	}
	if s == "" {
		return "", "", false
	}
	return s, "", true
}

func parseHostTransition(row string) (when int64, offset int, dst bool, abbr string, ok bool) {
	// "<unix> <offset> <0|1> <abbr>"
	a, row, ok := cutField(row)
	if !ok {
		return
	}
	b, row, ok := cutField(row)
	if !ok {
		return
	}
	c, abbr, ok := cutField(row)
	if !ok || abbr == "" {
		ok = false
		return
	}
	when, ok = parseDecimal(a)
	if !ok {
		return
	}
	off, ok := parseDecimal(b)
	if !ok {
		return
	}
	offset = int(off)
	switch c {
	case "0":
		dst = false
	case "1":
		dst = true
	default:
		ok = false
	}
	return
}

func cutField(s string) (field, rest string, ok bool) {
	if s == "" {
		return "", "", false
	}
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", true
}

func parseDecimal(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	neg := false
	if s[0] == '-' {
		neg = true
		s = s[1:]
		if s == "" {
			return 0, false
		}
	}
	var n int64
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int64(c-'0')
	}
	if neg {
		n = -n
	}
	return n, true
}
