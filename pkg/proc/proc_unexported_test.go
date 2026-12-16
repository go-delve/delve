package proc

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/go-delve/delve/pkg/dwarf/frame"
	"github.com/go-delve/delve/pkg/dwarf/op"
	"github.com/go-delve/delve/pkg/dwarf/regnum"
)

func TestDefCFAExpressionValue(t *testing.T) {
	const sp = 0x1000
	fde := frame.FrameDescriptionEntry{
		CIE: &frame.CommonInformationEntry{},
		// DW_OP_breg7 (RSP) + 16 computes the CFA itself.
		Instructions: []byte{frame.DW_CFA_def_cfa_expression, 2, 0x77, 16},
	}
	ctx, err := fde.EstablishFrame(0)
	if err != nil {
		t.Fatal(err)
	}
	mem := &compositeMemory{base: sp + 16, data: make([]byte, 8)}
	binary.LittleEndian.PutUint64(mem.data, 0xdeadbeef)
	it := stackIterator{
		bi:   &BinaryInfo{Arch: AMD64Arch("linux")},
		regs: amd64AddrAndStackRegsToDwarfRegisters(0, 0, sp, 0, 0),
		mem:  mem,
	}
	cfa, err := it.executeFrameRegRule(0, ctx.CFA, 0)
	if err != nil {
		t.Fatal(err)
	}
	if cfa.Uint64Val != sp+16 {
		t.Errorf("CFA = %#x, want %#x", cfa.Uint64Val, sp+16)
	}
}

func TestAlignAddr(t *testing.T) {
	c := func(align, in, tgt int64) {
		out := alignAddr(in, align)
		if out != tgt {
			t.Errorf("alignAddr(%x, %x) = %x, expected %x", in, align, out, tgt)
		}
	}

	for i := int64(0); i <= 0xf; i++ {
		c(1, i, i)
		c(1, i+0x10000, i+0x10000)
	}

	for _, example := range []struct{ align, in, tgt int64 }{
		{2, 0, 0},
		{2, 1, 2},
		{2, 2, 2},
		{2, 3, 4},
		{2, 4, 4},
		{2, 5, 6},
		{2, 6, 6},
		{2, 7, 8},
		{2, 8, 8},
		{2, 9, 0xa},
		{2, 0xa, 0xa},
		{2, 0xb, 0xc},
		{2, 0xc, 0xc},
		{2, 0xd, 0xe},
		{2, 0xe, 0xe},
		{2, 0xf, 0x10},

		{4, 0, 0},
		{4, 1, 4},
		{4, 2, 4},
		{4, 3, 4},
		{4, 4, 4},
		{4, 5, 8},
		{4, 6, 8},
		{4, 7, 8},
		{4, 8, 8},
		{4, 9, 0xc},
		{4, 0xa, 0xc},
		{4, 0xb, 0xc},
		{4, 0xc, 0xc},
		{4, 0xd, 0x10},
		{4, 0xe, 0x10},
		{4, 0xf, 0x10},

		{8, 0, 0},
		{8, 1, 8},
		{8, 2, 8},
		{8, 3, 8},
		{8, 4, 8},
		{8, 5, 8},
		{8, 6, 8},
		{8, 7, 8},
		{8, 8, 8},
		{8, 9, 0x10},
		{8, 0xa, 0x10},
		{8, 0xb, 0x10},
		{8, 0xc, 0x10},
		{8, 0xd, 0x10},
		{8, 0xe, 0x10},
		{8, 0xf, 0x10},
	} {
		c(example.align, example.in, example.tgt)
		c(example.align, example.in+0x10000, example.tgt+0x10000)
	}
}

func TestConvertInt(t *testing.T) {
	var testCases = []struct {
		in     uint64
		signed bool
		size   int64
		tgt    uint64
	}{
		{1, false, 1, 1},
		{uint64(0xf0), true, 1, 0xfffffffffffffff0},
		{uint64(0xf0), false, 1, 0xf0},
		{uint64(0x70), true, 1, 0x70},
		{uint64(0x90f0), true, 2, 0xffffffffffff90f0},
		{uint64(0x90f0), false, 2, 0x90f0},
	}
	for _, tc := range testCases {
		out := convertInt(tc.in, tc.signed, tc.size)
		t.Logf("in=%#016x signed=%v size=%d -> %#016x\n", tc.in, tc.signed, tc.size, out)
		if out != tc.tgt {
			t.Errorf("expected=%#016x got=%#016x\n", tc.tgt, out)
		}
	}
}

// WrapGMemory replaces g's underlying memory reader with wrap(mem) for testing.
func WrapGMemory(g *G, wrap func(MemoryReadWriter) MemoryReadWriter) {
	g.variable.mem = wrap(g.variable.mem)
}

type fakeFPRegs struct {
	Registers
	sliceFn func(floatingPoint bool) ([]Register, error)
}

func (r fakeFPRegs) Slice(floatingPoint bool) ([]Register, error) {
	return r.sliceFn(floatingPoint)
}

func TestLoadMoreDwarfRegistersIdempotent(t *testing.T) {
	xmm := bytes.Repeat([]byte{0x11}, 16)
	ymm := bytes.Repeat([]byte{0x22}, 16)
	zmm := bytes.Repeat([]byte{0x33}, 32)

	for _, tc := range []struct {
		name   string
		avx512 bool
		reuse  bool
	}{
		{"AVX/reused", false, true},
		{"AVX/fresh", false, false},
		{"AVX512/reused", true, true},
		{"AVX512/fresh", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			makeSlice := func() []Register {
				var out []Register
				out = AppendBytesRegister(out, "XMM0", append([]byte(nil), xmm...))
				out = AppendBytesRegister(out, "YMM0", append([]byte(nil), ymm...))
				if tc.avx512 {
					out = AppendBytesRegister(out, "ZMM0", append([]byte(nil), zmm...))
				}
				return out
			}
			var cached []Register
			if tc.reuse {
				cached = makeSlice()
			}
			regs := fakeFPRegs{
				sliceFn: func(floatingPoint bool) ([]Register, error) {
					if !floatingPoint {
						return nil, nil
					}
					if tc.reuse {
						return cached, nil
					}
					return makeSlice(), nil
				},
			}

			want := append(append([]byte(nil), xmm...), ymm...)
			if tc.avx512 {
				want = append(want, zmm...)
			}

			checkXMM0 := func(label string, got *op.DwarfRegister) {
				t.Helper()
				if got == nil || !bytes.Equal(got.Bytes, want) {
					var gotBytes []byte
					if got != nil {
						gotBytes = got.Bytes
					}
					t.Fatalf("%s: got len=%d %x, want len=%d %x", label, len(gotBytes), gotBytes, len(want), want)
				}
			}

			// Trigger loadMore on a value copy first (as in FrameToScope), then again
			// on the original DwarfRegisters, and also on a fresh DwarfRegisters built
			// from the same Registers instance.
			dr := amd64RegistersToDwarfRegisters(0, regs)
			valCopy := *dr
			checkXMM0("first loadMore", valCopy.Reg(regnum.AMD64_XMM0))
			cp := dr.Copy()
			checkXMM0("second loadMore", cp.Reg(regnum.AMD64_XMM0))
			dr2 := amd64RegistersToDwarfRegisters(0, regs)
			checkXMM0("second DwarfRegisters", dr2.Reg(regnum.AMD64_XMM0))
		})
	}
}
