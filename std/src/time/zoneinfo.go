// Copyright 2009 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// TZif parser and zone lookup, derived from go1.27.4 src/time.
// Host files are read through runtime.HostReadFile so this package
// does not depend on os (and fmt hello never links it).

package time

import (
	"errors"
	"runtime"
	"sync"
)

// A Location maps time instants to the zone in use at that time.
type Location struct {
	name string
	zone []zone
	tx   []zoneTrans

	extend string

	cacheStart int64
	cacheEnd   int64
	cacheZone  *zone

	// hostName is the IANA name for an Intl-backed location. When non-empty,
	// years are loaded on demand through runtime.HostZoneYear.
	// hostYears is a sorted list of UTC years already probed (no map: fmt hello
	// already links time via os, and a map field would pull the map runtime).
	hostName  string
	hostYears []int
}

type zone struct {
	name   string
	offset int
	isDST  bool
}

type zoneTrans struct {
	when         int64
	index        uint8
	isstd, isutc bool
}

const (
	alpha = -1 << 63
	omega = 1<<63 - 1
)

var (
	utcLoc    = Location{name: "UTC"}
	UTC       = &utcLoc
	localLoc  Location
	Local     = &localLoc
	localOnce sync.Once
)

func (l *Location) get() *Location {
	if l == nil {
		return &utcLoc
	}
	if l == &localLoc {
		localOnce.Do(initLocal)
	}
	return l
}

func (l *Location) String() string {
	return l.get().name
}

// FixedZone returns a Location that always uses the given zone name and
// offset (seconds east of UTC).
func FixedZone(name string, offset int) *Location {
	l := &Location{
		name:       name,
		zone:       []zone{{name, offset, false}},
		tx:         []zoneTrans{{alpha, 0, false, false}},
		cacheStart: alpha,
		cacheEnd:   omega,
	}
	l.cacheZone = &l.zone[0]
	return l
}

func (l *Location) lookup(sec int64) (name string, offset int, start, end int64, isDST bool) {
	l = l.get()
	if l.hostName != "" {
		l.ensureHostYear(unixUTCYear(sec))
	}

	if len(l.zone) == 0 {
		return "UTC", 0, alpha, omega, false
	}

	if zone := l.cacheZone; zone != nil && l.cacheStart <= sec && sec < l.cacheEnd {
		return zone.name, zone.offset, l.cacheStart, l.cacheEnd, zone.isDST
	}

	if len(l.tx) == 0 || sec < l.tx[0].when {
		z := &l.zone[l.lookupFirstZone()]
		end = omega
		if len(l.tx) > 0 {
			end = l.tx[0].when
		}
		return z.name, z.offset, alpha, end, z.isDST
	}

	tx := l.tx
	end = omega
	lo := 0
	hi := len(tx)
	for hi-lo > 1 {
		m := int(uint(lo+hi) >> 1)
		lim := tx[m].when
		if sec < lim {
			end = lim
			hi = m
		} else {
			lo = m
		}
	}
	z := &l.zone[tx[lo].index]
	name = z.name
	offset = z.offset
	start = tx[lo].when
	isDST = z.isDST

	if lo == len(tx)-1 && l.extend != "" {
		if ename, eoffset, estart, eend, eisDST, ok := tzset(l.extend, start, sec); ok {
			return ename, eoffset, estart, eend, eisDST
		}
	}
	return
}

func (l *Location) lookupFirstZone() int {
	if !l.firstZoneUsed() {
		return 0
	}
	if len(l.tx) > 0 && l.zone[l.tx[0].index].isDST {
		for zi := int(l.tx[0].index) - 1; zi >= 0; zi-- {
			if !l.zone[zi].isDST {
				return zi
			}
		}
	}
	for zi := range l.zone {
		if !l.zone[zi].isDST {
			return zi
		}
	}
	return 0
}

func (l *Location) firstZoneUsed() bool {
	for _, tx := range l.tx {
		if tx.index == 0 {
			return true
		}
	}
	return false
}

func (l *Location) lookupName(name string, unix int64) (offset int, ok bool) {
	l = l.get()
	for i := range l.zone {
		z := &l.zone[i]
		if z.name == name {
			nam, off, _, _, _ := l.lookup(unix - int64(z.offset))
			if nam == z.name {
				return off, true
			}
		}
	}
	for i := range l.zone {
		z := &l.zone[i]
		if z.name == name {
			return z.offset, true
		}
	}
	return
}

var errLocation = errors.New("time: invalid location name")

// errNoZoneFile means this source does not contain the requested zone.
// LoadLocation ignores it and reports "unknown time zone" if every source misses.
var errNoZoneFile = errors.New("no such file or directory")

var zoneinfo *string
var zoneinfoOnce sync.Once

var platformZoneSources = []string{
	"/usr/share/zoneinfo/",
	"/usr/share/lib/zoneinfo/",
	"/usr/lib/locale/TZ/",
	"/etc/zoneinfo",
}

// LoadLocation returns a Location with the given IANA name.
func LoadLocation(name string) (*Location, error) {
	if name == "" || name == "UTC" {
		return UTC, nil
	}
	if name == "Local" {
		return Local, nil
	}
	if containsDotDot(name) || name[0] == '/' || name[0] == '\\' {
		return nil, errLocation
	}
	var firstErr error
	if !hostZonesOnly() {
		zoneinfoOnce.Do(func() {
			env, _ := runtime.Getenv("ZONEINFO")
			zoneinfo = &env
		})
		if zoneinfo != nil && *zoneinfo != "" {
			if zoneData, err := loadTzinfoFromDirOrZip(*zoneinfo, name); err == nil {
				if z, err := LoadLocationFromTZData(name, zoneData); err == nil {
					return z, nil
				} else {
					firstErr = err
				}
			} else if err != errNoZoneFile {
				firstErr = err
			}
		}
		if z, err := loadLocation(name, platformZoneSources); err == nil {
			return z, nil
		} else if firstErr == nil {
			firstErr = err
		}
		if z, err := loadEmbeddedTZData(name); err == nil {
			return z, nil
		} else if firstErr == nil && err != errNoZoneFile {
			firstErr = err
		}
	}
	// No zone file and no embedded tzdata: ask the host (Intl in the browser).
	// A known IANA name must not fall through to UTC.
	if z, ok := loadHostLocation(name); ok {
		return z, nil
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return nil, errors.New("unknown time zone " + name)
}

func containsDotDot(s string) bool {
	if len(s) < 2 {
		return false
	}
	for i := 0; i < len(s)-1; i++ {
		if s[i] == '.' && s[i+1] == '.' {
			return true
		}
	}
	return false
}

func initLocal() {
	tz, ok := runtime.Getenv("TZ")
	switch {
	case !ok:
		if hostZonesOnly() {
			if z, ok := loadHostLocation(""); ok {
				localLoc = *z
				return
			}
			break
		}
		z, err := loadLocation("localtime", []string{"/etc"})
		if err == nil {
			localLoc = *z
			localLoc.name = "Local"
			return
		}
		// Browser and other hosts without /etc/localtime: Local's IANA name
		// comes from the host (Intl.DateTimeFormat().resolvedOptions().timeZone).
		if z, ok := loadHostLocation(""); ok {
			// Keep the IANA name from Intl. A filesystem Local is named "Local";
			// a browser has no zone file, and callers need the host zone name.
			localLoc = *z
			return
		}
	case tz != "":
		if tz[0] == ':' {
			tz = tz[1:]
		}
		if tz != "" && tz[0] == '/' {
			if z, err := loadLocation(tz, []string{""}); err == nil {
				localLoc = *z
				if tz == "/etc/localtime" {
					localLoc.name = "Local"
				} else {
					localLoc.name = tz
				}
				return
			}
			// Match upstream: an unloadable TZ file falls back to UTC.
		} else if tz != "" && tz != "UTC" {
			if z, err := LoadLocation(tz); err == nil {
				localLoc = *z
				return
			}
			// Match upstream: an unrecognized TZ name falls back to UTC.
		}
	}
	// TZ unset and the host has no zone, TZ empty / UTC, or TZ unloadable.
	localLoc = Location{name: "UTC"}
}

const maxFileSize = 10 << 20

var errBadData = errors.New("malformed time zone information")

type dataIO struct {
	p     []byte
	error bool
}

func (d *dataIO) read(n int) []byte {
	if n < 0 || len(d.p) < n {
		d.p = nil
		d.error = true
		return nil
	}
	p := d.p[0:n]
	d.p = d.p[n:]
	return p
}

func (d *dataIO) big4() (n uint32, ok bool) {
	p := d.read(4)
	if len(p) < 4 {
		d.error = true
		return 0, false
	}
	return uint32(p[3]) | uint32(p[2])<<8 | uint32(p[1])<<16 | uint32(p[0])<<24, true
}

func (d *dataIO) big8() (n uint64, ok bool) {
	n1, ok1 := d.big4()
	n2, ok2 := d.big4()
	if !ok1 || !ok2 {
		d.error = true
		return 0, false
	}
	return (uint64(n1) << 32) | uint64(n2), true
}

func (d *dataIO) byte() (n byte, ok bool) {
	p := d.read(1)
	if len(p) < 1 {
		d.error = true
		return 0, false
	}
	return p[0], true
}

func (d *dataIO) rest() []byte {
	r := d.p
	d.p = nil
	return r
}

func byteString(p []byte) string {
	for i, b := range p {
		if b == 0 {
			return string(p[:i])
		}
	}
	return string(p)
}

// LoadLocationFromTZData returns a Location initialized from IANA TZif data.
func LoadLocationFromTZData(name string, data []byte) (*Location, error) {
	d := dataIO{data, false}

	if magic := d.read(4); string(magic) != "TZif" {
		return nil, errBadData
	}

	var version int
	var p []byte
	if p = d.read(16); len(p) != 16 {
		return nil, errBadData
	}
	switch p[0] {
	case 0:
		version = 1
	case '2':
		version = 2
	case '3', '4':
		version = 3
	default:
		return nil, errBadData
	}

	const (
		nutcLocal = iota
		nstdWall
		nLeap
		nTime
		nZone
		nChar
	)
	var n [6]int
	for i := 0; i < 6; i++ {
		nn, ok := d.big4()
		if !ok || uint32(int(nn)) != nn {
			return nil, errBadData
		}
		n[i] = int(nn)
	}

	is64 := false
	if version > 1 {
		skip := n[nTime]*4 +
			n[nTime] +
			n[nZone]*6 +
			n[nChar] +
			n[nLeap]*8 +
			n[nstdWall] +
			n[nutcLocal]
		skip += 4 + 16
		d.read(skip)
		is64 = true
		for i := 0; i < 6; i++ {
			nn, ok := d.big4()
			if !ok || uint32(int(nn)) != nn {
				return nil, errBadData
			}
			n[i] = int(nn)
		}
	}

	size := 4
	if is64 {
		size = 8
	}

	txtimes := dataIO{d.read(n[nTime] * size), false}
	txzones := d.read(n[nTime])
	zonedata := dataIO{d.read(n[nZone] * 6), false}
	abbrev := d.read(n[nChar])
	d.read(n[nLeap] * (size + 4))
	isstd := d.read(n[nstdWall])
	isutc := d.read(n[nutcLocal])

	if d.error {
		return nil, errBadData
	}

	var extend string
	rest := d.rest()
	if len(rest) > 2 && rest[0] == '\n' && rest[len(rest)-1] == '\n' {
		extend = string(rest[1 : len(rest)-1])
	}

	nzone := n[nZone]
	if nzone == 0 {
		return nil, errBadData
	}
	zones := make([]zone, nzone)
	for i := range zones {
		nn, ok := zonedata.big4()
		if !ok || uint32(int(nn)) != nn {
			return nil, errBadData
		}
		zones[i].offset = int(int32(nn))
		b, ok := zonedata.byte()
		if !ok {
			return nil, errBadData
		}
		zones[i].isDST = b != 0
		b, ok = zonedata.byte()
		if !ok || int(b) >= len(abbrev) {
			return nil, errBadData
		}
		zones[i].name = byteString(abbrev[b:])
	}

	tx := make([]zoneTrans, n[nTime])
	for i := range tx {
		var when int64
		if !is64 {
			n4, ok := txtimes.big4()
			if !ok {
				return nil, errBadData
			}
			when = int64(int32(n4))
		} else {
			n8, ok := txtimes.big8()
			if !ok {
				return nil, errBadData
			}
			when = int64(n8)
		}
		tx[i].when = when
		if i >= len(txzones) || int(txzones[i]) >= len(zones) {
			return nil, errBadData
		}
		tx[i].index = txzones[i]
		if i < len(isstd) {
			tx[i].isstd = isstd[i] != 0
		}
		if i < len(isutc) {
			tx[i].isutc = isutc[i] != 0
		}
	}

	if len(tx) == 0 {
		tx = append(tx, zoneTrans{when: alpha, index: 0})
	}

	l := &Location{zone: zones, tx: tx, name: name, extend: extend}

	sec, _ := runtime.Walltime()
	for i := range tx {
		if tx[i].when <= sec && (i+1 == len(tx) || sec < tx[i+1].when) {
			l.cacheStart = tx[i].when
			l.cacheEnd = omega
			l.cacheZone = &l.zone[tx[i].index]
			if i+1 < len(tx) {
				l.cacheEnd = tx[i+1].when
			} else if l.extend != "" {
				if zname, offset, estart, eend, isDST, ok := tzset(l.extend, l.cacheStart, sec); ok {
					l.cacheStart = estart
					l.cacheEnd = eend
					if zoneIdx := findZone(l.zone, zname, offset, isDST); zoneIdx != -1 {
						l.cacheZone = &l.zone[zoneIdx]
					} else {
						l.cacheZone = &zone{name: zname, offset: offset, isDST: isDST}
					}
				}
			}
			break
		}
	}
	return l, nil
}

func findZone(zones []zone, name string, offset int, isDST bool) int {
	for i, z := range zones {
		if z.name == name && z.offset == offset && z.isDST == isDST {
			return i
		}
	}
	return -1
}

func readFile(name string) ([]byte, error) {
	b, ok := runtime.HostReadFile(name)
	if !ok {
		return nil, errNoZoneFile
	}
	if len(b) > maxFileSize {
		return nil, errors.New("time: file " + name + " is too large")
	}
	return b, nil
}

func loadTzinfoFromDirOrZip(dir, name string) ([]byte, error) {
	if len(dir) > 4 && dir[len(dir)-4:] == ".zip" {
		return loadTzinfoFromZip(dir, name)
	}
	if dir != "" {
		if dir[len(dir)-1] != '/' {
			name = dir + "/" + name
		} else {
			name = dir + name
		}
	}
	return readFile(name)
}

func loadTzinfo(name string, source string) ([]byte, error) {
	return loadTzinfoFromDirOrZip(source, name)
}

// gorootZoneSource returns the zoneinfo.zip path under goroot.
// An empty goroot means the caller has no GOROOT to search.
func gorootZoneSource(goroot string) (string, bool) {
	if goroot == "" {
		return "", false
	}
	return goroot + "/lib/time/zoneinfo.zip", true
}

func loadLocation(name string, sources []string) (z *Location, firstErr error) {
	for _, source := range sources {
		zoneData, err := loadTzinfo(name, source)
		if err == nil {
			if z, err = LoadLocationFromTZData(name, zoneData); err == nil {
				return z, nil
			}
		}
		if firstErr == nil && err != errNoZoneFile {
			firstErr = err
		}
	}
	if goroot, ok := runtime.Getenv("GOROOT"); ok && goroot != "" {
		zoneData, err := loadTzinfo(name, goroot+"/lib/time/zoneinfo.zip")
		if err == nil {
			if z, err = LoadLocationFromTZData(name, zoneData); err == nil {
				return z, nil
			}
		}
		if firstErr == nil && err != errNoZoneFile {
			firstErr = err
		}
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return nil, errors.New("unknown time zone " + name)
}

func get4(b []byte) int {
	if len(b) < 4 {
		return 0
	}
	return int(b[0]) | int(b[1])<<8 | int(b[2])<<16 | int(b[3])<<24
}

func get2(b []byte) int {
	if len(b) < 2 {
		return 0
	}
	return int(b[0]) | int(b[1])<<8
}

func loadTzinfoFromZip(zipfile, name string) ([]byte, error) {
	data, err := readFile(zipfile)
	if err != nil {
		return nil, err
	}
	return tzifFromZipBytes(data, name, zipfile)
}

func tzifFromZipBytes(data []byte, name, zipfile string) ([]byte, error) {
	const (
		zecheader = 0x06054b50
		zcheader  = 0x02014b50
		ztailsize = 22
		zheader   = 0x04034b50
	)
	if len(data) < ztailsize {
		return nil, errors.New("corrupt zip file " + zipfile)
	}
	tail := data[len(data)-ztailsize:]
	if get4(tail) != zecheader {
		// Some zips have a comment; scan backward for the EOCD signature.
		found := false
		for i := len(data) - ztailsize; i >= 0 && i > len(data)-ztailsize-65536; i-- {
			if get4(data[i:]) == zecheader {
				tail = data[i : i+ztailsize]
				found = true
				break
			}
		}
		if !found {
			return nil, errors.New("corrupt zip file " + zipfile)
		}
	}
	n := get2(tail[10:])
	size := get4(tail[12:])
	off := get4(tail[16:])
	if off < 0 || size < 0 || off+size > len(data) {
		return nil, errors.New("corrupt zip file " + zipfile)
	}
	buf := data[off : off+size]
	for i := 0; i < n; i++ {
		if len(buf) < 46 || get4(buf) != zcheader {
			break
		}
		meth := get2(buf[10:])
		usize := get4(buf[24:])
		namelen := get2(buf[28:])
		xlen := get2(buf[30:])
		fclen := get2(buf[32:])
		loff := get4(buf[42:])
		if 46+namelen > len(buf) {
			return nil, errors.New("corrupt zip file " + zipfile)
		}
		zname := buf[46 : 46+namelen]
		next := 46 + namelen + xlen + fclen
		if next > len(buf) {
			return nil, errors.New("corrupt zip file " + zipfile)
		}
		buf = buf[next:]
		if string(zname) != name {
			continue
		}
		if meth != 0 {
			return nil, errors.New("unsupported compression for " + name + " in " + zipfile)
		}
		if loff < 0 || loff+30 > len(data) {
			return nil, errors.New("corrupt zip file " + zipfile)
		}
		lh := data[loff:]
		if get4(lh) != zheader || get2(lh[8:]) != meth || get2(lh[26:]) != namelen ||
			string(lh[30:30+namelen]) != name {
			return nil, errors.New("corrupt zip file " + zipfile)
		}
		xlen = get2(lh[28:])
		start := loff + 30 + namelen + xlen
		if start < 0 || usize < 0 || start+usize > len(data) {
			return nil, errors.New("corrupt zip file " + zipfile)
		}
		return data[start : start+usize], nil
	}
	return nil, errNoZoneFile
}
