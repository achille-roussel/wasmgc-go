package main

import (
	"fmt"
	"time"
	_ "time/tzdata"
)

func show(label string, t time.Time) {
	name, off := t.Zone()
	fmt.Printf("%s %s %s %d dst=%v\n", label, t.Format("2006-01-02 15:04:05"), name, off, t.IsDST())
}

func main() {
	loc, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		fmt.Println("ERR", err)
		return
	}
	show("Paris", time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC).In(loc))
	show("Paris", time.Date(2026, 7, 15, 12, 0, 0, 0, time.UTC).In(loc))
}
