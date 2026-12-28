// Host imports and thin wrappers for lazy Error.stack + pclntab traceback.
// Linked with public_stubs when Caller/Callers/Stack/FuncForPC are reachable.
package runtime

// stackWalk captures the current Wasm call stack via the JS host
// (Error.stack), skips the first skip Wasm frames, caches the rest, and
// returns how many frames were cached. Indexed accessors below read that cache.
func stackWalk(skip int32) int32

func stackPC(i int32) uint32
func stackLine(i int32) int32
func stackEntry(i int32) uint32

// stackNameBytes / stackFileBytes copy UTF-8 into linear memory (getArg style).
// max=0 queries length. Codegen fills stackName / stackFile into Go strings.
func stackNameBytes(i, ptr, max int32) int32
func stackFileBytes(i, ptr, max int32) int32
func stackName(i int32) string
func stackFile(i int32) string

// stackLookup* resolves a raw module byte-offset PC via wasmgc.pclntab.
func stackLookupLine(pc uint32) int32
func stackLookupEntry(pc uint32) uint32
func stackLookupNameBytes(pc uint32, ptr, max int32) int32
func stackLookupFileBytes(pc uint32, ptr, max int32) int32
func stackLookupName(pc uint32) string
func stackLookupFile(pc uint32) string

// notePanicStack snapshots Wasm PCs at throw time so recover+Caller can
// report the panic site after EH moves the frame PC to the catch handler.
func notePanicStack()
func clearPanicStack()
