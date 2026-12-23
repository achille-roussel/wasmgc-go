//go:build wasmgc_finroots

// Finalizer stack/global root tracking for the fake GC in public_stubs.go.
// Linked only when registerFinalizer is live (EnsurePublic+needFin), so fmt
// hello does not pull root instrumentation. The build tag keeps this file out
// of normal package runtime loads from the materialized GOROOT; EnsurePublic
// typechecks the source directly and strips the stub bodies from public_stubs.
// No unsafe / reflect: WasmGC iface values are $go.iface refs; field keep uses
// lowerer-emitted edges (registerFinEdge). Maps are OK here — finroots is
// gated out of fmt hello; O(n) keep-set rebuild avoids O(n²) GC on gcstring.
package runtime

// rootFrame is one function's fin-root slots. Frames are identified by id so
// concurrent goroutines (deferfin) can leave without clobbering each other.
type rootFrame struct {
	id    int32
	slots []any
}

var (
	rootFrames []rootFrame
	frameGen   int32
	// curFrame is the most recently entered frame id for this JSPI turn.
	// Concurrent gosched may interleave; setRoot uses the frame matching
	// curFrame, falling back to the topmost frame.
	curFrame int32
)

// globalSlots are package vars keyed by compile-time setGlobalRoot ids.
// globalExtras holds unkeyed roots from noteGlobal.
var (
	globalSlots  []any
	globalExtras []any
)

// finEdges records kid→parent keep edges (SetFinalizer on x.f → edge(f,x)).
// finSlotEdges keeps kid while globalSlots[slot] != nil (issue54343 method
// values — func parents are uncomparable so anyEq cannot match them).
var (
	finEdges     [][2]any
	finSlotEdges []finSlotEdge
)

type finSlotEdge struct {
	kid  any
	slot int
}

// keepSet is rebuilt once per GC() drain so finRootsKeep is O(1) amortized
// instead of O(n_roots) per finalizer (gcstring: 10k finals × 10k roots).
// keepList mirrors keepSet for anyEq fallback when an iface key is not
// reliably hashable (issue46725 pointer/slice ifaces).
// slotKeepKids mirrors finSlotEdges whose globalSlots[slot] is live — checked
// with anyEq because some iface keys (method-value receivers) are unreliable
// as map keys under the late-linked map runtime (issue54343).
var (
	keepSet      map[any]bool
	keepList     []any
	keepSetOn    bool
	slotKeepKids []any
)

func finRootsActive() bool { return true }

// enterRootFrame pushes a frame and returns its id for leaveRootFrame.
func enterRootFrame() int32 {
	frameGen++
	if frameGen <= 0 {
		frameGen = 1
	}
	id := frameGen
	rootFrames = append(rootFrames, rootFrame{id: id})
	curFrame = id
	return id
}

func leaveRootFrame(id int32) {
	for i := len(rootFrames) - 1; i >= 0; i-- {
		if rootFrames[i].id == id {
			rootFrames = append(rootFrames[:i], rootFrames[i+1:]...)
			break
		}
	}
	if n := len(rootFrames); n > 0 {
		curFrame = rootFrames[n-1].id
	} else {
		curFrame = 0
	}
}

func frameIndex() int {
	if len(rootFrames) == 0 {
		return -1
	}
	for i := len(rootFrames) - 1; i >= 0; i-- {
		if rootFrames[i].id == curFrame {
			return i
		}
	}
	return len(rootFrames) - 1
}

// noteRoot appends x to the current frame and returns its slot index.
func noteRoot(x any) int {
	i := frameIndex()
	if i < 0 {
		return -1
	}
	rootFrames[i].slots = append(rootFrames[i].slots, x)
	return len(rootFrames[i].slots) - 1
}

func setRoot(i int, x any) {
	if i < 0 {
		return
	}
	fi := frameIndex()
	if fi < 0 {
		return
	}
	fr := &rootFrames[fi]
	for len(fr.slots) <= i {
		fr.slots = append(fr.slots, nil)
	}
	fr.slots[i] = x
}

// setRoot2 stores parent+one pointer field so GC sees both and KeepAlive(parent)
// clears the whole slot (issue30476 / stackobj).
func setRoot2(i int, parent, kid any) {
	setRoot(i, []any{parent, kid})
}

func clearRoot(i int) {
	setRoot(i, nil)
}

// rootBundleStart stores {parent} as a []any bundle in slot i; rootBundleAdd
// appends container elements so markReachable keeps them without reflect
// (issue46725: s[0] reachable only through an iface-held []*T).
func rootBundleStart(i int, parent any, n int) {
	b := make([]any, 1, 1+n)
	b[0] = parent
	setRoot(i, b)
}

func rootBundleAdd(i int, x any) {
	if i < 0 || x == nil {
		return
	}
	fi := frameIndex()
	if fi < 0 {
		return
	}
	fr := &rootFrames[fi]
	if i >= len(fr.slots) {
		return
	}
	if b, ok := fr.slots[i].([]any); ok {
		fr.slots[i] = append(b, x)
	}
}

func anyEq(a, b any) bool {
	if a == nil || b == nil {
		return a == b
	}
	// []any and func values are uncomparable — never use == on them
	// (issue54343 method-value globals panic on func==func).
	switch a.(type) {
	case []any:
		return false
	}
	switch b.(type) {
	case []any:
		return false
	}
	return anyEqCmp(a, b)
}

func anyEqCmp(a, b any) (eq bool) {
	defer func() {
		if recover() != nil {
			eq = false
		}
	}()
	return a == b
}

// noteGlobal appends x to the unkeyed global root list. Prefer setGlobalRoot
// for package vars that can be overwritten with nil. Slice elements are walked
// at keep-set rebuild time — do not expand into extras (O(n²) on gcstring).
func noteGlobal(x any) {
	addGlobal(x)
}

func addGlobal(x any) {
	for i, g := range globalExtras {
		if anyEq(g, x) {
			globalExtras[i] = x
			return
		}
	}
	globalExtras = append(globalExtras, x)
}

// setGlobalRoot stores x at a stable compile-time slot (package var overwrite /
// nil clear for issue54343 method values). Slice elements stay inside the
// stored value; markReachable walks them during finRootsBeginGC.
func setGlobalRoot(id int, x any) {
	if id < 0 {
		return
	}
	for len(globalSlots) <= id {
		globalSlots = append(globalSlots, nil)
	}
	globalSlots[id] = x
}

// clearGlobalRoot nils a slot without boxing (typed-nil func in an any is a
// non-nil iface and would keep finSlotEdges live — issue54343 m=nil).
func clearGlobalRoot(id int) {
	if id < 0 {
		return
	}
	if id < len(globalSlots) {
		globalSlots[id] = nil
	}
}

func clearGlobal(x any) {
	for i, g := range globalSlots {
		if anyEq(g, x) {
			globalSlots[i] = nil
			return
		}
	}
	for i, g := range globalExtras {
		if anyEq(g, x) {
			globalExtras[i] = nil
			return
		}
	}
}

// registerFinEdge records that kid stays live while parent is reachable
// (SetFinalizer on t.ptr with t in a global). Append-only: dedup scans were
// O(n²) for gcstring's 10k SetFinalizer calls; rebuild walks edges once.
func registerFinEdge(kid, parent any) {
	if kid == nil || parent == nil {
		return
	}
	finEdges = append(finEdges, [2]any{kid, parent})
}

// registerFinSlotEdge keeps kid while globalSlots[slot] is non-nil
// (method-value package vars: m = p.M; m = nil releases p).
func registerFinSlotEdge(kid any, slot int) {
	if kid == nil || slot < 0 {
		return
	}
	for i, e := range finSlotEdges {
		if anyEq(e.kid, kid) {
			finSlotEdges[i].slot = slot
			return
		}
	}
	finSlotEdges = append(finSlotEdges, finSlotEdge{kid: kid, slot: slot})
}

// finRootsBeginGC builds the keep set once for this GC drain.
func finRootsBeginGC() {
	n := 64
	for _, fr := range rootFrames {
		n += len(fr.slots)
	}
	n += len(globalSlots) + len(globalExtras) + len(finEdges) + len(finSlotEdges)
	keepSet = make(map[any]bool, n)
	keepList = keepList[:0]
	if cap(keepList) < n {
		keepList = make([]any, 0, n)
	}
	keepSetOn = true
	for _, fr := range rootFrames {
		for _, r := range fr.slots {
			markReachable(r, 5)
		}
	}
	for _, g := range globalSlots {
		markReachable(g, 5)
	}
	for _, g := range globalExtras {
		markReachable(g, 5)
	}
	for _, e := range finEdges {
		if keepSetHas(e[1]) {
			keepSetPut(e[0])
		}
	}
	slotKeepKids = slotKeepKids[:0]
	for _, e := range finSlotEdges {
		if e.slot >= 0 && e.slot < len(globalSlots) && globalSlots[e.slot] != nil {
			slotKeepKids = append(slotKeepKids, e.kid)
			keepSetPut(e.kid)
		}
	}
}

func finRootsEndGC() {
	keepSetOn = false
	keepSet = nil
	keepList = nil
	slotKeepKids = nil
}

func markReachable(r any, depth int) {
	if r == nil || depth < 0 {
		return
	}
	if s, ok := r.([]any); ok {
		for _, e := range s {
			markReachable(e, depth-1)
		}
		return
	}
	keepSetPut(r)
}

func keepSetPut(x any) {
	if x == nil || keepSet == nil {
		return
	}
	keepList = append(keepList, x)
	defer func() { recover() }()
	keepSet[x] = true
}

func keepSetHas(x any) bool {
	if x == nil || keepSet == nil {
		return false
	}
	hit := false
	func() {
		defer func() { recover() }()
		hit = keepSet[x]
	}()
	if hit {
		return true
	}
	for _, k := range keepList {
		if anyEq(k, x) {
			return true
		}
	}
	return false
}

// finRootsKeep reports whether obj is reachable from active stack frames,
// package-level roots, or a fin edge whose parent is reachable.
func finRootsKeep(obj any) bool {
	if obj == nil {
		return false
	}
	if keepSetOn {
		for _, k := range slotKeepKids {
			if anyEq(k, obj) {
				return true
			}
		}
		return keepSetHas(obj)
	}
	// Slow path if called outside a GC drain (should be rare).
	if rootedKeep(obj, 5) {
		return true
	}
	for _, e := range finEdges {
		if anyEq(e[0], obj) && rootedKeep(e[1], 4) {
			return true
		}
	}
	for _, e := range finSlotEdges {
		if anyEq(e.kid, obj) && e.slot >= 0 && e.slot < len(globalSlots) && globalSlots[e.slot] != nil {
			return true
		}
	}
	return false
}

func rootedKeep(obj any, depth int) bool {
	for _, fr := range rootFrames {
		for _, r := range fr.slots {
			if rootHolds(r, obj, depth) {
				return true
			}
		}
	}
	for _, g := range globalSlots {
		if rootHolds(g, obj, depth) {
			return true
		}
	}
	for _, g := range globalExtras {
		if rootHolds(g, obj, depth) {
			return true
		}
	}
	return false
}

func rootHolds(r, obj any, depth int) bool {
	if r == nil || depth < 0 {
		return false
	}
	if s, ok := r.([]any); ok {
		for _, e := range s {
			if rootHolds(e, obj, depth-1) {
				return true
			}
		}
		return false
	}
	return anyEq(r, obj)
}

// keepAliveFin clears root slots that hold x (live-until-KeepAlive) so a
// later GC in the same frame can collect (stackobj). Slots may hold a plain
// value or a []any bundle {parent, pointer-fields…} from the lowerer.
func keepAliveFin(x any) {
	if x == nil {
		return
	}
	for i := range rootFrames {
		fr := rootFrames[i].slots
		for j, r := range fr {
			if r == nil {
				continue
			}
			if s, ok := r.([]any); ok {
				for _, e := range s {
					if anyEq(e, x) {
						fr[j] = nil
						break
					}
				}
				continue
			}
			if anyEq(r, x) {
				fr[j] = nil
			}
		}
		rootFrames[i].slots = fr
	}
}
