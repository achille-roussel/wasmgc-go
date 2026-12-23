package codegen

import (
	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

func (g *gen) hostFSFill(name string) bool {
	f := g.m.LookupFunc(name)
	return f != nil && emptyPrintBody(f)
}

func (g *gen) anyHostFSFill() bool {
	for _, name := range hostFSFillNames {
		if g.hostFSFill(name) {
			return true
		}
	}
	return false
}

var hostFSFillNames = []string{
	"runtime.HostHasFS", "runtime.HostOpen", "runtime.HostClose",
	"runtime.HostRead", "runtime.HostWrite", "runtime.HostStat",
	"runtime.HostFstat", "runtime.HostReadDir", "runtime.HostMkdir",
	"runtime.HostMkdirAll", "runtime.HostRemove", "runtime.HostRemoveAll",
	"runtime.HostRename", "runtime.HostGetwd", "runtime.HostChdir",
	"runtime.HostTempDir", "runtime.HostMkdtemp", "runtime.HostMktemp",
	"runtime.HostReadlink", "runtime.HostEnvList", "runtime.HostStdinRead",
}

func (g *gen) hostFSImportFor(fill string) string {
	switch fill {
	case "runtime.HostHasFS":
		return "runtime.fsHas"
	case "runtime.HostOpen":
		return "runtime.fsOpen"
	case "runtime.HostClose":
		return "runtime.fsClose"
	case "runtime.HostRead":
		return "runtime.fsRead"
	case "runtime.HostWrite":
		return "runtime.fsWrite"
	case "runtime.HostStat":
		return "runtime.fsStat"
	case "runtime.HostFstat":
		return "runtime.fsFstat"
	case "runtime.HostReadDir":
		return "runtime.fsReadDir"
	case "runtime.HostMkdir":
		return "runtime.fsMkdir"
	case "runtime.HostMkdirAll":
		return "runtime.fsMkdirAll"
	case "runtime.HostRemove":
		return "runtime.fsRemove"
	case "runtime.HostRemoveAll":
		return "runtime.fsRemoveAll"
	case "runtime.HostRename":
		return "runtime.fsRename"
	case "runtime.HostGetwd":
		return "runtime.fsGetwd"
	case "runtime.HostChdir":
		return "runtime.fsChdir"
	case "runtime.HostTempDir":
		return "runtime.fsTempDir"
	case "runtime.HostMkdtemp":
		return "runtime.fsMkdtemp"
	case "runtime.HostMktemp":
		return "runtime.fsMktemp"
	case "runtime.HostReadlink":
		return "runtime.fsReadlink"
	case "runtime.HostEnvList":
		return "runtime.envList"
	case "runtime.HostStdinRead":
		return "runtime.stdinReadHost"
	}
	return ""
}

func (g *gen) emitGrow(enc *wasm.Encoder, locNeed uint32) {
	enc.Block(wasm.BlockEmpty())
	enc.Loop(wasm.BlockEmpty())
	enc.MemorySize()
	enc.I32Const(65536)
	enc.I32Mul()
	enc.LocalGet(locNeed)
	enc.I32GeU()
	enc.BrIf(1)
	enc.I32Const(1)
	enc.MemoryGrow()
	enc.Drop()
	enc.Br(0)
	enc.End()
	enc.End()
}

func (g *gen) emitLoadString(enc *wasm.Encoder, strIdx, locStr, locData, locOff, locLen uint32) {
	enc.LocalGet(locStr)
	enc.StructGet(strIdx, 0)
	enc.LocalSet(locData)
	enc.LocalGet(locStr)
	enc.StructGet(strIdx, 1)
	enc.LocalSet(locOff)
	enc.LocalGet(locStr)
	enc.StructGet(strIdx, 2)
	enc.LocalSet(locLen)
}

func (g *gen) emitCopyString(enc *wasm.Encoder, strIdx, bytesIdx, locStr, locData, locOff, locLen, locI, dest uint32) {
	g.emitCopyStringAt(enc, strIdx, bytesIdx, locStr, locData, locOff, locLen, locI, false, dest)
}

func (g *gen) emitCopyStringLocal(enc *wasm.Encoder, strIdx, bytesIdx, locStr, locData, locOff, locLen, locI, destLocal uint32) {
	g.emitCopyStringAt(enc, strIdx, bytesIdx, locStr, locData, locOff, locLen, locI, true, destLocal)
}

func (g *gen) emitCopyStringAt(enc *wasm.Encoder, strIdx, bytesIdx, locStr, locData, locOff, locLen, locI uint32, destLocal bool, dest uint32) {
	g.emitLoadString(enc, strIdx, locStr, locData, locOff, locLen)
	enc.I32Const(0)
	enc.LocalSet(locI)
	enc.Block(wasm.BlockEmpty())
	enc.Loop(wasm.BlockEmpty())
	enc.LocalGet(locI)
	enc.LocalGet(locLen)
	enc.I32GeU()
	enc.BrIf(1)
	if destLocal {
		enc.LocalGet(dest)
	} else {
		enc.I32Const(int32(dest))
	}
	enc.LocalGet(locI)
	enc.I32Add()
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
}

func (g *gen) emitStringFromMem(enc *wasm.Encoder, strIdx, bytesIdx, locN, locJ, locArr uint32) {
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
}

func (g *gen) emitErrnoPair(enc *wasm.Encoder, locN uint32) {
	enc.LocalGet(locN)
	enc.I32Const(0)
	enc.I32LtS()
	enc.If(wasm.BlockEmpty())
	enc.I32Const(0)
	enc.I32Const(0)
	enc.LocalGet(locN)
	enc.I32Sub()
	enc.Return()
	enc.End()
}

func (g *gen) bodyHostHasFS() wasm.Code {
	enc := wasm.NewEncoder()
	enc.Call(g.funcs["runtime.fsHas"])
	enc.I32Const(0)
	enc.I32Ne()
	return wasm.CodeFrom(nil, enc)
}

func (g *gen) bodyHostOpen() wasm.Code {
	strIdx := g.types.ByName["$go.string"]
	bytesIdx := g.types.ByName["$go.bytes"]
	enc := wasm.NewEncoder()
	const (
		locPath = 0
		locFlag = 1
		locPerm = 2
		locData = 3
		locOff  = 4
		locLen  = 5
		locI    = 6
		locN    = 7
	)
	bytesRef := wasm.Ref(wasm.TypeIndexHeap(bytesIdx))
	g.emitLoadString(enc, strIdx, locPath, locData, locOff, locLen)
	g.emitGrow(enc, locLen)
	g.emitCopyString(enc, strIdx, bytesIdx, locPath, locData, locOff, locLen, locI, 0)
	enc.I32Const(0)
	enc.LocalGet(locLen)
	enc.LocalGet(locFlag)
	enc.LocalGet(locPerm)
	enc.Call(g.funcs["runtime.fsOpen"])
	enc.LocalSet(locN)
	g.emitErrnoPair(enc, locN)
	enc.LocalGet(locN)
	enc.I32Const(0)
	locals := []wasm.Local{
		{Count: 1, Type: bytesRef},
		{Count: 4, Type: wasm.I32()},
	}
	return wasm.CodeFrom(locals, enc)
}

func (g *gen) bodyHostClose() wasm.Code {
	enc := wasm.NewEncoder()
	enc.LocalGet(0)
	enc.Call(g.funcs["runtime.fsClose"])
	enc.LocalSet(1)
	enc.LocalGet(1)
	enc.I32Const(0)
	enc.I32LtS()
	enc.If(wasm.BlockEmpty())
	enc.I32Const(0)
	enc.LocalGet(1)
	enc.I32Sub()
	enc.Return()
	enc.End()
	enc.I32Const(0)
	return wasm.CodeFrom([]wasm.Local{{Count: 1, Type: wasm.I32()}}, enc)
}

func (g *gen) bodyHostRW(write bool) wasm.Code {
	sliceIdx := g.types.ByName["$go.slice.i8"]
	bytesIdx := g.types.ByName["$go.bytes"]
	enc := wasm.NewEncoder()
	const (
		locFD   = 0
		locP    = 1
		locOff  = 2
		locData = 3
		locSOff = 4
		locLen  = 5
		locI    = 6
		locN    = 7
	)
	bytesRef := wasm.Ref(wasm.TypeIndexHeap(bytesIdx))
	sliceRef := wasm.RefNull(wasm.TypeIndexHeap(sliceIdx))
	_ = sliceRef

	enc.LocalGet(locP)
	enc.RefIsNull()
	enc.If(wasm.BlockEmpty())
	enc.I32Const(0)
	enc.I32Const(0)
	enc.Return()
	enc.End()

	enc.LocalGet(locP)
	enc.StructGet(sliceIdx, 0)
	enc.LocalSet(locData)
	enc.LocalGet(locP)
	enc.StructGet(sliceIdx, 1)
	enc.LocalSet(locSOff)
	enc.LocalGet(locP)
	enc.StructGet(sliceIdx, 2)
	enc.LocalSet(locLen)

	g.emitGrow(enc, locLen)
	enc.I32Const(0)
	enc.LocalSet(locI)
	enc.Block(wasm.BlockEmpty())
	enc.Loop(wasm.BlockEmpty())
	enc.LocalGet(locI)
	enc.LocalGet(locLen)
	enc.I32GeU()
	enc.BrIf(1)
	enc.LocalGet(locI)
	enc.LocalGet(locData)
	enc.LocalGet(locSOff)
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

	enc.LocalGet(locFD)
	enc.I32Const(0)
	enc.LocalGet(locLen)
	enc.LocalGet(locOff)
	enc.I32WrapI64()
	if write {
		enc.Call(g.funcs["runtime.fsWrite"])
	} else {
		enc.Call(g.funcs["runtime.fsRead"])
	}
	enc.LocalSet(locN)
	g.emitErrnoPair(enc, locN)

	if !write {
		enc.I32Const(0)
		enc.LocalSet(locI)
		enc.Block(wasm.BlockEmpty())
		enc.Loop(wasm.BlockEmpty())
		enc.LocalGet(locI)
		enc.LocalGet(locN)
		enc.I32GeU()
		enc.BrIf(1)
		enc.LocalGet(locData)
		enc.LocalGet(locSOff)
		enc.LocalGet(locI)
		enc.I32Add()
		enc.LocalGet(locI)
		enc.I32Load8U(0, 0)
		enc.ArraySet(bytesIdx)
		enc.LocalGet(locI)
		enc.I32Const(1)
		enc.I32Add()
		enc.LocalSet(locI)
		enc.Br(0)
		enc.End()
		enc.End()
	}

	enc.LocalGet(locN)
	enc.I32Const(0)
	locals := []wasm.Local{
		{Count: 1, Type: bytesRef},
		{Count: 4, Type: wasm.I32()},
	}
	return wasm.CodeFrom(locals, enc)
}

func (g *gen) bodyHostStdinRead() wasm.Code {
	sliceIdx := g.types.ByName["$go.slice.i8"]
	bytesIdx := g.types.ByName["$go.bytes"]
	enc := wasm.NewEncoder()
	const (
		locP    = 0
		locData = 1
		locSOff = 2
		locLen  = 3
		locI    = 4
		locN    = 5
	)
	bytesRef := wasm.Ref(wasm.TypeIndexHeap(bytesIdx))

	enc.LocalGet(locP)
	enc.RefIsNull()
	enc.If(wasm.BlockEmpty())
	enc.I32Const(0)
	enc.I32Const(0)
	enc.Return()
	enc.End()
	enc.LocalGet(locP)
	enc.StructGet(sliceIdx, 0)
	enc.LocalSet(locData)
	enc.LocalGet(locP)
	enc.StructGet(sliceIdx, 1)
	enc.LocalSet(locSOff)
	enc.LocalGet(locP)
	enc.StructGet(sliceIdx, 2)
	enc.LocalSet(locLen)
	g.emitGrow(enc, locLen)
	enc.I32Const(0)
	enc.LocalGet(locLen)
	enc.Call(g.funcs["runtime.stdinReadHost"])
	enc.LocalSet(locN)
	g.emitErrnoPair(enc, locN)
	enc.I32Const(0)
	enc.LocalSet(locI)
	enc.Block(wasm.BlockEmpty())
	enc.Loop(wasm.BlockEmpty())
	enc.LocalGet(locI)
	enc.LocalGet(locN)
	enc.I32GeU()
	enc.BrIf(1)
	enc.LocalGet(locData)
	enc.LocalGet(locSOff)
	enc.LocalGet(locI)
	enc.I32Add()
	enc.LocalGet(locI)
	enc.I32Load8U(0, 0)
	enc.ArraySet(bytesIdx)
	enc.LocalGet(locI)
	enc.I32Const(1)
	enc.I32Add()
	enc.LocalSet(locI)
	enc.Br(0)
	enc.End()
	enc.End()
	enc.LocalGet(locN)
	enc.I32Const(0)
	return wasm.CodeFrom([]wasm.Local{
		{Count: 1, Type: bytesRef},
		{Count: 4, Type: wasm.I32()},
	}, enc)
}

func (g *gen) bodyHostPathErr(importName string) wasm.Code {
	strIdx := g.types.ByName["$go.string"]
	bytesIdx := g.types.ByName["$go.bytes"]
	enc := wasm.NewEncoder()
	const (
		locPath = 0
		locData = 1
		locOff  = 2
		locLen  = 3
		locI    = 4
		locN    = 5
	)
	bytesRef := wasm.Ref(wasm.TypeIndexHeap(bytesIdx))
	g.emitLoadString(enc, strIdx, locPath, locData, locOff, locLen)
	g.emitGrow(enc, locLen)
	g.emitCopyString(enc, strIdx, bytesIdx, locPath, locData, locOff, locLen, locI, 0)
	enc.I32Const(0)
	enc.LocalGet(locLen)
	enc.Call(g.funcs[importName])
	enc.LocalSet(locN)
	enc.LocalGet(locN)
	enc.I32Const(0)
	enc.I32LtS()
	enc.If(wasm.BlockEmpty())
	enc.I32Const(0)
	enc.LocalGet(locN)
	enc.I32Sub()
	enc.Return()
	enc.End()
	enc.I32Const(0)
	return wasm.CodeFrom([]wasm.Local{
		{Count: 1, Type: bytesRef},
		{Count: 4, Type: wasm.I32()},
	}, enc)
}

func (g *gen) bodyHostPathPerm(importName string) wasm.Code {
	strIdx := g.types.ByName["$go.string"]
	bytesIdx := g.types.ByName["$go.bytes"]
	enc := wasm.NewEncoder()
	const (
		locPath = 0
		locPerm = 1
		locData = 2
		locOff  = 3
		locLen  = 4
		locI    = 5
		locN    = 6
	)
	bytesRef := wasm.Ref(wasm.TypeIndexHeap(bytesIdx))
	g.emitLoadString(enc, strIdx, locPath, locData, locOff, locLen)
	g.emitGrow(enc, locLen)
	g.emitCopyString(enc, strIdx, bytesIdx, locPath, locData, locOff, locLen, locI, 0)
	enc.I32Const(0)
	enc.LocalGet(locLen)
	enc.LocalGet(locPerm)
	enc.Call(g.funcs[importName])
	enc.LocalSet(locN)
	enc.LocalGet(locN)
	enc.I32Const(0)
	enc.I32LtS()
	enc.If(wasm.BlockEmpty())
	enc.I32Const(0)
	enc.LocalGet(locN)
	enc.I32Sub()
	enc.Return()
	enc.End()
	enc.I32Const(0)
	return wasm.CodeFrom([]wasm.Local{
		{Count: 1, Type: bytesRef},
		{Count: 4, Type: wasm.I32()},
	}, enc)
}

func (g *gen) bodyHostRename() wasm.Code {
	strIdx := g.types.ByName["$go.string"]
	bytesIdx := g.types.ByName["$go.bytes"]
	enc := wasm.NewEncoder()
	const (
		locOld  = 0
		locNew  = 1
		locData = 2
		locOff  = 3
		locLen  = 4
		locI    = 5
		locN    = 6
		locLen2 = 7
		locNeed = 8
	)
	bytesRef := wasm.Ref(wasm.TypeIndexHeap(bytesIdx))
	g.emitLoadString(enc, strIdx, locOld, locData, locOff, locLen)
	enc.LocalGet(locNew)
	enc.StructGet(strIdx, 2)
	enc.LocalSet(locLen2)
	enc.LocalGet(locLen)
	enc.LocalGet(locLen2)
	enc.I32Add()
	enc.LocalSet(locNeed)
	g.emitGrow(enc, locNeed)
	g.emitCopyString(enc, strIdx, bytesIdx, locOld, locData, locOff, locLen, locI, 0)
	g.emitCopyStringLocal(enc, strIdx, bytesIdx, locNew, locData, locOff, locLen2, locI, locLen)
	enc.I32Const(0)
	enc.LocalGet(locLen)
	enc.LocalGet(locLen)
	enc.LocalGet(locLen2)
	enc.Call(g.funcs["runtime.fsRename"])
	enc.LocalSet(locN)
	enc.LocalGet(locN)
	enc.I32Const(0)
	enc.I32LtS()
	enc.If(wasm.BlockEmpty())
	enc.I32Const(0)
	enc.LocalGet(locN)
	enc.I32Sub()
	enc.Return()
	enc.End()
	enc.I32Const(0)
	return wasm.CodeFrom([]wasm.Local{
		{Count: 1, Type: bytesRef},
		{Count: 6, Type: wasm.I32()},
	}, enc)
}

func (g *gen) bodyHostQueryPath(importName string, follow bool) wasm.Code {
	strIdx := g.types.ByName["$go.string"]
	bytesIdx := g.types.ByName["$go.bytes"]
	enc := wasm.NewEncoder()
	// HostStat has (path, follow); HostReadDir/HostReadlink have (path).
	base := uint32(1)
	if follow {
		base = 2
	}
	locPath := uint32(0)
	locArg := uint32(1)
	locData := base
	locOff := base + 1
	locLen := base + 2
	locI := base + 3
	locN := base + 4
	locJ := base + 5
	locArr := base + 6
	locNeed := base + 7
	bytesRef := wasm.Ref(wasm.TypeIndexHeap(bytesIdx))
	g.emitLoadString(enc, strIdx, locPath, locData, locOff, locLen)
	g.emitGrow(enc, locLen)
	g.emitCopyString(enc, strIdx, bytesIdx, locPath, locData, locOff, locLen, locI, 0)
	enc.I32Const(0)
	enc.LocalGet(locLen)
	if follow {
		enc.LocalGet(locArg)
	}
	enc.I32Const(0)
	enc.I32Const(0)
	enc.Call(g.funcs[importName])
	enc.LocalSet(locN)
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
	enc.LocalGet(locN)
	enc.I32Sub()
	enc.Return()
	enc.End()
	enc.LocalGet(locLen)
	enc.LocalGet(locN)
	enc.I32Add()
	enc.LocalSet(locNeed)
	g.emitGrow(enc, locNeed)
	g.emitCopyString(enc, strIdx, bytesIdx, locPath, locData, locOff, locLen, locI, 0)
	enc.I32Const(0)
	enc.LocalGet(locLen)
	if follow {
		enc.LocalGet(locArg)
	}
	enc.LocalGet(locLen)
	enc.LocalGet(locN)
	enc.Call(g.funcs[importName])
	enc.Drop()
	// result bytes sit at locLen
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
	enc.LocalGet(locLen)
	enc.LocalGet(locJ)
	enc.I32Add()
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
	enc.I32Const(0)
	return wasm.CodeFrom([]wasm.Local{
		{Count: 1, Type: bytesRef},
		{Count: 5, Type: wasm.I32()},
		{Count: 1, Type: bytesRef},
		{Count: 1, Type: wasm.I32()},
	}, enc)
}

func (g *gen) bodyHostQueryFD() wasm.Code {
	strIdx := g.types.ByName["$go.string"]
	bytesIdx := g.types.ByName["$go.bytes"]
	enc := wasm.NewEncoder()
	const (
		locFD  = 0
		locArr = 1
		locN   = 2
		locJ   = 3
	)
	bytesRef := wasm.Ref(wasm.TypeIndexHeap(bytesIdx))
	enc.LocalGet(locFD)
	enc.I32Const(0)
	enc.I32Const(0)
	enc.Call(g.funcs["runtime.fsFstat"])
	enc.LocalSet(locN)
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
	enc.LocalGet(locN)
	enc.I32Sub()
	enc.Return()
	enc.End()
	g.emitGrow(enc, locN)
	enc.LocalGet(locFD)
	enc.I32Const(0)
	enc.LocalGet(locN)
	enc.Call(g.funcs["runtime.fsFstat"])
	enc.Drop()
	g.emitStringFromMem(enc, strIdx, bytesIdx, locN, locJ, locArr)
	enc.I32Const(0)
	return wasm.CodeFrom([]wasm.Local{
		{Count: 1, Type: bytesRef},
		{Count: 2, Type: wasm.I32()},
	}, enc)
}

func (g *gen) bodyHostQuery0(importName string) wasm.Code {
	strIdx := g.types.ByName["$go.string"]
	bytesIdx := g.types.ByName["$go.bytes"]
	enc := wasm.NewEncoder()
	const (
		locArr = 0
		locN   = 1
		locJ   = 2
	)
	bytesRef := wasm.Ref(wasm.TypeIndexHeap(bytesIdx))
	enc.I32Const(0)
	enc.I32Const(0)
	enc.Call(g.funcs[importName])
	enc.LocalSet(locN)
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
	enc.LocalGet(locN)
	enc.I32Sub()
	enc.Return()
	enc.End()
	g.emitGrow(enc, locN)
	enc.I32Const(0)
	enc.LocalGet(locN)
	enc.Call(g.funcs[importName])
	enc.Drop()
	g.emitStringFromMem(enc, strIdx, bytesIdx, locN, locJ, locArr)
	enc.I32Const(0)
	return wasm.CodeFrom([]wasm.Local{
		{Count: 1, Type: bytesRef},
		{Count: 2, Type: wasm.I32()},
	}, enc)
}

func (g *gen) bodyHostTwoPath(importName string) wasm.Code {
	strIdx := g.types.ByName["$go.string"]
	bytesIdx := g.types.ByName["$go.bytes"]
	enc := wasm.NewEncoder()
	const (
		locA    = 0
		locB    = 1
		locData = 2
		locOff  = 3
		locLen  = 4
		locI    = 5
		locN    = 6
		locJ    = 7
		locArr  = 8
		locLen2 = 9
		locNeed = 10
	)
	bytesRef := wasm.Ref(wasm.TypeIndexHeap(bytesIdx))
	g.emitLoadString(enc, strIdx, locA, locData, locOff, locLen)
	enc.LocalGet(locB)
	enc.StructGet(strIdx, 2)
	enc.LocalSet(locLen2)
	enc.LocalGet(locLen)
	enc.LocalGet(locLen2)
	enc.I32Add()
	enc.LocalSet(locNeed)
	g.emitGrow(enc, locNeed)
	g.emitCopyString(enc, strIdx, bytesIdx, locA, locData, locOff, locLen, locI, 0)
	g.emitCopyStringLocal(enc, strIdx, bytesIdx, locB, locData, locOff, locLen2, locI, locLen)
	enc.I32Const(0)
	enc.LocalGet(locLen)
	enc.LocalGet(locLen)
	enc.LocalGet(locLen2)
	enc.I32Const(0)
	enc.I32Const(0)
	enc.Call(g.funcs[importName])
	enc.LocalSet(locN)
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
	enc.LocalGet(locN)
	enc.I32Sub()
	enc.Return()
	enc.End()
	enc.LocalGet(locNeed)
	enc.LocalGet(locN)
	enc.I32Add()
	enc.LocalSet(locNeed)
	g.emitGrow(enc, locNeed)
	g.emitCopyString(enc, strIdx, bytesIdx, locA, locData, locOff, locLen, locI, 0)
	g.emitCopyStringLocal(enc, strIdx, bytesIdx, locB, locData, locOff, locLen2, locI, locLen)
	enc.LocalGet(locLen)
	enc.LocalGet(locLen2)
	enc.I32Add()
	enc.LocalSet(locI) // out ptr temp reuse
	enc.I32Const(0)
	enc.LocalGet(locLen)
	enc.LocalGet(locLen)
	enc.LocalGet(locLen2)
	enc.LocalGet(locI)
	enc.LocalGet(locN)
	enc.Call(g.funcs[importName])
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
	enc.LocalGet(locI)
	enc.LocalGet(locJ)
	enc.I32Add()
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
	enc.I32Const(0)
	return wasm.CodeFrom([]wasm.Local{
		{Count: 1, Type: bytesRef},
		{Count: 5, Type: wasm.I32()},
		{Count: 1, Type: bytesRef},
		{Count: 2, Type: wasm.I32()},
	}, enc)
}

func (g *gen) bodyHostMktemp() wasm.Code {
	strIdx := g.types.ByName["$go.string"]
	bytesIdx := g.types.ByName["$go.bytes"]
	enc := wasm.NewEncoder()
	const (
		locA    = 0
		locB    = 1
		locData = 2
		locOff  = 3
		locLen  = 4
		locI    = 5
		locN    = 6
		locJ    = 7
		locArr  = 8
		locLen2 = 9
		locNeed = 10
		locOut  = 11
		locPath = 12
	)
	bytesRef := wasm.Ref(wasm.TypeIndexHeap(bytesIdx))
	g.emitLoadString(enc, strIdx, locA, locData, locOff, locLen)
	enc.LocalGet(locB)
	enc.StructGet(strIdx, 2)
	enc.LocalSet(locLen2)
	enc.LocalGet(locLen)
	enc.LocalGet(locLen2)
	enc.I32Add()
	enc.LocalSet(locNeed)
	g.emitGrow(enc, locNeed)
	g.emitCopyString(enc, strIdx, bytesIdx, locA, locData, locOff, locLen, locI, 0)
	g.emitCopyStringLocal(enc, strIdx, bytesIdx, locB, locData, locOff, locLen2, locI, locLen)
	enc.I32Const(0)
	enc.LocalGet(locLen)
	enc.LocalGet(locLen)
	enc.LocalGet(locLen2)
	enc.I32Const(0)
	enc.I32Const(0)
	enc.Call(g.funcs["runtime.fsMktemp"])
	enc.LocalSet(locN)
	enc.LocalGet(locN)
	enc.I32Const(0)
	enc.I32LtS()
	enc.If(wasm.BlockEmpty())
	enc.I32Const(0)
	enc.ArrayNewDefault(bytesIdx)
	enc.I32Const(0)
	enc.I32Const(0)
	enc.StructNew(strIdx)
	enc.I32Const(-1)
	enc.I32Const(0)
	enc.LocalGet(locN)
	enc.I32Sub()
	enc.Return()
	enc.End()
	// max=0 creates once and returns the path length.
	enc.LocalGet(locN)
	enc.LocalSet(locOut) // path length
	enc.LocalGet(locNeed)
	enc.LocalGet(locOut)
	enc.I32Add()
	enc.LocalSet(locNeed)
	g.emitGrow(enc, locNeed)
	g.emitCopyString(enc, strIdx, bytesIdx, locA, locData, locOff, locLen, locI, 0)
	g.emitCopyStringLocal(enc, strIdx, bytesIdx, locB, locData, locOff, locLen2, locI, locLen)
	enc.LocalGet(locLen)
	enc.LocalGet(locLen2)
	enc.I32Add()
	enc.LocalSet(locPath)
	enc.I32Const(0)
	enc.LocalGet(locLen)
	enc.LocalGet(locLen)
	enc.LocalGet(locLen2)
	enc.LocalGet(locPath)
	enc.LocalGet(locOut)
	enc.Call(g.funcs["runtime.fsMktemp"])
	enc.LocalSet(locN) // fd
	enc.LocalGet(locOut)
	enc.ArrayNewDefault(bytesIdx)
	enc.LocalSet(locArr)
	enc.I32Const(0)
	enc.LocalSet(locJ)
	enc.Block(wasm.BlockEmpty())
	enc.Loop(wasm.BlockEmpty())
	enc.LocalGet(locJ)
	enc.LocalGet(locOut)
	enc.I32GeU()
	enc.BrIf(1)
	enc.LocalGet(locArr)
	enc.LocalGet(locJ)
	enc.LocalGet(locPath)
	enc.LocalGet(locJ)
	enc.I32Add()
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
	enc.LocalGet(locOut)
	enc.StructNew(strIdx)
	enc.LocalGet(locN)
	enc.I32Const(0)
	return wasm.CodeFrom([]wasm.Local{
		{Count: 1, Type: bytesRef},
		{Count: 5, Type: wasm.I32()},
		{Count: 1, Type: bytesRef},
		{Count: 4, Type: wasm.I32()},
	}, enc)
}
