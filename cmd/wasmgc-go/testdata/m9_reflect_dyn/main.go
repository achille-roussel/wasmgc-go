package main

import (
	"encoding/json"
	"fmt"
	"reflect"
)

func must(ok bool, msg string) {
	if !ok {
		panic(msg)
	}
}

func main() {
	// StructOf: tags, New/Field/Set, DeepEqual, json, intern, compiled match.
	fields := []reflect.StructField{
		{Name: "X", Type: reflect.TypeOf(0), Tag: `json:"x"`},
		{Name: "Y", Type: reflect.TypeOf(""), Tag: `json:"y"`},
	}
	st := reflect.StructOf(fields)
	st2 := reflect.StructOf(fields)
	must(st == st2, "intern")
	must(st.Kind() == reflect.Struct && st.NumField() == 2, "struct kind")
	must(st.String() == `struct { X int "json:\"x\""; Y string "json:\"y\"" }`, "struct string "+st.String())
	must(st.AssignableTo(st2) && st.ConvertibleTo(st2) && st.Comparable(), "assign")
	must(st.Field(0).Name == "X" && st.Field(0).Tag.Get("json") == "x", "tag")
	f, ok := st.FieldByName("Y")
	must(ok && f.Type.Kind() == reflect.String, "FieldByName")

	plain := []reflect.StructField{
		{Name: "X", Type: reflect.TypeOf(0)},
		{Name: "Y", Type: reflect.TypeOf("")},
	}
	stPlain := reflect.StructOf(plain)
	compiled := reflect.TypeOf(struct {
		X int
		Y string
	}{})
	must(stPlain == compiled, "match compiled unnamed struct")

	v := reflect.New(st).Elem()
	v.Field(0).SetInt(7)
	v.FieldByName("Y").SetString("hi")
	must(v.Field(0).Int() == 7 && v.Field(1).String() == "hi", "set")
	pv := reflect.New(stPlain).Elem()
	pv.Field(0).SetInt(7)
	pv.Field(1).SetString("hi")
	got := pv.Interface().(struct {
		X int
		Y string
	})
	must(got.X == 7 && got.Y == "hi", "assert compiled")

	b, err := json.Marshal(v.Interface())
	must(err == nil, "marshal")
	must(string(b) == `{"x":7,"y":"hi"}`, "json "+string(b))
	dst := reflect.New(st).Elem()
	must(json.Unmarshal(b, dst.Addr().Interface()) == nil, "unmarshal")
	must(reflect.DeepEqual(v.Interface(), dst.Interface()), "deepequal")

	// Brand-new struct shape (not in the compiled binary).
	nf := []reflect.StructField{{Name: "Z", Type: reflect.TypeOf(int32(0)), Tag: `json:"z"`}}
	nt := reflect.StructOf(nf)
	must(nt != st && nt.NumField() == 1 && nt.Field(0).Name == "Z", "dyn struct")
	nv := reflect.New(nt).Elem()
	nv.Field(0).SetInt(9)
	must(nv.Field(0).Int() == 9, "dyn set")
	nb, err := json.Marshal(nv.Interface())
	must(err == nil && string(nb) == `{"z":9}`, "dyn json "+string(nb))
	fmt.Println(nv.Field(0).Int())

	// ArrayOf / SliceOf / PointerTo
	at := reflect.ArrayOf(2, reflect.TypeOf(0))
	must(at.Len() == 2 && at.Elem().Kind() == reflect.Int, "array")
	av := reflect.New(at).Elem()
	av.Index(0).SetInt(3)
	av.Index(1).SetInt(4)
	must(av.Index(0).Int()+av.Index(1).Int() == 7, "array idx")
	must(at == reflect.TypeOf([2]int{}), "array match")

	dynArr := reflect.ArrayOf(3, nt)
	must(dynArr.Len() == 3, "dyn array")
	dav := reflect.New(dynArr).Elem()
	dav.Index(1).Set(nv)
	must(dav.Index(1).Field(0).Int() == 9, "dyn array elem")

	slt := reflect.SliceOf(reflect.TypeOf(""))
	must(slt == reflect.TypeOf([]string(nil)), "slice match")
	sv := reflect.MakeSlice(slt, 1, 2)
	sv.Index(0).SetString("a")
	sv = reflect.Append(sv, reflect.ValueOf("b"))
	must(sv.Len() == 2 && sv.Index(1).String() == "b", "append")

	dynSl := reflect.SliceOf(nt)
	ds := reflect.MakeSlice(dynSl, 1, 1)
	ds.Index(0).Set(nv)
	must(ds.Index(0).Field(0).Int() == 9, "dyn slice")
	ds = reflect.Append(ds, nv)
	must(ds.Len() == 2, "dyn append")
	sub := ds.Slice(1, 2)
	must(sub.Len() == 1 && sub.Index(0).Field(0).Int() == 9, "slice")

	pt := reflect.PointerTo(nt)
	must(pt.Kind() == reflect.Pointer && pt.Elem() == nt, "ptr")
	np := reflect.New(nt)
	must(np.Type() == pt && np.Elem().Field(0).Int() == 0, "new ptr")

	// MapOf + MakeMap
	mt := reflect.MapOf(reflect.TypeOf(""), reflect.TypeOf(0))
	must(mt.Key().Kind() == reflect.String && mt.Elem().Kind() == reflect.Int, "map type")
	mv := reflect.MakeMap(mt)
	mv.SetMapIndex(reflect.ValueOf("k"), reflect.ValueOf(5))
	must(mv.MapIndex(reflect.ValueOf("k")).Int() == 5 && mv.Len() == 1, "map set")
	must(len(mv.MapKeys()) == 1, "map keys")
	it := mv.MapRange()
	must(it.Next() && it.Key().String() == "k" && it.Value().Int() == 5, "map range")

	dynMap := reflect.MapOf(reflect.TypeOf(""), nt)
	dm := reflect.MakeMapWithSize(dynMap, 2)
	dm.SetMapIndex(reflect.ValueOf("z"), nv)
	must(dm.MapIndex(reflect.ValueOf("z")).Field(0).Int() == 9, "dyn map")

	// ChanOf + MakeChan + Select
	ct := reflect.ChanOf(reflect.BothDir, reflect.TypeOf(0))
	must(ct.Kind() == reflect.Chan && ct.Elem().Kind() == reflect.Int && ct.ChanDir() == reflect.BothDir, "chan type")
	must(reflect.ChanOf(reflect.BothDir, reflect.TypeOf(0)) == ct, "chan intern")
	cv := reflect.MakeChan(ct, 1)
	cv.Send(reflect.ValueOf(11))
	rv, rok := cv.Recv()
	must(rok && rv.Int() == 11, "chan send/recv")
	must(cv.TrySend(reflect.ValueOf(12)), "trysend")
	tr, tok := cv.TryRecv()
	must(tok && tr.Int() == 12, "tryrecv")
	chosen, _, _ := reflect.Select([]reflect.SelectCase{{Dir: reflect.SelectDefault}})
	must(chosen == 0, "select default")
	cv.Send(reflect.ValueOf(13))
	chosen, recv, recvb := reflect.Select([]reflect.SelectCase{{Dir: reflect.SelectRecv, Chan: cv}})
	must(chosen == 0 && recvb && recv.Int() == 13, "select recv")
	chosen, _, _ = reflect.Select([]reflect.SelectCase{{Dir: reflect.SelectSend, Chan: cv, Send: reflect.ValueOf(14)}})
	must(chosen == 0, "select send")
	got14, ok14 := cv.Recv()
	must(ok14 && got14.Int() == 14, "select send value")
	cv.Close()
	_, closed := cv.Recv()
	must(!closed, "close")

	// FuncOf + MakeFunc + Call
	ft := reflect.FuncOf([]reflect.Type{reflect.TypeOf(0), reflect.TypeOf(0)}, []reflect.Type{reflect.TypeOf(0)}, false)
	must(ft.NumIn() == 2 && ft.NumOut() == 1 && ft.In(0).Kind() == reflect.Int && ft.Out(0).Kind() == reflect.Int, "func type")
	fn := reflect.MakeFunc(ft, func(args []reflect.Value) []reflect.Value {
		return []reflect.Value{reflect.ValueOf(int(args[0].Int() + args[1].Int()))}
	})
	outs := fn.Call([]reflect.Value{reflect.ValueOf(2), reflect.ValueOf(3)})
	must(len(outs) == 1 && outs[0].Int() == 5, "makefunc call")

	// Whole-value Set copies every slot and does not alias nested containers.
	sc := reflect.New(nt).Elem()
	sc.Set(nv)
	must(sc.Field(0).Int() == 9, "struct set")
	sc.Field(0).SetInt(1)
	must(nv.Field(0).Int() == 9 && sc.Field(0).Int() == 1, "struct set alias")
	acopy := reflect.New(dynArr).Elem()
	acopy.Set(dav)
	must(acopy.Index(1).Field(0).Int() == 9, "array set")
	acopy.Index(1).Field(0).SetInt(2)
	must(dav.Index(1).Field(0).Int() == 9 && acopy.Index(1).Field(0).Int() == 2, "array set alias")

	outerT := reflect.StructOf([]reflect.StructField{{Name: "N", Type: nt}})
	ov := reflect.New(outerT).Elem()
	ov.Field(0).Set(nv)
	oc := reflect.New(outerT).Elem()
	oc.Set(ov)
	must(oc.Field(0).Field(0).Int() == 9, "nested struct set")
	oc.Field(0).Field(0).SetInt(4)
	must(ov.Field(0).Field(0).Int() == 9 && oc.Field(0).Field(0).Int() == 4, "nested struct alias")

	eqA := reflect.New(nt).Elem()
	eqB := reflect.New(nt).Elem()
	eqA.Field(0).SetInt(4)
	eqB.Field(0).SetInt(4)
	must(reflect.DeepEqual(eqA.Interface(), eqB.Interface()), "deepequal equal dyn struct")
	eqB.Field(0).SetInt(5)
	must(!reflect.DeepEqual(eqA.Interface(), eqB.Interface()), "deepequal different dyn struct")

	// Unexported fields from different packages stay distinct types.
	pa := reflect.StructOf([]reflect.StructField{{Name: "x", PkgPath: "example.com/a", Type: reflect.TypeOf(0)}})
	pb := reflect.StructOf([]reflect.StructField{{Name: "x", PkgPath: "example.com/b", Type: reflect.TypeOf(0)}})
	must(pa != pb, "pkgpath intern")
	must(pa.Field(0).PkgPath == "example.com/a" && pb.Field(0).PkgPath == "example.com/b", "pkgpath field")
	tagged := reflect.StructOf([]reflect.StructField{{Name: "x", PkgPath: "example.com/a", Type: reflect.TypeOf(0), Tag: `json:"x"`}})
	must(tagged != pa, "tag intern")

	// SetMapIndex with an invalid element deletes the key.
	cm := reflect.ValueOf(map[string]int{"k": 1, "keep": 2})
	cm.SetMapIndex(reflect.ValueOf("k"), reflect.Value{})
	must(cm.Len() == 1 && !cm.MapIndex(reflect.ValueOf("k")).IsValid() && cm.MapIndex(reflect.ValueOf("keep")).Int() == 2, "compiled map delete")
	dm.SetMapIndex(reflect.ValueOf("z"), reflect.Value{})
	must(dm.Len() == 0 && !dm.MapIndex(reflect.ValueOf("z")).IsValid(), "dyn map delete")

	// Compiled Slice shares backing storage with the original slice.
	cs := []int{10, 20, 30, 40}
	csv := reflect.ValueOf(cs)
	csub := csv.Slice(1, 3)
	must(csub.Len() == 2 && csub.Cap() == 3, "compiled slice bounds")
	csub.Index(0).SetInt(9)
	must(cs[1] == 9 && csub.Index(0).Int() == 9, "compiled slice share")

	// Slice3 keeps Len=j-i and Cap=k-i while sharing the backing array.
	s3 := csv.Slice3(1, 2, 2)
	must(s3.Len() == 1 && s3.Cap() == 1 && s3.Index(0).Int() == 9, "slice3 tight")
	s3b := csv.Slice3(0, 1, 2)
	must(s3b.Len() == 1 && s3b.Cap() == 2 && s3b.Index(0).Int() == 10, "slice3 mid")
	s3b.Index(0).SetInt(11)
	must(cs[0] == 11, "slice3 share")

	ca := [4]int{10, 20, 30, 40}
	cav := reflect.ValueOf(&ca).Elem()
	a3 := cav.Slice3(1, 2, 2)
	must(a3.Len() == 1 && a3.Cap() == 1 && a3.Index(0).Int() == 20, "array slice3 tight")
	a3b := cav.Slice3(0, 1, 2)
	must(a3b.Len() == 1 && a3b.Cap() == 2 && a3b.Index(0).Int() == 10, "array slice3 mid")
	a3b.Index(0).SetInt(12)
	must(ca[0] == 12, "array slice3 share")

	fmt.Println("ok")
}
