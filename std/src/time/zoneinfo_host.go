// Host zone tables for environments without TZif files (the browser).
// Offsets and transitions come from the host. Abbreviations are the host's
// short names and may differ from Go's zoneinfo abbreviations.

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

func loadHostLocation(name string) (*Location, bool) {
	dump, ok := runtime.HostZoneDump(name)
	if !ok || dump == "" {
		return nil, false
	}
	loc, err := parseHostZoneDump(name, dump)
	if err != nil {
		return nil, false
	}
	return loc, true
}

func parseHostZoneDump(want, dump string) (*Location, error) {
	line, rest, ok := cutLine(dump)
	if !ok || line == "" {
		return nil, errBadData
	}
	locName := want
	if locName == "" {
		locName = line
	}
	var zones []zone
	var tx []zoneTrans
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
		idx := findZone(zones, abbr, offset, dst)
		if idx < 0 {
			if len(zones) >= 256 {
				return nil, errors.New("time: too many host zone transitions")
			}
			zones = append(zones, zone{name: abbr, offset: offset, isDST: dst})
			idx = len(zones) - 1
		}
		tx = append(tx, zoneTrans{when: when, index: uint8(idx)})
	}
	if len(zones) == 0 || len(tx) == 0 {
		return nil, errBadData
	}
	l := &Location{name: locName, zone: zones, tx: tx}
	sec, _ := runtime.Walltime()
	for i := range tx {
		if tx[i].when <= sec && (i+1 == len(tx) || sec < tx[i+1].when) {
			l.cacheStart = tx[i].when
			l.cacheEnd = omega
			l.cacheZone = &l.zone[tx[i].index]
			if i+1 < len(tx) {
				l.cacheEnd = tx[i+1].when
			}
			break
		}
	}
	return l, nil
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
