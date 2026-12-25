package desc

import (
	"strings"
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/ir"
)

func TestTypeForDoesNotSeedLiveAny(t *testing.T) {
	m := &ir.Module{}
	m.Funcs = []*ir.Func{
		{Name: "main.run", Export: "run", Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.ExprStmt{X: &ir.Instr{Op: ir.OpCall, Func: "reflect.TypeFor$time.Time"}},
			&ir.Return{},
		}}},
		{Name: "reflect.TypeFor$time.Time", Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.ExprStmt{X: &ir.Instr{
				Op:     ir.OpIfaceMake,
				Global: "$go.itab.any.@.*time.Time",
				Str:    "type:*time.Time",
				Args:   []ir.Expr{&ir.Instr{Op: ir.OpRefNull}},
			}},
			&ir.Return{},
		}}},
		{Name: "main.main", Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.ExprStmt{X: &ir.Instr{
				Op:     ir.OpIfaceMake,
				Global: "$go.itab.any.@.string",
				Str:    "type:string",
			}},
			&ir.Return{},
		}}},
	}
	g := &gen{
		mod:              m,
		types:            map[string]*typeRec{},
		itabs:            map[string]*itabRec{},
		ifaces:           map[string]bool{},
		asserts:          map[string]bool{},
		liveAnyConcretes: map[string]bool{},
		assertItabs:      map[string]bool{},
	}
	g.scanModule()
	if g.liveAnyConcretes["*time.Time"] {
		t.Fatalf("TypeFor typed-nil must not seed liveAnyConcretes, got %v", g.liveAnyConcretes)
	}
	if g.assertItabs["$go.itab.any.@.*time.Time"] {
		t.Fatalf("TypeFor typed-nil must not seed assertItabs (liveMonoOrigins leak)")
	}
	if !g.liveAnyConcretes["string"] {
		t.Fatalf("real box should seed string, got %v", g.liveAnyConcretes)
	}
	// itab should still be registered for descriptor
	if g.itabs["$go.itab.any.@.*time.Time"] == nil {
		t.Fatal("expected itab registered for TypeFor descriptor")
	}
	_ = strings.Contains
}

func TestEscapedTypeForSeedsLiveAny(t *testing.T) {
	m := &ir.Module{}
	m.Funcs = []*ir.Func{
		{Name: "main.run", Export: "run", Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.ExprStmt{X: &ir.Instr{
				Op:   ir.OpCall,
				Func: "reflect.New",
				Args: []ir.Expr{&ir.Instr{Op: ir.OpCall, Func: "reflect.TypeFor$main.OnlyReflect"}},
			}},
			&ir.Return{},
		}}},
		{Name: "reflect.New", Body: &ir.Seq{Stmts: []ir.Stmt{&ir.Return{}}}},
		{Name: "reflect.TypeFor$main.OnlyReflect", Body: &ir.Seq{Stmts: []ir.Stmt{
			&ir.ExprStmt{X: &ir.Instr{
				Op:     ir.OpIfaceMake,
				Global: "$go.itab.any.@.*main.OnlyReflect",
				Str:    "type:*main.OnlyReflect",
				Args:   []ir.Expr{&ir.Instr{Op: ir.OpRefNull}},
			}},
			&ir.Return{},
		}}},
	}
	g := &gen{
		mod:              m,
		types:            map[string]*typeRec{},
		itabs:            map[string]*itabRec{},
		ifaces:           map[string]bool{},
		asserts:          map[string]bool{},
		liveAnyConcretes: map[string]bool{},
		assertItabs:      map[string]bool{},
	}
	g.scanModule()
	if !g.liveAnyConcretes["*main.OnlyReflect"] || !g.liveAnyConcretes["main.OnlyReflect"] {
		t.Fatalf("escaped TypeFor must seed T and *T, got %v", g.liveAnyConcretes)
	}
	if !g.assertItabs["$go.itab.any.@.*main.OnlyReflect"] {
		t.Fatal("escaped TypeFor must seed assertItabs for *T")
	}
}
