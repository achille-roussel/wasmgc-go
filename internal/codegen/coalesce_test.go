package codegen_test

import (
	"testing"

	"github.com/achille-roussel/wasmgc-go/internal/codegen"
	"github.com/achille-roussel/wasmgc-go/internal/ir"
	"github.com/achille-roussel/wasmgc-go/internal/wasm"
)

func countModuleLocals(t *testing.T, bin []byte) int {
	t.Helper()
	if _, err := wasm.SectionSizes(bin); err != nil {
		t.Fatal(err)
	}
	if len(bin) < 8 {
		t.Fatal("short wasm")
	}
	i := 8
	total := 0
	for i < len(bin) {
		id := bin[i]
		i++
		size, n := readLocalU32(bin[i:])
		i += n
		body := bin[i : i+int(size)]
		i += int(size)
		if id != 10 {
			continue
		}
		nFuncs, off := readLocalU32(body)
		for f := 0; f < int(nFuncs); f++ {
			bodySize, k := readLocalU32(body[off:])
			off += k
			fb := body[off : off+int(bodySize)]
			off += int(bodySize)
			nRuns, p := readLocalU32(fb)
			for r := 0; r < int(nRuns); r++ {
				cnt, k := readLocalU32(fb[p:])
				p += k
				p = skipLocalValType(fb, p)
				total += int(cnt)
			}
		}
	}
	return total
}

func readLocalU32(b []byte) (uint32, int) {
	var result uint32
	var shift uint
	for i := 0; i < len(b) && i < 5; i++ {
		result |= uint32(b[i]&0x7f) << shift
		if b[i]&0x80 == 0 {
			return result, i + 1
		}
		shift += 7
	}
	panic("bad u32")
}

func skipLocalValType(b []byte, p int) int {
	switch b[p] {
	case 0x63, 0x64:
		p++
		for {
			c := b[p]
			p++
			if c&0x80 == 0 {
				break
			}
		}
		return p
	default:
		return p + 1
	}
}

func TestCoalesceReuseTemps(t *testing.T) {
	// Many non-overlapping i32 temps should collapse to a handful of locals.
	src := `low
func export "run" main.run() {
  call main.main()
  return
}
func main.main() {
  %0 = i32.const 1
  call runtime.printint(%0)
  %1 = i32.const 2
  call runtime.printint(%1)
  %2 = i32.const 3
  call runtime.printint(%2)
  %3 = i32.const 4
  call runtime.printint(%3)
  call runtime.printnl()
  return
}
`
	m, err := ir.Parse("coalesce.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	b, err := codegen.Module(m, codegen.Options{SynthPrintRuntime: true})
	if err != nil {
		t.Fatal(err)
	}
	validateWasm(t, b)
	runNode(t, b, "1234\n", 0)
	n := countModuleLocals(t, b)
	// 4 sequential temps of i32 must share; print stubs add a few locals.
	if n > 20 {
		t.Fatalf("expected coalesced locals, got total_locals=%d", n)
	}
	t.Logf("total_locals=%d", n)
}

func TestCoalescePreservesLoopCarriedVar(t *testing.T) {
	src := `low
func export "run" main.run() {
  call main.main()
  return
}
func main.main() {
  var i i32
  var sum i32
  i = 0
  sum = 0
  block $done {
    loop $L {
      br_if $done i32.ge_u i, 5
      sum = i32.add sum, i
      i = i32.add i, 1
      br $L
    }
  }
  call runtime.printint(sum)
  call runtime.printnl()
  return
}
`
	m, err := ir.Parse("coalesce_loop.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	b, err := codegen.Module(m, codegen.Options{SynthPrintRuntime: true})
	if err != nil {
		t.Fatal(err)
	}
	validateWasm(t, b)
	runNode(t, b, "10\n", 0)
}

func TestCoalesceZeroInitNoAlias(t *testing.T) {
	// Two i32 vars: a dies after use; b's first mention is `b = i32.add b, 7`
	// which reads the zero-init value. They must not share a slot or we'd add
	// into a's leftover 1 and print 8.
	src := `low
func export "run" main.run() {
  call main.main()
  return
}
func main.main() {
  var a i32
  var b i32
  a = 1
  call runtime.printint(a)
  call runtime.printnl()
  b = i32.add b, 7
  call runtime.printint(b)
  call runtime.printnl()
  return
}
`
	m, err := ir.Parse("zeroinit.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	b, err := codegen.Module(m, codegen.Options{SynthPrintRuntime: true})
	if err != nil {
		t.Fatal(err)
	}
	validateWasm(t, b)
	runNode(t, b, "1\n7\n", 0)
}

func TestCoalescePartialAssignNoAlias(t *testing.T) {
	// Def of x only in then; use after join still needs zero when cond is false.
	// Must not reuse a's slot (which held 99).
	src := `low
func export "run" main.run() {
  call main.main()
  return
}
func main.main() {
  var a i32
  var x i32
  a = 99
  call runtime.printint(a)
  call runtime.printnl()
  if 0 {
    x = 1
  }
  call runtime.printint(x)
  call runtime.printnl()
  return
}
`
	m, err := ir.Parse("partial.ir", src)
	if err != nil {
		t.Fatal(err)
	}
	b, err := codegen.Module(m, codegen.Options{SynthPrintRuntime: true})
	if err != nil {
		t.Fatal(err)
	}
	validateWasm(t, b)
	runNode(t, b, "99\n0\n", 0)
}

func TestCoalesceDeterministic(t *testing.T) {
	src := `low
func export "run" main.run() {
  %0 = i32.const 1
  %1 = i32.const 2
  %2 = i32.add %0, %1
  drop %2
  %3 = i32.const 3
  %4 = i32.const 4
  %5 = i32.add %3, %4
  drop %5
  return
}
`
	var prev []byte
	for i := 0; i < 3; i++ {
		m, err := ir.Parse("det.ir", src)
		if err != nil {
			t.Fatal(err)
		}
		b, err := codegen.Module(m, codegen.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if prev != nil && string(prev) != string(b) {
			t.Fatalf("non-deterministic wasm on iteration %d", i)
		}
		prev = b
	}
}
