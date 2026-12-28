package wasm

import "fmt"

// CallOffsets returns the module-relative offsets of the call instructions
// in the function body r.
func CallOffsets(module []byte, r CodeFuncRange) ([]uint32, error) {
	s := &scanner{b: module, i: int(r.InstrStart), end: int(r.InstrEnd)}
	var out []uint32
	for s.i < s.end && s.err == nil {
		at := uint32(s.i)
		op := s.byte()
		switch {
		case op == OpUnreachable || op == OpNop || op == OpElse || op == OpThrowRef || op == OpEnd || op == OpReturn ||
			op == OpDrop || op == OpSelect || op == OpRefIsNull || op == OpRefEq || op == OpRefAsNonNull ||
			(op >= 0x45 && op <= 0xC4):
		case op == OpBlock || op == OpLoop || op == OpIf:
			s.blockType()
		case op == OpTryTable:
			s.blockType()
			for n := s.u(); n > 0 && s.err == nil; n-- {
				switch k := s.byte(); k {
				case Catch, CatchRef:
					s.leb(2)
				case CatchAll, CatchAllRef:
					s.leb(1)
				default:
					s.fail("unknown catch kind")
				}
			}
		case op == OpBrTable:
			n := s.u()
			s.leb(int(n) + 1)
		case op == OpCall || op == OpCallRef || op == 0x12 || op == 0x15:
			out = append(out, at)
			s.leb(1)
		case op == OpCallIndirect || op == 0x13:
			out = append(out, at)
			s.leb(2)
		case op == OpThrow || op == OpBr || op == OpBrIf || (op >= 0x20 && op <= 0x26) ||
			op == OpMemorySize || op == OpMemoryGrow || op == OpRefNull || op == OpRefFunc ||
			op == OpBrOnNull || op == OpBrOnNonNull || op == OpI32Const || op == OpI64Const:
			s.leb(1)
		case op == OpSelectTyped:
			for n := s.u(); n > 0 && s.err == nil; n-- {
				s.valType()
			}
		case op >= 0x28 && op <= 0x3E:
			s.leb(2)
		case op == OpF32Const:
			s.i += 4
		case op == OpF64Const:
			s.i += 8
		case op == OpGCPrefix:
			switch sub := s.u(); sub {
			case GCStructNew, GCStructNewDefault, GCArrayNew, GCArrayNewDefault, GCArrayGet, GCArrayGetS,
				GCArrayGetU, GCArraySet, GCArrayFill, GCRefTest, GCRefTestNull, GCRefCast, GCRefCastNull:
				s.leb(1)
			case GCStructGet, GCStructGetS, GCStructGetU, GCStructSet, GCArrayNewFixed, GCArrayNewData,
				GCArrayNewElem, GCArrayCopy, GCArrayInitData, GCArrayInitElem:
				s.leb(2)
			case GCBrOnCast, GCBrOnCastFail:
				s.byte()
				s.leb(3)
			case GCArrayLen, GCAnyConvertExtern, GCExternConvertAny, GCRefI31, GCI31GetS, GCI31GetU:
			default:
				s.fail(fmt.Sprintf("unknown GC opcode %#x", sub))
			}
		case op == OpFCPrefix:
			switch sub := s.u(); {
			case sub <= 7:
			case sub == 8 || sub == 10 || sub == 12 || sub == 14:
				s.leb(2)
			case sub <= 17:
				s.leb(1)
			default:
				s.fail(fmt.Sprintf("unknown opcode 0xfc %#x", sub))
			}
		default:
			s.fail(fmt.Sprintf("unknown opcode %#x at %d", op, at))
		}
	}
	if s.err == nil && s.i != s.end {
		s.fail("overran function body")
	}
	return out, s.err
}

type scanner struct {
	b      []byte
	i, end int
	err    error
}

func (s *scanner) fail(msg string) {
	if s.err == nil {
		s.err = fmt.Errorf("wasm: %s", msg)
	}
}

func (s *scanner) byte() byte {
	if s.i >= s.end {
		s.fail("truncated instruction")
		return 0
	}
	c := s.b[s.i]
	s.i++
	return c
}

func (s *scanner) u() uint32 {
	if s.err != nil {
		return 0
	}
	v, n, err := ReadU32(s.b[s.i:s.end])
	if err != nil {
		s.fail(err.Error())
		return 0
	}
	s.i += n
	return v
}

func (s *scanner) leb(n int) {
	for ; n > 0 && s.err == nil; n-- {
		for s.byte()&0x80 != 0 && s.err == nil {
		}
	}
}

func (s *scanner) valType() {
	switch s.byte() {
	case TypeRef, TypeRefNull:
		s.leb(1)
	}
}

func (s *scanner) blockType() {
	if s.i < s.end && (s.b[s.i] == TypeRef || s.b[s.i] == TypeRefNull) {
		s.valType()
		return
	}
	s.leb(1)
}
