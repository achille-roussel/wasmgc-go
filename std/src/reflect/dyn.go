package reflect

import (
	"runtime"
	"unsafe"
)

// dynType is the runtime shape of a type minted by StructOf/ArrayOf/… when
// the module has no compiled $go.type for that shape.
type dynType struct {
	kind     Kind
	str      string
	elem     Type
	key      Type
	n        int
	fields   []StructField
	in, out  []Type
	variadic bool
	dir      ChanDir
}

// dynVal is the generic container for a brand-new struct, array, or slice.
type dynVal struct {
	t     *rtype
	slots []any
	n     int
	cap   int
}

// dynPtr is a pointer to a dynamic value (New of a dyn type).
type dynPtr struct {
	t    *rtype
	elem any
}

// dynBox wraps a dynamic Value so TypeOf/ValueOf recover the minted type.
type dynBox struct {
	t *rtype
	v Value
}

var dynCache []*rtype
var dynCacheInfo []*dynType

func internDyn(d *dynType) *rtype {
	for i, r := range dynCache {
		if r != nil && dynTypeEqual(dynCacheInfo[i], d) {
			return r
		}
	}
	r := &rtype{kind: uint8(d.kind), str: d.str}
	dynCache = append(dynCache, r)
	dynCacheInfo = append(dynCacheInfo, d)
	return r
}

// dynInfo returns the minted descriptor for t, or nil for compiled types.
// Kept off rtype so fmt hello does not walk dynType fields into the
// equality / descriptor universe.
func dynInfo(t *rtype) *dynType {
	if t == nil {
		return nil
	}
	for i, r := range dynCache {
		if r == t {
			return dynCacheInfo[i]
		}
	}
	return nil
}

func typeEq(a, b Type) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a == b
}

func matchCompiled(pred func(*rtype) bool) *rtype {
	n := runtime.ReflectTypeCount()
	for i := 0; i < n; i++ {
		rt := runtime.ReflectTypeAt(i)
		if rt == nil {
			continue
		}
		t := wrap(rt)
		if t != nil && pred(t) {
			return t
		}
	}
	return nil
}

func fieldsMatch(t *rtype, fields []StructField) bool {
	if t.Kind() != Struct || t.Name() != "" || t.NumField() != len(fields) {
		return false
	}
	for i, f := range fields {
		cf := t.Field(i)
		if cf.Name != f.Name || cf.PkgPath != f.PkgPath || cf.Anonymous != f.Anonymous || string(cf.Tag) != string(f.Tag) {
			return false
		}
		if !typeEq(cf.Type, f.Type) {
			return false
		}
	}
	return true
}

func structString(fields []StructField) string {
	s := "struct {"
	for i, f := range fields {
		if i > 0 {
			s += ";"
		}
		s += " "
		if !f.Anonymous {
			s += f.Name + " "
		}
		if f.Type != nil {
			s += f.Type.String()
		}
		if f.Tag != "" {
			s += " " + quoteTag(string(f.Tag))
		}
	}
	if len(fields) > 0 {
		s += " "
	}
	return s + "}"
}

func quoteTag(tag string) string {
	b := make([]byte, 0, len(tag)+2)
	b = append(b, '"')
	for i := 0; i < len(tag); i++ {
		c := tag[i]
		if c == '"' || c == '\\' {
			b = append(b, '\\')
		}
		b = append(b, c)
	}
	b = append(b, '"')
	return string(b)
}

func funcString(in, out []Type, variadic bool) string {
	s := "func("
	for i, t := range in {
		if i > 0 {
			s += ", "
		}
		if variadic && i == len(in)-1 && t != nil && t.Kind() == Slice {
			s += "..." + t.Elem().String()
		} else if t != nil {
			s += t.String()
		}
	}
	s += ")"
	switch len(out) {
	case 0:
	case 1:
		s += " " + out[0].String()
	default:
		s += " ("
		for i, t := range out {
			if i > 0 {
				s += ", "
			}
			s += t.String()
		}
		s += ")"
	}
	return s
}

func chanString(dir ChanDir, elem Type) string {
	es := ""
	if elem != nil {
		es = elem.String()
	}
	switch dir {
	case RecvDir:
		return "<-chan " + es
	case SendDir:
		return "chan<- " + es
	default:
		return "chan " + es
	}
}

func comparableKey(k Type) bool {
	if k == nil {
		return false
	}
	return k.Comparable()
}

func copyFields(fields []StructField) []StructField {
	out := make([]StructField, len(fields))
	for i, f := range fields {
		out[i] = f
		out[i].Index = []int{i}
		if f.Type != nil && f.Anonymous {
			out[i].Name = f.Type.Name()
		}
		if out[i].Name != "" && !exportedIdent(out[i].Name) && out[i].PkgPath == "" {
			out[i].PkgPath = "?"
		}
	}
	return out
}

func dynZeroSlots(t *rtype, n int) []any {
	slots := make([]any, n)
	switch t.Kind() {
	case Struct:
		for i := 0; i < n && i < t.NumField(); i++ {
			ft := t.Field(i).Type
			slots[i] = zeroAny(ft)
		}
	case Array, Slice:
		et := t.Elem()
		for i := 0; i < n; i++ {
			slots[i] = zeroAny(et)
		}
	}
	return slots
}

func zeroAny(t Type) any {
	if t == nil {
		return nil
	}
	switch t.Kind() {
	case Interface, Slice, Map, Chan, Func, Pointer, UnsafePointer:
		return nil
	}
	z := Zero(t)
	if !z.IsValid() {
		return nil
	}
	return z.Interface()
}

func newDynVal(t *rtype, n, cap int) *dynVal {
	if cap < n {
		cap = n
	}
	return &dynVal{t: t, slots: dynZeroSlots(t, cap), n: n, cap: cap}
}

func dynValOf(v Value) *dynVal {
	if v.typ == nil || dynInfo(v.typ) == nil {
		return nil
	}
	d := v.dataWord()
	if d == nil {
		return nil
	}
	if v.Kind() == Pointer {
		return nil
	}
	return (*dynVal)(d)
}

func dynPtrOf(v Value) *dynPtr {
	if v.data == nil {
		return nil
	}
	return (*dynPtr)(v.data)
}

func valueFromAny(x any, t Type) Value {
	if t == nil {
		return Value{}
	}
	if x == nil {
		return Zero(t)
	}
	if b, ok := x.(dynBox); ok {
		return b.v
	}
	if dv, ok := x.(*dynVal); ok {
		return Value{typ: dv.t, data: unsafe.Pointer(dv)}
	}
	if dp, ok := x.(*dynPtr); ok {
		return Value{typ: dp.t, data: unsafe.Pointer(dp)}
	}
	vv := ValueOf(x)
	if vv.IsValid() && t.Kind() != Interface && vv.Type() != t && vv.Kind() == t.Kind() {
		vv.typ = asRtype(t)
	}
	if t.Kind() == Interface {
		return Value{typ: asRtype(t), data: runtime.ReflectPackAny(x)}
	}
	return vv
}

func (v Value) dynParent() *dynVal {
	if v.base == nil {
		return nil
	}
	return (*dynVal)(v.base)
}

func (v Value) dynLoadSlot() any {
	p := v.dynParent()
	if p == nil || v.slot < 0 || v.slot >= len(p.slots) {
		return nil
	}
	return p.slots[v.slot]
}

func (v Value) dynStoreSlot(x Value) {
	p := v.dynParent()
	if p == nil || v.slot < 0 || v.slot >= len(p.slots) {
		return
	}
	if !x.IsValid() {
		p.slots[v.slot] = nil
		return
	}
	if x.Kind() == Struct || x.Kind() == Array {
		p.slots[v.slot] = cloneDynValue(x).Interface()
		return
	}
	p.slots[v.slot] = x.Interface()
}

func isDyn(t *rtype) bool {
	return dynInfo(t) != nil
}

// chanLen/chanCap stay 0 so fmt.Println does not link the channel runtime.
// desc rewrites them to ReflectChanLen/Cap when reflect.MakeChan is live.
func chanLen(v Value) int { return 0 }
func chanCap(v Value) int { return 0 }

func chanLenImpl(v Value) int {
	if !isDyn(v.typ) {
		return 0
	}
	return runtime.ReflectChanLen(v.dataWord())
}
func chanCapImpl(v Value) int {
	if !isDyn(v.typ) {
		return 0
	}
	return runtime.ReflectChanCap(v.dataWord())
}

// --- Type methods for dynamic descriptors ---

func (t *rtype) numInDyn() int {
	if t == nil || dynInfo(t) == nil {
		return 0
	}
	return len(dynInfo(t).in)
}

func (t *rtype) numOutDyn() int {
	if t == nil || dynInfo(t) == nil {
		return 0
	}
	return len(dynInfo(t).out)
}

func (t *rtype) inDyn(i int) Type {
	if t == nil || dynInfo(t) == nil || i < 0 || i >= len(dynInfo(t).in) {
		return nil
	}
	return dynInfo(t).in[i]
}

func (t *rtype) outDyn(i int) Type {
	if t == nil || dynInfo(t) == nil || i < 0 || i >= len(dynInfo(t).out) {
		return nil
	}
	return dynInfo(t).out[i]
}

func (t *rtype) isVariadicDyn() bool {
	d := dynInfo(t)
	return d != nil && d.variadic
}

func (t *rtype) chanDirDyn() ChanDir {
	d := dynInfo(t)
	if d != nil && d.kind == Chan {
		return d.dir
	}
	return BothDir
}

func dynNew(t *rtype) Value {
	pt := asRtype(PointerTo(t))
	switch t.Kind() {
	case Struct:
		dv := newDynVal(t, t.NumField(), t.NumField())
		p := &dynPtr{t: pt, elem: dv}
		return Value{typ: pt, data: unsafe.Pointer(p), flag: flagAddr}
	case Array:
		n := t.Len()
		dv := newDynVal(t, n, n)
		p := &dynPtr{t: pt, elem: dv}
		return Value{typ: pt, data: unsafe.Pointer(p), flag: flagAddr}
	case Slice, Map, Chan, Func, Interface, Pointer:
		p := &dynPtr{t: pt, elem: nil}
		return Value{typ: pt, data: unsafe.Pointer(p), flag: flagAddr}
	default:
		z := Zero(t)
		p := &dynPtr{t: pt, elem: z.Interface()}
		return Value{typ: pt, data: unsafe.Pointer(p), flag: flagAddr}
	}
}

func dynZero(t *rtype) Value {
	switch t.Kind() {
	case Struct:
		dv := newDynVal(t, t.NumField(), t.NumField())
		return Value{typ: t, data: unsafe.Pointer(dv)}
	case Array:
		n := t.Len()
		dv := newDynVal(t, n, n)
		return Value{typ: t, data: unsafe.Pointer(dv)}
	default:
		return Value{typ: t}
	}
}

func dynTypeOf(i any) Type {
	if b, ok := i.(dynBox); ok {
		return b.t
	}
	return nil
}

func dynValueOf(i any) Value {
	if b, ok := i.(dynBox); ok {
		return b.v
	}
	return Value{}
}

func dynInterface(v Value) any {
	return dynBox{t: v.typ, v: v}
}

func dynIsNil(v Value) bool {
	switch v.Kind() {
	case Pointer:
		return v.data == nil
	case Slice, Map, Chan, Func, Interface:
		return v.dataWord() == nil
	}
	return false
}

func dynNumField(v Value) int {
	return v.typ.NumField()
}

func dynField(v Value, i int) Value {
	dv := dynValOf(v)
	ft := v.typ.Field(i)
	var x any
	if dv != nil && i >= 0 && i < len(dv.slots) {
		x = dv.slots[i]
	}
	out := valueFromAny(x, ft.Type)
	fl := v.flag & (flagStickyRO | flagAddr)
	if !ft.IsExported() {
		if ft.Anonymous {
			fl |= flagEmbedRO
		} else {
			fl |= flagStickyRO
		}
	}
	out.flag |= fl
	if fl&flagAddr != 0 {
		out.flag |= flagField | flagAddr
		out.base = v.data
		out.baseTyp = v.typ
		out.slot = i
	}
	return out
}

func dynLen(v Value) int {
	if v.Kind() == Array {
		return v.typ.Len()
	}
	dv := dynValOf(v)
	if dv == nil {
		return 0
	}
	return dv.n
}

func dynCap(v Value) int {
	dv := dynValOf(v)
	if dv == nil {
		return 0
	}
	return dv.cap
}

func dynIndex(v Value, i int) Value {
	dv := dynValOf(v)
	et := v.typ.Elem()
	var x any
	if dv != nil && i >= 0 && i < dv.n && i < len(dv.slots) {
		x = dv.slots[i]
	}
	out := valueFromAny(x, et)
	out.flag |= flagAddr | flagIndex
	out.base = v.dataWord()
	out.baseTyp = v.typ
	out.slot = i
	return out
}

func dynDataWord(v Value) unsafe.Pointer {
	x := v.dynLoadSlot()
	if x == nil {
		return nil
	}
	if dv, ok := x.(*dynVal); ok {
		return unsafe.Pointer(dv)
	}
	if dp, ok := x.(*dynPtr); ok {
		return unsafe.Pointer(dp)
	}
	if b, ok := x.(dynBox); ok {
		return b.v.dataWord()
	}
	return runtime.ReflectData(x)
}

func dynBytes(v Value) []byte {
	n := v.Len()
	b := make([]byte, n)
	for i := 0; i < n; i++ {
		b[i] = byte(v.Index(i).Uint())
	}
	return b
}

func dynAddr(v Value, pt Type) Value {
	if v.baseTyp != nil && v.baseTyp.Kind() == Pointer && isDyn(v.baseTyp) && v.base != nil && v.flag&flagField == 0 && v.flag&flagIndex == 0 {
		return Value{typ: asRtype(pt), data: v.base, flag: flagAddr}
	}
	var elem any
	if dv := dynValOf(v); dv != nil {
		elem = dv
	} else if v.IsValid() {
		elem = v.Interface()
	}
	p := &dynPtr{t: asRtype(pt), elem: elem}
	return Value{typ: asRtype(pt), data: unsafe.Pointer(p), flag: flagAddr}
}

func dynSetSlot(v Value, boxed unsafe.Pointer) {
	v.dynStoreSlot(Value{typ: v.typ, data: boxed})
}

func dynSet(v Value, x Value) bool {
	if v.baseTyp != nil && isDyn(v.baseTyp) && v.flag&(flagField|flagIndex) != 0 {
		v.dynStoreSlot(x)
		return true
	}
	if isDyn(v.typ) && (v.Kind() == Struct || v.Kind() == Array) {
		// Copy into the destination container. New(T).Elem() keeps the
		// original *dynVal in v.data; rewriting the pointer cell would
		// leave Field/Index reading the old slots, and a shallow slot
		// copy would alias nested structs and arrays with x.
		dst := dynContainerOf(v)
		src := dynContainerOf(x)
		if dst != nil && src != nil {
			copyDynAggregate(dst, src)
			if v.baseTyp != nil && v.baseTyp.Kind() == Pointer && isDyn(v.baseTyp) && v.base != nil {
				if p := (*dynPtr)(v.base); p != nil {
					p.elem = dst
				}
			}
		}
		return true
	}
	if v.baseTyp != nil && v.baseTyp.Kind() == Pointer && isDyn(v.baseTyp) {
		p := (*dynPtr)(v.base)
		if p != nil {
			if isDyn(v.typ) && v.Kind() == Slice {
				if dv := dynValOf(x); dv != nil {
					p.elem = dv
				} else {
					p.elem = x.Interface()
				}
			} else {
				p.elem = x.Interface()
			}
			return true
		}
	}
	if isDyn(v.typ) && v.Kind() == Slice {
		if v.flag&flagField != 0 || v.flag&flagIndex != 0 {
			v.dynStoreSlot(x)
			return true
		}
	}
	return false
}

// dynTypeEqual is the intern key. Printed type strings omit unexported
// field PkgPath, so structs compare Name, PkgPath, Anonymous, Tag, and
// exact field Type identity.
func dynTypeEqual(a, b *dynType) bool {
	if a == nil || b == nil || a.kind != b.kind {
		return false
	}
	if a.kind == Struct {
		if len(a.fields) != len(b.fields) {
			return false
		}
		for i := range a.fields {
			af, bf := a.fields[i], b.fields[i]
			if af.Name != bf.Name || af.PkgPath != bf.PkgPath || af.Anonymous != bf.Anonymous || string(af.Tag) != string(bf.Tag) {
				return false
			}
			if af.Type != bf.Type {
				return false
			}
		}
		return true
	}
	return a.str == b.str
}

func dynContainerOf(v Value) *dynVal {
	if dv := dynValOf(v); dv != nil {
		return dv
	}
	if v.baseTyp != nil && v.baseTyp.Kind() == Pointer && v.base != nil {
		p := (*dynPtr)(v.base)
		if p == nil || p.elem == nil {
			return nil
		}
		if dv, ok := p.elem.(*dynVal); ok {
			return dv
		}
		if b, ok := p.elem.(dynBox); ok {
			return dynValOf(b.v)
		}
	}
	return nil
}

func copyDynAggregate(dst, src *dynVal) {
	if dst == nil || src == nil || dst == src {
		return
	}
	n := len(dst.slots)
	if len(src.slots) < n {
		n = len(src.slots)
	}
	tmp := make([]any, n)
	for i := 0; i < n; i++ {
		tmp[i] = cloneDynAny(src.slots[i])
	}
	for i := 0; i < n; i++ {
		dst.slots[i] = tmp[i]
	}
}

func cloneDynAny(x any) any {
	if x == nil {
		return nil
	}
	if b, ok := x.(dynBox); ok {
		return dynBox{t: b.t, v: cloneDynValue(b.v)}
	}
	if dv, ok := x.(*dynVal); ok {
		return cloneDynVal(dv)
	}
	return x
}

func cloneDynValue(v Value) Value {
	if !v.IsValid() {
		return v
	}
	if v.Kind() != Struct && v.Kind() != Array {
		return v
	}
	src := dynValOf(v)
	if src == nil {
		return v
	}
	cp := cloneDynVal(src)
	if cp == nil {
		return v
	}
	return Value{typ: cp.t, data: unsafe.Pointer(cp)}
}

func cloneDynVal(src *dynVal) *dynVal {
	if src == nil {
		return nil
	}
	dst := &dynVal{t: src.t, n: src.n, cap: src.cap, slots: make([]any, len(src.slots))}
	for i, s := range src.slots {
		dst.slots[i] = cloneDynAny(s)
	}
	return dst
}

func dynSetLen(v Value, n int) {
	dv := dynValOf(v)
	if dv == nil {
		return
	}
	if n > dv.cap {
		panic("reflect: reflect.Value.SetLen of " + v.Type().String() + " with out-of-bound length")
	}
	dv.n = n
}

func dynSlice(v Value, st Type, i, j, k int) Value {
	out := &dynVal{t: asRtype(st), n: j - i, cap: k - i}
	src := dynValOf(v)
	if src != nil {
		if k > len(src.slots) {
			panic("reflect: slice index out of bounds")
		}
		out.slots = src.slots[i:k]
	}
	return Value{typ: asRtype(st), data: unsafe.Pointer(out)}
}

func dynMakeSlice(r *rtype, len, cap int) Value {
	dv := newDynVal(r, len, cap)
	return Value{typ: r, data: unsafe.Pointer(dv), flag: flagAddr}
}

func dynElem(v Value) Value {
	if v.IsNil() {
		return Value{}
	}
	p := dynPtrOf(v)
	if p == nil {
		return Value{}
	}
	et := v.Type().Elem()
	if et == nil {
		return Value{}
	}
	if p.elem == nil {
		z := Zero(et)
		z.flag |= flagAddr
		z.base = v.data
		z.baseTyp = v.typ
		return z
	}
	out := valueFromAny(p.elem, et)
	out.flag |= flagAddr
	out.base = v.data
	out.baseTyp = v.typ
	return out
}

type SelectDir int

const (
	SelectSend SelectDir = iota
	SelectRecv
	SelectDefault
)

type SelectCase struct {
	Dir  SelectDir
	Chan Value
	Send Value
}

func MakeChan(typ Type, buffer int) Value {
	if typ == nil || typ.Kind() != Chan {
		panic("reflect: MakeChan of non-chan type")
	}
	if buffer < 0 {
		panic("reflect: MakeChan with negative buffer size")
	}
	if typ.ChanDir() != BothDir {
		panic("reflect: MakeChan of unidirectional channel")
	}
	r := asRtype(typ)
	return Value{typ: r, data: runtime.ReflectMakeChan(buffer)}
}

func (v Value) Send(x Value) {
	if v.Kind() != Chan {
		panic("reflect: call of reflect.Value.Send on " + v.Kind().String() + " Value")
	}
	if v.typ.ChanDir() == RecvDir {
		panic("reflect: send on recv-only channel")
	}
	runtime.ReflectChanSend(v.dataWord(), x.Interface(), true)
}

func (v Value) Recv() (Value, bool) {
	if v.Kind() != Chan {
		panic("reflect: call of reflect.Value.Recv on " + v.Kind().String() + " Value")
	}
	if v.typ.ChanDir() == SendDir {
		panic("reflect: receive from send-only channel")
	}
	x, ok := runtime.ReflectChanRecv(v.dataWord(), true)
	if !ok {
		return Zero(v.Type().Elem()), false
	}
	return valueFromAny(x, v.Type().Elem()), true
}

func (v Value) TrySend(x Value) bool {
	if v.Kind() != Chan {
		panic("reflect: call of reflect.Value.TrySend on " + v.Kind().String() + " Value")
	}
	if v.typ.ChanDir() == RecvDir {
		panic("reflect: send on recv-only channel")
	}
	return runtime.ReflectChanSend(v.dataWord(), x.Interface(), false)
}

func (v Value) TryRecv() (Value, bool) {
	if v.Kind() != Chan {
		panic("reflect: call of reflect.Value.TryRecv on " + v.Kind().String() + " Value")
	}
	if v.typ.ChanDir() == SendDir {
		panic("reflect: receive from send-only channel")
	}
	x, ok := runtime.ReflectChanRecv(v.dataWord(), false)
	if !ok {
		return Zero(v.Type().Elem()), false
	}
	return valueFromAny(x, v.Type().Elem()), true
}

func (v Value) Close() {
	if v.Kind() != Chan {
		panic("reflect: call of reflect.Value.Close on " + v.Kind().String() + " Value")
	}
	if v.typ.ChanDir() == RecvDir {
		panic("reflect: close of receive-only channel")
	}
	runtime.ReflectChanClose(v.dataWord())
}

func Select(cases []SelectCase) (chosen int, recv Value, recvOK bool) {
	if len(cases) > 65536 {
		panic("reflect.Select: too many cases")
	}
	dirs := make([]int, len(cases))
	chans := make([]unsafe.Pointer, len(cases))
	sends := make([]any, len(cases))
	for i, c := range cases {
		switch c.Dir {
		case SelectDefault:
			dirs[i] = 2
		case SelectSend:
			dirs[i] = 1
			if c.Chan.IsValid() {
				chans[i] = c.Chan.dataWord()
			}
			if c.Send.IsValid() {
				sends[i] = c.Send.Interface()
			}
		case SelectRecv:
			dirs[i] = 0
			if c.Chan.IsValid() {
				chans[i] = c.Chan.dataWord()
			}
		default:
			panic("reflect.Select: invalid Dir")
		}
	}
	chosen, x, ok := runtime.ReflectSelect(dirs, chans, sends)
	if chosen < 0 {
		return chosen, Value{}, false
	}
	if cases[chosen].Dir == SelectRecv {
		et := Type(nil)
		if cases[chosen].Chan.IsValid() {
			et = cases[chosen].Chan.Type().Elem()
		}
		if !ok {
			if et != nil {
				return chosen, Zero(et), false
			}
			return chosen, Value{}, false
		}
		return chosen, valueFromAny(x, et), true
	}
	return chosen, Value{}, false
}

// NewAt is unsupported: Wasm GC has no linear address for a GC object, so
// reinterpreting raw memory as a typed value cannot be implemented.
func NewAt(typ Type, p unsafe.Pointer) Value {
	panic("reflect.NewAt: unsupported under Wasm GC (no linear address space for GC objects)")
}

// SliceAt is unsupported for the same reason as NewAt.
func SliceAt(typ Type, p unsafe.Pointer, n int) Value {
	panic("reflect.SliceAt: unsupported under Wasm GC (no linear address space for GC objects)")
}
