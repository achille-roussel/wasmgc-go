package main

import "reflect"

// NeverInstantiated is never constructed as a value — only inspected via TypeFor.
type NeverInstantiated struct {
	Alpha string
	Beta  int
}

func main() {
	t := reflect.TypeFor[NeverInstantiated]()
	if t.NumField() != 2 {
		panic("NumField")
	}
	f0 := t.Field(0)
	if f0.Name != "Alpha" {
		panic("Field.Name: " + f0.Name)
	}
	if f0.Type == nil {
		panic("Field.Type nil")
	}
	if t.Name() != "NeverInstantiated" {
		panic("Name: " + t.Name())
	}
	if t.String() == "" {
		panic("String empty")
	}
	if t.Kind() != reflect.Struct {
		panic("Kind")
	}
	pt := reflect.TypeFor[*NeverInstantiated]()
	if pt.Kind() != reflect.Pointer {
		panic("pointer kind")
	}
	if pt.Elem().Name() != "NeverInstantiated" {
		panic("Elem name: " + pt.Elem().Name())
	}
	println("r11 typefor inspect ok")
}
