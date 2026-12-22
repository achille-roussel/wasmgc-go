package main

import (
	"fmt"
	"time"
)

func show(label string, t time.Time) {
	name, off := t.Zone()
	fmt.Printf("%s %s %s %d dst=%v\n", label, t.Format("2006-01-02 15:04:05"), name, off, t.IsDST())
}

func main() {
	zones := []string{"Europe/Paris", "Asia/Taipei", "America/New_York", "Australia/Sydney"}
	instants := []time.Time{
		time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC),
		time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC),
		time.Date(1918, 3, 31, 12, 0, 0, 0, time.UTC),
	}
	for _, z := range zones {
		loc, err := time.LoadLocation(z)
		if err != nil {
			fmt.Println("ERR", z, err)
			continue
		}
		for _, inst := range instants {
			show(z, inst.In(loc))
		}
	}
	show("Local", time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC).In(time.Local))
	fmt.Println("LocalName", time.Local.String())
}
