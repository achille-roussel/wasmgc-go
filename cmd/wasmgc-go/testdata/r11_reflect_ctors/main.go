package main

import "reflect"

type Box struct {
	N int
}

func main() {
	// reflect.New(TypeFor[T]()).Interface()
	p := reflect.New(reflect.TypeFor[Box]()).Interface().(*Box)
	p.N = 3
	if p.N != 3 {
		panic("New")
	}

	// Same MakeSlice/Index pattern as m9_reflect_make.
	st := reflect.SliceOf(reflect.TypeOf(0))
	s := reflect.MakeSlice(st, 2, 2)
	s.Index(0).SetInt(3)
	s.Index(1).SetInt(1)
	if s.Index(0).Int() != 3 || s.Index(1).Int() != 1 {
		panic("SliceOf")
	}

	mt := reflect.TypeOf(map[string]int(nil))
	m := reflect.MakeMap(mt)
	k := reflect.New(mt.Key()).Elem()
	k.SetString("a")
	v := reflect.New(mt.Elem()).Elem()
	v.SetInt(7)
	m.SetMapIndex(k, v)
	if m.MapIndex(k).Int() != 7 {
		panic("MapOf")
	}

	fields := []reflect.StructField{{
		Name: "X",
		Type: reflect.TypeFor[int](),
	}}
	dyn := reflect.StructOf(fields)
	dv := reflect.New(dyn).Elem()
	dv.Field(0).SetInt(5)
	if dv.Field(0).Int() != 5 {
		panic("StructOf")
	}

	func() {
		defer func() {
			r := recover()
			if r == nil {
				panic("no recover")
			}
			rt := reflect.TypeOf(r)
			if rt == nil || rt.Kind() != reflect.Struct {
				panic("recover type")
			}
			if rt.Name() != "Box" {
				panic("recover name: " + rt.Name())
			}
		}()
		panic(Box{N: 1})
	}()

	println("r11 reflect ctors ok")
}
