package desc

import (
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

// isReflectValueInterface reports the reflect.Value.Interface entry points
// whose scalar kind-switch boxes every basic type as any. When Interface is
// live (fmt), that switch used to seed $go.itab.any.@.float64 and friends,
// which kept fmt float/strconv paths and ReflectImplements pairs alive for
// fmt.Println("hello").
func isReflectValueInterface(name string) bool {
	switch name {
	case "reflect.Value.Interface", "reflect.Value.interfaceDyn":
		return true
	}
	return false
}

// isReflectTypeTokenFunc reports monomorphized reflect.TypeFor[T] helpers.
// Their bodies box (*T)(nil) solely to obtain a reflect.Type descriptor; that
// must not seed liveAnyConcretes — otherwise encoding/json's
// TypeFor[time.Time]() keeps Marshaler×time.Time assert itabs and ~120 KiB
// of time in programs that never construct a time.Time value.
//
// reflect.TypeOf itself is not included: callers may pass real values.
func isReflectTypeTokenFunc(name string) bool {
	return strings.HasPrefix(name, "reflect.TypeFor$")
}

func typeForKeyEscaped(escaped map[string]bool, key string) bool {
	if len(escaped) == 0 || key == "" {
		return false
	}
	base := strings.TrimPrefix(key, "*")
	return escaped[key] || escaped[base] || escaped["*"+base]
}

// rewriteReflectInterfaceKinds blanks Value.Interface kind-switch arms for
// kinds that this program never otherwise boxes as any, then registers itabs
// only for the arms that remain. Call after scanModule + closeLiveConcreteFields
// so liveAnyConcretes reflects real boxes (fmt string, errors, …).
func (g *gen) rewriteReflectInterfaceKinds() {
	liveKinds := g.liveKindsFromConcretes()
	// Always keep string/bool/interface — panic paths and nil iface formatting.
	liveKinds[KindBool] = true
	liveKinds[KindString] = true
	liveKinds[KindInterface] = true

	for _, name := range []string{"reflect.Value.Interface", "reflect.Value.interfaceDyn"} {
		f := g.mod.LookupFunc(name)
		if f == nil || f.Body == nil {
			continue
		}
		g.pruneInterfaceKindSwitch(f.Body, liveKinds)
		// Re-scan kept arms so needItab / liveAny / assertItabs match the body.
		g.seedItabsFromRegion(f.Body, true)
	}
}

func (g *gen) liveKindsFromConcretes() map[int]bool {
	live := map[int]bool{}
	for key := range g.liveAnyConcretes {
		k, _, _ := kindFromKey(strings.TrimPrefix(key, "*"))
		if k > 0 {
			live[k] = true
		}
		// Pointer form of a concrete still needs the pointer kind arm only
		// via the default ReflectIface path; no scalar arm for "*float64".
		if strings.HasPrefix(key, "*") {
			live[KindPointer] = true
		}
		if tr := g.types[key]; tr != nil && tr.goType != nil {
			live[kindOf(tr.goType)] = true
		}
	}
	return live
}

func (g *gen) pruneInterfaceKindSwitch(r ir.Region, liveKinds map[int]bool) {
	if r == nil {
		return
	}
	switch r := r.(type) {
	case *ir.Seq:
		for _, s := range r.Stmts {
			if reg, ok := s.(ir.Region); ok {
				g.pruneInterfaceKindSwitch(reg, liveKinds)
			}
		}
	case *ir.Block:
		g.pruneInterfaceKindSwitch(r.Body, liveKinds)
	case *ir.Loop:
		g.pruneInterfaceKindSwitch(r.Body, liveKinds)
	case *ir.If:
		g.pruneInterfaceKindSwitch(r.Then, liveKinds)
		g.pruneInterfaceKindSwitch(r.Else, liveKinds)
	case *ir.Switch:
		// Blank dead kind arms in place (keep Case values) so the switch
		// stays dense for codegen; removing cases made interfaceDyn fail
		// "non-dense switch; lowerer should emit if-chain".
		for i := range r.Cases {
			kind := int(r.Cases[i].Value)
			if kind >= KindBool && kind <= KindUnsafePointer && !liveKinds[kind] {
				r.Cases[i].Body = &ir.Seq{}
				continue
			}
			g.pruneInterfaceKindSwitch(r.Cases[i].Body, liveKinds)
		}
		g.pruneInterfaceKindSwitch(r.Default, liveKinds)
	case *ir.Try:
		g.pruneInterfaceKindSwitch(r.Body, liveKinds)
		g.pruneInterfaceKindSwitch(r.Handler, liveKinds)
	case *ir.Dispatch:
		for _, arm := range r.Arms {
			g.pruneInterfaceKindSwitch(arm, liveKinds)
		}
	}
}

// seedItabsFromRegion registers itab globals mentioned in r (post-prune).
func (g *gen) seedItabsFromRegion(r ir.Region, live bool) {
	if r == nil {
		return
	}
	walkRegion(r, func(e ir.Expr) {
		in, ok := e.(*ir.Instr)
		if !ok {
			return
		}
		switch in.Op {
		case ir.OpIfaceMake, ir.OpGlobalGet:
			if in.Global != "" && strings.HasPrefix(in.Global, "$go.itab.") {
				g.needItabFromName(in.Global)
				if live {
					g.assertItabs[in.Global] = true
					g.noteLiveAnyConcrete(in.Global)
				}
			}
		}
	})
}
