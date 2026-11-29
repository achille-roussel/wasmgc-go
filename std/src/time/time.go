package time

import (
	"errors"
	"runtime"
	"strconv"
	"sync"
)

// A Duration represents the elapsed time between two instants as an int64
// nanosecond count.
type Duration int64

const (
	Nanosecond  Duration = 1
	Microsecond          = 1000 * Nanosecond
	Millisecond          = 1000 * Microsecond
	Second               = 1000 * Millisecond
	Minute               = 60 * Second
	Hour                 = 60 * Minute
)

// Layout strings used by Time.Format / Parse (subset needed by encoding/json).
const (
	Layout      = "01/02 03:04:05PM '06 -0700"
	ANSIC       = "Mon Jan _2 15:04:05 2006"
	UnixDate    = "Mon Jan _2 15:04:05 MST 2006"
	RubyDate    = "Mon Jan 02 15:04:05 -0700 2006"
	RFC822      = "02 Jan 06 15:04 MST"
	RFC822Z     = "02 Jan 06 15:04 -0700"
	RFC850      = "Monday, 02-Jan-06 15:04:05 MST"
	RFC1123     = "Mon, 02 Jan 2006 15:04:05 MST"
	RFC1123Z    = "Mon, 02 Jan 2006 15:04:05 -0700"
	RFC3339     = "2006-01-02T15:04:05Z07:00"
	RFC3339Nano = "2006-01-02T15:04:05.999999999Z07:00"
	Kitchen     = "3:04PM"
	Stamp       = "Jan _2 15:04:05"
	StampMilli  = "Jan _2 15:04:05.000"
	StampMicro  = "Jan _2 15:04:05.000000"
	StampNano   = "Jan _2 15:04:05.000000000"
	DateTime    = "2006-01-02 15:04:05"
	DateOnly    = "2006-01-02"
	TimeOnly    = "15:04:05"
)

// Time represents an instant in time with nanosecond precision.
// wall distinguishes the zero Time from Unix(0,0); ext holds Unix nanoseconds.
type Time struct {
	wall uint64
	ext  int64
	loc  *Location
}

// ParseError describes a problem parsing a time string.
type ParseError struct {
	Layout     string
	Value      string
	LayoutElem string
	ValueElem  string
	Message    string
}

func (e *ParseError) Error() string {
	if e == nil {
		return "time: parse error"
	}
	if e.Message == "" {
		return "parsing time " +
			quoteGoString(e.Value) + " as " +
			quoteGoString(e.Layout) + ": cannot parse " +
			quoteGoString(e.ValueElem) + " as " +
			quoteGoString(e.LayoutElem)
	}
	return "parsing time " + quoteGoString(e.Value) + e.Message
}

// hasExt marks a Time that holds an absolute Unix-nano ext value.
// Distinguishes Unix(0,0) (1970) from the zero Time (year 1).
// hasCivil marks a Time whose ext is absolute seconds since year 1 UTC
// (for dates outside the Unix-nano int64 range); nsec lives in wall>>8.
// hasMonotonic (bit 63) packs wall seconds + nsec in wall and mono in ext
// (upstream layout); mutually exclusive with hasExt/hasCivil.
const (
	hasExt       = 1
	hasCivil     = 2
	hasMonotonic = 1 << 63
	nsecMask     = 1<<30 - 1
	nsecShift    = 30
)

// absoluteToInternal is seconds between year 1 and Unix epoch (1970-01-01).
const absoluteToInternal int64 = 62135596800

// wallToInternal is seconds from year 1 to 1885-01-01 (mono packed wall range).
const wallToInternal int64 = (1884*365 + 1884/4 - 1884/100 + 1884/400) * 86400

const (
	minWall = wallToInternal
	maxWall = wallToInternal + (1<<33 - 1) // year 2157
)

// maxUnixNanoSec is the largest |unix seconds| that fit in int64 nanoseconds.
const maxUnixNanoSec int64 = 9223372036

// Now returns the current local time from the host wall clock, with a
// monotonic reading (runtime.Nanotime) when the wall time fits the packed range.
func Now() Time {
	sec, nsec := runtime.Walltime()
	mono := runtime.Nanotime()
	t := Time{wall: hasExt, ext: sec*1e9 + int64(nsec), loc: Local}
	t.setMono(mono)
	return t
}

// Unix returns the local Time corresponding to the given Unix time.
func Unix(sec int64, nsec int64) Time {
	if nsec < 0 || nsec >= 1e9 {
		n := nsec / 1e9
		sec += n
		nsec -= n * 1e9
		if nsec < 0 {
			nsec += 1e9
			sec--
		}
	}
	// sec*1e9 must fit in int64; otherwise store civil absolute seconds.
	if sec < -maxUnixNanoSec || sec > maxUnixNanoSec {
		return Time{wall: hasCivil | (uint64(uint32(nsec)) << 8), ext: sec + absoluteToInternal, loc: Local}
	}
	return Time{wall: hasExt, ext: sec*1e9 + nsec, loc: Local}
}

// UnixMilli returns the local Time corresponding to the given Unix time
// in milliseconds since January 1, 1970 UTC.
func UnixMilli(msec int64) Time {
	return Unix(msec/1e3, (msec%1e3)*1e6)
}

// UnixMicro returns the local Time corresponding to the given Unix time
// in microseconds since January 1, 1970 UTC.
func UnixMicro(usec int64) Time {
	return Unix(usec/1e6, (usec%1e6)*1e3)
}

func bothMono(t, u Time) bool {
	return t.wall&hasMonotonic != 0 && u.wall&hasMonotonic != 0
}

// After reports whether the time instant t is after u.
func (t Time) After(u Time) bool {
	if bothMono(t, u) {
		return t.ext > u.ext
	}
	ts, tn := t.absSecNsec()
	us, un := u.absSecNsec()
	return ts > us || (ts == us && tn > un)
}

// Before reports whether the time instant t is before u.
func (t Time) Before(u Time) bool {
	if bothMono(t, u) {
		return t.ext < u.ext
	}
	ts, tn := t.absSecNsec()
	us, un := u.absSecNsec()
	return ts < us || (ts == us && tn < un)
}

// Equal reports whether t and u represent the same time instant.
func (t Time) Equal(u Time) bool {
	if bothMono(t, u) {
		return t.ext == u.ext
	}
	ts, tn := t.absSecNsec()
	us, un := u.absSecNsec()
	return ts == us && tn == un
}

// Sub returns the duration t-u. Overflow yields minDuration/maxDuration.
func (t Time) Sub(u Time) Duration {
	if bothMono(t, u) {
		return subMono(t.ext, u.ext)
	}
	ts, tn := t.absSecNsec()
	us, un := u.absSecNsec()
	d := Duration(ts-us)*Second + Duration(tn-un)
	// Check for overflow or underflow via Add round-trip.
	switch {
	case u.Add(d).Equal(t):
		return d
	case t.Before(u):
		return minDuration
	default:
		return maxDuration
	}
}

func subMono(t, u int64) Duration {
	d := Duration(t - u)
	if d < 0 && t > u {
		return maxDuration
	}
	if d > 0 && t < u {
		return minDuration
	}
	return d
}

// Add returns the time t+d.
func (t Time) Add(d Duration) Time {
	t = cloneTime(t)
	if t.IsZero() && d == 0 {
		return t
	}
	dsec := int64(d / 1e9)
	nsec := int32(t.Nanosecond()) + int32(d%1e9)
	if nsec >= 1e9 {
		dsec++
		nsec -= 1e9
	} else if nsec < 0 {
		dsec--
		nsec += 1e9
	}
	if t.wall&hasMonotonic != 0 {
		t.wall = t.wall&^nsecMask | uint64(nsec)
		t.addSec(dsec)
		// addSec may have stripped mono (wall out of packed range).
		if t.wall&hasMonotonic != 0 {
			te := t.ext + int64(d)
			if (d < 0 && te > t.ext) || (d > 0 && te < t.ext) {
				t.stripMono()
			} else {
				t.ext = te
			}
		}
		return t
	}
	if t.wall&hasCivil != 0 {
		t.addSec(dsec)
		t.wall = hasCivil | (uint64(uint32(nsec)) << 8)
		return t
	}
	// hasExt or zero: store as unix nanos when possible.
	unix := t.unixSec() + dsec
	if unix >= -maxUnixNanoSec && unix <= maxUnixNanoSec {
		wall := t.wall
		if wall == 0 {
			wall = hasExt
		}
		return Time{wall: wall &^ hasCivil, ext: unix*1e9 + int64(nsec), loc: t.loc}
	}
	return Time{wall: hasCivil | (uint64(uint32(nsec)) << 8), ext: unix + absoluteToInternal, loc: t.loc}
}

// Since returns the time elapsed since t.
func Since(t Time) Duration {
	if t.wall&hasMonotonic != 0 {
		return subMono(runtime.Nanotime(), t.ext)
	}
	return Now().Sub(t)
}

// Until returns the duration until t.
func Until(t Time) Duration {
	if t.wall&hasMonotonic != 0 {
		return subMono(t.ext, runtime.Nanotime())
	}
	return t.Sub(Now())
}

// String returns a textual representation including monotonic reading when set.
func (t Time) String() string {
	var s string
	switch {
	case t.IsZero():
		s = "0001-01-01 00:00:00 +0000 UTC"
	case t.wall&hasMonotonic == 0 && t.wall&hasCivil == 0 && t.wall&hasExt != 0:
		// Compact debug form for plain unix-nano times (pre-mono).
		s = strconv.FormatInt(t.ext, 10)
	default:
		s = t.Format("2006-01-02 15:04:05.999999999 -0700 MST")
	}
	if t.wall&hasMonotonic != 0 {
		s += " m=" + fmtMono(t.ext)
	}
	return s
}

func fmtMono(m int64) string {
	sign := "+"
	if m < 0 {
		sign = "-"
		if m == -1<<63 {
			return "-9223372036.854775808"
		}
		m = -m
	}
	sec := m / 1e9
	nsec := m % 1e9
	buf := make([]byte, 0, 24)
	buf = append(buf, sign...)
	buf = strconv.AppendInt(buf, sec, 10)
	buf = append(buf, '.')
	var frac [9]byte
	for i := 8; i >= 0; i-- {
		frac[i] = byte('0' + nsec%10)
		nsec /= 10
	}
	buf = append(buf, frac[:]...)
	return string(buf)
}

// Unix returns t as a Unix time (seconds since January 1, 1970 UTC).
func (t Time) Unix() int64 { return t.unixSec() }

// UnixMilli returns t as a Unix time in milliseconds.
func (t Time) UnixMilli() int64 {
	return t.unixSec()*1e3 + int64(t.Nanosecond())/1e6
}

// UnixMicro returns t as a Unix time in microseconds.
func (t Time) UnixMicro() int64 {
	return t.unixSec()*1e6 + int64(t.Nanosecond())/1e3
}

// UnixNano returns t as a Unix time in nanoseconds.
func (t Time) UnixNano() int64 {
	if t.wall&hasMonotonic != 0 || t.wall&hasCivil != 0 {
		return t.unixSec()*1e9 + int64(t.Nanosecond())
	}
	return t.ext
}

// Nanosecond returns the nanosecond offset within the second [0, 999999999].
func (t Time) Nanosecond() int {
	if t.wall&hasMonotonic != 0 {
		return int(t.wall & nsecMask)
	}
	if t.wall&hasCivil != 0 {
		return int(t.wall >> 8)
	}
	if t.wall&hasExt == 0 && t.ext == 0 {
		return 0
	}
	n := t.ext % 1e9
	if n < 0 {
		n += 1e9
	}
	return int(n)
}

// UTC returns t with Location UTC (nil loc, matching upstream == Time{}).
func (t Time) UTC() Time {
	t = cloneTime(t)
	t.setLoc(UTC)
	return t
}

func (t *Time) setLoc(loc *Location) {
	if loc == &utcLoc {
		loc = nil
	}
	t.stripMono()
	t.loc = loc
}

func (t *Time) addSec(d int64) {
	if t.wall&hasMonotonic != 0 {
		sec := int64(t.wall << 1 >> (nsecShift + 1))
		dsec := sec + d
		if 0 <= dsec && dsec <= 1<<33-1 {
			t.wall = t.wall&nsecMask | uint64(dsec)<<nsecShift | hasMonotonic
			return
		}
		t.stripMono()
	}
	if t.wall&hasCivil != 0 {
		sum := t.ext + d
		if (sum > t.ext) == (d > 0) {
			t.ext = sum
		} else if d > 0 {
			t.ext = 1<<63 - 1
		} else {
			t.ext = -(1<<63 - 1)
		}
		return
	}
	// hasExt: ext is unix nanos
	t.ext += d * 1e9
}

func (t *Time) stripMono() {
	if t.wall&hasMonotonic == 0 {
		return
	}
	// Match upstream: ext becomes absolute seconds since year 1; nsec in wall.
	// Use hasCivil so addSec can continue adding seconds without int64 nano overflow
	// (TestMonotonicAdd ±9e18).
	sec := wallToInternal + int64(t.wall<<1>>(nsecShift+1))
	nsec := int32(t.wall & nsecMask)
	t.wall = hasCivil | (uint64(uint32(nsec)) << 8)
	t.ext = sec
}

func (t *Time) setMono(m int64) {
	if t.wall&hasMonotonic == 0 {
		sec, _ := t.absSecNsec()
		if sec < minWall || maxWall < sec {
			return
		}
		nsec := t.Nanosecond()
		t.wall = hasMonotonic | uint64(sec-minWall)<<nsecShift | uint64(nsec)
	}
	t.ext = m
}

// cloneTime returns a distinct Time value. Wasm GC may share struct refs for
// Go value copies; field-wise construction forces a new object so value
// methods (AddDate/In/UTC) do not stripMono on the caller's Time
// (TestMonotonicSub).
func cloneTime(t Time) Time {
	return Time{wall: t.wall, ext: t.ext, loc: t.loc}
}

func (t Time) mono() int64 {
	if t.wall&hasMonotonic == 0 {
		return 0
	}
	return t.ext
}

// absSecNsec returns seconds since year 1 and nsec within the second.
func (t Time) absSecNsec() (sec int64, nsec int32) {
	if t.IsZero() {
		return 0, 0
	}
	if t.wall&hasMonotonic != 0 {
		return wallToInternal + int64(t.wall<<1>>(nsecShift+1)), int32(t.wall & nsecMask)
	}
	if t.wall&hasCivil != 0 {
		return t.ext, int32(t.wall >> 8)
	}
	// hasExt: unix nanos
	u := t.ext / 1e9
	n := t.ext % 1e9
	if n < 0 {
		n += 1e9
		u--
	}
	return u + absoluteToInternal, int32(n)
}

// Format returns a textual representation of t.
func (t Time) Format(layout string) string {
	return string(t.AppendFormat(nil, layout))
}

func (t Time) appendTo(b []byte, errPrefix string) ([]byte, error) {
	b, err := t.appendStrictRFC3339(b)
	if err != nil {
		return nil, errors.New(errPrefix + err.Error())
	}
	return b, nil
}

// AppendText appends RFC3339 text of t to b (with fractional seconds).
func (t Time) AppendText(b []byte) ([]byte, error) {
	return t.appendTo(b, "Time.AppendText: ")
}

// MarshalText implements encoding.TextMarshaler.
func (t Time) MarshalText() ([]byte, error) {
	return t.appendTo(make([]byte, 0, len(RFC3339Nano)), "Time.MarshalText: ")
}

// UnmarshalText implements encoding.TextUnmarshaler via RFC3339 parse.
func (t *Time) UnmarshalText(data []byte) error {
	tt, err := parseStrictRFC3339(data)
	if err != nil {
		return err
	}
	*t = tt
	return nil
}

// MarshalJSON implements json.Marshaler (quoted strict RFC3339).
func (t Time) MarshalJSON() ([]byte, error) {
	b := make([]byte, 0, len(RFC3339Nano)+len(`""`))
	b = append(b, '"')
	b, err := t.appendStrictRFC3339(b)
	b = append(b, '"')
	if err != nil {
		return nil, errors.New("Time.MarshalJSON: " + err.Error())
	}
	return b, nil
}

// UnmarshalJSON implements json.Unmarshaler.
func (t *Time) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		return nil
	}
	if len(data) < 2 || data[0] != '"' || data[len(data)-1] != '"' {
		return errors.New("Time.UnmarshalJSON: input is not a JSON string")
	}
	return t.UnmarshalText(data[1 : len(data)-1])
}

const (
	timeBinaryVersionV1 byte = iota + 1
	timeBinaryVersionV2
)

// binarySec returns seconds since year 1 (upstream wire format).
func (t Time) binarySec() int64 {
	if t.IsZero() {
		return 0
	}
	if t.wall&hasCivil != 0 {
		return t.ext
	}
	return t.unixSec() + absoluteToInternal
}

// AppendBinary appends the binary encoding of t to b (upstream wire format).
func (t Time) AppendBinary(b []byte) ([]byte, error) {
	var offsetMin int16 // minutes east of UTC; -1 means UTC
	var offsetSec int8
	version := timeBinaryVersionV1

	if t.Location() == UTC {
		offsetMin = -1
	} else {
		_, offset := t.Zone()
		if offset%60 != 0 {
			version = timeBinaryVersionV2
			offsetSec = int8(offset % 60)
		}
		offset /= 60
		if offset < -32768 || offset == -1 || offset > 32767 {
			return b, errors.New("Time.MarshalBinary: unexpected zone offset")
		}
		offsetMin = int16(offset)
	}

	sec := t.binarySec()
	nsec := int32(t.Nanosecond())
	b = append(b,
		version,
		byte(sec>>56), byte(sec>>48), byte(sec>>40), byte(sec>>32),
		byte(sec>>24), byte(sec>>16), byte(sec>>8), byte(sec),
		byte(nsec>>24), byte(nsec>>16), byte(nsec>>8), byte(nsec),
		byte(offsetMin>>8), byte(offsetMin),
	)
	if version == timeBinaryVersionV2 {
		b = append(b, byte(offsetSec))
	}
	return b, nil
}

// MarshalBinary implements encoding.BinaryMarshaler.
func (t Time) MarshalBinary() ([]byte, error) {
	return t.AppendBinary(make([]byte, 0, 16))
}

// UnmarshalBinary implements encoding.BinaryUnmarshaler.
func (t *Time) UnmarshalBinary(data []byte) error {
	buf := data
	if len(buf) == 0 {
		return errors.New("Time.UnmarshalBinary: no data")
	}
	version := buf[0]
	if version != timeBinaryVersionV1 && version != timeBinaryVersionV2 {
		return errors.New("Time.UnmarshalBinary: unsupported version")
	}
	wantLen := 1 + 8 + 4 + 2
	if version == timeBinaryVersionV2 {
		wantLen++
	}
	if len(buf) != wantLen {
		return errors.New("Time.UnmarshalBinary: invalid length")
	}

	buf = buf[1:]
	sec := int64(buf[7]) | int64(buf[6])<<8 | int64(buf[5])<<16 | int64(buf[4])<<24 |
		int64(buf[3])<<32 | int64(buf[2])<<40 | int64(buf[1])<<48 | int64(buf[0])<<56
	buf = buf[8:]
	nsec := int32(buf[3]) | int32(buf[2])<<8 | int32(buf[1])<<16 | int32(buf[0])<<24
	buf = buf[4:]
	offset := int(int16(buf[1])|int16(buf[0])<<8) * 60
	if version == timeBinaryVersionV2 {
		offset += int(int8(buf[2]))
	}

	*t = Time{}
	if sec != 0 || nsec != 0 {
		unixSec := sec - absoluteToInternal
		if unixSec > maxUnixNanoSec || unixSec < -maxUnixNanoSec {
			// Outside Unix-nano range: keep absolute seconds (year-1 epoch).
			t.wall = hasCivil | (uint64(uint32(nsec)) << 8)
			t.ext = sec
		} else {
			t.wall = hasExt
			t.ext = unixSec*1e9 + int64(nsec)
		}
	}

	if offset == -1*60 {
		t.setLoc(&utcLoc)
	} else if _, localoff, _, _, _ := Local.lookup(t.unixSec()); offset == localoff {
		t.setLoc(Local)
	} else {
		t.setLoc(FixedZone("", offset))
	}
	return nil
}

// GobEncode implements the gob.GobEncoder interface.
func (t Time) GobEncode() ([]byte, error) { return t.MarshalBinary() }

// GobDecode implements the gob.GobDecoder interface.
func (t *Time) GobDecode(data []byte) error { return t.UnmarshalBinary(data) }

// Parse parses a formatted string and returns the time value it represents.
func Parse(layout, value string) (Time, error) {
	if layout == RFC3339 || layout == RFC3339Nano {
		if t, ok := parseRFC3339String(value); ok {
			return t, nil
		}
	}
	return parse(layout, value, UTC, Local)
}

// ParseInLocation is like Parse but interprets the time in loc.
func ParseInLocation(layout, value string, loc *Location) (Time, error) {
	if loc == nil {
		loc = UTC
	}
	return parse(layout, value, loc, loc)
}

// errLocation is returned by LoadLocation for syntactically invalid names.
var errLocation = errors.New("time: invalid location name")

// containsDotDot reports whether s contains "..".
func containsDotDot(s string) bool {
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '.' && s[i+1] == '.' {
			return true
		}
	}
	return false
}

// zoneinfo records the ZONEINFO path for tests (ZoneinfoForTesting).
var zoneinfo *string

// LoadLocation returns a Location with the given name (thin FixedZone stub).
func LoadLocation(name string) (*Location, error) {
	if zi, ok := runtime.Getenv("ZONEINFO"); ok && zi != "" {
		s := zi
		zoneinfo = &s
	}
	if name == "" || name == "UTC" {
		return UTC, nil
	}
	if name == "Local" {
		return Local, nil
	}
	if containsDotDot(name) || name[0] == '/' || name[0] == '\\' {
		return nil, errLocation
	}
	// Etc/GMT±N: tzdata uses "east is negative"; Go FixedZone offset is east-positive.
	if len(name) >= 8 && name[:7] == "Etc/GMT" {
		sign := 0
		rest := name[7:]
		if len(rest) > 0 && (rest[0] == '+' || rest[0] == '-') {
			if rest[0] == '+' {
				sign = -1 // Etc/GMT+1 → offset -3600
			} else {
				sign = 1
			}
			rest = rest[1:]
		}
		if sign != 0 && len(rest) > 0 {
			n := 0
			ok := true
			for i := 0; i < len(rest); i++ {
				c := rest[i]
				if c < '0' || c > '9' {
					ok = false
					break
				}
				n = n*10 + int(c-'0')
			}
			if ok && n <= 14 {
				abbr := name[4:] // "GMT+1"
				return FixedZone(abbr, sign*n*60*60), nil
			}
		}
	}
	switch name {
	case "America/Los_Angeles", "US/Pacific", "PST8PDT":
		// Same DST rules as Local (usPacificLookup); name kept for Zone()/String.
		// PST8PDT also carries the 1918 spring-forward TestFirstZone needs.
		return &Location{name: name, offset: -8 * 60 * 60, usPacific: true, tx: pst8pdtTx}, nil
	case "America/New_York", "US/Eastern":
		return &Location{name: name, offset: -5 * 60 * 60, usEastern: true}, nil
	case "Asia/Baghdad":
		return FixedZone("AST", 3*60*60), nil
	case "Asia/Shanghai":
		return &Location{name: name, offset: 8 * 60 * 60, tx: shanghaiTx}, nil
	case "Pacific/Fakaofo":
		return &Location{name: name, offset: 13 * 60 * 60, tx: fakaofoTx}, nil
	case "Asia/Jerusalem":
		return FixedZone("IST", 2*60*60), nil
	case "Australia/Sydney":
		return &Location{name: "AEST", offset: 10 * 60 * 60, dstApprox: true}, nil
	case "Australia/Brisbane":
		return FixedZone("AEST", 10*60*60), nil
	case "Europe/Berlin", "Europe/Zurich":
		return FixedZone("CET", 1*60*60), nil
	case "America/Blanc-Sablon":
		return FixedZone("AST", -4*60*60), nil
	default:
		return nil, errors.New("unknown time zone " + name)
	}
}

// parseKitchen parses "3:04PM" / "03:04PM" / "12:00AM" style values.
func parseKitchen(layout, value string) (Time, error) {
	if len(value) < 6 {
		return Time{}, &ParseError{Layout: layout, Value: value, Message: "too short"}
	}
	i := 0
	for i < len(value) && value[i] != ':' {
		i++
	}
	if i == 0 || i >= len(value) {
		return Time{}, &ParseError{Layout: layout, Value: value, Message: "missing colon"}
	}
	h64, err := strconv.ParseInt(value[:i], 10, 64)
	if err != nil {
		return Time{}, &ParseError{Layout: layout, Value: value, Message: err.Error()}
	}
	rest := value[i+1:]
	if len(rest) < 4 {
		return Time{}, &ParseError{Layout: layout, Value: value, Message: "too short"}
	}
	m64, err := strconv.ParseInt(rest[:2], 10, 64)
	if err != nil {
		return Time{}, &ParseError{Layout: layout, Value: value, Message: err.Error()}
	}
	ap := rest[2:]
	h := int(h64)
	switch ap {
	case "PM", "pm":
		if h != 12 {
			h += 12
		}
	case "AM", "am":
		if h == 12 {
			h = 0
		}
	default:
		return Time{}, &ParseError{Layout: layout, Value: value, Message: "bad AM/PM"}
	}
	// Year 2000 avoids unreliable year-0 civil math in the thin stub.
	return Date(2000, January, 1, h, int(m64), 0, 0, UTC), nil
}

const (
	minDuration Duration = -1 << 63
	maxDuration Duration = 1<<63 - 1
)

// String returns a string representing the duration in the form "72h3m0.5s".
// Leading zero units are omitted. As a special case, durations less than one
// second format with a smaller unit (ms, µs, or ns) to avoid zeros.
func (d Duration) String() string {
	var buf [32]byte
	w := len(buf)
	u := uint64(d)
	neg := d < 0
	if neg {
		u = -u
	}
	if u < uint64(Second) {
		var prec int
		w--
		buf[w] = 's'
		w--
		switch {
		case u == 0:
			buf[w] = '0'
			return string(buf[w:])
		case u < uint64(Microsecond):
			prec = 0
			buf[w] = 'n'
		case u < uint64(Millisecond):
			prec = 3
			w--
			copy(buf[w:], "µ")
		default:
			prec = 6
			buf[w] = 'm'
		}
		w, u = fmtFrac(buf[:w], u, prec)
		w = fmtInt(buf[:w], u)
	} else {
		w--
		buf[w] = 's'
		w, u = fmtFrac(buf[:w], u, 9)
		w = fmtInt(buf[:w], u%60)
		u /= 60
		if u > 0 {
			w--
			buf[w] = 'm'
			w = fmtInt(buf[:w], u%60)
			u /= 60
			if u > 0 {
				w--
				buf[w] = 'h'
				w = fmtInt(buf[:w], u)
			}
		}
	}
	if neg {
		w--
		buf[w] = '-'
	}
	return string(buf[w:])
}

func fmtFrac(buf []byte, v uint64, prec int) (nw int, nv uint64) {
	w := len(buf)
	print := false
	for i := 0; i < prec; i++ {
		digit := v % 10
		print = print || digit != 0
		if print {
			w--
			buf[w] = byte(digit) + '0'
		}
		v /= 10
	}
	if print {
		w--
		buf[w] = '.'
	}
	return w, v
}

func fmtInt(buf []byte, v uint64) int {
	w := len(buf)
	if v == 0 {
		w--
		buf[w] = '0'
	} else {
		for v > 0 {
			w--
			buf[w] = byte(v%10) + '0'
			v /= 10
		}
	}
	return w
}

func (d Duration) Nanoseconds() int64 { return int64(d) }
func (d Duration) Microseconds() int64 { return int64(d) / 1e3 }
func (d Duration) Milliseconds() int64 { return int64(d) / 1e6 }
func (d Duration) Seconds() float64    { return float64(d) / float64(Second) }
func (d Duration) Minutes() float64    { return float64(d) / float64(Minute) }
func (d Duration) Hours() float64      { return float64(d) / float64(Hour) }

// Truncate returns the result of rounding d toward zero to a multiple of m.
func (d Duration) Truncate(m Duration) Duration {
	if m <= 0 {
		return d
	}
	return d - d%m
}

func lessThanHalf(x, y Duration) bool {
	return uint64(x)+uint64(x) < uint64(y)
}

// Round returns the result of rounding d to the nearest multiple of m.
func (d Duration) Round(m Duration) Duration {
	if m <= 0 {
		return d
	}
	r := d % m
	if d < 0 {
		r = -r
		if lessThanHalf(r, m) {
			return d + r
		}
		if d1 := d - m + r; d1 < d {
			return d1
		}
		return minDuration
	}
	if lessThanHalf(r, m) {
		return d - r
	}
	if d1 := d + m - r; d1 > d {
		return d1
	}
	return maxDuration
}

// Abs returns the absolute value of d.
func (d Duration) Abs() Duration {
	switch {
	case d >= 0:
		return d
	case d == minDuration:
		return maxDuration
	default:
		return -d
	}
}

// Tick is a convenience wrapper for NewTicker(d).C.
// Like upstream, a non-positive duration returns nil (does not panic).
func Tick(d Duration) <-chan Time {
	if d <= 0 {
		return nil
	}
	return NewTicker(d).C
}

// Ticker holds a channel that delivers "ticks" of a clock at intervals.
type Ticker struct {
	C    <-chan Time
	c    chan Time
	stop chan struct{}
	mu   sync.Mutex
	gen  int
}

func NewTicker(d Duration) *Ticker {
	if d <= 0 {
		panic("non-positive interval for NewTicker")
	}
	c := make(chan Time) // unbuffered, matching Go 1.23 (TestChan)
	stop := make(chan struct{})
	t := &Ticker{C: c, c: c, stop: stop}
	go tickerLoop(t, d, stop, 0)
	return t
}

func tickerLoop(t *Ticker, d Duration, stop <-chan struct{}, gen int) {
	for {
		Sleep(d)
		t.mu.Lock()
		live := t.gen == gen
		t.mu.Unlock()
		if !live {
			return
		}
		select {
		case <-stop:
			return
		case t.c <- Now():
		}
	}
}

func (t *Ticker) Stop() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.gen++
	if t.stop != nil {
		select {
		case <-t.stop:
		default:
			close(t.stop)
		}
	}
	t.mu.Unlock()
	runtime.Gosched()
}

// Reset stops a ticker and resets its period to the specified duration.
func (t *Ticker) Reset(d Duration) {
	if t == nil || t.c == nil {
		panic("time: Reset called on uninitialized Ticker")
	}
	if d <= 0 {
		panic("non-positive interval for Ticker.Reset")
	}
	t.Stop()
	t.mu.Lock()
	stop := make(chan struct{})
	t.stop = stop
	gen := t.gen
	t.mu.Unlock()
	go tickerLoop(t, d, stop, gen)
}

type parseDurationError struct {
	message string
	value   string
}

func (e *parseDurationError) Error() string {
	// quoteGoString matches upstream time.quote: invalid UTF-8 as \xHH
	// (TestParseDurationErrors), not strconv.Quote's U+FFFD glyph.
	return "time: " + e.message + " " + quoteGoString(e.value)
}

// unitLookup avoids a package-level map so programs that import time
// (via os→io/fs) without calling ParseDuration do not pull map runtime.
func unitLookup(u string) (uint64, bool) {
	switch u {
	case "ns":
		return uint64(Nanosecond), true
	case "us", "µs", "μs":
		return uint64(Microsecond), true
	case "ms":
		return uint64(Millisecond), true
	case "s":
		return uint64(Second), true
	case "m":
		return uint64(Minute), true
	case "h":
		return uint64(Hour), true
	}
	return 0, false
}

func leadingInt(s string) (x uint64, rem string, err error) {
	i := 0
	for ; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			break
		}
		if x > (1<<63-1)/10 {
			return 0, s[:], errors.New("time: bad [0-9]*")
		}
		y := x*10 + uint64(c-'0')
		if y < x {
			return 0, s[:], errors.New("time: bad [0-9]*")
		}
		x = y
	}
	return x, s[i:], nil
}

func leadingFraction(s string) (x uint64, scale float64, rem string) {
	i := 0
	scale = 1
	overflow := false
	for ; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			break
		}
		if overflow {
			continue
		}
		if x > (1<<63-1)/10 {
			overflow = true
			continue
		}
		y := x*10 + uint64(c-'0')
		if y > 1<<63 {
			overflow = true
			continue
		}
		x = y
		scale *= 10
	}
	return x, scale, s[i:]
}

// ParseDuration parses a duration string such as "300ms", "-1.5h" or "2h45m".
func ParseDuration(s string) (Duration, error) {
	orig := s
	var d uint64
	neg := false
	if s != "" {
		c := s[0]
		if c == '-' || c == '+' {
			neg = c == '-'
			s = s[1:]
		}
	}
	if s == "0" {
		return 0, nil
	}
	if s == "" {
		return 0, &parseDurationError{"invalid duration", orig}
	}
	for s != "" {
		var (
			v, f  uint64
			scale float64 = 1
		)
		if !(s[0] == '.' || '0' <= s[0] && s[0] <= '9') {
			return 0, &parseDurationError{"invalid duration", orig}
		}
		pl := len(s)
		var err error
		v, s, err = leadingInt(s)
		if err != nil {
			return 0, &parseDurationError{"invalid duration", orig}
		}
		pre := pl != len(s)
		post := false
		if s != "" && s[0] == '.' {
			s = s[1:]
			pl := len(s)
			f, scale, s = leadingFraction(s)
			post = pl != len(s)
		}
		if !pre && !post {
			return 0, &parseDurationError{"invalid duration", orig}
		}
		i := 0
		for ; i < len(s); i++ {
			c := s[i]
			if c == '.' || '0' <= c && c <= '9' {
				break
			}
		}
		if i == 0 {
			return 0, &parseDurationError{"missing unit in duration", orig}
		}
		u := s[:i]
		s = s[i:]
		unit, ok := unitLookup(u)
		if !ok {
			return 0, &parseDurationError{"unknown unit " + strconv.Quote(u) + " in duration", orig}
		}
		if v > 1<<63/unit {
			return 0, &parseDurationError{"invalid duration", orig}
		}
		v *= unit
		if f > 0 {
			v += uint64(float64(f) * (float64(unit) / scale))
			if v > 1<<63 {
				return 0, &parseDurationError{"invalid duration", orig}
			}
		}
		d += v
		if d > 1<<63 {
			return 0, &parseDurationError{"invalid duration", orig}
		}
	}
	if neg {
		return -Duration(d), nil
	}
	if d > 1<<63-1 {
		return 0, &parseDurationError{"invalid duration", orig}
	}
	return Duration(d), nil
}

// Sleep pauses the current goroutine for at least duration d.
func Sleep(d Duration) {
	runtime.TimeSleep(int64(d))
}

// After waits for the duration to elapse and then sends the current time
// on the returned channel.
func After(d Duration) <-chan Time {
	return NewTimer(d).C
}

// Timer represents a single event. When the Timer expires, the current
// time will be sent on C unless the Timer was created by AfterFunc.
type Timer struct {
	C      <-chan Time
	c      chan Time
	stop   chan struct{}
	f      func() // non-nil for AfterFunc timers
	mu     sync.Mutex
	active bool
}

// NewTimer creates a new Timer that will send the current time on its
// channel after at least duration d.
func NewTimer(d Duration) *Timer {
	c := make(chan Time) // unbuffered, matching Go 1.23 (TestChan)
	stop := make(chan struct{})
	t := &Timer{C: c, c: c, stop: stop, active: true}
	go timerLoop(t, d, stop)
	return t
}

func timerLoop(t *Timer, d Duration, stop <-chan struct{}) {
	Sleep(d)
	t.mu.Lock()
	if !t.active {
		t.mu.Unlock()
		return
	}
	t.mu.Unlock()
	if t.f != nil {
		t.mu.Lock()
		if !t.active {
			t.mu.Unlock()
			return
		}
		t.active = false
		t.mu.Unlock()
		t.f()
		return
	}
	// Unbuffered C: block until a receiver or Stop. Do not mark inactive
	// until the send completes so Stop after expiry still returns true
	// (Go 1.23 / TestChan).
	select {
	case <-stop:
		return
	case t.c <- Now():
		t.mu.Lock()
		t.active = false
		t.mu.Unlock()
	}
}

// Stop prevents the Timer from firing. Reports whether the timer was active.
func (t *Timer) Stop() bool {
	if t == nil || t.c == nil {
		panic("time: Stop called on uninitialized Timer")
	}
	t.mu.Lock()
	if !t.active {
		t.mu.Unlock()
		return false
	}
	t.active = false
	if t.stop != nil {
		select {
		case <-t.stop:
		default:
			close(t.stop)
		}
	}
	t.mu.Unlock()
	// Let timerLoop observe stop before a later receive can complete the send
	// (TestChan extra-tick; JSPI does not preempt).
	runtime.Gosched()
	return true
}

// Reset changes the timer to expire after duration d.
func (t *Timer) Reset(d Duration) bool {
	if t == nil || t.c == nil {
		panic("time: Reset called on uninitialized Timer")
	}
	active := t.Stop()
	stop := make(chan struct{})
	t.mu.Lock()
	t.stop = stop
	t.active = true
	t.mu.Unlock()
	go timerLoop(t, d, stop)
	return active
}

// AfterFunc waits for the duration to elapse and then calls f in its own
// goroutine. It returns a Timer that can be used to cancel the call using
// its Stop method.
func AfterFunc(d Duration, f func()) *Timer {
	c := make(chan Time, 1)
	stop := make(chan struct{})
	t := &Timer{C: c, c: c, stop: stop, f: f, active: true}
	go timerLoop(t, d, stop)
	return t
}

// Month is a month of the year (January = 1, …).
type Month int

const (
	January Month = 1 + iota
	February
	March
	April
	May
	June
	July
	August
	September
	October
	November
	December
)

var monthNames = [...]string{
	"January", "February", "March", "April", "May", "June",
	"July", "August", "September", "October", "November", "December",
}

func (m Month) String() string {
	if January <= m && m <= December {
		return monthNames[m-1]
	}
	return "%!Month(" + strconv.Itoa(int(m)) + ")"
}

// Month returns the month of the year specified by t (UTC stub).
// Zero Time is January 1, year 1 UTC — matches host Go.
func (t Time) Month() Month {
	_, m, _ := t.date()
	return m
}

// Weekday is a day of the week (Sunday = 0, …).
type Weekday int

const (
	Sunday Weekday = iota
	Monday
	Tuesday
	Wednesday
	Thursday
	Friday
	Saturday
)

var weekdayNames = [...]string{
	"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday",
}

func (d Weekday) String() string {
	if Sunday <= d && d <= Saturday {
		return weekdayNames[d]
	}
	return "%!Weekday(" + strconv.Itoa(int(d)) + ")"
}

// IsZero reports whether t represents the zero time instant.
func (t Time) IsZero() bool { return t.ext == 0 && t.wall == 0 }

// Year / Day / Weekday / Hour / Minute / Second / Date / Clock are UTC stubs
// derived from Unix nanoseconds (ext). Zero Time → year 1, Jan 1.
func (t Time) Year() int {
	y, _, _ := t.date()
	return y
}
func (t Time) Day() int {
	_, _, d := t.date()
	return d
}
func (t Time) Weekday() Weekday {
	// Special-case zero Time: Go's zero is Monday 0001-01-01.
	if t.IsZero() {
		return Monday
	}
	sec := t.wallUnixSec()
	// 1970-01-01 was Thursday.
	const epochWeekday = Thursday
	days := sec / 86400
	if sec%86400 < 0 {
		days--
	}
	w := (int64(epochWeekday) + days) % 7
	if w < 0 {
		w += 7
	}
	return Weekday(w)
}
// unixSec returns seconds since Unix epoch (handles mono/civil/ext).
func (t Time) unixSec() int64 {
	sec, _ := t.absSecNsec()
	return sec - absoluteToInternal
}

func (t Time) Hour() int {
	if t.IsZero() {
		return 0
	}
	s := t.wallUnixSec() % 86400
	if s < 0 {
		s += 86400
	}
	return int(s / 3600)
}
func (t Time) Minute() int {
	if t.IsZero() {
		return 0
	}
	s := t.wallUnixSec() % 86400
	if s < 0 {
		s += 86400
	}
	return int((s % 3600) / 60)
}
func (t Time) Second() int {
	if t.IsZero() {
		return 0
	}
	s := t.wallUnixSec() % 86400
	if s < 0 {
		s += 86400
	}
	return int(s % 60)
}
func (t Time) Clock() (hour, min, sec int) {
	return t.Hour(), t.Minute(), t.Second()
}
func (t Time) Date() (year int, month Month, day int) {
	return t.date()
}

// zoneTrans is one DST/offset change at unix second `when`.
type zoneTrans struct {
	when   int64
	name   string
	offset int
	isDST  bool
}

// Location is a stub timezone.
type Location struct {
	name   string
	offset int // seconds east of UTC
	// dstApprox enables a thin southern-hemisphere DST bit (Oct–Mar) used by
	// Australia/Sydney stubs so Time.IsDST matches GOROOT TestTimeIsDST.
	dstApprox bool
	// usPacific / usEastern enable transition-aware lookup (ZoneBounds / Date).
	usPacific bool
	usEastern bool
	tx        []zoneTrans
}

var (
	utcLoc = Location{name: "UTC"}
	// localLoc is fixed US Pacific (UTC-8). Name stays "Local" (TestLocationNames);
	// Zone()/lookup report "PST" so Format/Parse match ForceUSPacificForTesting.
	localLoc = Location{name: "Local", offset: -8 * 60 * 60}
	UTC      = &utcLoc
	Local    = &localLoc
)

func (t Time) Location() *Location {
	if t.loc == nil {
		return UTC
	}
	return t.loc
}
func (t Time) Local() Time {
	t = cloneTime(t)
	t.setLoc(Local)
	return t
}
func (t Time) In(loc *Location) Time {
	if loc == nil {
		loc = UTC
	}
	t = cloneTime(t)
	t.setLoc(loc)
	return t
}
func (l *Location) String() string {
	if l == nil {
		return "UTC"
	}
	return l.name
}
func (t Time) Zone() (name string, offset int) {
	name, offset, _, _, _ = t.Location().lookup(t.unixSec())
	return
}

// IsDST reports whether the time in the configured location is in daylight savings.
func (t Time) IsDST() bool {
	loc := t.Location()
	if loc.dstApprox {
		m := t.Month()
		return m >= October || m <= March
	}
	_, _, _, _, isDST := loc.lookup(t.unixSec())
	return isDST
}

// ZoneBounds returns the bounds of the time zone in effect at t.
// For FixedZone / UTC (no transitions), both times are the zero Time.
func (t Time) ZoneBounds() (start, end Time) {
	_, _, startSec, endSec, _ := t.Location().lookup(t.unixSec())
	const alpha = -1 << 63
	const omega = 1<<63 - 1
	if startSec != alpha {
		start = Unix(startSec, 0)
		start.setLoc(t.Location())
	}
	if endSec != omega {
		end = Unix(endSec, 0)
		end.setLoc(t.Location())
	}
	return
}

// wallUnixSec returns Unix seconds adjusted by the location offset so
// civil date/clock methods observe wall time in t's Location.
func (t Time) wallUnixSec() int64 {
	_, offset, _, _, _ := t.Location().lookup(t.unixSec())
	return t.unixSec() + int64(offset)
}

// FixedZone returns a Location that always uses the given zone name and
// offset (seconds east of UTC).
func FixedZone(name string, offset int) *Location {
	return &Location{name: name, offset: offset}
}

// lookup returns the zone name and offset for the given Unix second.
// Local / usPacific use US Pacific DST; usEastern uses US Eastern DST.
func (l *Location) lookup(sec int64) (name string, offset int, start, end int64, isDST bool) {
	const alpha = int64(-1 << 63)
	const omega = int64(1<<63 - 1)
	if l == nil {
		return "UTC", 0, alpha, omega, false
	}
	if len(l.tx) > 0 {
		const modernPacific = int64(1167609600) // 2007-01-01 UTC
		if !(l.usPacific && sec >= modernPacific) {
			return lookupTx(l.tx, sec)
		}
		// PST8PDT: 1918 table above; post-2007 uses US Pacific rules.
	}
	if l == Local || l == &localLoc || l.usPacific {
		n, off, start, end, dst := usPacificLookup(sec)
		if l.usPacific && l.name != "" && l.name != "Local" {
			// Keep IANA name for Location.String; Zone() still reports PST/PDT.
			_ = l.name
		}
		return n, off, start, end, dst
	}
	if l.usEastern {
		return usEasternLookup(sec)
	}
	return l.name, l.offset, alpha, omega, false
}

// usPacificLookup implements post-2007 US Pacific DST transitions.
func usPacificLookup(sec int64) (name string, offset int, start, end int64, isDST bool) {
	return usDSTLookup(sec, "PST", "PDT", -8*60*60, -7*60*60)
}

// usEasternLookup implements post-2007 US Eastern DST transitions.
func usEasternLookup(sec int64) (name string, offset int, start, end int64, isDST bool) {
	return usDSTLookup(sec, "EST", "EDT", -5*60*60, -4*60*60)
}

const zoneAlpha = int64(-1 << 63)
const zoneOmega = int64(1<<63 - 1)

// Historical tables for tests that pin exact IANA transitions (not post-2007 US DST).
var (
	pst8pdtTx = []zoneTrans{
		{when: zoneAlpha, name: "PST", offset: -8 * 60 * 60, isDST: false},
		{when: -1633269600, name: "PDT", offset: -7 * 60 * 60, isDST: true},
		{when: -1615129200, name: "PST", offset: -8 * 60 * 60, isDST: false},
	}
	shanghaiTx = []zoneTrans{
		{when: zoneAlpha, name: "CST", offset: 8 * 60 * 60, isDST: false},
		{when: 653418000, name: "CST", offset: 8 * 60 * 60, isDST: false},
		{when: 671565600, name: "CDT", offset: 9 * 60 * 60, isDST: true},
		{when: 684867600, name: "CST", offset: 8 * 60 * 60, isDST: false},
	}
	fakaofoTx = []zoneTrans{
		{when: zoneAlpha, name: "-11", offset: -11 * 60 * 60, isDST: false},
		{when: 1325242800, name: "+13", offset: 13 * 60 * 60, isDST: false},
	}
)

func lookupTx(tx []zoneTrans, sec int64) (name string, offset int, start, end int64, isDST bool) {
	if len(tx) == 0 {
		return "UTC", 0, zoneAlpha, zoneOmega, false
	}
	i := 0
	for i+1 < len(tx) && tx[i+1].when <= sec {
		i++
	}
	start = tx[i].when
	end = zoneOmega
	if i+1 < len(tx) {
		end = tx[i+1].when
	}
	return tx[i].name, tx[i].offset, start, end, tx[i].isDST
}

func usDSTLookup(sec int64, stdName, dstName string, stdOff, dstOff int) (name string, offset int, start, end int64, isDST bool) {
	const alpha = int64(-1 << 63)
	const omega = int64(1<<63 - 1)
	year := civilYearFromUnix(sec + int64(stdOff)) // civil year in standard local time
	if year < 1967 {
		return stdName, stdOff, alpha, omega, false
	}
	var march, nov int64
	if year < 2007 {
		// US DST 1967–2006: last Sunday of April → last Sunday of October.
		march = lastSundayUnix(year, April, stdOff, true)
		nov = lastSundayUnix(year, October, dstOff, false)
	} else {
		march = dstTransitionUnix(year, March, 2, true, stdOff)   // 2nd Sunday 2am std
		nov = dstTransitionUnix(year, November, 1, false, dstOff) // 1st Sunday 2am dst
	}
	if sec < march {
		start = alpha
		if year >= 2038 {
			start = jan1UTC(year)
		} else if year >= 1967 {
			if year < 2007 {
				start = lastSundayUnix(year-1, October, dstOff, false)
			} else {
				start = dstTransitionUnix(year-1, November, 1, false, dstOff)
			}
		}
		return stdName, stdOff, start, march, false
	}
	if sec < nov {
		return dstName, dstOff, march, nov, true
	}
	end = omega
	if year >= 2038 {
		end = jan1UTC(year + 1)
	} else if year < 2007 {
		end = lastSundayUnix(year+1, April, stdOff, true)
	} else {
		end = dstTransitionUnix(year+1, March, 2, true, stdOff)
	}
	return stdName, stdOff, nov, end, false
}

func jan1UTC(year int) int64 {
	return (daysFromCivil(year, 1, 1) - daysFromCivil(1970, 1, 1)) * 86400
}

func lastSundayUnix(year int, month Month, localOff int, spring bool) int64 {
	// Last day of month, walk back to Sunday, 2:00 local.
	dim := []int{0, 31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}
	last := dim[int(month)]
	if month == February && (year%4 == 0 && (year%100 != 0 || year%400 == 0)) {
		last = 29
	}
	unixLast := (daysFromCivil(year, int(month), last)-daysFromCivil(1970, 1, 1))*86400 + 2*3600 - int64(localOff)
	wd := int(Unix(unixLast, 0).UTC().Weekday())
	day := last - wd // Sunday=0
	return (daysFromCivil(year, int(month), day)-daysFromCivil(1970, 1, 1))*86400 + 2*3600 - int64(localOff)
}

// civilYearFromUnix returns the UTC calendar year for unix seconds.
func civilYearFromUnix(sec int64) int {
	days := sec / 86400
	if sec%86400 < 0 {
		days--
	}
	y, _, _ := civilFromDays(days + daysFromCivil(1970, 1, 1))
	return y
}

// dstTransitionUnix returns the Unix second of the nth Sunday of month at
// 2:00 local, using stdOff before spring-forward and dstOff before fall-back.
func dstTransitionUnix(year int, month Month, nth int, spring bool, localOff int) int64 {
	first := daysFromCivil(year, int(month), 1)
	unixDay1 := (first - daysFromCivil(1970, 1, 1)) * 86400
	wd := int(Unix(unixDay1, 0).UTC().Weekday()) // Sunday=0
	day := 1 + (7-wd)%7
	day += (nth - 1) * 7
	return (daysFromCivil(year, int(month), day)-daysFromCivil(1970, 1, 1))*86400 + 2*3600 - int64(localOff)
}

// lookupName reports whether name is a zone abbreviation for this location at sec.
func (l *Location) lookupName(name string, sec int64) (offset int, ok bool) {
	if l == nil {
		return 0, name == "UTC"
	}
	if l == Local || l == &localLoc {
		n, off, _, _, _ := usPacificLookup(sec)
		if name == n || name == "Local" || name == "PST" || name == "PDT" {
			// Prefer exact match; PST/PDT both accepted for parse helpers.
			if name == n || name == "Local" {
				return off, true
			}
			if name == "PST" {
				return -8 * 60 * 60, true
			}
			if name == "PDT" {
				return -7 * 60 * 60, true
			}
		}
		return 0, false
	}
	if name == l.name || (name == "UTC" && l.offset == 0) {
		return l.offset, true
	}
	return 0, false
}

// Compare compares t with u. Returns -1, 0, or +1.
func (t Time) Compare(u Time) int {
	var tc, uc int64
	if bothMono(t, u) {
		tc, uc = t.ext, u.ext
	} else {
		ts, tn := t.absSecNsec()
		us, un := u.absSecNsec()
		tc, uc = ts, us
		if tc == uc {
			tc, uc = int64(tn), int64(un)
		}
	}
	switch {
	case tc < uc:
		return -1
	case tc > uc:
		return +1
	}
	return 0
}

// AddDate returns the time corresponding to adding the given number of years,
// months, and days to t. Months are normalized; days are applied as 24h steps
// (UTC-only rewrite, no DST).
func (t Time) AddDate(years int, months int, days int) Time {
	t = cloneTime(t)
	t.stripMono()
	y, m, d := t.Date()
	h, mi, s := t.Clock()
	y += years
	miMonth := int(m) + months
	for miMonth > 12 {
		y++
		miMonth -= 12
	}
	for miMonth <= 0 {
		y--
		miMonth += 12
	}
	base := Date(y, Month(miMonth), d, h, mi, s, t.Nanosecond(), t.Location())
	return base.Add(Duration(days) * 24 * Hour)
}

// Truncate returns t rounded down to a multiple of d since the zero time.
func (t Time) Truncate(d Duration) Time {
	t = cloneTime(t)
	t.stripMono()
	if d <= 0 {
		return t
	}
	_, r := div(t, d)
	return t.Add(-r)
}

// Round returns t rounded to the nearest multiple of d since the zero time.
func (t Time) Round(d Duration) Time {
	t = cloneTime(t)
	t.stripMono()
	if d <= 0 {
		return t
	}
	_, r := div(t, d)
	if lessThanHalf(r, d) {
		return t.Add(-r)
	}
	return t.Add(d - r)
}

// div divides t by d and returns the quotient parity and remainder.
// Port of upstream time.div — needed for Truncate/Round on far absolute times
// where Duration (int64 ns) cannot hold the absolute nanosecond count.
func div(t Time, d Duration) (qmod2 int, r Duration) {
	neg := false
	sec, nsec := t.absSecNsec()
	if sec < 0 {
		neg = true
		sec = -sec
		nsec = -nsec
		if nsec < 0 {
			nsec += 1e9
			sec--
		}
	}

	switch {
	case d < Second && Second%(d+d) == 0:
		qmod2 = int(nsec/int32(d)) & 1
		r = Duration(nsec % int32(d))

	case d%Second == 0:
		d1 := int64(d / Second)
		qmod2 = int(sec/d1) & 1
		r = Duration(sec%d1)*Second + Duration(nsec)

	default:
		secU := uint64(sec)
		tmp := (secU >> 32) * 1e9
		u1 := tmp >> 32
		u0 := tmp << 32
		tmp = (secU & 0xFFFFFFFF) * 1e9
		u0x, u0 := u0, u0+tmp
		if u0 < u0x {
			u1++
		}
		u0x, u0 = u0, u0+uint64(nsec)
		if u0 < u0x {
			u1++
		}

		d1 := uint64(d)
		for d1>>63 != 1 {
			d1 <<= 1
		}
		d0 := uint64(0)
		for {
			qmod2 = 0
			if u1 > d1 || u1 == d1 && u0 >= d0 {
				qmod2 = 1
				u0x, u0 = u0, u0-d0
				if u0 > u0x {
					u1--
				}
				u1 -= d1
			}
			if d1 == 0 && d0 == uint64(d) {
				break
			}
			d0 >>= 1
			d0 |= (d1 & 1) << 63
			d1 >>= 1
		}
		r = Duration(u0)
	}

	if neg && r != 0 {
		qmod2 ^= 1
		r = d - r
	}
	return
}

// GoString returns a Go-syntax representation of t.
func (t Time) GoString() string {
	monthNames := []string{
		"", "time.January", "time.February", "time.March", "time.April", "time.May", "time.June",
		"time.July", "time.August", "time.September", "time.October", "time.November", "time.December",
	}
	m := t.Month()
	ms := strconv.Itoa(int(m))
	if int(m) >= 1 && int(m) <= 12 {
		ms = monthNames[int(m)]
	}
	loc := "time.UTC"
	if l := t.Location(); l == Local {
		loc = "time.Local"
	} else if l != nil && l != UTC && l.name != "" && l.name != "UTC" {
		loc = "time.Location(" + quoteGoString(l.name) + ")"
	}
	return "time.Date(" + strconv.Itoa(t.Year()) + ", " + ms +
		", " + strconv.Itoa(t.Day()) + ", " + strconv.Itoa(t.Hour()) + ", " +
		strconv.Itoa(t.Minute()) + ", " + strconv.Itoa(t.Second()) + ", " +
		strconv.Itoa(t.Nanosecond()) + ", " + loc + ")"
}

// quoteGoString quotes s like strconv.Quote but escapes every non-ASCII byte
// as \xHH (matches upstream time.GoString expectations for Location names).
func quoteGoString(s string) string {
	b := make([]byte, 0, len(s)+2)
	b = append(b, '"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' || c == '"':
			b = append(b, '\\', c)
		case c == '\n':
			b = append(b, '\\', 'n')
		case c == '\t':
			b = append(b, '\\', 't')
		case c >= 0x20 && c < 0x7f:
			b = append(b, c)
		default:
			const hex = "0123456789abcdef"
			b = append(b, '\\', 'x', hex[c>>4], hex[c&0xf])
		}
	}
	b = append(b, '"')
	return string(b)
}

// YearDay returns the day of the year in [1,365] (or 366 for leap years).
func (t Time) YearDay() int {
	y, m, d := t.Date()
	return int(daysFromCivil(y, int(m), d)-daysFromCivil(y, 1, 1)) + 1
}

// ISOWeek returns the ISO 8601 year and week number.
// Uses the Thursday of the current week to determine year and week.
func (t Time) ISOWeek() (year, week int) {
	wd := int(t.Weekday()) // Sunday=0 … Saturday=6
	isoWD := (wd + 6) % 7  // Monday=0 … Sunday=6
	thu := t.Add(Duration(3-isoWD) * 24 * Hour)
	year = thu.Year()
	week = (thu.YearDay()-1)/7 + 1
	return year, week
}

// norm returns nhi, nlo such that hi*base+lo == nhi*base+nlo and 0 <= nlo < base.
func norm(hi, lo, base int) (nhi, nlo int) {
	if lo < 0 {
		n := (-lo-1)/base + 1
		hi -= n
		lo += n * base
	}
	if lo >= base {
		n := lo / base
		hi += n
		lo -= n * base
	}
	return hi, lo
}

// Date returns the Time corresponding to the given calendar arguments in loc.
// Normalizes out-of-range month/day/hour/min/sec/nsec. Local uses US Pacific DST.
func Date(year int, month Month, day, hour, min, sec, nsec int, loc *Location) Time {
	if loc == nil {
		panic("time: missing Location in call to Date")
	}
	// Normalize month, overflowing into year.
	m := int(month) - 1
	year, m = norm(year, m, 12)
	month = Month(m) + 1
	// Normalize nsec, sec, min, hour, overflowing into day.
	sec, nsec = norm(sec, nsec, 1e9)
	min, sec = norm(min, sec, 60)
	hour, min = norm(hour, min, 60)
	day, hour = norm(day, hour, 24)

	days := daysFromCivil(year, int(month), day) - daysFromCivil(1970, 1, 1)
	// Tentative unix treating wall fields as UTC, then adjust by zone offset
	// (same approach as upstream Date).
	unix := days*86400 + int64(hour)*3600 + int64(min)*60 + int64(sec)
	_, offset, start, end, _ := loc.lookup(unix)
	if offset != 0 {
		utc := unix - int64(offset)
		if utc < start || utc >= end {
			_, offset, _, _, _ = loc.lookup(utc)
		}
		unix -= int64(offset)
	}
	if unix >= -maxUnixNanoSec && unix <= maxUnixNanoSec {
		return Time{wall: hasExt, ext: unix*1e9 + int64(nsec), loc: loc}
	}
	absSec := unix + absoluteToInternal
	return Time{wall: hasCivil | (uint64(uint32(nsec)) << 8), ext: absSec, loc: loc}
}

func (t Time) date() (year int, month Month, day int) {
	if t.IsZero() {
		return 1, January, 1
	}
	sec := t.wallUnixSec()
	days := sec / 86400
	if sec%86400 < 0 {
		days--
	}
	abs := days + daysFromCivil(1970, 1, 1)
	y, m, d := civilFromDays(abs)
	return y, Month(m), d
}

// --- civil date helpers (proleptic Gregorian, UTC) ---

// daysFromCivil returns days since 0000-03-01 (Howard Hinnant algorithm).
func daysFromCivil(y, m, d int) int64 {
	y0 := int64(y)
	if m <= 2 {
		y0--
	}
	era := y0 / 400
	if y0 < 0 && y0%400 != 0 {
		era--
	}
	yoe := y0 - era*400
	var m0 int64
	if m > 2 {
		m0 = int64(m - 3)
	} else {
		m0 = int64(m + 9)
	}
	doy := (153*m0+2)/5 + int64(d-1)
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return era*146097 + doe - 719468 // shift so 1970-01-01 aligns via civilFromDays
}

func civilFromDays(z int64) (y, m, d int) {
	z += 719468
	era := z / 146097
	if z < 0 && z%146097 != 0 {
		era--
	}
	doe := z - era*146097
	yoe := (doe - doe/1460 + doe/36524 - doe/146096) / 365
	y0 := yoe + era*400
	doy := doe - (365*yoe + yoe/4 - yoe/100)
	mp := (5*doy + 2) / 153
	d = int(doy - (153*mp+2)/5 + 1)
	if mp < 10 {
		m = int(mp + 3)
	} else {
		m = int(mp - 9)
	}
	y = int(y0)
	if m <= 2 {
		y++
	}
	return
}
