package op

import (
	"strings"
	"testing"
)

func assertExprResult(t *testing.T, expected int64, instructions []byte) {
	t.Helper()
	actual, _, err := ExecuteStackProgram(DwarfRegisters{}, instructions, 8, nil)
	if err != nil {
		t.Error(err)
	}
	if actual != expected {
		buf := new(strings.Builder)
		PrettyPrint(buf, instructions, nil)
		t.Errorf("actual %d != expected %d (in %s)", actual, expected, buf.String())
	}
}

func TestExecuteStackProgram(t *testing.T) {
	t.Parallel()
	assertExprResult(t, 56, []byte{byte(DW_OP_consts), 0x1c, byte(DW_OP_consts), 0x1c, byte(DW_OP_plus)})
}

func TestSignExtension(t *testing.T) {
	t.Parallel()
	var tgt uint64 = 0xffffffffffffff88
	assertExprResult(t, int64(tgt), []byte{byte(DW_OP_const1s), 0x88})
	tgt = 0xffffffffffff8888
	assertExprResult(t, int64(tgt), []byte{byte(DW_OP_const2s), 0x88, 0x88})
}

func TestStackOps(t *testing.T) {
	t.Parallel()
	assertExprResult(t, 1, []byte{byte(DW_OP_lit1), byte(DW_OP_lit2), byte(DW_OP_drop)})
	assertExprResult(t, 0, []byte{byte(DW_OP_lit1), byte(DW_OP_lit0), byte(DW_OP_pick), 0})
	assertExprResult(t, 1, []byte{byte(DW_OP_lit1), byte(DW_OP_lit0), byte(DW_OP_pick), 1})
}

// DW_OP_shr is a logical shift (zero-fill); DW_OP_shra is arithmetic (sign-extend).
// For a negative value being shifted, the two opcodes must disagree.
func TestBinaryOp_ShrVsShra_NegativeShiftedValue(t *testing.T) {
	t.Parallel()
	second := int64(-8)
	shift := uint64(1)
	wantShr := int64(uint64(second) >> shift)
	wantShra := second >> shift
	assertExprResult(t, wantShr, []byte{
		byte(DW_OP_const1s), 0xf8, // -8
		byte(DW_OP_lit1),
		byte(DW_OP_shr),
	})
	assertExprResult(t, wantShra, []byte{
		byte(DW_OP_const1s), 0xf8,
		byte(DW_OP_lit1),
		byte(DW_OP_shra),
	})
}

func TestBra(t *testing.T) {
	t.Parallel()
	assertExprResult(t, 32, []byte{
		byte(DW_OP_lit1),
		byte(DW_OP_lit5),

		byte(DW_OP_dup),
		byte(DW_OP_lit0),
		byte(DW_OP_eq),
		byte(DW_OP_bra), 9, 0x0,

		byte(DW_OP_swap),
		byte(DW_OP_dup),
		byte(DW_OP_plus),
		byte(DW_OP_swap),
		byte(DW_OP_lit1),
		byte(DW_OP_minus),
		byte(DW_OP_skip), 0xf1, 0xff,

		byte(DW_OP_drop),
	})
}

func TestDwarfRegistersCopy(t *testing.T) {
	t.Parallel()
	dregs := make([]*DwarfRegister, 4)
	dregs[0] = DwarfRegisterFromUint64(0x10)
	regs := NewDwarfRegisters(0, dregs, nil, 0, 1, 2, 3)

	loadCount := 0
	regs.SetLoadMoreCallback(func() {
		loadCount++
		regs.AddReg(3, DwarfRegisterFromUint64(0x42))
	})

	cp := regs.Copy()
	if loadCount != 1 {
		t.Fatalf("expected loadMore called once on Copy, got %d", loadCount)
	}
	if got := cp.Uint64Val(3); got != 0x42 {
		t.Fatalf("copied deferred reg 3 = %#x, want 0x42", got)
	}
	// Accessing an undefined register on the copy must not re-invoke loadMore.
	_ = cp.Reg(2)
	if loadCount != 1 {
		t.Fatalf("expected loadMore not called again, got %d", loadCount)
	}
	cp.AddReg(0, DwarfRegisterFromUint64(0x99))
	if got := regs.Uint64Val(0); got != 0x10 {
		t.Fatalf("AddReg on copy mutated original reg 0: got %#x, want 0x10", got)
	}
}
