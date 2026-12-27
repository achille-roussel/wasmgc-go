package desc

import (
	"strings"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

// PruneUnusedFieldNames clears field name/tag tables when
// runtime.ReflectStructFieldName / ReflectStructFieldTag are no longer in
// the module. Call after PruneUnreachable so Field/FieldByName DCE has
// removed those helpers; follow with another PruneUnreachable so any
// leftover table walkers die when unreferenced.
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
	if !needNames {
		if d := m.LookupData(fieldNameTab); d != nil {
			d.Bytes = packFieldStringTab(nil)
		}
		// Drop per-type legacy blobs if any remain from older pipelines.
		for _, d := range m.Data {
			if d != nil && strings.HasPrefix(d.Name, "$go.fieldNameData.") {
				d.Bytes = nil
			}
		}
	}
	if !needTags {
		if d := m.LookupData(fieldTagTab); d != nil {
			d.Bytes = packFieldStringTab(nil)
		}
		for _, d := range m.Data {
			if d != nil && strings.HasPrefix(d.Name, "$go.fieldTagData.") {
				d.Bytes = nil
			}
		}
	}
	// Legacy funcref shape: rewrite slots to empty stubs when still present.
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
	emptyName := ""
	emptyTag := ""
	if !needNames && nameIdx >= 0 {
		emptyName = ensureSharedEmptyFieldName(m)
	}
	if !needTags && tagIdx >= 0 {
		emptyTag = ensureSharedEmptyFieldTag(m)
	}
	for _, g := range m.Globals {
		if g == nil || !strings.HasPrefix(g.Name, "$go.type.") {
			continue
		}
		in, ok := g.Init.(*ir.Instr)
		if !ok || in.Op != ir.OpStructNew || len(in.Args) < 4 {
			continue
		}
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
