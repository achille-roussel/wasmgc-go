// Package js is a wasmgc rewrite: js.Value is externref (docs/design/07).
//
// Host imports live under module "go" as js.get / js.set / js.call / js.new /
// js.value / js.await (suspending). String bridging copies through linear
// memory; codegen fills valueOfString / valueToString.
package js

import (
	"errors"
	"runtime"
)

// Host-invoked callbacks (setTimeout, DOM events, Promise.then) run under
// WebAssembly.promising, so JSPI suspension works and JS sees a Promise.
// Synchronous Go→JS→Go callbacks (Array.map / forEach during js.call)
// return the plain value on the same turn and cannot suspend across that
// sync JS frame (JSPI spec limitation).

// Value is a JavaScript value. The compiler maps this named type to externref.
type Value struct{}

// Type of a JavaScript value (subset; enough for callers that branch on Type).
type Type int

const (
	TypeUndefined Type = iota
	TypeNull
	TypeBoolean
	TypeNumber
	TypeString
	TypeSymbol
	TypeObject
	TypeFunction
)

func (t Type) String() string {
	switch t {
	case TypeUndefined:
		return "undefined"
	case TypeNull:
		return "null"
	case TypeBoolean:
		return "boolean"
	case TypeNumber:
		return "number"
	case TypeString:
		return "string"
	case TypeSymbol:
		return "symbol"
	case TypeObject:
		return "object"
	case TypeFunction:
		return "function"
	default:
		return "unknown"
	}
}

// js.value kinds (must match lib/wasmgc.js).
const (
	valueUndefined = 0
	valueNull      = 1
	valueBool      = 2
	valueNumber    = 3
	valueString    = 4
	valueGlobal    = 5
)

// Body-less host imports (module go). Codegen emits them only when called.

func jsGet(obj, name Value) Value
func jsSet(obj, name, val Value)
func jsCall(obj, name, a0, a1, a2 Value, argc int32) Value
func jsNew(ctor, a0, a1, a2 Value, argc int32) Value
func jsValue(kind int32, num float64, ptr, length int32) Value
func jsAwait(p Value) (ok int32, result Value)
func jsHTTPGet(url Value) (ok, status int32, body Value)
func jsStringCopy(v Value, ptr, max int32) int32
func jsNumber(v Value) float64
func jsTruthy(v Value) int32
func jsTypeof(v Value) int32
func jsEqual(a, b Value) int32
func jsInstanceOf(v, t Value) int32

// jsMakeFunc registers id with the host and returns a JS function that
// calls export _jsCallback(id, this, args) (docs/design/07).
func jsMakeFunc(id int32) Value

// Codegen fills: Go string ↔ JS string via linear memory + js.value / js.stringCopy.
func valueOfString(s string) Value
func valueToString(v Value) string

var undefined Value

func init() {
	undefined = jsValue(valueUndefined, 0, 0, 0)
}

// Global returns the JavaScript global object (globalThis).
func Global() Value {
	return jsValue(valueGlobal, 0, 0, 0)
}

// Null returns the JavaScript null value.
func Null() Value {
	return jsValue(valueNull, 0, 0, 0)
}

// Undefined returns the JavaScript undefined value.
func Undefined() Value {
	return undefined
}

// ValueOf converts a Go value to a JS value (subset of upstream).
// Supported: nil, bool, numbers, string, Value, Func, *Func, []any, map[string]any.
func ValueOf(x any) Value {
	switch x := x.(type) {
	case nil:
		return Null()
	case Value:
		return x
	case Func:
		return x.Value
	case *Func:
		if x == nil {
			return Null()
		}
		return x.Value
	case bool:
		return Bool(x)
	case string:
		return valueOfString(x)
	case float64:
		return Float(x)
	case float32:
		return Float(float64(x))
	case int:
		return Float(float64(x))
	case int8:
		return Float(float64(x))
	case int16:
		return Float(float64(x))
	case int32:
		return Float(float64(x))
	case int64:
		return Float(float64(x))
	case uint:
		return Float(float64(x))
	case uint8:
		return Float(float64(x))
	case uint16:
		return Float(float64(x))
	case uint32:
		return Float(float64(x))
	case uint64:
		return Float(float64(x))
	case []any:
		a := Global().Get("Array").New(len(x))
		for i, v := range x {
			a.SetIndex(i, ValueOf(v))
		}
		return a
	case map[string]any:
		o := Global().Get("Object").New()
		for k, v := range x {
			o.SetValue(k, ValueOf(v))
		}
		return o
	default:
		panic("syscall/js: ValueOf of unsupported type")
	}
}

func Bool(x bool) Value {
	if x {
		return jsValue(valueBool, 1, 0, 0)
	}
	return jsValue(valueBool, 0, 0, 0)
}

func Float(x float64) Value {
	return jsValue(valueNumber, x, 0, 0)
}

func (v Value) Get(name string) Value {
	return jsGet(v, valueOfString(name))
}

// Set sets a property. x is converted with ValueOf.
func (v Value) Set(name string, x any) {
	jsSet(v, valueOfString(name), ValueOf(x))
}

// SetValue sets a property to a JS Value.
func (v Value) SetValue(name string, x Value) {
	jsSet(v, valueOfString(name), x)
}

func (v Value) Call(name string, args ...any) Value {
	a0, a1, a2, n := packAnyArgs(args)
	return jsCall(v, valueOfString(name), a0, a1, a2, n)
}

// CallValue is Call for js.Value arguments (avoids boxing Value in any).
func (v Value) CallValue(name string, args ...Value) Value {
	a0, a1, a2, n := packValueArgs(args)
	return jsCall(v, valueOfString(name), a0, a1, a2, n)
}

func (v Value) Invoke(args ...any) Value {
	a0, a1, a2, n := packAnyArgs(args)
	return jsCall(v, Null(), a0, a1, a2, n)
}

// InvokeValue is Invoke for js.Value arguments (avoids boxing Value in any).
func (v Value) InvokeValue(args ...Value) Value {
	a0, a1, a2, n := packValueArgs(args)
	return jsCall(v, Null(), a0, a1, a2, n)
}

func (v Value) New(args ...any) Value {
	a0, a1, a2, n := packAnyArgs(args)
	return jsNew(v, a0, a1, a2, n)
}

func packAnyArgs(args []any) (a0, a1, a2 Value, n int32) {
	n = int32(len(args))
	if n > 3 {
		panic("syscall/js: at most 3 arguments supported")
	}
	if n > 0 {
		a0 = ValueOf(args[0])
	}
	if n > 1 {
		a1 = ValueOf(args[1])
	}
	if n > 2 {
		a2 = ValueOf(args[2])
	}
	return
}

func packValueArgs(args []Value) (a0, a1, a2 Value, n int32) {
	n = int32(len(args))
	if n > 3 {
		panic("syscall/js: at most 3 arguments supported")
	}
	if n > 0 {
		a0 = args[0]
	}
	if n > 1 {
		a1 = args[1]
	}
	if n > 2 {
		a2 = args[2]
	}
	return
}

// Await parks until a Promise settles (JSPI suspending import js.await).
func Await(v Value) (Value, error) {
	ok, result := jsAwait(v)
	if ok == 0 {
		return Null(), errors.New(valueToString(result))
	}
	return result, nil
}

// HTTPGet performs globalThis.fetch(url) and reads text() on the host
// (suspending js.httpGet). Prefer this over Get("fetch").Invoke + Await when
// undici must not start from a non-suspending Wasm import under JSPI.
func HTTPGet(url string) (status int, body string, err error) {
	ok, st, b := jsHTTPGet(valueOfString(url))
	if ok == 0 {
		return 0, "", errors.New(valueToString(b))
	}
	return int(st), valueToString(b), nil
}

func (v Value) Type() Type {
	return Type(jsTypeof(v))
}

func (v Value) IsUndefined() bool {
	return jsEqual(v, undefined) != 0
}

func (v Value) IsNull() bool {
	return jsEqual(v, Null()) != 0
}

func (v Value) IsNaN() bool {
	return false
}

func (v Value) Bool() bool {
	return jsTruthy(v) != 0
}

func (v Value) Int() int {
	return int(jsNumber(v))
}

func (v Value) Float() float64 {
	return jsNumber(v)
}

func (v Value) String() string {
	return valueToString(v)
}

func (v Value) Length() int {
	return v.Get("length").Int()
}

func (v Value) Index(i int) Value {
	return jsGet(v, Float(float64(i)))
}

func (v Value) SetIndex(i int, x Value) {
	jsSet(v, Float(float64(i)), x)
}

func (v Value) Delete(p string) {}

func (v Value) Truthy() bool {
	return jsTruthy(v) != 0
}

func (v Value) Equal(w Value) bool {
	return jsEqual(v, w) != 0
}

// InstanceOf reports whether v is an instance of constructor t
// (JavaScript instanceof).
func (v Value) InstanceOf(t Value) bool {
	return jsInstanceOf(v, t) != 0
}

// Error is a JavaScript exception converted to a Go error.
type Error struct {
	Value Value
}

func (e Error) Error() string {
	return "JavaScript error: " + e.Value.String()
}

// Func is a Go function exposed to JavaScript via js.makeFunc + _jsCallback.
type Func struct {
	Value
	id int32
}

var (
	funcTable        = map[int32]func(Value, []Value) any{}
	funcNextID int32 = 1
)

// FuncOf returns a function that can be passed to JS (docs/design/07).
// The host invokes export _jsCallback(id, this, args); this package
// dispatches to fn with the JS this value and argument list.
// ValueOf accepts Func (and therefore Call / Invoke / Set do too).
//
// Host-invoked callbacks run as their own promising turn (JSPI may suspend).
// Callbacks fired synchronously from a Go→JS call return immediately and
// must not suspend.
func FuncOf(fn func(this Value, args []Value) any) Func {
	id := funcNextID
	funcNextID++
	funcTable[id] = fn
	runtime.JSCallbackAdd()
	v := jsMakeFunc(id)
	return Func{Value: v, id: id}
}

// Release drops the Go callback so later host calls are no-ops.
func (f Func) Release() {
	if f.id == 0 {
		return
	}
	if _, ok := funcTable[f.id]; !ok {
		return
	}
	delete(funcTable, f.id)
	runtime.JSCallbackDrop()
}

// _jsCallback is exported as "_jsCallback" for the host (DCE seeds the export
// when FuncOf/jsMakeFunc is live). The host passes the JS this value and an
// Array of arguments as externrefs; the Go return becomes the JS return value.
func _jsCallback(id int32, this Value, argsObj Value) Value {
	fn := funcTable[id]
	if fn == nil {
		return Undefined()
	}
	var args []Value
	if !argsObj.IsUndefined() && !argsObj.IsNull() {
		n := argsObj.Length()
		if n < 0 {
			n = 0
		}
		args = make([]Value, n)
		for i := 0; i < n; i++ {
			args[i] = argsObj.Index(i)
		}
	}
	result := fn(this, args)
	if result == nil {
		return Undefined()
	}
	return ValueOf(result)
}

// CopyBytesToGo copies bytes from a JS Uint8Array (or array-like) into dst.
func CopyBytesToGo(dst []byte, src Value) int {
	if len(dst) == 0 || src.IsUndefined() || src.IsNull() {
		return 0
	}
	n := src.Get("byteLength").Int()
	if n == 0 {
		n = src.Length()
	}
	if n > len(dst) {
		n = len(dst)
	}
	for i := 0; i < n; i++ {
		dst[i] = byte(src.Index(i).Int())
	}
	return n
}

// CopyBytesToJS copies src into a JS Uint8Array (or array-like).
func CopyBytesToJS(dst Value, src []byte) int {
	if len(src) == 0 || dst.IsUndefined() || dst.IsNull() {
		return 0
	}
	n := len(src)
	if bl := dst.Get("byteLength").Int(); bl > 0 && bl < n {
		n = bl
	}
	for i := 0; i < n; i++ {
		dst.SetIndex(i, Float(float64(src[i])))
	}
	return n
}
