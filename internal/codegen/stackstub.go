package codegen

import (
	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

// stackName(i): query length via stackNameBytes(i,0,0), copy host bytes into
// linear memory, then build a Go string (mirror of getArgString).
func (g *gen) bodyStackName() wasm.Code {
	return g.bodyHostBytesToString("runtime.stackNameBytes")
}

// stackFile(i): same bridge as stackName via stackFileBytes.
func (g *gen) bodyStackFile() wasm.Code {
	return g.bodyHostBytesToString("runtime.stackFileBytes")
}

// stackLookupName(pc): query/copy via stackLookupNameBytes.
func (g *gen) bodyStackLookupName() wasm.Code {
	return g.bodyHostBytesToString("runtime.stackLookupNameBytes")
}

// stackLookupFile(pc): query/copy via stackLookupFileBytes.
func (g *gen) bodyStackLookupFile() wasm.Code {
	return g.bodyHostBytesToString("runtime.stackLookupFileBytes")
}

// bodyHostBytesToString fills a (i32) string helper that calls bytesFn(arg, ptr, max).
// Param 0 is the i32 index or PC. Locals: 1=n, 2=j, 3=arr.
func (g *gen) bodyHostBytesToString(bytesFn string) wasm.Code {
	strIdx := g.types.ByName["$go.string"]
	bytesIdx := g.types.ByName["$go.bytes"]
	host := g.funcs[bytesFn]
	enc := wasm.NewEncoder()

	const (
		locI   = 0
		locN   = 1
		locJ   = 2
		locArr = 3
	)

	strRef := wasm.Ref(wasm.TypeIndexHeap(strIdx))
	bytesRef := wasm.Ref(wasm.TypeIndexHeap(bytesIdx))

	// n = bytesFn(i, 0, 0)
	enc.LocalGet(locI)
	enc.I32Const(0)
	enc.I32Const(0)
	enc.Call(host)
	enc.LocalSet(locN)

	// n == 0 → empty string
	enc.LocalGet(locN)
	enc.I32Eqz()
	enc.If(wasm.BlockVal(strRef))
	enc.I32Const(0)
	enc.ArrayNewDefault(bytesIdx)
	enc.I32Const(0)
	enc.I32Const(0)
	enc.StructNew(strIdx)
	enc.Else()

	// Grow memory until size*65536 >= n
	enc.Block(wasm.BlockEmpty())
	enc.Loop(wasm.BlockEmpty())
	enc.MemorySize()
	enc.I32Const(65536)
	enc.I32Mul()
	enc.LocalGet(locN)
	enc.I32GeU()
	enc.BrIf(1)
	enc.I32Const(1)
	enc.MemoryGrow()
	enc.Drop()
	enc.Br(0)
	enc.End()
	enc.End()

	// bytesFn(i, 0, n) — write into linear memory at ptr 0
	enc.LocalGet(locI)
	enc.I32Const(0)
	enc.LocalGet(locN)
	enc.Call(host)
	enc.Drop()

	enc.LocalGet(locN)
	enc.ArrayNewDefault(bytesIdx)
	enc.LocalSet(locArr)

	enc.I32Const(0)
	enc.LocalSet(locJ)
	enc.Block(wasm.BlockEmpty())
	enc.Loop(wasm.BlockEmpty())
	enc.LocalGet(locJ)
	enc.LocalGet(locN)
	enc.I32GeU()
	enc.BrIf(1)

	enc.LocalGet(locArr)
	enc.LocalGet(locJ)
	enc.LocalGet(locJ)
	enc.I32Load8U(0, 0)
	enc.ArraySet(bytesIdx)

	enc.LocalGet(locJ)
	enc.I32Const(1)
	enc.I32Add()
	enc.LocalSet(locJ)
	enc.Br(0)
	enc.End()
	enc.End()

	enc.LocalGet(locArr)
	enc.I32Const(0)
	enc.LocalGet(locN)
	enc.StructNew(strIdx)

	enc.End() // if

	locals := []wasm.Local{
		{Count: 2, Type: wasm.I32()},
		{Count: 1, Type: bytesRef},
	}
	return wasm.CodeFrom(locals, enc)
}
