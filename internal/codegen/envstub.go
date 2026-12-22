package codegen

import (
	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

// getEnvString(key): copy key into linear memory, query/copy via getEnv, build
// a Go string and found flag (docs/design/07). Returns (string, i32 bool).
//
// Params: 0=key. Locals: 1=data, 2=off, 3=keyLen, 4=i, 5=n, 6=j, 7=arr
func (g *gen) bodyGetEnvString() wasm.Code {
	strIdx := g.types.ByName["$go.string"]
	bytesIdx := g.types.ByName["$go.bytes"]
	getEnv := g.funcs["runtime.getEnv"]
	enc := wasm.NewEncoder()

	const (
		locKey    = 0
		locData   = 1
		locOff    = 2
		locKeyLen = 3
		locI      = 4
		locN      = 5
		locJ      = 6
		locArr    = 7
	)

	strRef := wasm.Ref(wasm.TypeIndexHeap(strIdx))
	bytesRef := wasm.Ref(wasm.TypeIndexHeap(bytesIdx))

	// data/off/len from key string
	enc.LocalGet(locKey)
	enc.StructGet(strIdx, 0)
	enc.LocalSet(locData)
	enc.LocalGet(locKey)
	enc.StructGet(strIdx, 1)
	enc.LocalSet(locOff)
	enc.LocalGet(locKey)
	enc.StructGet(strIdx, 2)
	enc.LocalSet(locKeyLen)

	// Grow memory for key
	enc.Block(wasm.BlockEmpty())
	enc.Loop(wasm.BlockEmpty())
	enc.MemorySize()
	enc.I32Const(65536)
	enc.I32Mul()
	enc.LocalGet(locKeyLen)
	enc.I32GeU()
	enc.BrIf(1)
	enc.I32Const(1)
	enc.MemoryGrow()
	enc.Drop()
	enc.Br(0)
	enc.End()
	enc.End()

	// Copy key bytes to linear memory at 0
	enc.I32Const(0)
	enc.LocalSet(locI)
	enc.Block(wasm.BlockEmpty())
	enc.Loop(wasm.BlockEmpty())
	enc.LocalGet(locI)
	enc.LocalGet(locKeyLen)
	enc.I32GeU()
	enc.BrIf(1)
	enc.LocalGet(locI)
	enc.LocalGet(locData)
	enc.LocalGet(locOff)
	enc.LocalGet(locI)
	enc.I32Add()
	enc.ArrayGetU(bytesIdx)
	enc.I32Store8(0, 0)
	enc.LocalGet(locI)
	enc.I32Const(1)
	enc.I32Add()
	enc.LocalSet(locI)
	enc.Br(0)
	enc.End()
	enc.End()

	// n = getEnv(0, keyLen, 0, 0) — length query
	enc.I32Const(0)
	enc.LocalGet(locKeyLen)
	enc.I32Const(0)
	enc.I32Const(0)
	enc.Call(getEnv)
	enc.LocalSet(locN)

	// n < 0 → ("", false)
	enc.LocalGet(locN)
	enc.I32Const(0)
	enc.I32LtS()
	enc.If(wasm.BlockEmpty())
	enc.I32Const(0)
	enc.ArrayNewDefault(bytesIdx)
	enc.I32Const(0)
	enc.I32Const(0)
	enc.StructNew(strIdx)
	enc.I32Const(0)
	enc.Return()
	enc.End()

	// n == 0 → ("", true) — present empty value
	enc.LocalGet(locN)
	enc.I32Eqz()
	enc.If(wasm.BlockEmpty())
	enc.I32Const(0)
	enc.ArrayNewDefault(bytesIdx)
	enc.I32Const(0)
	enc.I32Const(0)
	enc.StructNew(strIdx)
	enc.I32Const(1)
	enc.Return()
	enc.End()

	// Grow for value (overwrite key buffer at 0)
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

	// Re-copy key then write value at 0 (key still needed for lookup)
	enc.I32Const(0)
	enc.LocalSet(locI)
	enc.Block(wasm.BlockEmpty())
	enc.Loop(wasm.BlockEmpty())
	enc.LocalGet(locI)
	enc.LocalGet(locKeyLen)
	enc.I32GeU()
	enc.BrIf(1)
	enc.LocalGet(locI)
	enc.LocalGet(locData)
	enc.LocalGet(locOff)
	enc.LocalGet(locI)
	enc.I32Add()
	enc.ArrayGetU(bytesIdx)
	enc.I32Store8(0, 0)
	enc.LocalGet(locI)
	enc.I32Const(1)
	enc.I32Add()
	enc.LocalSet(locI)
	enc.Br(0)
	enc.End()
	enc.End()

	// getEnv(0, keyLen, 0, n) — value overwrites key buffer
	enc.I32Const(0)
	enc.LocalGet(locKeyLen)
	enc.I32Const(0)
	enc.LocalGet(locN)
	enc.Call(getEnv)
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
	enc.I32Const(1)

	locals := []wasm.Local{
		{Count: 1, Type: bytesRef},   // data
		{Count: 5, Type: wasm.I32()}, // off, keyLen, i, n, j
		{Count: 1, Type: bytesRef},   // arr
	}
	_ = strRef
	return wasm.CodeFrom(locals, enc)
}

// HostZoneDump(name): copy the zone name into linear memory, query/copy via
// zoneDump, and build a Go string. Empty name means the host local zone.
// Returns (string, i32 bool). Same linear-memory ABI as getEnvString.
//
// Params: 0=key. Locals: 1=data, 2=off, 3=keyLen, 4=i, 5=n, 6=j, 7=arr
func (g *gen) bodyHostZoneDump() wasm.Code {
	strIdx := g.types.ByName["$go.string"]
	bytesIdx := g.types.ByName["$go.bytes"]
	getEnv := g.funcs["runtime.zoneDump"]
	enc := wasm.NewEncoder()

	const (
		locKey    = 0
		locData   = 1
		locOff    = 2
		locKeyLen = 3
		locI      = 4
		locN      = 5
		locJ      = 6
		locArr    = 7
	)

	strRef := wasm.Ref(wasm.TypeIndexHeap(strIdx))
	bytesRef := wasm.Ref(wasm.TypeIndexHeap(bytesIdx))

	// data/off/len from key string
	enc.LocalGet(locKey)
	enc.StructGet(strIdx, 0)
	enc.LocalSet(locData)
	enc.LocalGet(locKey)
	enc.StructGet(strIdx, 1)
	enc.LocalSet(locOff)
	enc.LocalGet(locKey)
	enc.StructGet(strIdx, 2)
	enc.LocalSet(locKeyLen)

	// Grow memory for key
	enc.Block(wasm.BlockEmpty())
	enc.Loop(wasm.BlockEmpty())
	enc.MemorySize()
	enc.I32Const(65536)
	enc.I32Mul()
	enc.LocalGet(locKeyLen)
	enc.I32GeU()
	enc.BrIf(1)
	enc.I32Const(1)
	enc.MemoryGrow()
	enc.Drop()
	enc.Br(0)
	enc.End()
	enc.End()

	// Copy key bytes to linear memory at 0
	enc.I32Const(0)
	enc.LocalSet(locI)
	enc.Block(wasm.BlockEmpty())
	enc.Loop(wasm.BlockEmpty())
	enc.LocalGet(locI)
	enc.LocalGet(locKeyLen)
	enc.I32GeU()
	enc.BrIf(1)
	enc.LocalGet(locI)
	enc.LocalGet(locData)
	enc.LocalGet(locOff)
	enc.LocalGet(locI)
	enc.I32Add()
	enc.ArrayGetU(bytesIdx)
	enc.I32Store8(0, 0)
	enc.LocalGet(locI)
	enc.I32Const(1)
	enc.I32Add()
	enc.LocalSet(locI)
	enc.Br(0)
	enc.End()
	enc.End()

	// n = zoneDump(0, keyLen, 0, 0) — length query
	enc.I32Const(0)
	enc.LocalGet(locKeyLen)
	enc.I32Const(0)
	enc.I32Const(0)
	enc.Call(getEnv)
	enc.LocalSet(locN)

	// n < 0 → ("", false)
	enc.LocalGet(locN)
	enc.I32Const(0)
	enc.I32LtS()
	enc.If(wasm.BlockEmpty())
	enc.I32Const(0)
	enc.ArrayNewDefault(bytesIdx)
	enc.I32Const(0)
	enc.I32Const(0)
	enc.StructNew(strIdx)
	enc.I32Const(0)
	enc.Return()
	enc.End()

	// n == 0 → ("", true) — present empty value
	enc.LocalGet(locN)
	enc.I32Eqz()
	enc.If(wasm.BlockEmpty())
	enc.I32Const(0)
	enc.ArrayNewDefault(bytesIdx)
	enc.I32Const(0)
	enc.I32Const(0)
	enc.StructNew(strIdx)
	enc.I32Const(1)
	enc.Return()
	enc.End()

	// Grow for value (overwrite key buffer at 0)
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

	// Re-copy key then write value at 0 (key still needed for lookup)
	enc.I32Const(0)
	enc.LocalSet(locI)
	enc.Block(wasm.BlockEmpty())
	enc.Loop(wasm.BlockEmpty())
	enc.LocalGet(locI)
	enc.LocalGet(locKeyLen)
	enc.I32GeU()
	enc.BrIf(1)
	enc.LocalGet(locI)
	enc.LocalGet(locData)
	enc.LocalGet(locOff)
	enc.LocalGet(locI)
	enc.I32Add()
	enc.ArrayGetU(bytesIdx)
	enc.I32Store8(0, 0)
	enc.LocalGet(locI)
	enc.I32Const(1)
	enc.I32Add()
	enc.LocalSet(locI)
	enc.Br(0)
	enc.End()
	enc.End()

	// zoneDump(0, keyLen, 0, n) — value overwrites key buffer
	enc.I32Const(0)
	enc.LocalGet(locKeyLen)
	enc.I32Const(0)
	enc.LocalGet(locN)
	enc.Call(getEnv)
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
	enc.I32Const(1)

	locals := []wasm.Local{
		{Count: 1, Type: bytesRef},   // data
		{Count: 5, Type: wasm.I32()}, // off, keyLen, i, n, j
		{Count: 1, Type: bytesRef},   // arr
	}
	_ = strRef
	return wasm.CodeFrom(locals, enc)
}

// HostReadFile(path): copy path into linear memory, query/copy via readFile,
// build a []byte and found flag. Missing files return (nil, false).
//
// Params: 0=path. Locals: 1=data, 2=off, 3=pathLen, 4=i, 5=n, 6=j, 7=arr, 8=slice
func (g *gen) bodyHostReadFile() wasm.Code {
	strIdx := g.types.ByName["$go.string"]
	bytesIdx := g.types.ByName["$go.bytes"]
	sliceIdx, hasSlice := g.types.ByName["$go.slice.i8"]
	readFile := g.funcs["runtime.readFile"]
	enc := wasm.NewEncoder()
	if !hasSlice {
		enc.RefNull(wasm.HeapTypeNone())
		enc.I32Const(0)
		return wasm.CodeFrom(nil, enc)
	}

	const (
		locPath    = 0
		locData    = 1
		locOff     = 2
		locPathLen = 3
		locI       = 4
		locN       = 5
		locJ       = 6
		locArr     = 7
	)

	bytesRef := wasm.Ref(wasm.TypeIndexHeap(bytesIdx))
	sliceRef := wasm.RefNull(wasm.TypeIndexHeap(sliceIdx))

	enc.LocalGet(locPath)
	enc.StructGet(strIdx, 0)
	enc.LocalSet(locData)
	enc.LocalGet(locPath)
	enc.StructGet(strIdx, 1)
	enc.LocalSet(locOff)
	enc.LocalGet(locPath)
	enc.StructGet(strIdx, 2)
	enc.LocalSet(locPathLen)

	enc.Block(wasm.BlockEmpty())
	enc.Loop(wasm.BlockEmpty())
	enc.MemorySize()
	enc.I32Const(65536)
	enc.I32Mul()
	enc.LocalGet(locPathLen)
	enc.I32GeU()
	enc.BrIf(1)
	enc.I32Const(1)
	enc.MemoryGrow()
	enc.Drop()
	enc.Br(0)
	enc.End()
	enc.End()

	enc.I32Const(0)
	enc.LocalSet(locI)
	enc.Block(wasm.BlockEmpty())
	enc.Loop(wasm.BlockEmpty())
	enc.LocalGet(locI)
	enc.LocalGet(locPathLen)
	enc.I32GeU()
	enc.BrIf(1)
	enc.LocalGet(locI)
	enc.LocalGet(locData)
	enc.LocalGet(locOff)
	enc.LocalGet(locI)
	enc.I32Add()
	enc.ArrayGetU(bytesIdx)
	enc.I32Store8(0, 0)
	enc.LocalGet(locI)
	enc.I32Const(1)
	enc.I32Add()
	enc.LocalSet(locI)
	enc.Br(0)
	enc.End()
	enc.End()

	enc.I32Const(0)
	enc.LocalGet(locPathLen)
	enc.I32Const(0)
	enc.I32Const(0)
	enc.Call(readFile)
	enc.LocalSet(locN)

	// n < 0 → (nil, false)
	enc.LocalGet(locN)
	enc.I32Const(0)
	enc.I32LtS()
	enc.If(wasm.BlockEmpty())
	enc.RefNull(wasm.TypeIndexHeap(sliceIdx))
	enc.I32Const(0)
	enc.Return()
	enc.End()

	// n == 0 → (empty slice, true)
	enc.LocalGet(locN)
	enc.I32Eqz()
	enc.If(wasm.BlockEmpty())
	enc.I32Const(0)
	enc.ArrayNewDefault(bytesIdx)
	enc.I32Const(0)
	enc.I32Const(0)
	enc.I32Const(0)
	enc.StructNew(sliceIdx)
	enc.I32Const(1)
	enc.Return()
	enc.End()

	// Grow for file bytes (overwrite path buffer at 0). Cap at 10 MiB.
	enc.LocalGet(locN)
	enc.I32Const(10 << 20)
	enc.I32GtU()
	enc.If(wasm.BlockEmpty())
	enc.RefNull(wasm.TypeIndexHeap(sliceIdx))
	enc.I32Const(0)
	enc.Return()
	enc.End()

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

	// Re-copy path then read into offset 0.
	enc.I32Const(0)
	enc.LocalSet(locI)
	enc.Block(wasm.BlockEmpty())
	enc.Loop(wasm.BlockEmpty())
	enc.LocalGet(locI)
	enc.LocalGet(locPathLen)
	enc.I32GeU()
	enc.BrIf(1)
	enc.LocalGet(locI)
	enc.LocalGet(locData)
	enc.LocalGet(locOff)
	enc.LocalGet(locI)
	enc.I32Add()
	enc.ArrayGetU(bytesIdx)
	enc.I32Store8(0, 0)
	enc.LocalGet(locI)
	enc.I32Const(1)
	enc.I32Add()
	enc.LocalSet(locI)
	enc.Br(0)
	enc.End()
	enc.End()

	enc.I32Const(0)
	enc.LocalGet(locPathLen)
	enc.I32Const(0)
	enc.LocalGet(locN)
	enc.Call(readFile)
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
	enc.LocalGet(locN)
	enc.StructNew(sliceIdx)
	enc.I32Const(1)

	locals := []wasm.Local{
		{Count: 1, Type: bytesRef},   // data
		{Count: 5, Type: wasm.I32()}, // off, pathLen, i, n, j
		{Count: 1, Type: bytesRef},   // arr
	}
	_ = sliceRef
	return wasm.CodeFrom(locals, enc)
}
