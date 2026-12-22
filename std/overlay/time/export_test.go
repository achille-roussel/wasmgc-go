// overlay of go1.27.4 time/export_test.go
//
// Thin rewrite of package time drops upstream export_test.go (it references
// zoneinfo/tzset symbols we do not provide). This overlay re-exports the
// subset our Format/Parse port implements so format_test.go can link.

package time

import "sync"

var (
	NextStdChunk = nextStdChunk
	AppendInt    = appendInt
	Quote        = quote
	DaysIn       = daysIn
	DaysBefore   = daysBefore
)

// StdChunkNames maps from nextStdChunk results to the matched strings.
var StdChunkNames = map[int]string{
	0:                               "",
	stdLongMonth:                    "January",
	stdMonth:                        "Jan",
	stdNumMonth:                     "1",
	stdZeroMonth:                    "01",
	stdLongWeekDay:                  "Monday",
	stdWeekDay:                      "Mon",
	stdDay:                          "2",
	stdUnderDay:                     "_2",
	stdZeroDay:                      "02",
	stdUnderYearDay:                 "__2",
	stdZeroYearDay:                  "002",
	stdHour:                         "15",
	stdHour12:                       "3",
	stdZeroHour12:                   "03",
	stdMinute:                       "4",
	stdZeroMinute:                   "04",
	stdSecond:                       "5",
	stdZeroSecond:                   "05",
	stdLongYear:                     "2006",
	stdYear:                         "06",
	stdPM:                           "PM",
	stdpm:                           "pm",
	stdTZ:                           "MST",
	stdISO8601TZ:                    "Z0700",
	stdISO8601SecondsTZ:             "Z070000",
	stdISO8601ShortTZ:               "Z07",
	stdISO8601ColonTZ:               "Z07:00",
	stdISO8601ColonSecondsTZ:        "Z07:00:00",
	stdNumTZ:                        "-0700",
	stdNumSecondsTz:                 "-070000",
	stdNumShortTZ:                   "-07",
	stdNumColonTZ:                   "-07:00",
	stdNumColonSecondsTZ:            "-07:00:00",
	stdFracSecond0 | 1<<stdArgShift: ".0",
	stdFracSecond0 | 2<<stdArgShift: ".00",
	stdFracSecond0 | 3<<stdArgShift: ".000",
	stdFracSecond0 | 4<<stdArgShift: ".0000",
	stdFracSecond0 | 5<<stdArgShift: ".00000",
	stdFracSecond0 | 6<<stdArgShift: ".000000",
	stdFracSecond0 | 7<<stdArgShift: ".0000000",
	stdFracSecond0 | 8<<stdArgShift: ".00000000",
	stdFracSecond0 | 9<<stdArgShift: ".000000000",
	stdFracSecond9 | 1<<stdArgShift: ".9",
	stdFracSecond9 | 2<<stdArgShift: ".99",
	stdFracSecond9 | 3<<stdArgShift: ".999",
	stdFracSecond9 | 4<<stdArgShift: ".9999",
	stdFracSecond9 | 5<<stdArgShift: ".99999",
	stdFracSecond9 | 6<<stdArgShift: ".999999",
	stdFracSecond9 | 7<<stdArgShift: ".9999999",
	stdFracSecond9 | 8<<stdArgShift: ".99999999",
	stdFracSecond9 | 9<<stdArgShift: ".999999999",
}

var (
	ParseTimeZone    = parseTimeZone
	ErrLocation      = errLocation
	Tzset            = tzset
	TzsetName        = tzsetName
	TzsetOffset      = tzsetOffset
	GorootZoneSource = gorootZoneSource
	LoadTzinfo       = loadTzinfo
)

type RuleKind int

const (
	RuleJulian       = RuleKind(ruleJulian)
	RuleDOY          = RuleKind(ruleDOY)
	RuleMonthWeekDay = RuleKind(ruleMonthWeekDay)
)

type Rule struct {
	Kind RuleKind
	Day  int
	Week int
	Mon  int
	Time int
}

func TzsetRule(s string) (Rule, string, bool) {
	r, rs, ok := tzsetRule(s)
	return Rule{
		Kind: RuleKind(r.kind),
		Day:  r.day,
		Week: r.week,
		Mon:  r.mon,
		Time: r.time,
	}, rs, ok
}

func ResetZoneinfoForTesting() {
	zoneinfo = nil
	zoneinfoOnce = sync.Once{}
}
func ZoneinfoForTesting() *string { return zoneinfo }

var origPlatformZoneSources = platformZoneSources

func DisablePlatformSources() (undo func()) {
	platformZoneSources = nil
	return func() {
		platformZoneSources = origPlatformZoneSources
	}
}

// Mono helpers wrap Time.setMono/mono. Prefer funcs over method-values so
// wasmgc lowering always emits a real call (TestMonotonicSub).
func SetMono(t *Time, m int64) { t.setMono(m) }
func GetMono(t *Time) int64    { return t.mono() }

const UnixToInternal = absoluteToInternal

func ResetLocalOnceForTest() {
	localOnce = sync.Once{}
	localLoc = Location{}
}

func init() {
	// Upstream internal_test.go does this. That file has no Test funcs, and the
	// test scanner drops helper files nothing in the internal tests references,
	// so the zone force lives here where the export overlay is always linked.
	ForceUSPacificForTesting()
}

// ForceUSPacificForTesting sets Local to America/Los_Angeles, matching upstream.
func ForceUSPacificForTesting() {
	ResetLocalOnceForTest()
	localOnce.Do(func() {
		z, err := LoadLocation("America/Los_Angeles")
		if err != nil {
			panic("cannot load America/Los_Angeles for testing: " + err.Error())
		}
		z.name = "Local"
		localLoc = *z
	})
}

// CheckRuntimeTimerPeriodOverflow is a smoke stub: the rewrite has no
// unexported runtimeTimer heap to corrupt. Wait on a short timer like
// upstream's trailing After(25ms) check.
func CheckRuntimeTimerPeriodOverflow() {
	<-After(25 * Millisecond)
}

// ReadFile is the zoneinfo reader used by time tests.
func ReadFile(name string) ([]byte, error) {
	return readFile(name)
}

var (
	// Match upstream internal_test: hasMonotonic packed wall with extreme mono.
	MinMonoTime         = Time{wall: hasMonotonic, ext: -1 << 63, loc: UTC}
	MaxMonoTime         = Time{wall: hasMonotonic, ext: 1<<63 - 1, loc: UTC}
	NotMonoNegativeTime = Time{wall: 0, ext: -1<<63 + 50}
)

// testingT matches upstream abs_test.go so TestInternal can pass *testing.T.
// Do not call methods on t: iface call_ref on that shape fails wasm validate
// (i32.sub where anyref is expected). Panic instead; the test harness recovers.
type testingT interface {
	Error(args ...any)
	Errorf(format string, args ...any)
	Fail()
	FailNow()
	Failed() bool
	Fatal(args ...any)
	Fatalf(format string, args ...any)
	Helper()
	Log(args ...any)
	Logf(format string, args ...any)
	Skip(args ...any)
	SkipNow()
	Skipf(format string, args ...any)
}

var InternalTests = []struct {
	Name string
	Test func(testingT)
}{
	{"DaysIn", testDaysIn},
	{"DaysBefore", testDaysBefore},
}

func testDaysIn(t testingT) {
	_ = t
	isLeap := func(year int) bool {
		return year%4 == 0 && (year%100 != 0 || year%400 == 0)
	}
	want := []int{0, 31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}
	for year := 0; year <= 1600; year++ {
		for m := January; m <= December; m++ {
			w := want[m]
			if m == February && isLeap(year) {
				w++
			}
			d := daysIn(m, year-800)
			if d != w {
				panic("daysIn mismatch")
			}
		}
	}
}

func testDaysBefore(t testingT) {
	_ = t
	for m, want := range []int{0, 31, 59, 90, 120, 151, 181, 212, 243, 273, 304, 334, 365} {
		d := daysBefore(Month(m + 1))
		if d != want {
			panic("daysBefore mismatch")
		}
	}
}
