package desc

import (
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

// PruneUnusedFieldNames rewrites per-type $go.fieldName.* (and unused
// fieldTag) slots on live $go.type.* extras to shared empty stubs when
// runtime.ReflectStructFieldName / ReflectStructFieldTag are no longer in
// the module. Call after PruneUnreachable so Field/FieldByName DCE has
// removed those helpers; follow with another PruneUnreachable so the
// per-type name funcs and $go.fieldNameData.* segments die.
//
// fmt %v struct printing uses getField only; %+v/%#v and encoding/json keep
// ReflectStructFieldName alive. Comparable no longer calls Field().
func PruneUnusedFieldNames(m *ir.Module) {
	if m == nil {
		return
	}
	needNames := m.LookupFunc("runtime.ReflectStructFieldName") != nil
	needTags := m.LookupFunc("runtime.ReflectStructFieldTag") != nil
	if needNames && needTags {
		return
	}
	emptyName := ""
	emptyTag := ""
	if !needNames {
		emptyName = ensureSharedEmptyFieldName(m)
	}
	if !needTags {
		emptyTag = ensureSharedEmptyFieldTag(m)
	}
	exTd := m.LookupType("$go.extra.struct")
	nameIdx, tagIdx := -1, -1
	if exTd != nil {
		for i, f := range exTd.Fields {
			switch f.Name {
			case "fieldName":
				nameIdx = i
			case "fieldTag":
				tagIdx = i
			}
		}
	}
	if nameIdx < 0 && tagIdx < 0 {
		return
	}
	for _, g := range m.Globals {
		if g == nil || !strings.HasPrefix(g.Name, "$go.type.") {
			continue
		}
		in, ok := g.Init.(*ir.Instr)
		if !ok || in.Op != ir.OpStructNew || len(in.Args) < 4 {
			continue
		}
		// args: id, kind, name, extra
		extra, ok := in.Args[3].(*ir.Instr)
		if !ok || extra.Op != ir.OpStructNew {
			continue
		}
		exName := ""
		if r, ok := extra.Type.(*ir.Ref); ok {
			exName = r.Named
		}
		if exName != "$go.extra.struct" {
			continue
		}
		if !needNames && nameIdx >= 0 && nameIdx < len(extra.Args) && emptyName != "" {
			extra.Args[nameIdx] = &ir.Instr{Op: ir.OpRefFunc, Func: emptyName}
		}
		if !needTags && tagIdx >= 0 && tagIdx < len(extra.Args) && emptyTag != "" {
			extra.Args[tagIdx] = &ir.Instr{Op: ir.OpRefFunc, Func: emptyTag}
		}
	}
}

func ensureSharedEmptyFieldName(m *ir.Module) string {
	const name = "$go.fieldName.empty"
	if m.LookupFunc(name) != nil {
		return name
	}
	idx := &ir.Var{Name: "i", Typ: ir.TypeI32}
	strTy := &ir.Ref{Named: "$go.string"}
	m.Funcs = append(m.Funcs, &ir.Func{
		Name:    name,
		Params:  []*ir.Var{idx},
		Results: []ir.Type{strTy},
		Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{emptyStringConst(m)}},
		}},
	})
	return name
}

func ensureSharedEmptyFieldTag(m *ir.Module) string {
	const name = "$go.fieldTag.empty"
	if m.LookupFunc(name) != nil {
		return name
	}
	idx := &ir.Var{Name: "i", Typ: ir.TypeI32}
	strTy := &ir.Ref{Named: "$go.string"}
	m.Funcs = append(m.Funcs, &ir.Func{
		Name:    name,
		Params:  []*ir.Var{idx},
		Results: []ir.Type{strTy},
		Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.Return{Results: []ir.Expr{emptyStringConst(m)}},
		}},
	})
	return name
}

func emptyStringConst(m *ir.Module) ir.Expr {
	// Prefer the module's empty-bytes global when present (desc stringConstExpr).
	if m.LookupGlobal("$go.emptyBytes") != nil {
		return &ir.Instr{
			Op:   ir.OpStructNew,
			Type: &ir.Ref{Named: "$go.string"},
			Args: []ir.Expr{
				&ir.Instr{Op: ir.OpGlobalGet, Global: "$go.emptyBytes"},
				&ir.Const{Op: ir.OpI32Const, I64: 0},
				&ir.Const{Op: ir.OpI32Const, I64: 0},
			},
		}
	}
	return &ir.Instr{
		Op:   ir.OpStructNew,
		Type: &ir.Ref{Named: "$go.string"},
		Args: []ir.Expr{
			&ir.Instr{Op: ir.OpArrayNewDefault, Type: &ir.Ref{Named: "$go.bytes"}, Args: []ir.Expr{
				&ir.Const{Op: ir.OpI32Const, I64: 0},
			}},
			&ir.Const{Op: ir.OpI32Const, I64: 0},
			&ir.Const{Op: ir.OpI32Const, I64: 0},
		},
	}
}
