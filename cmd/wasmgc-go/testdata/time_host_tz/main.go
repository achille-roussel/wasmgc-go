package main

import (
	"fmt"
	"os"
	"time"
)

// Exercises the Intl host-zone path (WASMGC_HOST_TZ) against fixed instants.
// Abbreviations may differ from Go. Offsets must match host Go for every zone.
// IsDST must match for ordinary DST / permanent-shift zones; Europe/Dublin's
// IANA negative-DST bit is not exposed by Intl, so tests compare offsets only
// for Dublin (import time/tzdata for exact IANA IsDST).

func main() {
	mode := "check"
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	switch mode {
	case "invalid_tz":
		// TZ is set by the runner to an unloadable value; Local must be UTC.
		fmt.Println("LocalName", time.Local.String())
		t := time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC).In(time.Local)
		name, off := t.Zone()
		fmt.Printf("Local %s %d dst=%v\n", name, off, t.IsDST())
	case "latency":
		t0 := time.Now()
		loc, err := time.LoadLocation("Europe/Paris")
		if err != nil {
			fmt.Println("ERR", err)
			return
		}
		_ = time.Date(2033, 7, 15, 12, 0, 0, 0, time.UTC).In(loc)
		elapsed := time.Since(t0)
		fmt.Printf("latency_ns %d\n", elapsed.Nanoseconds())
		if elapsed > 50*time.Millisecond {
			fmt.Println("SLOW")
			os.Exit(1)
		}
		fmt.Println("OK")
	default:
		zones := []string{
			"Europe/Paris", "Asia/Taipei", "America/New_York",
			"Australia/Sydney", "Europe/Istanbul", "Europe/Dublin",
		}
		instants := []time.Time{
			time.Date(1970, 1, 15, 12, 0, 0, 0, time.UTC),
			time.Date(1970, 7, 15, 12, 0, 0, 0, time.UTC),
			time.Date(2016, 1, 15, 12, 0, 0, 0, time.UTC),
			time.Date(2016, 7, 15, 12, 0, 0, 0, time.UTC),
			time.Date(2016, 10, 1, 12, 0, 0, 0, time.UTC),
			time.Date(2017, 1, 15, 12, 0, 0, 0, time.UTC),
			time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC),
			time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC),
			time.Date(2101, 1, 15, 12, 0, 0, 0, time.UTC),
			time.Date(2101, 7, 15, 12, 0, 0, 0, time.UTC),
			time.Date(2110, 1, 15, 12, 0, 0, 0, time.UTC),
			time.Date(2110, 7, 15, 12, 0, 0, 0, time.UTC),
		}
		for _, z := range zones {
			loc, err := time.LoadLocation(z)
			if err != nil {
				fmt.Println("ERR", z, err)
				continue
			}
			for _, inst := range instants {
				t := inst.In(loc)
				_, off := t.Zone()
				fmt.Printf("%s %s %d dst=%v\n", z, inst.Format(time.RFC3339), off, t.IsDST())
			}
		}
	}
}
