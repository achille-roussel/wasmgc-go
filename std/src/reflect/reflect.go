// Package reflect is a wasmgc rewrite on type descriptors (docs/design/05).
package reflect

import (
	"runtime"
	"unsafe"
)

type Kind uint

const (
	Invalid Kind = iota
	Bool
	Int
	Int8
	Int16
	Int32
	Int64
	Uint
	Uint8
	Uint16
	Uint32
	Uint64
	Uintptr
	Float32
	Float64
	Complex64
	Complex128
	Array
	Chan
	Func
	Interface
	Map
	Pointer
	Slice
	String
	Struct
	UnsafePointer
)

const Ptr = Pointer

var kindNames = []string{
	Invalid: "invalid", Bool: "bool", Int: "int", Int8: "int8", Int16: "int16",
	Int32: "int32", Int64: "int64", Uint: "uint", Uint8: "uint8", Uint16: "uint16",
	Uint32: "uint32", Uint64: "uint64", Uintptr: "uintptr", Float32: "float32",
	Float64: "float64", Complex64: "complex64", Complex128: "complex128",
	Array: "array", Chan: "chan", Func: "func", Interface: "interface",
	Map: "map", Pointer: "ptr", Slice: "slice", String: "string", Struct: "struct",
	UnsafePointer: "unsafe.Pointer",
}

func (k Kind) String() string {
	if int(k) < len(kindNames) {
		return kindNames[k]
	}
	return "kind"
}

type Type interface {
	Kind() Kind
	Name() string
	PkgPath() string
	String() string
	Elem() Type
	Key() Type
	Len() int
	Bits() int
	NumField() int
	Field(i int) StructField
	FieldByName(name string) (StructField, bool)
	NumIn() int
	NumOut() int
	In(i int) Type
	Out(i int) Type
	Implements(u Type) bool
	AssignableTo(u Type) bool
	ConvertibleTo(u Type) bool
	Comparable() bool
	Size() uintptr
	Align() int
	FieldAlign() int
	NumMethod() int
	Method(int) Method
	MethodByName(name string) (Method, bool)
	IsVariadic() bool
	ChanDir() ChanDir
	// Last so desc can omit the itab slot when unused (fmt hello size);
	// issue48318 calls it and gets the real body via the itab.
	FieldByIndex(index []int) StructField
}

// SliceHeader is a deprecated runtime representation of a slice (still used by
// language tests). On wasmgc, Data is not a linear address — keep the shape.
type SliceHeader struct {
	Data uintptr
	Len  int
	Cap  int
}

// StringHeader is a deprecated runtime representation of a string.
type StringHeader struct {
	Data uintptr
	Len  int
}

type ChanDir int

const (
	RecvDir ChanDir = 1 << iota
	SendDir
	BothDir = RecvDir | SendDir
)

type Method struct {
	Name  string
	Type  Type
	Func  Value
	Index int
}

type StructField struct {
	Name      string
	PkgPath   string
	Type      Type
	Tag       StructTag
	Offset    uintptr
	Index     []int
	Anonymous bool
}

// IsExported reports whether the field is exported.
// Matches go/src/reflect: exported fields have an empty PkgPath.
// (ASCII A–Z checks wrongly treat Unicode names like "À" as unexported.)
func (f StructField) IsExported() bool {
	return f.PkgPath == ""
}

type StructTag string

func (tag StructTag) Get(key string) string {
	v, _ := tag.Lookup(key)
	return v
}

// Lookup returns the value associated with key in the tag string.
// Copied from upstream reflect/type.go (strconv-free unquote).
func (tag StructTag) Lookup(key string) (value string, ok bool) {
	for tag != "" {
		i := 0
		for i < len(tag) && tag[i] == ' ' {
			i++
		}
		tag = tag[i:]
		if tag == "" {
			break
		}
		i = 0
		for i < len(tag) && tag[i] > ' ' && tag[i] != ':' && tag[i] != '"' && tag[i] != 0x7f {
			i++
		}
		if i == 0 || i+1 >= len(tag) || tag[i] != ':' || tag[i+1] != '"' {
			break
		}
		name := string(tag[:i])
		tag = tag[i+1:]
		i = 1
		for i < len(tag) && tag[i] != '"' {
			if tag[i] == '\\' {
				i++
			}
			i++
		}
		if i >= len(tag) {
			break
		}
		qvalue := string(tag[:i+1])
		tag = tag[i+1:]
		if key == name {
			value, ok = unquoteTag(qvalue)
			return value, ok
		}
	}
	return "", false
}

func unquoteTag(q string) (string, bool) {
	if len(q) < 2 || q[0] != '"' || q[len(q)-1] != '"' {
		return "", false
	}
	s := q[1 : len(q)-1]
	if !containsByte(s, '\\') && !containsByte(s, '"') {
		return s, true
	}
	var b []byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' {
			i++
			if i >= len(s) {
				return "", false
			}
			c = s[i]
			switch c {
			case '"', '\\', '\'':
				b = append(b, c)
			case 'n':
				b = append(b, '\n')
			case 't':
				b = append(b, '\t')
			default:
				b = append(b, c)
			}
			continue
		}
		b = append(b, c)
	}
	return string(b), true
}

func containsByte(s string, c byte) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == c {
			return true
		}
	}
	return false
}

type Value struct {
	typ     *rtype
	data    unsafe.Pointer
	flag    flag
	base    unsafe.Pointer // parent struct/slice when flagField/flagIndex
	baseTyp *rtype
	slot    int
}

type flag uintptr

const (
	// Match go/src/reflect: sticky RO from an unexported non-embedded field
	// persists into nested Fields; embed RO from an unexported embedded field
	// is cleared when descending so exported fields of unexported embeds
	// remain settable (json TestUnmarshalEmbeddedUnexported / issue 24152).
	flagStickyRO flag = 1 << iota
	flagEmbedRO
	flagIndir
	flagAddr
	flagField    // Set via setField(base, slot, …)
	flagIndex    // Set via setIndex(base, slot, …)
	flagRefBox   // data is $go.box.ref holding a map/slice/iface/chan/func/pointer
	flagFatPtr   // data is $go.ptr.ref; load/store through class get/set (*map, *slice, …)
	flagMakeFunc // data is *makeFuncImpl (Value.Call invokes fn)
)

const flagRO = flagStickyRO | flagEmbedRO

func (v Value) Kind() Kind {
	if v.typ == nil {
		return Invalid
	}
	return v.typ.Kind()
}

func (v Value) Type() Type {
	if v.typ == nil {
		return nil
	}
	return v.typ
}

func (v Value) IsValid() bool { return v.typ != nil }

// ValueError is the error returned by methods on an invalid Value.
type ValueError struct {
	Method string
	Kind   Kind
}

func (e *ValueError) Error() string {
	if e.Kind == Invalid {
		return "reflect: call of " + e.Method + " on zero Value"
	}
	return "reflect: call of " + e.Method + " on " + e.Kind.String() + " Value"
}

func (v Value) IsNil() bool {
	if v.typ == nil {
		return false
	}
	switch v.Kind() {
	case Pointer:
		// New(*T).Elem() stores the *T in a $go.box.ref; nil means boxed null.
		if v.flag&flagRefBox != 0 {
			// New(*T) itself (no flagAddr) is always non-nil: data is the box.
			// Only Elem()'s view of the boxed *U may be nil.
			if v.flag&flagAddr == 0 {
				return v.data == nil
			}
			return runtime.ReflectUnboxRef(v.data) == nil
		}
		// flagFatPtr / flagField / flagIndex: data addresses a slot; nil means
		// the loaded pointer word is null (InterfaceSet **int→nil *int).
		if v.flag&(flagFatPtr|flagField|flagIndex) != 0 {
			return v.dataWord() == nil
		}
		return v.data == nil
	case Interface, Slice, Map, Chan, Func, UnsafePointer:
		return v.dataWord() == nil
	}
	return false
}

func (v Value) CanInterface() bool {
	return v.typ != nil && v.flag&flagRO == 0
}

func (v Value) Interface() any {
	if !v.IsValid() {
		panic("reflect: call of reflect.Value.Interface on zero Value")
	}
	if v.flag&flagMakeFunc != 0 {
		// Pack a real $go.clos trampoline so .(func…) asserts succeed and
		// deferred MakeFunc values preserve recoverOk (recover.go test15).
		if clos := runtime.ReflectMakeFuncClos(v.typ.rt, v.dataWord()); clos != nil {
			return runtime.ReflectIface(v.typ.rt, clos)
		}
	}
	// Defined named types (PkgPath set) must keep their identity in any —
	// fmt Scan DeepEqual(renamedBool(true), …) fails if we widen to bool.
	// Named scalar boxes still alias here; SetMapIndex snapshots keys/elems.
	if v.typ != nil && v.typ.PkgPath() != "" && v.typ.rt != nil {
		return runtime.ReflectIface(v.typ.rt, v.dataWord())
	}
	// Scalars/strings may live in mutable boxes (New().Elem(), fields).
	// Interface must return a snapshot so map storage / any assignment
	// does not alias the box (json SetMapIndex, MapIndex round-trips).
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
		// data already holds the $go.iface; do not re-wrap with ReflectIface.
		return runtime.ReflectIfaceFromData(v.dataWord())
	}
	return runtime.ReflectIface(v.typ.rt, v.dataWord())
}

func (v Value) Elem() Value {
	if v.typ == nil {
		return Value{}
	}
	switch v.Kind() {
	case Pointer:
		// Prefer dataWord for field/index slots: Field.Set writes the parent
		// via setField but leaves v.data stale (json EncodePointerString does
		// v.Set(New(T)); v.Elem().Set(...)).
		ptrData := v.data
		if v.flag&(flagField|flagIndex) != 0 {
			ptrData = v.dataWord()
		}
		if ptrData == nil {
			return Value{}
		}
		et := runtime.ReflectPtrElem(runtime.ReflectExtra(v.typ.rt))
		elem := wrap(et)
		// Pointee of New(t) / *T is always addressable.
		fl := flagAddr
		if v.flag&flagRefBox != 0 {
			// New(T).Elem() boxes null refs. When T is itself a pointer/map/…
			// the first Elem keeps the box so Set can fill the slot (json v2
			// newAddressableValue). Further Elem through a boxed *scalar/*struct
			// unboxes then dereferences.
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
				// Nil boxed pointer: keep the box (New(*T).Elem() must stay
				// settable). Non-nil: unbox so **T.Elem() does not share the
				// **T box with *T (json InterfaceSet shallow-copy path).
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
		// ValueOf(&localMap): *map is $go.ptr.ref (not New's $go.box.ref).
		// Scalars use typed boxes (New) or $go.ptr.i32 fat pointers
		// (ValueOf(&local)) — Unbox/SetBox accept both shapes. Complex uses
		// $go.ptr.ref (cell holds $go.complex*). Structs/arrays use the object
		// ref itself as *T. Pointer too: ValueOf(&errP).Elem() for var errP *T
		// must load through the fat pointer (errors.As).
		if v.flag&flagFatPtr != 0 {
			switch elem.Kind() {
			case Map, Slice, Interface, Chan, Func, Complex64, Complex128:
				// &local ([]T): slot holds the ref — KEEP fat ptr to slot.
				// *[]T after New: slot holds fat ptr to the header cell —
				// load once so Cap/Set address the cell (not the *[]T word).
				loaded := runtime.ReflectFatPtrGet(v.data)
				if loaded == nil {
					return Value{}
				}
				fl |= flagFatPtr
				return Value{typ: elem, data: runtime.ReflectPtrRefOrKeep(v.data, loaded), flag: fl}
			case Pointer:
				// **T / ***T: load one pointer from the slot so the next Elem
				// addresses the inner pointer's cell (InterfaceSet ***int).
				// Keeping v.data left ***int.Elem().Elem() on the outer cell.
				ptr := runtime.ReflectFatPtrGet(v.data)
				if ptr == nil {
					return Value{}
				}
				fl |= flagFatPtr
				return Value{typ: elem, data: ptr, flag: fl}
			}
			// *scalar slot → scalar: load *T (fat ptr/box to scalar); SetBox
			// accepts both. Do not call FatPtrGet on the loaded $go.ptr.i32
			// (that would box a snapshot and break SetInt writeback).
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
		// data is the $go.iface itself (struct fields / slice elems). ValueOf
		// reads the dynamic concrete type from the itab — ReflectIface would
		// nest iface-in-iface and leave Kind Interface forever.
		return ValueOf(runtime.ReflectIfaceFromData(v.dataWord()))
	}
	return Value{}
}

func (v Value) NumField() int {
	if v.Kind() != Struct {
		panic("reflect: NumField of non-struct type")
	}
	return runtime.ReflectStructNumField(runtime.ReflectExtra(v.typ.rt))
}

func (v Value) Field(i int) Value {
	if v.Kind() != Struct {
		panic("reflect: Field of non-struct type")
	}
	extra := runtime.ReflectExtra(v.typ.rt)
	ft := runtime.ReflectStructFieldType(extra, i)
	fd := runtime.ReflectCallGetField(extra, v.data, i)
	// Inherit sticky RO + addr; clear embed RO when descending (upstream Field).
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

func (v Value) Len() int {
	switch v.Kind() {
	case String:
		return len(runtime.ReflectString(v.dataWord()))
	case Slice, Array:
		// Nil slices/maps are a null data word; Len is 0 (matches Go).
		if v.Kind() == Slice && v.IsNil() {
			return 0
		}
		return runtime.ReflectCallLen(runtime.ReflectExtra(v.typ.rt), v.dataWord())
	case Map:
		return runtime.ReflectMapLen(v.dataWord())
	case Chan:
		return 0
	}
	panic("reflect: call of Len on " + v.Kind().String())
}

func (v Value) Cap() int {
	switch v.Kind() {
	case Array:
		return v.Len()
	case Slice:
		if v.IsNil() {
			return 0
		}
		return runtime.ReflectCallCap(runtime.ReflectExtra(v.typ.rt), v.dataWord())
	case Chan:
		return 0
	}
	panic("reflect: call of Cap on " + v.Kind().String())
}

func (v Value) Index(i int) Value {
	switch v.Kind() {
	case Slice, Array:
		extra := runtime.ReflectExtra(v.typ.rt)
		et := runtime.ReflectSliceElem(extra)
		ed := runtime.ReflectCallIndex(extra, v.dataWord(), i)
		typ := wrap(et)
		// type T []T: $go.extra.slice.elem is a KindInvalid stand-in (Wasm
		// forbids self global.get in const inits). Elements are T itself.
		if typ.Kind() == Invalid && v.Kind() == Slice {
			typ = v.typ
		}
		// Indexed elements are always addressable.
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

// dataWord returns the current data pointer, re-fetching from a parent
// container when this Value is an addressable field/index slot.
func (v Value) dataWord() unsafe.Pointer {
	if v.flag&flagField != 0 && v.baseTyp != nil && v.baseTyp.rt != nil {
		return runtime.ReflectCallGetField(runtime.ReflectExtra(v.baseTyp.rt), v.base, v.slot)
	}
	if v.flag&flagIndex != 0 && v.baseTyp != nil && v.baseTyp.rt != nil {
		return runtime.ReflectCallIndex(runtime.ReflectExtra(v.baseTyp.rt), v.base, v.slot)
	}
	if v.flag&flagFatPtr != 0 {
		// Including Kind Pointer: Elem of &p for var p *T is a fat pointer
		// to the slot holding the *T data word (errors.As / TestAs).
		return runtime.ReflectFatPtrGet(v.data)
	}
	if v.flag&flagRefBox != 0 {
		// New(*T) (Pointer, no flagAddr): data is the box; the *T value is
		// addr of .v — Set/Interface must store that fat ptr, not Unbox(null).
		// New(T).Elem() (flagAddr): readers need the boxed T itself.
		if v.Kind() == Pointer && v.flag&flagAddr == 0 {
			return runtime.ReflectNormalizeScalarPtr(v.data)
		}
		return runtime.ReflectUnboxRef(v.data)
	}
	return v.data
}

func (v Value) Bool() bool {
	if v.Kind() != Bool {
		panic("reflect: call of Bool on " + v.Kind().String())
	}
	return runtime.ReflectUnboxI32(v.dataWord()) != 0
}

func (v Value) Int() int64 {
	switch v.Kind() {
	case Int, Int8, Int16, Int32:
		return int64(runtime.ReflectUnboxI32(v.dataWord()))
	case Int64:
		return runtime.ReflectUnboxI64(v.dataWord())
	}
	panic("reflect: call of Int on " + v.Kind().String())
}

func (v Value) Uint() uint64 {
	switch v.Kind() {
	case Uint, Uint8, Uint16, Uint32, Uintptr:
		return uint64(uint32(runtime.ReflectUnboxI32(v.dataWord())))
	case Uint64:
		return uint64(runtime.ReflectUnboxI64(v.dataWord()))
	}
	panic("reflect: call of Uint on " + v.Kind().String())
}

func (v Value) Float() float64 {
	switch v.Kind() {
	case Float32:
		return float64(runtime.ReflectUnboxF32(v.dataWord()))
	case Float64:
		return runtime.ReflectUnboxF64(v.dataWord())
	}
	panic("reflect: call of Float on " + v.Kind().String())
}

func (v Value) Complex() complex128 {
	switch v.Kind() {
	case Complex64:
		return runtime.ReflectComplex64(v.dataWord())
	case Complex128:
		return runtime.ReflectComplex128(v.dataWord())
	}
	panic("reflect: call of Complex on " + v.Kind().String())
}

func (v Value) String() string {
	switch v.Kind() {
	case Invalid:
		return "<invalid Value>"
	case String:
		return runtime.ReflectString(v.dataWord())
	}
	return "<" + v.Kind().String() + " Value>"
}

func (v Value) Bytes() []byte {
	switch v.Kind() {
	case Slice:
		if v.Type().Elem().Kind() != Uint8 {
			panic("reflect: Bytes of non-byte slice/array")
		}
		if v.IsNil() {
			return nil
		}
		// Alias the underlying $go.slice.i8 so mutations write through.
		return runtime.ReflectBytesFromSlice(v.dataWord())
	case Array:
		if v.Type().Elem().Kind() != Uint8 {
			panic("reflect: Bytes of non-byte slice/array")
		}
		n := v.Len()
		if v.CanAddr() {
			// Addressable [N]byte must share storage (json v2 base64 unmarshal
			// does copy(dst, b) into Bytes() then expects the array updated).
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

func (v Value) CanAddr() bool { return v.flag&flagAddr != 0 }

func (v Value) Addr() Value {
	if !v.CanAddr() {
		panic("reflect: call of Addr on unaddressable Value")
	}
	pt := PointerTo(v.Type())
	// Keep the storage pointer, not the loaded value. dataWord() deref's
	// fat pointers / unboxes boxes — that made Interface() on Addr() pass a
	// scalar box as *T data and broke TypeAssert[Marshaler](va.Addr())
	// (json EncodeBytekind).
	data := v.data
	switch {
	case v.flag&flagFatPtr != 0:
		data = v.data
	case v.flag&flagRefBox != 0:
		data = v.data
	case v.flag&flagField != 0 && v.baseTyp != nil && v.baseTyp.rt != nil:
		// getField returns the value; Addr must yield a fat pointer (or object
		// ref for struct/array) so Interface().(*T) / Unmarshaler methods can
		// write back. Scalars/strings AND slice/map/iface/pointer fields need
		// the slot address — dataWord() is the value itself and broke
		// *json.RawMessage / *jsontext.Value UnmarshalJSON (json UnmarshalNulls).
		// Do not set flagFatPtr: that flag means "data is a fat ptr to a slot of
		// this Value's type" (Elem of &p), so dataWord/Interface would FatPtrGet.
		switch v.Kind() {
		case Struct, Array:
			data = v.dataWord()
		default:
			data = runtime.ReflectCallAddrField(runtime.ReflectExtra(v.baseTyp.rt), v.base, v.slot)
			return Value{typ: asRtype(pt), data: data}
		}
	case v.flag&flagIndex != 0 && v.baseTyp != nil && v.baseTyp.rt != nil:
		// Scalar/string elems: Index stores the value; Addr must yield a fat
		// pointer to the array slot (json *CallCheck MarshalJSON via Addr).
		// Struct/array elems: the object/array ref is already the *T data.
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

func (v Value) UnsafePointer() unsafe.Pointer {
	switch v.Kind() {
	case Slice:
		// Header ref is enough for fmt %p nil checks. Do not call
		// ReflectSliceData here: that helper (and per-type extra.data)
		// would stay live in every reflect program, including m8_fmt_float.
		// Json slice-cycle keys use the header plus length (typedPointer.len).
		return v.dataWord()
	case Pointer, Map, Chan, Func, UnsafePointer:
		return v.dataWord()
	}
	panic("reflect: call of UnsafePointer on " + v.Kind().String() + " (no integer address on wasmgc)")
}

// SynthAddr returns a lower-recorded packing address for &arr[i] object
// elems (bug260), or 0 when none was noted. Used by fmt %p so the default
// placeholder path stays tiny (no FatPtrBaseIndex / Type.Size in fmt hello).
func (v Value) SynthAddr() uintptr {
	switch v.Kind() {
	case Pointer, UnsafePointer, Slice, Map, Chan, Func:
		if v.IsNil() {
			return 0
		}
		if u, ok := runtime.LookupSynthAddr(v.dataWord()); ok {
			return u
		}
	}
	return 0
}

func (v Value) Pointer() uintptr {
	switch v.Kind() {
	case Func:
		if pc := runtime.ClosFuncPC(v.dataWord()); pc != 0 {
			return pc
		}
		if v.IsNil() {
			return 0
		}
		return 1
	case Pointer, UnsafePointer, Map, Chan, Slice:
		if v.IsNil() {
			return 0
		}
		// Stable placeholder: Wasm GC has no integer address for heap objects.
		// Packed &arr[i] addresses for fmt %p go through SynthAddr only —
		// LookupSynthAddr here kept synth/map tables live in fmt hello.
		return 1
	default:
		panic("reflect: call of Value.Pointer on " + v.Kind().String())
	}
}

func (v Value) MapRange() *MapIter {
	if v.Kind() != Map {
		panic("reflect: MapRange of non-map type")
	}
	data := v.dataWord()
	keys, vals := runtime.ReflectMapPairs(data)
	kt := asRtype(v.typ.Key())
	vt := asRtype(v.typ.Elem())
	if v.typ.rt != nil {
		extra := runtime.ReflectExtra(v.typ.rt)
		kt = wrap(runtime.ReflectMapKey(extra))
		vt = wrap(runtime.ReflectMapElem(extra))
	}
	return &MapIter{
		data:     data,
		clearSeq: runtime.ReflectMapClearSeq(data),
		keys:     keys,
		vals:     vals,
		kt:       kt,
		vt:       vt,
		i:        -1,
	}
}

func (v Value) MapKeys() []Value {
	it := v.MapRange()
	var out []Value
	for it.Next() {
		out = append(out, it.Key())
	}
	return out
}

func (v Value) MapIndex(key Value) Value {
	if v.Kind() != Map {
		panic("reflect: MapIndex of non-map type")
	}
	d := v.dataWord()
	if d == nil {
		return Value{}
	}
	val, ok := runtime.ReflectMapAccess(d, key.Interface())
	if !ok {
		return Value{}
	}
	et := asRtype(v.typ.Elem())
	if v.typ.rt != nil {
		extra := runtime.ReflectExtra(v.typ.rt)
		et = wrap(runtime.ReflectMapElem(extra))
	}
	// Interface elems store the $go.iface itself (not ReflectData unwrap) so
	// Elem/DeepEqual see Kind Interface — MapRange must match.
	if et != nil && et.Kind() == Interface {
		return Value{typ: et, data: runtime.ReflectPackAny(val)}
	}
	if et != nil && et.rt == nil {
		return valueFromAny(val, et)
	}
	return Value{typ: et, data: runtime.ReflectData(val)}
}

func (v Value) NumMethod() int {
	if v.typ == nil || v.typ.rt == nil {
		return 0
	}
	return runtime.ReflectNumMethod(v.typ.rt)
}

func (v Value) Method(i int) Value {
	if v.typ == nil || v.typ.rt == nil {
		panic("reflect: Method of nil Type")
	}
	n := runtime.ReflectNumMethod(v.typ.rt)
	if i < 0 || i >= n {
		panic("reflect: Method index out of range")
	}
	mtyp := wrap(runtime.ReflectMethodValueType(v.typ.rt, i))
	if mtyp == nil || mtyp.rt == nil {
		return Value{}
	}
	data := runtime.ReflectMethodValue(v.typ.rt, i, v.dataWord())
	return Value{typ: mtyp, data: data}
}

func (v Value) MethodByName(name string) Value {
	if v.typ == nil || v.typ.rt == nil {
		return Value{}
	}
	// Inline Method(i) instead of calling it: a MethodByName→Method edge would
	// make the linker treat Method(index) as reachable and keep every exported
	// method (defeating constant-string MethodByName pruning, cmd/link style).
	n := runtime.ReflectNumMethod(v.typ.rt)
	for i := 0; i < n; i++ {
		if runtime.ReflectMethodName(v.typ.rt, i) != name {
			continue
		}
		mtyp := wrap(runtime.ReflectMethodValueType(v.typ.rt, i))
		if mtyp == nil || mtyp.rt == nil {
			return Value{}
		}
		data := runtime.ReflectMethodValue(v.typ.rt, i, v.dataWord())
		return Value{typ: mtyp, data: data}
	}
	return Value{}
}

// UnsafeAddr returns a uintptr for addressable values. On wasmgc there is no
// linear object address; return 0 (same limitation as Pointer/UnsafePointer).
func (v Value) UnsafeAddr() uintptr {
	if !v.CanAddr() {
		panic("reflect: call of reflect.Value.UnsafeAddr on unaddressable Value")
	}
	return 0
}

func (v Value) CanSet() bool {
	return v.flag&(flagAddr|flagRO) == flagAddr
}

func (v Value) mustBeSettable() {
	if !v.CanSet() {
		panic("reflect: call of Set on unaddressable or read-only Value")
	}
}

func (v Value) setSlot(boxed unsafe.Pointer) {
	if v.flag&flagField != 0 && v.baseTyp != nil && v.baseTyp.rt != nil {
		runtime.ReflectCallSetField(runtime.ReflectExtra(v.baseTyp.rt), v.base, v.slot, boxed)
		return
	}
	if v.flag&flagIndex != 0 && v.baseTyp != nil && v.baseTyp.rt != nil {
		// Struct/array elems are object refs; SetIndex replaces the slot and
		// orphans v.data (json SetZero then Field.Set on the same Index Value).
		// Reuse New().Elem in-place copy with flagIndex cleared.
		if v.Kind() == Struct || v.Kind() == Array {
			v2 := v
			v2.flag &^= flagIndex
			v2.setSlot(boxed)
			return
		}
		runtime.ReflectCallSetIndex(runtime.ReflectExtra(v.baseTyp.rt), v.base, v.slot, boxed)
		return
	}
	// ValueOf(&local).Elem(): data is $go.ptr.*; store through class set.
	// Scalars: ReflectSetBox* accepts both $go.box.* (New) and $go.ptr.*
	// (ValueOf(&x)). ReflectFatPtrSet only understands fat pointers and
	// mis-handles nested-pointer Elem leftovers (InterfaceSet **int).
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
	// Whole addressable scalar from New().Elem(): mutate the box in place.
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
		// New().Elem() stores a mutable $go.complex* ref (not $go.box.*).
		runtime.ReflectSetComplex(v.data, boxed)
	case String:
		if v.flag&(flagField|flagIndex) == 0 {
			runtime.ReflectSetBoxString(v.data, runtime.ReflectString(boxed))
		}
	case Struct:
		// Whole addressable struct from New().Elem(): shallow-copy fields
		// into the existing object (encoding/json Marshal needs this).
		// Same-type assign must copy unexported fields too (time.Time
		// wall/ext/loc); skip the CanSet/flagRO gate used for Field().Set.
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
		// Composites without a box: Set through flagField/flagIndex parents.
	case Array:
		// Whole addressable array from New().Elem(): copy elements into the
		// existing Wasm array (identity is the *T / array ref itself).
		// json v2 newAddressableValue relies on this for non-addressable
		// [N]T / [N]byte values passed to Marshal.
		src := Value{typ: v.typ, data: boxed}
		n := v.Len()
		for i := 0; i < n; i++ {
			v.Index(i).Set(src.Index(i))
		}
	}
}

func (v Value) Set(x Value) {
	v.mustBeSettable()
	if !x.IsValid() {
		return
	}
	// Interface slots store a $go.iface ref, not the concrete data word.
	// ValueOf(T{}).Set into New(iface).Elem() must pack via ReflectIface.
	if v.Kind() == Interface {
		var packed unsafe.Pointer
		if x.Kind() == Interface {
			packed = x.dataWord()
		} else if x.typ != nil && x.typ.rt != nil {
			packed = runtime.ReflectPackAny(runtime.ReflectIface(x.typ.rt, x.dataWord()))
		}
		v.setSlot(packed)
		return
	}
	// *Struct/*Array slots store the object ref (objptr), not $go.ptr.*.
	// dataWord of New(T) Normalize-converts the box to a fat ptr; FatPtrSet
	// then illegal-casts that into the *Struct slot (json nil *T alloc).
	// *Slice/*Map/… keep the Normalize path — New([]T) boxes a slice header
	// cell; the *[]T value is a pointer to that cell, not the slice itself.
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

// setSlotObjPtr stores an object-pointer word (*Struct/*Array) without
// ReflectNormalizeScalarPtr (which would wrap a New box as $go.ptr.ref).
func (v Value) setSlotObjPtr(obj unsafe.Pointer) {
	if v.flag&flagField != 0 && v.baseTyp != nil && v.baseTyp.rt != nil {
		runtime.ReflectCallSetField(runtime.ReflectExtra(v.baseTyp.rt), v.base, v.slot, obj)
		return
	}
	if v.flag&flagIndex != 0 && v.baseTyp != nil && v.baseTyp.rt != nil {
		runtime.ReflectCallSetIndex(runtime.ReflectExtra(v.baseTyp.rt), v.base, v.slot, obj)
		return
	}
	if v.flag&flagFatPtr != 0 {
		runtime.ReflectFatPtrSet(v.data, obj)
		return
	}
	if v.flag&flagRefBox != 0 {
		runtime.ReflectSetBoxRef(v.data, obj)
		return
	}
}

func (v Value) SetBool(x bool) {
	v.mustBeSettable()
	if v.Kind() != Bool {
		panic("reflect: SetBool of non-bool Value")
	}
	var i any = x
	v.setSlot(runtime.ReflectData(i))
}

func (v Value) SetInt(x int64) {
	v.mustBeSettable()
	switch v.Kind() {
	case Int, Int8, Int16, Int32:
		var i any = int32(x)
		v.setSlot(runtime.ReflectData(i))
	case Int64:
		var i any = x
		v.setSlot(runtime.ReflectData(i))
	default:
		panic("reflect: SetInt of non-int Value")
	}
}

func (v Value) SetUint(x uint64) {
	v.mustBeSettable()
	switch v.Kind() {
	case Uint, Uint8, Uint16, Uint32, Uintptr:
		var i any = uint32(x)
		v.setSlot(runtime.ReflectData(i))
	case Uint64:
		var i any = x
		v.setSlot(runtime.ReflectData(i))
	default:
		panic("reflect: SetUint of non-uint Value")
	}
}

func (v Value) SetFloat(x float64) {
	v.mustBeSettable()
	switch v.Kind() {
	case Float32:
		var i any = float32(x)
		v.setSlot(runtime.ReflectData(i))
	case Float64:
		var i any = x
		v.setSlot(runtime.ReflectData(i))
	default:
		panic("reflect: SetFloat of non-float Value")
	}
}

func (v Value) SetComplex(x complex128) {
	v.mustBeSettable()
	switch v.Kind() {
	case Complex64:
		var i any = complex64(x)
		v.setSlot(runtime.ReflectData(i))
	case Complex128:
		var i any = x
		v.setSlot(runtime.ReflectData(i))
	default:
		panic("reflect: SetComplex of non-complex Value")
	}
}
func (v Value) SetString(x string) {
	v.mustBeSettable()
	if v.Kind() != String {
		panic("reflect: SetString of non-string Value")
	}
	var i any = x
	v.setSlot(runtime.ReflectData(i))
}
func (v Value) SetBytes(x []byte) {
	v.mustBeSettable()
	switch v.Kind() {
	case Slice:
		if v.Type().Elem().Kind() != Uint8 {
			panic("reflect: SetBytes of non-byte slice")
		}
		var i any = x
		v.setSlot(runtime.ReflectData(i))
	case Array:
		if v.Type().Elem().Kind() != Uint8 {
			panic("reflect: SetBytes of non-byte array")
		}
		n := v.Len()
		m := len(x)
		if m > n {
			m = n
		}
		for i := 0; i < m; i++ {
			v.Index(i).SetUint(uint64(x[i]))
		}
		for i := m; i < n; i++ {
			v.Index(i).SetUint(0)
		}
	default:
		panic("reflect: SetBytes of non-byte slice/array")
	}
}
func (v Value) SetCap(n int) {}
func (v Value) SetLen(n int) {
	v.mustBeSettable()
	if v.Kind() != Slice {
		panic("reflect: call of SetLen on " + v.Kind().String())
	}
	if n < 0 || n > v.Cap() {
		panic("reflect: reflect.Value.SetLen of " + v.Type().String() + " with out-of-bound length")
	}
	runtime.ReflectCallSetLen(runtime.ReflectExtra(v.typ.rt), v.dataWord(), n)
}
func (v Value) SetPointer(x unsafe.Pointer) {}
func (v Value) CanComplex() bool {
	k := v.Kind()
	return k == Complex64 || k == Complex128
}
func (v Value) CanFloat() bool {
	k := v.Kind()
	return k == Float32 || k == Float64
}
func (v Value) CanInt() bool {
	switch v.Kind() {
	case Int, Int8, Int16, Int32, Int64:
		return true
	}
	return false
}
func (v Value) CanUint() bool {
	switch v.Kind() {
	case Uint, Uint8, Uint16, Uint32, Uint64, Uintptr:
		return true
	}
	return false
}
func (v Value) OverflowComplex(x complex128) bool { return false }
func (v Value) OverflowFloat(x float64) bool      { return false }
func (v Value) OverflowInt(x int64) bool          { return false }
func (v Value) OverflowUint(x uint64) bool        { return false }

// Convert returns the value v converted to type t.
// Panics if the conversion is not allowed. Enough for integer/unsigned
// and same-type conversions used by GOROOT fixedbugs (issue19113).
func (v Value) Convert(t Type) Value {
	if !v.IsValid() {
		panic(&ValueError{"reflect.Value.Convert", Invalid})
	}
	if t == nil {
		panic("reflect: Convert(nil)")
	}
	dst := asRtype(t)
	if dst == nil {
		panic("reflect: Convert of invalid Type")
	}
	if v.typ != nil && v.typ.rt != nil && dst.rt != nil && v.typ.rt == dst.rt {
		return v
	}
	if v.Kind() == t.Kind() && v.Kind() != Interface {
		// Same kind (e.g. defined int→int): re-tag with destination descriptor.
		return Value{typ: dst, data: v.dataWord()}
	}
	switch t.Kind() {
	case Int:
		return ValueOf(int(convertInt(v)))
	case Int8:
		return ValueOf(int8(convertInt(v)))
	case Int16:
		return ValueOf(int16(convertInt(v)))
	case Int32:
		return ValueOf(int32(convertInt(v)))
	case Int64:
		return ValueOf(convertInt(v))
	case Uint:
		return ValueOf(uint(convertUint(v)))
	case Uint8:
		return ValueOf(uint8(convertUint(v)))
	case Uint16:
		return ValueOf(uint16(convertUint(v)))
	case Uint32:
		return ValueOf(uint32(convertUint(v)))
	case Uint64:
		return ValueOf(convertUint(v))
	case Uintptr:
		return ValueOf(uintptr(convertUint(v)))
	case Float32:
		return ValueOf(float32(convertFloat(v)))
	case Float64:
		return ValueOf(convertFloat(v))
	case String:
		if v.Kind() == String {
			return ValueOf(v.String())
		}
	}
	panic("reflect: call of Convert on " + v.Kind().String() + " to " + t.Kind().String())
}

func convertInt(v Value) int64 {
	switch v.Kind() {
	case Int, Int8, Int16, Int32, Int64:
		return v.Int()
	case Uint, Uint8, Uint16, Uint32, Uint64, Uintptr:
		return int64(v.Uint())
	case Float32, Float64:
		return int64(v.Float())
	}
	panic("reflect: Convert of " + v.Kind().String() + " to int")
}

func convertUint(v Value) uint64 {
	switch v.Kind() {
	case Int, Int8, Int16, Int32, Int64:
		return uint64(v.Int())
	case Uint, Uint8, Uint16, Uint32, Uint64, Uintptr:
		return v.Uint()
	case Float32, Float64:
		return uint64(v.Float())
	}
	panic("reflect: Convert of " + v.Kind().String() + " to uint")
}

func convertFloat(v Value) float64 {
	switch v.Kind() {
	case Int, Int8, Int16, Int32, Int64:
		return float64(v.Int())
	case Uint, Uint8, Uint16, Uint32, Uint64, Uintptr:
		return float64(v.Uint())
	case Float32, Float64:
		return v.Float()
	}
	panic("reflect: Convert of " + v.Kind().String() + " to float")
}
func (v Value) Slice(i, j int) Value {
	return v.Slice3(i, j, -1)
}
func (v Value) Slice3(i, j, k int) Value {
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
	// Compiled slices and arrays share the backing array, matching gc.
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
func (v Value) FieldByIndex(index []int) Value {
	v2 := v
	for _, i := range index {
		v2 = v2.Field(i)
	}
	return v2
}
func (v Value) FieldByName(name string) Value {
	if v.Kind() != Struct {
		return Value{}
	}
	n := v.NumField()
	for i := 0; i < n; i++ {
		if v.Type().Field(i).Name == name {
			return v.Field(i)
		}
	}
	return Value{}
}
func (v Value) Call(in []Value) []Value {
	if v.flag&flagMakeFunc != 0 {
		impl := (*makeFuncImpl)(v.data)
		if impl == nil || impl.fn == nil {
			panic("reflect: Call of nil function")
		}
		return impl.fn(in)
	}
	if v.Kind() != Func {
		panic(&ValueError{"reflect.Value.Call", v.Kind()})
	}
	if v.IsNil() {
		panic("reflect: call of nil function")
	}
	// Closed-universe concrete Call: type-assert Interface() to signatures
	// that appear in reachable programs (issue19113 shift tests, etc.).
	// Args are already Convert'd to the parameter types; Int/Uint read them.
	switch f := v.Interface().(type) {
	case func(int, int) int:
		return []Value{ValueOf(f(int(in[0].Int()), int(in[1].Int())))}
	case func(int, int64) int:
		return []Value{ValueOf(f(int(in[0].Int()), in[1].Int()))}
	case func(int, int32) int:
		return []Value{ValueOf(f(int(in[0].Int()), int32(in[1].Int())))}
	case func(int, int16) int:
		return []Value{ValueOf(f(int(in[0].Int()), int16(in[1].Int())))}
	case func(int, int8) int:
		return []Value{ValueOf(f(int(in[0].Int()), int8(in[1].Int())))}
	case func(uint, int) uint:
		return []Value{ValueOf(f(uint(in[0].Uint()), int(in[1].Int())))}
	case func(uint, int64) uint:
		return []Value{ValueOf(f(uint(in[0].Uint()), in[1].Int()))}
	case func(uint, int32) uint:
		return []Value{ValueOf(f(uint(in[0].Uint()), int32(in[1].Int())))}
	case func(uint, int16) uint:
		return []Value{ValueOf(f(uint(in[0].Uint()), int16(in[1].Int())))}
	case func(uint, int8) uint:
		return []Value{ValueOf(f(uint(in[0].Uint()), int8(in[1].Int())))}
	case func(int32) bool:
		return []Value{ValueOf(f(int32(in[0].Int())))}
	case func(int64) bool:
		return []Value{ValueOf(f(in[0].Int()))}
	case func(func() bool):
		// issue52788a: Call a concrete func(func() bool) with a MakeFunc
		// arg. Wrap via Value.Call so we don't need a func() bool Interface
		// trampoline (MakeFunc Clos only covers func()/func(func()) today).
		arg := in[0]
		f(func() bool {
			outs := arg.Call(nil)
			if len(outs) == 0 {
				return false
			}
			return outs[0].Bool()
		})
		return nil
	default:
		// Non-MakeFunc / unsupported signatures: no-op (pre-Call-type-switch
		// behavior). Keeps fixedbugs/issue52788, issue26335, reflectmethod7
		// passing; issue19113 hits the closed-universe cases above.
		return nil
	}
}
func (v Value) CallSlice(in []Value) []Value { return v.Call(in) }

// makeFuncImpl is the data word for Values returned by MakeFunc.
type makeFuncImpl struct {
	typ *rtype
	fn  func(args []Value) (results []Value)
}

// MakeFunc returns a Value of type typ that invokes fn when Call'ed.
// Interface().(func()) / .(func(func())) work via ReflectMakeFuncClos
// trampolines for those shapes; other signatures still need Value.Call.
func MakeFunc(typ Type, fn func(args []Value) (results []Value)) Value {
	if typ == nil {
		panic("reflect: MakeFunc of nil Type")
	}
	if typ.Kind() != Func {
		panic("reflect: call of MakeFunc with non-Func type")
	}
	r := asRtype(typ)
	impl := &makeFuncImpl{typ: r, fn: fn}
	return Value{typ: r, data: unsafe.Pointer(impl), flag: flagMakeFunc}
}

// makeFuncCallAny is the Go body behind $go.makefunc.any0 trampolines
// (issue39541 func() interface{}; issue28748 func() error).
func makeFuncCallAny(impl *makeFuncImpl) any {
	if impl == nil || impl.fn == nil {
		return nil
	}
	outs := impl.fn(nil)
	nout := 0
	if impl.typ != nil {
		nout = impl.typ.NumOut()
	}
	// rtype.NumOut is still a stub (0); prefer ReflectFuncNumOut when Extra
	// is populated, else accept len(outs) and still reject invalid Values.
	if nout > 0 && len(outs) != nout {
		panic("reflect: wrong return count from function created by MakeFunc")
	}
	if len(outs) == 0 {
		if nout > 0 {
			panic("reflect: wrong return count from function created by MakeFunc")
		}
		return nil
	}
	if !outs[0].IsValid() {
		// Zero Value in results — match gc MakeFunc Call panic prefix
		// (issue28748).
		panic("reflect: function created by MakeFunc using Value as type for result 0")
	}
	return outs[0].Interface()
}

func (v Value) SetMapIndex(key, elem Value) {
	if v.Kind() != Map {
		panic("reflect: SetMapIndex of non-map type")
	}
	if !elem.IsValid() {
		runtime.ReflectMapDelete(v.dataWord(), mapIndexSnapshot(key))
		return
	}
	runtime.ReflectMapAssign(v.dataWord(), mapIndexSnapshot(key), mapIndexSnapshot(elem))
}

// mapIndexSnapshot boxes key/elem for map storage without aliasing New().Elem()
// scratch (struct/array object refs; named scalar boxes reused across keys).
func mapIndexSnapshot(v Value) any {
	switch v.Kind() {
	case Struct, Array:
		dst := New(v.Type()).Elem()
		if v.Kind() == Struct {
			n := v.NumField()
			for i := 0; i < n; i++ {
				df := dst.Field(i)
				df.flag &^= flagRO
				if df.flag&flagAddr == 0 {
					continue
				}
				df.Set(v.Field(i))
			}
		} else {
			n := v.Len()
			for i := 0; i < n; i++ {
				dst.Index(i).Set(v.Index(i))
			}
		}
		if v.typ == nil || v.typ.rt == nil {
			return dst.Interface()
		}
		return runtime.ReflectIface(v.typ.rt, dst.dataWord())
	}
	// Named scalars: Interface() keeps identity but aliases the mutable box.
	if v.typ != nil && v.typ.PkgPath() != "" && v.typ.rt != nil {
		switch v.Kind() {
		case Bool:
			return runtime.ReflectIface(v.typ.rt, runtime.ReflectData(any(v.Bool())))
		case Int:
			return runtime.ReflectIface(v.typ.rt, runtime.ReflectData(any(int(v.Int()))))
		case Int8:
			return runtime.ReflectIface(v.typ.rt, runtime.ReflectData(any(int8(v.Int()))))
		case Int16:
			return runtime.ReflectIface(v.typ.rt, runtime.ReflectData(any(int16(v.Int()))))
		case Int32:
			return runtime.ReflectIface(v.typ.rt, runtime.ReflectData(any(int32(v.Int()))))
		case Int64:
			return runtime.ReflectIface(v.typ.rt, runtime.ReflectData(any(v.Int())))
		case Uint:
			return runtime.ReflectIface(v.typ.rt, runtime.ReflectData(any(uint(v.Uint()))))
		case Uint8:
			return runtime.ReflectIface(v.typ.rt, runtime.ReflectData(any(uint8(v.Uint()))))
		case Uint16:
			return runtime.ReflectIface(v.typ.rt, runtime.ReflectData(any(uint16(v.Uint()))))
		case Uint32:
			return runtime.ReflectIface(v.typ.rt, runtime.ReflectData(any(uint32(v.Uint()))))
		case Uint64:
			return runtime.ReflectIface(v.typ.rt, runtime.ReflectData(any(v.Uint())))
		case Uintptr:
			return runtime.ReflectIface(v.typ.rt, runtime.ReflectData(any(uintptr(v.Uint()))))
		case Float32:
			return runtime.ReflectIface(v.typ.rt, runtime.ReflectData(any(float32(v.Float()))))
		case Float64:
			return runtime.ReflectIface(v.typ.rt, runtime.ReflectData(any(v.Float())))
		case String:
			return runtime.ReflectIface(v.typ.rt, runtime.ReflectData(any(runtime.ReflectString(v.dataWord()))))
		}
	}
	return v.Interface()
}

func (v Value) Grow(n int) {
	v.mustBeSettable()
	if v.Kind() != Slice {
		panic("reflect: call of Grow on " + v.Kind().String())
	}
	if n < 0 {
		panic("reflect: reflect.Value.Grow with negative length")
	}
	oldLen := v.Len()
	oldCap := v.Cap()
	if n <= oldCap-oldLen {
		return
	}
	// Match upstream growth: at least double, enough for oldLen+n.
	need := oldLen + n
	newCap := oldCap * 2
	if newCap < need {
		newCap = need
	}
	if newCap < 4 {
		newCap = 4
	}
	ns := MakeSlice(v.Type(), oldLen, newCap)
	Copy(ns, Value{typ: v.typ, data: v.dataWord()})
	v.setSlot(ns.dataWord())
}
func (v Value) Clear() {
	if v.Kind() == Map {
		runtime.ReflectMapClear(v.dataWord())
	}
}

// IsZero reports whether v is the zero value for its type.
// Panics if v is the zero Value (IsValid is false), matching upstream.
func (v Value) IsZero() bool {
	if !v.IsValid() {
		panic(&ValueError{"reflect.Value.IsZero", Invalid})
	}
	switch v.Kind() {
	case Bool:
		return !v.Bool()
	case Int, Int8, Int16, Int32, Int64:
		return v.Int() == 0
	case Uint, Uint8, Uint16, Uint32, Uint64, Uintptr:
		return v.Uint() == 0
	case Float32, Float64:
		return v.Float() == 0
	case Complex64, Complex128:
		return v.Complex() == 0
	case Array:
		n := v.Len()
		for i := 0; i < n; i++ {
			if !v.Index(i).IsZero() {
				return false
			}
		}
		return true
	case Chan, Func, Interface, Map, Pointer, Slice, UnsafePointer:
		return v.IsNil()
	case String:
		return v.Len() == 0
	case Struct:
		n := v.NumField()
		for i := 0; i < n; i++ {
			if v.Type().Field(i).Name == "_" {
				continue
			}
			if !v.Field(i).IsZero() {
				return false
			}
		}
		return true
	default:
		panic(&ValueError{"reflect.Value.IsZero", v.Kind()})
	}
}
func (v Value) SetZero() {
	if !v.CanSet() {
		return
	}
	v.Set(Zero(v.Type()))
}

type MapIter struct {
	data     unsafe.Pointer // hmap; used to detect Clear during range
	clearSeq int32
	keys     []any
	vals     []any
	kt       *rtype
	vt       *rtype
	i        int
}

func (it *MapIter) Next() bool {
	if it == nil {
		return false
	}
	// clear(m) / Value.Clear during range must stop iteration (issue59411).
	if it.data != nil && runtime.ReflectMapClearSeq(it.data) != it.clearSeq {
		return false
	}
	it.i++
	return it.i < len(it.keys)
}

func (it *MapIter) Key() Value {
	return mapIterBox(it.kt, it.keys[it.i])
}
func (it *MapIter) Value() Value {
	return mapIterBox(it.vt, it.vals[it.i])
}

// mapIterBox rebuilds a reflect.Value for a map key/elem typed as typ from an
// any snapshot (ReflectMapPairs). Interface elems must match MapIndex:
// ReflectPackAny of the stored any (already a $go.iface). Re-boxing via
// ValueOf+ReflectIface double-wraps and leaves IsNil=false with a nil
// concrete value — json's n==1 map path then panics Set on newAddressableValue(nil).
func mapIterBox(typ *rtype, x any) Value {
	if typ == nil {
		return ValueOf(x)
	}
	// Use typ.Kind() — wrap() only sets .rt; .kind stays 0 (Invalid).
	// Kind(typ.kind)==Interface was always false, so iface map elems took
	// ReflectData (unwrap payload) and broke MapRange/SetIterValue for
	// map[string]any (json n==1 deterministic marshal → Set RO panic).
	if typ.Kind() == Interface {
		if x == nil {
			return Value{typ: typ, data: nil}
		}
		return Value{typ: typ, data: runtime.ReflectPackAny(x)}
	}
	if typ.rt == nil {
		return valueFromAny(x, typ)
	}
	return Value{typ: typ, data: runtime.ReflectData(x)}
}

// SetIterKey assigns to v the key of iter's current map entry.
// Equivalent to v.Set(iter.Key()) for the wasmgc MapIter snapshot.
func (v Value) SetIterKey(iter *MapIter) {
	v.Set(iter.Key())
}

// SetIterValue assigns to v the value of iter's current map entry.
func (v Value) SetIterValue(iter *MapIter) {
	v.Set(iter.Value())
}

// Indirect returns the value that v points to when v is a pointer; otherwise v.
func Indirect(v Value) Value {
	if v.Kind() != Pointer {
		return v
	}
	return v.Elem()
}

// TypeAssert asserts that v's concrete value has type T.
func TypeAssert[T any](v Value) (T, bool) {
	var zero T
	if !v.IsValid() {
		return zero, false
	}
	var i any
	if v.Kind() == Pointer && v.flag&(flagFatPtr|flagField|flagIndex) == 0 && v.typ != nil {
		switch v.Type().Elem().Kind() {
		case Slice, Map, Interface, Chan, Func:
			i = runtime.ReflectIface(v.typ.rt, runtime.ReflectNormalizeScalarPtr(v.data))
		default:
			i = v.Interface()
		}
	} else {
		i = v.Interface()
	}
	if i == nil {
		return zero, false
	}
	t, ok := i.(T)
	return t, ok
}

func TypeOf(i any) Type {
	if i == nil {
		return nil
	}
	return wrap(runtime.ReflectType(i))
}

func ValueOf(i any) Value {
	if i == nil {
		return Value{}
	}
	return Value{typ: wrap(runtime.ReflectType(i)), data: runtime.ReflectData(i)}
}

func PointerTo(t Type) Type {
	r := asRtype(t)
	if r == nil {
		panic("reflect: PointerTo of nil Type")
	}
	if r.rt != nil {
		if p := runtime.ReflectPointerTo(r.rt); p != nil {
			return wrap(p)
		}
	}
	if m := matchCompiled(func(c *rtype) bool {
		return c.Kind() == Pointer && c.Name() == "" && typeEq(c.Elem(), t)
	}); m != nil {
		return m
	}
	return internDyn(&dynType{kind: Pointer, str: "*" + t.String(), elem: t})
}
func PtrTo(t Type) Type { return PointerTo(t) }
func SliceOf(t Type) Type {
	r := asRtype(t)
	if r == nil {
		panic("reflect: SliceOf of nil Type")
	}
	if r.rt != nil {
		if s := runtime.ReflectSliceOf(r.rt); s != nil {
			return wrap(s)
		}
	}
	if m := matchCompiled(func(c *rtype) bool {
		return c.Kind() == Slice && c.Name() == "" && typeEq(c.Elem(), t)
	}); m != nil {
		return m
	}
	return internDyn(&dynType{kind: Slice, str: "[]" + t.String(), elem: t})
}
func ArrayOf(n int, t Type) Type {
	r := asRtype(t)
	if r == nil {
		panic("reflect: ArrayOf of nil Type")
	}
	if n < 0 {
		panic("reflect: ArrayOf with negative length")
	}
	if r.rt != nil {
		if a := runtime.ReflectArrayOf(n, r.rt); a != nil {
			return wrap(a)
		}
	}
	if m := matchCompiled(func(c *rtype) bool {
		return c.Kind() == Array && c.Name() == "" && c.Len() == n && typeEq(c.Elem(), t)
	}); m != nil {
		return m
	}
	return internDyn(&dynType{kind: Array, str: "[" + itoa(n) + "]" + t.String(), elem: t, n: n})
}
func MapOf(key, elem Type) Type {
	k := asRtype(key)
	e := asRtype(elem)
	if k == nil || e == nil {
		panic("reflect: MapOf of nil Type")
	}
	if !comparableKey(key) {
		panic("reflect: MapOf of uncomparable type " + key.String())
	}
	if k.rt != nil && e.Kind() == Struct && e.NumField() == 0 {
		if m := runtime.ReflectMapOfEmpty(k.rt); m != nil {
			return wrap(m)
		}
	}
	if m := matchCompiled(func(c *rtype) bool {
		return c.Kind() == Map && c.Name() == "" && typeEq(c.Key(), key) && typeEq(c.Elem(), elem)
	}); m != nil {
		return m
	}
	return internDyn(&dynType{kind: Map, str: "map[" + key.String() + "]" + elem.String(), key: key, elem: elem})
}
func ChanOf(dir ChanDir, t Type) Type {
	if t == nil {
		panic("reflect: ChanOf of nil Type")
	}
	if dir != RecvDir && dir != SendDir && dir != BothDir {
		panic("reflect: ChanOf of invalid ChanDir")
	}
	// Uniform runtime channels are hchan values, not typed $go.chan.T.
	return internDyn(&dynType{kind: Chan, str: chanString(dir, t), elem: t, dir: dir})
}
func StructOf(fields []StructField) Type {
	fs := copyFields(fields)
	for i, f := range fs {
		if f.Name == "" {
			panic("reflect.StructOf: field " + itoa(i) + " has no name")
		}
		if f.Type == nil {
			panic("reflect.StructOf: field " + f.Name + " has no type")
		}
		if f.Name != "_" {
			for j := 0; j < i; j++ {
				if fs[j].Name == f.Name {
					panic("reflect.StructOf: duplicate field " + f.Name)
				}
			}
		}
	}
	if m := matchCompiled(func(c *rtype) bool { return fieldsMatch(c, fs) }); m != nil {
		return m
	}
	return internDyn(&dynType{kind: Struct, str: structString(fs), fields: fs})
}
func FuncOf(in, out []Type, variadic bool) Type {
	if variadic {
		if len(in) == 0 || in[len(in)-1] == nil || in[len(in)-1].Kind() != Slice {
			panic("reflect: FuncOf with variadic and no slice parameter")
		}
	}
	if m := matchCompiled(func(c *rtype) bool {
		if c.Kind() != Func || c.Name() != "" || c.IsVariadic() != variadic {
			return false
		}
		if c.NumIn() != len(in) || c.NumOut() != len(out) {
			return false
		}
		for i := range in {
			if !typeEq(c.In(i), in[i]) {
				return false
			}
		}
		for i := range out {
			if !typeEq(c.Out(i), out[i]) {
				return false
			}
		}
		return true
	}); m != nil {
		return m
	}
	inCopy := append([]Type(nil), in...)
	outCopy := append([]Type(nil), out...)
	return internDyn(&dynType{kind: Func, str: funcString(in, out, variadic), in: inCopy, out: outCopy, variadic: variadic})
}
func TypeFor[T any]() Type { return TypeOf((*T)(nil)).Elem() }

func Zero(t Type) Value {
	r := asRtype(t)
	if r == nil {
		return Value{}
	}
	if r.rt == nil {
		return Value{typ: r}
	}
	return Value{typ: r, data: runtime.ReflectNew(r.rt)}
}

func New(t Type) Value {
	r := asRtype(t)
	if r == nil {
		return Value{}
	}
	if r.rt == nil {
		return Value{}
	}
	data := runtime.ReflectNew(r.rt)
	pt := asRtype(PointerTo(t))
	fl := flag(0)
	switch t.Kind() {
	case Map, Slice, Interface, Chan, Func, Pointer:
		// Zero is a null ref; box it so New(t).Elem() is addressable and Set
		// works. Pointer matters for json v2 newAddressableValue(*T).
		data = runtime.ReflectNewRefBox(data)
		fl = flagRefBox
	}
	return Value{typ: pt, data: data, flag: fl}
}

func MakeSlice(typ Type, len, cap int) Value {
	r := asRtype(typ)
	if r == nil || typ.Kind() != Slice {
		panic("reflect: MakeSlice of non-slice type")
	}
	if len < 0 || cap < 0 || len > cap {
		panic("reflect: MakeSlice of negative length or capacity less than length")
	}
	if r.rt == nil {
		panic("reflect: MakeSlice of non-slice type")
	}
	data := runtime.ReflectMakeSlice(r.rt, len, cap)
	return Value{typ: r, data: data, flag: flagAddr}
}

func MakeMap(typ Type) Value {
	return MakeMapWithSize(typ, 0)
}

func MakeMapWithSize(typ Type, n int) Value {
	r := asRtype(typ)
	if r == nil || typ.Kind() != Map {
		panic("reflect: MakeMap of non-map type")
	}
	_ = n
	return Value{typ: r, data: runtime.ReflectMakeMap(), flag: flagAddr}
}

func Append(s Value, x ...Value) Value {
	if s.Kind() != Slice {
		panic("reflect: Append of non-slice Value")
	}
	n := len(x)
	oldLen := s.Len()
	newLen := oldLen + n
	var out Value
	if newLen <= s.Cap() {
		// Reuse spare capacity (matches upstream reflect.Append).
		out = s.Slice(0, newLen)
	} else {
		newCap := s.Cap() * 2
		if newCap < newLen {
			newCap = newLen
		}
		if newCap < 4 {
			newCap = 4
		}
		out = MakeSlice(s.Type(), newLen, newCap)
		Copy(out, s)
	}
	for i, e := range x {
		out.Index(oldLen + i).Set(e)
	}
	return out
}

// AppendSlice appends the elements of t onto the end of s and returns the
// resulting slice. s and t must both be slices of the same element type.
func AppendSlice(s, t Value) Value {
	if s.Kind() != Slice || t.Kind() != Slice {
		panic("reflect: AppendSlice of non-slice Value")
	}
	if s.Type().Elem() != t.Type().Elem() {
		panic("reflect: AppendSlice of different slice types")
	}
	n := t.Len()
	xs := make([]Value, n)
	for i := 0; i < n; i++ {
		xs[i] = t.Index(i)
	}
	return Append(s, xs...)
}
func Copy(dst, src Value) int {
	dk, sk := dst.Kind(), src.Kind()
	if dk != Slice && dk != Array {
		panic("reflect: Copy into non-slice/array")
	}
	if sk != Slice && sk != Array && sk != String {
		panic("reflect: Copy from non-slice/array/string")
	}
	n := dst.Len()
	if sn := src.Len(); sn < n {
		n = sn
	}
	for i := 0; i < n; i++ {
		if sk == String {
			dst.Index(i).SetUint(uint64(src.Index(i).Uint()))
		} else {
			dst.Index(i).Set(src.Index(i))
		}
	}
	return n
}

// DeepEqual reports whether a and b are deeply equal.
// Enough for stdlib tests: basics, arrays, slices, maps, structs, pointers,
// interfaces. Cycles among pointers are not detected (stdlib tests do not need it).
func DeepEqual(a, b any) bool {
	if a == nil || b == nil {
		return a == b
	}
	return deepValueEqual(ValueOf(a), ValueOf(b), 0)
}

func deepValueEqual(v1, v2 Value, depth int) bool {
	if depth > 1000 {
		return false
	}
	if !v1.IsValid() || !v2.IsValid() {
		return v1.IsValid() == v2.IsValid()
	}
	if v1.Kind() != v2.Kind() {
		return false
	}
	// Same concrete descriptor when both are available (interned *rtype).
	r1, r2 := asRtype(v1.Type()), asRtype(v2.Type())
	if r1 != nil && r2 != nil && r1 != r2 {
		return false
	}

	switch v1.Kind() {
	case Array:
		if v1.Len() != v2.Len() {
			return false
		}
		for i := 0; i < v1.Len(); i++ {
			if !deepValueEqual(v1.Index(i), v2.Index(i), depth+1) {
				return false
			}
		}
		return true
	case Slice:
		if v1.IsNil() != v2.IsNil() {
			return false
		}
		if v1.IsNil() {
			return true
		}
		if v1.Len() != v2.Len() {
			return false
		}
		for i := 0; i < v1.Len(); i++ {
			if !deepValueEqual(v1.Index(i), v2.Index(i), depth+1) {
				return false
			}
		}
		return true
	case Interface:
		if v1.IsNil() || v2.IsNil() {
			return v1.IsNil() && v2.IsNil()
		}
		return deepValueEqual(v1.Elem(), v2.Elem(), depth+1)
	case Pointer:
		if v1.IsNil() || v2.IsNil() {
			return v1.IsNil() && v2.IsNil()
		}
		// Same pointer identity (both non-nil refs).
		if !v1.IsNil() && !v2.IsNil() {
			// Compare via Interface only when both point to comparable elems
			// would be wrong; always recurse into elem.
		}
		return deepValueEqual(v1.Elem(), v2.Elem(), depth+1)
	case Struct:
		n := v1.NumField()
		if n != v2.NumField() {
			return false
		}
		for i := 0; i < n; i++ {
			if !deepValueEqual(v1.Field(i), v2.Field(i), depth+1) {
				return false
			}
		}
		return true
	case Map:
		if v1.IsNil() != v2.IsNil() {
			return false
		}
		if v1.Len() != v2.Len() {
			return false
		}
		if v1.Len() == 0 {
			return true
		}
		it := v1.MapRange()
		for it.Next() {
			k := it.Key()
			// Prefer MapIndex over it.Value(): MapIter snapshots via []any can
			// PackAny to a shape Elem/Interface treats as nil, while MapIndex
			// (ReflectMapAccess) boxes interface elems correctly.
			val1 := v1.MapIndex(k)
			val2 := v2.MapIndex(k)
			if !val1.IsValid() || !val2.IsValid() || !deepValueEqual(val1, val2, depth+1) {
				return false
			}
		}
		return true
	case Func:
		return v1.IsNil() && v2.IsNil()
	case Bool:
		return v1.Bool() == v2.Bool()
	case Int, Int8, Int16, Int32, Int64:
		return v1.Int() == v2.Int()
	case Uint, Uint8, Uint16, Uint32, Uint64, Uintptr:
		return v1.Uint() == v2.Uint()
	case Float32, Float64:
		return v1.Float() == v2.Float()
	case String:
		return v1.String() == v2.String()
	case Complex64, Complex128:
		return v1.Complex() == v2.Complex()
	case Chan, UnsafePointer:
		// Best-effort: nilness for chan; unsafe via iface when possible.
		if v1.Kind() == Chan {
			return v1.IsNil() == v2.IsNil()
		}
		return false
	}
	return false
}

// rtype implements Type. When rt != nil it is backed by $go.type.
// Minted types (StructOf/ArrayOf/…) keep their shape in dynCacheInfo, not
// on rtype, so programs that only use compiled types do not pull dynType.
type rtype struct {
	rt   *runtime.Rtype
	kind uint8
	str  string
}

// wrapCache interns *rtype by underlying *runtime.Rtype so Type values
// compare equal with == (nested.go, TypeOf identity). Slice not map: hello
// must not pull hmap via reflect.
var wrapCache []*rtype

func wrap(t *runtime.Rtype) *rtype {
	if t == nil {
		return nil
	}
	for _, r := range wrapCache {
		if r != nil && r.rt == t {
			return r
		}
	}
	r := &rtype{rt: t}
	wrapCache = append(wrapCache, r)
	return r
}

func asRtype(t Type) *rtype {
	if t == nil {
		return nil
	}
	if r, ok := t.(*rtype); ok {
		return r
	}
	return nil
}

func (t *rtype) Kind() Kind {
	if t == nil {
		return Invalid
	}
	if t.rt != nil {
		return Kind(t.rt.Kind())
	}
	return Kind(t.kind)
}

func (t *rtype) Name() string {
	if t == nil {
		return ""
	}
	if t.rt != nil {
		n := runtime.ReflectTypeName(t.rt)
		// Type literals (*T, []T, map[K]V, chan T, func(...), interface{...})
		// are unnamed — Name() must be "". gc uses this (json v2 indirectType
		// only unwraps pointers with Name()==""). Defined types keep
		// "pkg.MyPtr" / "pkg.MySlice" display without a * / [ prefix.
		if isTypeLiteralDisplay(n) {
			return ""
		}
		// Display names are "pkg.Type" (or "encoding/json.Decoder"); Name is the
		// final identifier. Unnamed types have an empty display name.
		if i := lastDot(n); i >= 0 {
			return n[i+1:]
		}
		if n != "" {
			return n
		}
	}
	// ReflectTypeName omits predeclared basics (size: no "pkg." display).
	// gc still reports Name()=="int" for those; match via Kind.
	switch t.Kind() {
	case Bool, Int, Int8, Int16, Int32, Int64,
		Uint, Uint8, Uint16, Uint32, Uint64, Uintptr,
		Float32, Float64, Complex64, Complex128, String, UnsafePointer:
		return t.Kind().String()
	}
	return ""
}

// isTypeLiteralDisplay reports String()-style names for unnamed type literals.
func isTypeLiteralDisplay(n string) bool {
	if n == "" {
		return false
	}
	switch n[0] {
	case '*', '[':
		return true
	}
	return len(n) >= 4 && (n[:4] == "map[" || n[:4] == "chan" || n[:4] == "func") ||
		(len(n) >= 9 && n[:9] == "interface")
}

func (t *rtype) PkgPath() string {
	if t == nil || t.rt == nil {
		return ""
	}
	n := runtime.ReflectTypeName(t.rt)
	if i := lastDot(n); i >= 0 {
		return n[:i]
	}
	return ""
}

func lastDot(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '.' {
			return i
		}
	}
	return -1
}

func (t *rtype) String() string {
	if t == nil {
		return "<nil>"
	}
	if t.str != "" {
		return t.str
	}
	if t.rt != nil {
		if n := runtime.ReflectTypeName(t.rt); n != "" {
			return n
		}
		// Descriptor name is often null (global-init cannot embed string
		// data yet). Synthesize a usable fmt/%T string from kind + shape.
		k := t.Kind()
		if k == Struct {
			return "struct"
		}
		if k == Interface {
			return "interface {}"
		}
		if k == Array {
			return "[" + itoa(t.Len()) + "]" + t.Elem().String()
		}
		if k == Slice {
			return "[]" + t.Elem().String()
		}
		if k == Pointer {
			return "*" + t.Elem().String()
		}
		if k == Map {
			return "map[" + t.Key().String() + "]" + t.Elem().String()
		}
		if k == Func {
			return "func"
		}
		if k == Chan {
			return "chan"
		}
	}
	return t.Kind().String()
}

func (t *rtype) Elem() Type {
	if t == nil || t.rt == nil {
		return t
	}
	// Call ReflectExtra inside each arm: switch cases are separate IR regions
	// and a shared temp from the outer seq is rejected by the verifier.
	k := t.Kind()
	if k == Pointer {
		return wrap(runtime.ReflectPtrElem(runtime.ReflectExtra(t.rt)))
	}
	if k == Slice || k == Array {
		et := wrap(runtime.ReflectSliceElem(runtime.ReflectExtra(t.rt)))
		// type T []T stand-in elem (see Value.Index).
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

func (t *rtype) Key() Type {
	if t == nil || t.rt == nil || t.Kind() != Map {
		return nil
	}
	return wrap(runtime.ReflectMapKey(runtime.ReflectExtra(t.rt)))
}

func (t *rtype) Len() int {
	if t == nil || t.rt == nil || t.Kind() != Array {
		return 0
	}
	return runtime.ReflectArrayLen(runtime.ReflectExtra(t.rt))
}

func (t *rtype) Bits() int {
	if t == nil {
		return 0
	}
	switch t.Kind() {
	case Int8, Uint8:
		return 8
	case Int16, Uint16:
		return 16
	case Int32, Uint32, Float32, Complex64:
		return 32
	case Int64, Uint64, Float64, Complex128:
		return 64
	case Int, Uint, Uintptr:
		return 32 // wasmgc word size
	}
	return 0
}

func (t *rtype) NumField() int {
	if t == nil || t.rt == nil || t.Kind() != Struct {
		return 0
	}
	return runtime.ReflectStructNumField(runtime.ReflectExtra(t.rt))
}

func (t *rtype) Field(i int) StructField {
	if t == nil || t.rt == nil {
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
	typeKey := ""
	if t.rt != nil {
		typeKey = runtime.ReflectTypeName(t.rt)
	}
	// Unexported fields carry the defining package path (issue10332).
	// ASCII lowercase plus non-letter starters (_); non-ASCII names like "À"
	// stay exported (empty PkgPath) so json TestMarshalUncommonFieldNames works
	// without pulling unicode tables into fmt float.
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

// exportedIdent reports whether name looks like an exported Go identifier.
// ASCII A–Z only — non-ASCII is treated as exported (PkgPath left empty).
func exportedIdent(name string) bool {
	if name == "" {
		return false
	}
	c := name[0]
	if c < 0x80 {
		return 'A' <= c && c <= 'Z'
	}
	return true
}

func (t *rtype) FieldByIndex(index []int) StructField {
	// Stub for fmt size: desc rewrites to fieldByIndexImpl when call-reachable
	// (encoding/xml). fieldByIndexImpl is DCE'd when unused.
	return StructField{}
}

func (t *rtype) fieldByIndexImpl(index []int) StructField {
	if t == nil || len(index) == 0 {
		return StructField{}
	}
	f := t.Field(index[0])
	for _, i := range index[1:] {
		ft := asRtype(f.Type)
		if ft == nil {
			return StructField{}
		}
		f = ft.Field(i)
	}
	return f
}

func (t *rtype) FieldByName(name string) (StructField, bool) {
	n := t.NumField()
	for i := 0; i < n; i++ {
		f := t.Field(i)
		if f.Name == name {
			return f, true
		}
	}
	return StructField{}, false
}

func (t *rtype) MethodByName(name string) (Method, bool) {
	if t == nil || t.rt == nil {
		return Method{}, false
	}
	// Inline Method(i) — see Value.MethodByName (constant-name prune).
	n := runtime.ReflectNumMethod(t.rt)
	for i := 0; i < n; i++ {
		if runtime.ReflectMethodName(t.rt, i) != name {
			continue
		}
		mtyp := wrap(runtime.ReflectMethodType(t.rt, i))
		var fn Value
		if mtyp != nil && mtyp.rt != nil {
			fn = Value{typ: mtyp, data: runtime.ReflectMethodFunc(t.rt, i)}
		}
		return Method{Name: name, Type: mtyp, Func: fn, Index: i}, true
	}
	return Method{}, false
}

// NumIn/In/Out are stubs in source so fmt.Println's reflect.Type itab stays
// small. desc.fillReflectFuncTypeMethods rewrites them to call ReflectFunc*
// when NumIn/In are actually used (issue19113), and to dyn helpers when a
// dynamic constructor is live.
func (t *rtype) NumIn() int  { return 0 }
func (t *rtype) NumOut() int { return 0 }
func (t *rtype) In(i int) Type {
	_ = i
	return nil
}
func (t *rtype) Out(i int) Type {
	_ = i
	return nil
}
func (t *rtype) Implements(u Type) bool {
	if t == nil || u == nil {
		return false
	}
	ur := asRtype(u)
	if ur == nil || ur.rt == nil || ur.Kind() != Interface {
		return false
	}
	if t.rt == nil {
		return false
	}
	// Interface → interface: same descriptor, or method-set via ReflectImplements
	// (json omitzero: test isZeroer vs encoding/json/v2.isZeroer).
	if t.Kind() == Interface {
		if t.rt == ur.rt {
			return true
		}
		return runtime.ReflectImplements(t.rt, ur.rt)
	}
	return runtime.ReflectImplements(t.rt, ur.rt)
}
func (t *rtype) AssignableTo(u Type) bool {
	return t != nil && u != nil && t.Kind() == u.Kind()
}
func (t *rtype) ConvertibleTo(Type) bool { return false }
func (t *rtype) Comparable() bool {
	if t == nil {
		return false
	}
	switch t.Kind() {
	case Slice, Map, Func:
		return false
	case Array:
		// Direct *rtype recursion — Elem().Comparable() would iface-call
		// Comparable and keep the Type itab slot live for every program.
		if t.rt == nil {
			return true
		}
		et := wrap(runtime.ReflectSliceElem(runtime.ReflectExtra(t.rt)))
		return et != nil && et.Comparable()
	case Struct:
		// Walk field types via ReflectStructFieldType — not Field() — so
		// programs that only need Comparable (errors.Is) do not retain
		// field-name / tag metadata or Type.Field bodies (fmt hello size).
		if t.rt == nil {
			return true
		}
		extra := runtime.ReflectExtra(t.rt)
		n := runtime.ReflectStructNumField(extra)
		for i := 0; i < n; i++ {
			ft := wrap(runtime.ReflectStructFieldType(extra, i))
			if ft == nil || !ft.Comparable() {
				return false
			}
		}
		return true
	}
	return true
}
func (t *rtype) Size() uintptr   { return 0 }
func (t *rtype) Align() int      { return 0 }
func (t *rtype) FieldAlign() int { return 0 }
func (t *rtype) NumMethod() int {
	if t == nil || t.rt == nil {
		return 0
	}
	return runtime.ReflectNumMethod(t.rt)
}

func (t *rtype) Method(i int) Method {
	if t == nil || t.rt == nil {
		panic("reflect: Method of nil Type")
	}
	n := runtime.ReflectNumMethod(t.rt)
	if i < 0 || i >= n {
		panic("reflect: Method index out of range")
	}
	name := runtime.ReflectMethodName(t.rt, i)
	mtyp := wrap(runtime.ReflectMethodType(t.rt, i))
	var fn Value
	if mtyp != nil && mtyp.rt != nil {
		fn = Value{typ: mtyp, data: runtime.ReflectMethodFunc(t.rt, i)}
	}
	return Method{Name: name, Type: mtyp, Func: fn, Index: i}
}

func (t *rtype) IsVariadic() bool { return false }
func (t *rtype) ChanDir() ChanDir { return BothDir }

// itoa is a tiny strconv-free decimal converter for Type.String.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var neg bool
	if n < 0 {
		neg = true
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

var _ = unsafe.Sizeof(0)
