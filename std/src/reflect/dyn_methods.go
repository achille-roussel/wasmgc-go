package reflect

import (
	"runtime"
	"unsafe"
)

// Dyn-aware method bodies. Source Type/Value methods stay on the compiled
// path so fmt.Println does not grow; desc rewrites the public methods to
// these helpers when a dynamic constructor is call-reachable.

func (t *rtype) elemDyn() Type {
	if d := dynInfo(t); d != nil {
		if d.elem != nil {
			return d.elem
		}
		return t
	}
	if t == nil || t.rt == nil {
		return t
	}
	k := t.Kind()
	if k == Pointer {
		return wrap(runtime.ReflectPtrElem(runtime.ReflectExtra(t.rt)))
	}
	if k == Slice || k == Array {
		et := wrap(runtime.ReflectSliceElem(runtime.ReflectExtra(t.rt)))
		if et.Kind() == Invalid && k == Slice {
			return t
		}
		return et
	}
	if k == Map {
		return wrap(runtime.ReflectMapElem(runtime.ReflectExtra(t.rt)))
	}
	return t
}

func (t *rtype) keyDyn() Type {
	if t == nil || t.Kind() != Map {
		return nil
	}
	if d := dynInfo(t); d != nil {
		return d.key
	}
	if t.rt == nil {
		return nil
	}
	return wrap(runtime.ReflectMapKey(runtime.ReflectExtra(t.rt)))
}

func (t *rtype) lenTypeDyn() int {
	if t == nil || t.Kind() != Array {
		return 0
	}
	if d := dynInfo(t); d != nil {
		return d.n
	}
	if t.rt == nil {
		return 0
	}
	return runtime.ReflectArrayLen(runtime.ReflectExtra(t.rt))
}

func (t *rtype) numFieldDyn() int {
	if t == nil || t.Kind() != Struct {
		return 0
	}
	if d := dynInfo(t); d != nil {
		return len(d.fields)
	}
	if t.rt == nil {
		return 0
	}
	return runtime.ReflectStructNumField(runtime.ReflectExtra(t.rt))
}

func (t *rtype) fieldDyn(i int) StructField {
	if t == nil {
		return StructField{}
	}
	if d := dynInfo(t); d != nil {
		if i < 0 || i >= len(d.fields) {
			panic("reflect: Field index out of range")
		}
		return d.fields[i]
	}
	if t.rt == nil {
		return StructField{}
	}
	extra := runtime.ReflectExtra(t.rt)
	f := StructField{
		Name:      runtime.ReflectStructFieldName(extra, i),
		Type:      wrap(runtime.ReflectStructFieldType(extra, i)),
		Tag:       StructTag(runtime.ReflectStructFieldTag(extra, i)),
		Index:     []int{i},
		Anonymous: runtime.ReflectStructFieldAnonymous(extra, i) != 0,
	}
	typeKey := runtime.ReflectTypeName(t.rt)
	if f.Name != "" && !exportedIdent(f.Name) {
		if i := lastDot(typeKey); i >= 0 {
			f.PkgPath = typeKey[:i]
		} else if typeKey != "" {
			f.PkgPath = typeKey
		} else {
			f.PkgPath = "?"
		}
	}
	return f
}

func (t *rtype) assignableToDyn(u Type) bool {
	if t == nil || u == nil {
		return false
	}
	if ur := asRtype(u); ur != nil && t == ur {
		return true
	}
	if u.Kind() == Interface {
		return t.Implements(u)
	}
	if t.Name() == "" && u.Name() == "" && t.String() == u.String() {
		return true
	}
	return t.Kind() == u.Kind() && t.Kind() != Interface
}

func (t *rtype) convertibleToDyn(u Type) bool {
	if t == nil || u == nil {
		return false
	}
	if t.AssignableTo(u) {
		return true
	}
	tk, uk := t.Kind(), u.Kind()
	if tk == uk {
		return true
	}
	num := func(k Kind) bool {
		switch k {
		case Int, Int8, Int16, Int32, Int64, Uint, Uint8, Uint16, Uint32, Uint64, Uintptr, Float32, Float64, Complex64, Complex128:
			return true
		}
		return false
	}
	if num(tk) && num(uk) {
		return true
	}
	if (tk == String && (uk == Slice && u.Elem().Kind() == Uint8 || uk == Slice && u.Elem().Kind() == Int32)) ||
		(uk == String && (tk == Slice && t.Elem().Kind() == Uint8 || tk == Slice && t.Elem().Kind() == Int32)) {
		return true
	}
	return false
}

func typeOfDyn(i any) Type {
	if i == nil {
		return nil
	}
	if t := dynTypeOf(i); t != nil {
		return t
	}
	return wrap(runtime.ReflectType(i))
}

func valueOfDyn(i any) Value {
	if i == nil {
		return Value{}
	}
	if v := dynValueOf(i); v.IsValid() {
		return v
	}
	return Value{typ: wrap(runtime.ReflectType(i)), data: runtime.ReflectData(i)}
}

func zeroDyn(t Type) Value {
	r := asRtype(t)
	if r == nil {
		return Value{}
	}
	if dynInfo(r) != nil {
		return dynZero(r)
	}
	if r.rt == nil {
		return Value{typ: r}
	}
	return Value{typ: r, data: runtime.ReflectNew(r.rt)}
}

func newDynType(t Type) Value {
	r := asRtype(t)
	if r == nil {
		return Value{}
	}
	if dynInfo(r) != nil {
		return dynNew(r)
	}
	if r.rt == nil {
		return Value{}
	}
	data := runtime.ReflectNew(r.rt)
	pt := asRtype(PointerTo(t))
	fl := flag(0)
	switch t.Kind() {
	case Map, Slice, Interface, Chan, Func, Pointer:
		data = runtime.ReflectNewRefBox(data)
		fl = flagRefBox
	}
	return Value{typ: pt, data: data, flag: fl}
}

func makeSliceDyn(typ Type, len, cap int) Value {
	r := asRtype(typ)
	if r == nil || typ.Kind() != Slice {
		panic("reflect: MakeSlice of non-slice type")
	}
	if len < 0 || cap < 0 || len > cap {
		panic("reflect: MakeSlice of negative length or capacity less than length")
	}
	if dynInfo(r) != nil {
		return dynMakeSlice(r, len, cap)
	}
	if r.rt == nil {
		panic("reflect: MakeSlice of non-slice type")
	}
	data := runtime.ReflectMakeSlice(r.rt, len, cap)
	return Value{typ: r, data: data, flag: flagAddr}
}

func (v Value) isNilDyn() bool {
	if v.typ == nil {
		return false
	}
	if isDyn(v.typ) {
		return dynIsNil(v)
	}
	switch v.Kind() {
	case Pointer:
		if v.flag&flagRefBox != 0 {
			if v.flag&flagAddr == 0 {
				return v.data == nil
			}
			return runtime.ReflectUnboxRef(v.data) == nil
		}
		if v.flag&(flagFatPtr|flagField|flagIndex) != 0 {
			return v.dataWord() == nil
		}
		return v.data == nil
	case Interface, Slice, Map, Chan, Func, UnsafePointer:
		return v.dataWord() == nil
	}
	return false
}

func (v Value) interfaceDyn() any {
	if !v.IsValid() {
		panic("reflect: call of reflect.Value.Interface on zero Value")
	}
	if v.flag&flagMakeFunc != 0 {
		if v.typ != nil && v.typ.rt != nil {
			if clos := runtime.ReflectMakeFuncClos(v.typ.rt, v.dataWord()); clos != nil {
				return runtime.ReflectIface(v.typ.rt, clos)
			}
		}
		return dynInterface(v)
	}
	if v.typ != nil && v.typ.PkgPath() != "" && v.typ.rt != nil {
		return runtime.ReflectIface(v.typ.rt, v.dataWord())
	}
	switch v.Kind() {
	case String:
		return runtime.ReflectString(v.dataWord())
	case Bool:
		return v.Bool()
	case Int:
		return int(v.Int())
	case Int8:
		return int8(v.Int())
	case Int16:
		return int16(v.Int())
	case Int32:
		return int32(v.Int())
	case Int64:
		return v.Int()
	case Uint:
		return uint(v.Uint())
	case Uint8:
		return uint8(v.Uint())
	case Uint16:
		return uint16(v.Uint())
	case Uint32:
		return uint32(v.Uint())
	case Uint64:
		return v.Uint()
	case Uintptr:
		return uintptr(v.Uint())
	case Float32:
		return float32(v.Float())
	case Float64:
		return v.Float()
	case Interface:
		return runtime.ReflectIfaceFromData(v.dataWord())
	}
	if v.typ != nil && (v.typ.rt == nil || isDyn(v.typ)) {
		return dynInterface(v)
	}
	return runtime.ReflectIface(v.typ.rt, v.dataWord())
}

func (v Value) elemDyn() Value {
	if v.typ == nil {
		return Value{}
	}
	if isDyn(v.typ) && v.Kind() == Pointer {
		return dynElem(v)
	}
	switch v.Kind() {
	case Pointer:
		ptrData := v.data
		if v.flag&(flagField|flagIndex) != 0 {
			ptrData = v.dataWord()
		}
		if ptrData == nil {
			return Value{}
		}
		et := runtime.ReflectPtrElem(runtime.ReflectExtra(v.typ.rt))
		elem := wrap(et)
		fl := flagAddr
		if v.flag&flagRefBox != 0 {
			switch elem.Kind() {
			case Slice:
				if u := runtime.ReflectUnboxRef(v.data); u != nil {
					if p := runtime.ReflectPtrRefOrKeep(nil, u); p != nil {
						return Value{typ: elem, data: p, flag: fl | flagFatPtr}
					}
				}
				fallthrough
			case Map, Interface, Chan, Func:
				return Value{typ: elem, data: v.data, flag: fl | flagRefBox}
			case Pointer:
				ptr := runtime.ReflectUnboxRef(v.data)
				if ptr == nil {
					return Value{typ: elem, data: v.data, flag: fl | flagRefBox}
				}
				return Value{typ: elem, data: ptr, flag: fl | flagFatPtr}
			}
			ptr := runtime.ReflectUnboxRef(v.data)
			if ptr == nil {
				return Value{}
			}
			switch elem.Kind() {
			case Struct, Array:
				return Value{typ: elem, data: ptr, flag: fl}
			}
			return Value{typ: elem, data: ptr, flag: fl | flagFatPtr}
		}
		if v.flag&flagFatPtr != 0 {
			switch elem.Kind() {
			case Map, Slice, Interface, Chan, Func, Complex64, Complex128:
				loaded := runtime.ReflectFatPtrGet(v.data)
				if loaded == nil {
					return Value{}
				}
				fl |= flagFatPtr
				return Value{typ: elem, data: runtime.ReflectPtrRefOrKeep(v.data, loaded), flag: fl}
			case Pointer:
				ptr := runtime.ReflectFatPtrGet(v.data)
				if ptr == nil {
					return Value{}
				}
				fl |= flagFatPtr
				return Value{typ: elem, data: ptr, flag: fl}
			}
			ptr := runtime.ReflectFatPtrGet(v.data)
			if ptr == nil {
				return Value{}
			}
			return Value{typ: elem, data: ptr, flag: fl}
		}
		switch elem.Kind() {
		case Map, Slice, Interface, Chan, Func, Pointer, Complex64, Complex128:
			fl |= flagFatPtr
		}
		return Value{typ: elem, data: ptrData, flag: fl}
	case Interface:
		if v.dataWord() == nil {
			return Value{}
		}
		return ValueOf(runtime.ReflectIfaceFromData(v.dataWord()))
	}
	return Value{}
}

func (v Value) numFieldValueDyn() int {
	if v.Kind() != Struct {
		panic("reflect: NumField of non-struct type")
	}
	if isDyn(v.typ) {
		return dynNumField(v)
	}
	return runtime.ReflectStructNumField(runtime.ReflectExtra(v.typ.rt))
}

func (v Value) fieldValueDyn(i int) Value {
	if v.Kind() != Struct {
		panic("reflect: Field of non-struct type")
	}
	if isDyn(v.typ) {
		return dynField(v, i)
	}
	extra := runtime.ReflectExtra(v.typ.rt)
	ft := runtime.ReflectStructFieldType(extra, i)
	fd := runtime.ReflectCallGetField(extra, v.data, i)
	fl := v.flag & (flagStickyRO | flagAddr)
	sf := v.typ.Field(i)
	if !sf.IsExported() {
		if sf.Anonymous {
			fl |= flagEmbedRO
		} else {
			fl |= flagStickyRO
		}
	}
	out := Value{typ: wrap(ft), data: fd, flag: fl}
	if fl&flagAddr != 0 {
		out.flag |= flagField
		out.base = v.data
		out.baseTyp = v.typ
		out.slot = i
	}
	return out
}

func (v Value) lenDyn() int {
	switch v.Kind() {
	case String:
		return len(runtime.ReflectString(v.dataWord()))
	case Slice, Array:
		if v.Kind() == Slice && v.IsNil() {
			return 0
		}
		if isDyn(v.typ) {
			return dynLen(v)
		}
		return runtime.ReflectCallLen(runtime.ReflectExtra(v.typ.rt), v.dataWord())
	case Map:
		return runtime.ReflectMapLen(v.dataWord())
	case Chan:
		return chanLen(v)
	}
	panic("reflect: call of Len on " + v.Kind().String())
}

func (v Value) capDyn() int {
	switch v.Kind() {
	case Array:
		return v.Len()
	case Slice:
		if v.IsNil() {
			return 0
		}
		if isDyn(v.typ) {
			return dynCap(v)
		}
		return runtime.ReflectCallCap(runtime.ReflectExtra(v.typ.rt), v.dataWord())
	case Chan:
		return chanCap(v)
	}
	panic("reflect: call of Cap on " + v.Kind().String())
}

func (v Value) indexDyn(i int) Value {
	switch v.Kind() {
	case Slice, Array:
		if isDyn(v.typ) {
			return dynIndex(v, i)
		}
		extra := runtime.ReflectExtra(v.typ.rt)
		et := runtime.ReflectSliceElem(extra)
		ed := runtime.ReflectCallIndex(extra, v.dataWord(), i)
		typ := wrap(et)
		if typ.Kind() == Invalid && v.Kind() == Slice {
			typ = v.typ
		}
		return Value{
			typ:     typ,
			data:    ed,
			flag:    flagAddr | flagIndex,
			base:    v.dataWord(),
			baseTyp: v.typ,
			slot:    i,
		}
	case String:
		s := runtime.ReflectString(v.dataWord())
		return ValueOf(s[i])
	}
	panic("reflect: call of Index on " + v.Kind().String())
}

func (v Value) dataWordDyn() unsafe.Pointer {
	if v.flag&(flagField|flagIndex) != 0 && v.baseTyp != nil && isDyn(v.baseTyp) {
		return dynDataWord(v)
	}
	if v.flag&flagField != 0 && v.baseTyp != nil && v.baseTyp.rt != nil {
		return runtime.ReflectCallGetField(runtime.ReflectExtra(v.baseTyp.rt), v.base, v.slot)
	}
	if v.flag&flagIndex != 0 && v.baseTyp != nil && v.baseTyp.rt != nil {
		return runtime.ReflectCallIndex(runtime.ReflectExtra(v.baseTyp.rt), v.base, v.slot)
	}
	if v.flag&flagFatPtr != 0 {
		return runtime.ReflectFatPtrGet(v.data)
	}
	if v.flag&flagRefBox != 0 {
		if v.Kind() == Pointer && v.flag&flagAddr == 0 {
			return runtime.ReflectNormalizeScalarPtr(v.data)
		}
		return runtime.ReflectUnboxRef(v.data)
	}
	return v.data
}

func (v Value) bytesDyn() []byte {
	switch v.Kind() {
	case Slice:
		if v.Type().Elem().Kind() != Uint8 {
			panic("reflect: Bytes of non-byte slice/array")
		}
		if v.IsNil() {
			return nil
		}
		if isDyn(v.typ) {
			return dynBytes(v)
		}
		return runtime.ReflectBytesFromSlice(v.dataWord())
	case Array:
		if v.Type().Elem().Kind() != Uint8 {
			panic("reflect: Bytes of non-byte slice/array")
		}
		n := v.Len()
		if v.CanAddr() {
			return runtime.ReflectBytesFromArray(v.dataWord(), n)
		}
		b := make([]byte, n)
		for i := 0; i < n; i++ {
			b[i] = byte(v.Index(i).Uint())
		}
		return b
	case String:
		return []byte(runtime.ReflectString(v.data))
	}
	panic("reflect: Bytes of non-byte type")
}

func (v Value) addrDyn() Value {
	if !v.CanAddr() {
		panic("reflect: call of Addr on unaddressable Value")
	}
	pt := PointerTo(v.Type())
	if isDyn(v.typ) || (v.baseTyp != nil && isDyn(v.baseTyp)) {
		return dynAddr(v, pt)
	}
	data := v.data
	switch {
	case v.flag&flagFatPtr != 0:
		data = v.data
	case v.flag&flagRefBox != 0:
		data = v.data
	case v.flag&flagField != 0 && v.baseTyp != nil && v.baseTyp.rt != nil:
		switch v.Kind() {
		case Struct, Array:
			data = v.dataWord()
		default:
			data = runtime.ReflectCallAddrField(runtime.ReflectExtra(v.baseTyp.rt), v.base, v.slot)
			return Value{typ: asRtype(pt), data: data}
		}
	case v.flag&flagIndex != 0 && v.baseTyp != nil && v.baseTyp.rt != nil:
		switch v.Kind() {
		case Bool, Int, Int8, Int16, Int32, Int64,
			Uint, Uint8, Uint16, Uint32, Uint64, Uintptr,
			Float32, Float64, Complex64, Complex128, String:
			data = runtime.ReflectCallAddrIndex(runtime.ReflectExtra(v.baseTyp.rt), v.base, v.slot)
			return Value{typ: asRtype(pt), data: data}
		default:
			data = v.dataWord()
		}
	}
	return Value{typ: asRtype(pt), data: data}
}

func (v Value) setSlotDyn(boxed unsafe.Pointer) {
	if v.flag&(flagField|flagIndex) != 0 && v.baseTyp != nil && isDyn(v.baseTyp) {
		dynSetSlot(v, boxed)
		return
	}
	if v.flag&flagField != 0 && v.baseTyp != nil && v.baseTyp.rt != nil {
		runtime.ReflectCallSetField(runtime.ReflectExtra(v.baseTyp.rt), v.base, v.slot, boxed)
		return
	}
	if v.flag&flagIndex != 0 && v.baseTyp != nil && v.baseTyp.rt != nil {
		if v.Kind() == Struct || v.Kind() == Array {
			v2 := v
			v2.flag &^= flagIndex
			v2.setSlot(boxed)
			return
		}
		runtime.ReflectCallSetIndex(runtime.ReflectExtra(v.baseTyp.rt), v.base, v.slot, boxed)
		return
	}
	if v.flag&flagFatPtr != 0 {
		switch v.Kind() {
		case Bool, Int, Int8, Int16, Int32:
			runtime.ReflectSetBoxI32(v.data, runtime.ReflectUnboxI32(boxed))
			return
		case Int64:
			runtime.ReflectSetBoxI64(v.data, runtime.ReflectUnboxI64(boxed))
			return
		case Uint, Uint8, Uint16, Uint32, Uintptr:
			runtime.ReflectSetBoxI32(v.data, runtime.ReflectUnboxI32(boxed))
			return
		case Uint64:
			runtime.ReflectSetBoxI64(v.data, runtime.ReflectUnboxI64(boxed))
			return
		case Float32:
			runtime.ReflectSetBoxF32(v.data, runtime.ReflectUnboxF32(boxed))
			return
		case Float64:
			runtime.ReflectSetBoxF64(v.data, runtime.ReflectUnboxF64(boxed))
			return
		case String:
			runtime.ReflectSetBoxString(v.data, runtime.ReflectString(boxed))
			return
		case Pointer:
			boxed = runtime.ReflectNormalizeScalarPtr(boxed)
		}
		runtime.ReflectFatPtrSet(v.data, boxed)
		return
	}
	if v.flag&flagRefBox != 0 {
		runtime.ReflectSetBoxRef(v.data, boxed)
		return
	}
	switch v.Kind() {
	case Bool:
		runtime.ReflectSetBoxI32(v.data, runtime.ReflectUnboxI32(boxed))
	case Int, Int8, Int16, Int32:
		runtime.ReflectSetBoxI32(v.data, runtime.ReflectUnboxI32(boxed))
	case Int64:
		runtime.ReflectSetBoxI64(v.data, runtime.ReflectUnboxI64(boxed))
	case Uint, Uint8, Uint16, Uint32, Uintptr:
		runtime.ReflectSetBoxI32(v.data, runtime.ReflectUnboxI32(boxed))
	case Uint64:
		runtime.ReflectSetBoxI64(v.data, runtime.ReflectUnboxI64(boxed))
	case Float32:
		runtime.ReflectSetBoxF32(v.data, runtime.ReflectUnboxF32(boxed))
	case Float64:
		runtime.ReflectSetBoxF64(v.data, runtime.ReflectUnboxF64(boxed))
	case Complex64, Complex128:
		runtime.ReflectSetComplex(v.data, boxed)
	case String:
		if v.flag&(flagField|flagIndex) == 0 {
			runtime.ReflectSetBoxString(v.data, runtime.ReflectString(boxed))
		}
	case Struct:
		src := Value{typ: v.typ, data: boxed}
		n := v.NumField()
		for i := 0; i < n; i++ {
			df := v.Field(i)
			df.flag &^= flagRO
			if df.flag&flagAddr == 0 {
				continue
			}
			df.Set(src.Field(i))
		}
	case Map, Slice, Pointer, Interface, Chan, Func:
	case Array:
		src := Value{typ: v.typ, data: boxed}
		n := v.Len()
		for i := 0; i < n; i++ {
			v.Index(i).Set(src.Index(i))
		}
	}
}

func (v Value) setDyn(x Value) {
	v.mustBeSettable()
	if !x.IsValid() {
		return
	}
	if dynSet(v, x) {
		return
	}
	if v.Kind() == Interface {
		var packed unsafe.Pointer
		if x.Kind() == Interface {
			packed = x.dataWord()
		} else if x.typ != nil && x.typ.rt != nil {
			packed = runtime.ReflectPackAny(runtime.ReflectIface(x.typ.rt, x.dataWord()))
		} else if x.typ != nil {
			packed = runtime.ReflectPackAny(x.Interface())
		}
		v.setSlot(packed)
		return
	}
	if v.Kind() == Pointer && v.typ != nil {
		if et := v.Type().Elem(); et != nil && (et.Kind() == Struct || et.Kind() == Array) {
			var obj unsafe.Pointer
			switch {
			case x.flag&flagRefBox != 0:
				obj = runtime.ReflectUnboxRef(x.data)
			case x.flag&flagFatPtr != 0:
				obj = runtime.ReflectFatPtrGet(x.data)
			default:
				obj = x.dataWord()
			}
			v.setSlotObjPtr(obj)
			return
		}
	}
	v.setSlot(x.dataWord())
}

func (v Value) setLenDyn(n int) {
	v.mustBeSettable()
	if v.Kind() != Slice {
		panic("reflect: call of SetLen on " + v.Kind().String())
	}
	if n < 0 || n > v.Cap() {
		panic("reflect: reflect.Value.SetLen of " + v.Type().String() + " with out-of-bound length")
	}
	if isDyn(v.typ) {
		dynSetLen(v, n)
		return
	}
	runtime.ReflectCallSetLen(runtime.ReflectExtra(v.typ.rt), v.dataWord(), n)
}

func (v Value) slice3Dyn(i, j, k int) Value {
	switch v.Kind() {
	case Array:
		if !v.CanAddr() {
			panic("reflect: slice of unaddressable array")
		}
		if k < 0 {
			k = v.Len()
		}
	case Slice:
		if k < 0 {
			k = v.Cap()
		}
	default:
		panic("reflect: call of Slice on " + v.Kind().String())
	}
	if i < 0 || j < i || k < j {
		panic("reflect: slice index out of bounds")
	}
	st := SliceOf(v.Type().Elem())
	if v.Kind() == Slice && v.IsNil() {
		return Zero(st)
	}
	if isDyn(v.typ) || isDyn(asRtype(v.Type().Elem())) || isDyn(asRtype(st)) {
		return dynSlice(v, st, i, j, k)
	}
	if v.typ != nil && v.typ.rt != nil {
		if data := runtime.ReflectSlice3(v.typ.rt, v.dataWord(), i, j, k); data != nil || j == i {
			return Value{typ: asRtype(st), data: data}
		}
	}
	out := MakeSlice(st, j-i, k-i)
	for n := 0; n < j-i; n++ {
		out.Index(n).Set(v.Index(i + n))
	}
	return out
}
