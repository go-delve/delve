package frame

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"os"
	"testing"
	"unsafe"
)

func TestParseCIE(t *testing.T) {
	t.Parallel()
	data := []byte{3, 0, 1, 124, 16, 12, 7, 8, 5, 16, 2, 0, 36, 0, 0, 0, 0, 0, 0, 0, 0, 16, 64, 0, 0, 0, 0, 0}
	ctx := &parseContext{order: binary.LittleEndian, lastCIEOff: -1}
	common := &CommonInformationEntry{Length: 12}
	if err := ctx.parseCIE(common, data[:12:12], 0); err != nil {
		t.Fatalf("parseCIE failed: %v", err)
	}

	if common.Version != 3 {
		t.Fatalf("Expected Version 3, but get %d", common.Version)
	}
	if common.Augmentation != "" {
		t.Fatalf("Expected Augmentation \"\", but get %s", common.Augmentation)
	}
	if common.CodeAlignmentFactor != 1 {
		t.Fatalf("Expected CodeAlignmentFactor 1, but get %d", common.CodeAlignmentFactor)
	}
	if common.DataAlignmentFactor != -4 {
		t.Fatalf("Expected DataAlignmentFactor -4, but get %d", common.DataAlignmentFactor)
	}
	if common.ReturnAddressRegister != 16 {
		t.Fatalf("Expected ReturnAddressRegister 16, but get %d", common.ReturnAddressRegister)
	}
	initialInstructions := []byte{12, 7, 8, 5, 16, 2, 0}
	if !bytes.Equal(common.InitialInstructions, initialInstructions) {
		t.Fatalf("Expected InitialInstructions %v, but get %v", initialInstructions, common.InitialInstructions)
	}
}

// buildEntry wraps a CIE or FDE body with a 4-byte length and 4-byte cieid header.
func buildEntry(order binary.ByteOrder, cieid uint32, body []byte) []byte {
	out := make([]byte, 8+len(body))
	order.PutUint32(out[0:4], uint32(4+len(body)))
	order.PutUint32(out[4:8], cieid)
	copy(out[8:], body)
	return out
}

func appendUint16(dst []byte, order binary.ByteOrder, v uint16) []byte {
	var buf [2]byte
	order.PutUint16(buf[:], v)
	return append(dst, buf[:]...)
}

func appendUint32(dst []byte, order binary.ByteOrder, v uint32) []byte {
	var buf [4]byte
	order.PutUint32(buf[:], v)
	return append(dst, buf[:]...)
}

func appendUint64(dst []byte, order binary.ByteOrder, v uint64) []byte {
	var buf [8]byte
	order.PutUint64(buf[:], v)
	return append(dst, buf[:]...)
}

func negU64(v int64) uint64 { return uint64(v) }

func appendPtr(dst []byte, order binary.ByteOrder, enc ptrEnc, ptrSize int, val uint64) []byte {
	switch enc & 0x0f {
	case ptrEncAbs, ptrEncSigned:
		if ptrSize == 4 {
			return appendUint32(dst, order, uint32(val))
		}
		return appendUint64(dst, order, val)
	case ptrEncUdata2, ptrEncSdata2:
		return appendUint16(dst, order, uint16(val))
	case ptrEncUdata4, ptrEncSdata4:
		return appendUint32(dst, order, uint32(val))
	case ptrEncUdata8, ptrEncSdata8:
		return appendUint64(dst, order, val)
	case ptrEncUleb:
		return binary.AppendUvarint(dst, val)
	case ptrEncSleb:
		v := int64(val)
		for {
			b := byte(v & 0x7f)
			v >>= 7
			if (v == 0 && b&0x40 == 0) || (v == -1 && b&0x40 != 0) {
				return append(dst, b)
			}
			dst = append(dst, b|0x80)
		}
	case ptrEncOmit & 0x0f:
		return dst
	default:
		panic("unsupported test ptrEnc")
	}
}

func TestParse_TestdataFrame_Golden(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("testdata/frame")
	if err != nil {
		t.Fatal(err)
	}

	fdes, err := Parse(data, binary.LittleEndian, 0, 8, 0)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if len(fdes) != 1769 {
		t.Fatalf("got %d FDEs, want 1769", len(fdes))
	}

	cie := fdes[0].CIE
	if cie == nil {
		t.Fatal("first FDE has nil CIE")
	}
	if cie.Length != 12 || cie.CIE_id != 0xffffffff || cie.Version != 3 || cie.Augmentation != "" ||
		cie.CodeAlignmentFactor != 1 || cie.DataAlignmentFactor != -4 || cie.ReturnAddressRegister != 16 {
		t.Fatalf("unexpected CIE: %+v", cie)
	}
	wantInit := []byte{12, 7, 8, 144, 2, 0, 0}
	if !bytes.Equal(cie.InitialInstructions, wantInit) {
		t.Fatalf("InitialInstructions = %v, want %v", cie.InitialInstructions, wantInit)
	}

	dataStart := uintptr(unsafe.Pointer(&data[0]))
	dataEnd := dataStart + uintptr(len(data))
	checkSliceAliasing := func(name string, s []byte) {
		t.Helper()
		if s == nil {
			t.Fatalf("%s is nil, want non-nil", name)
		}
		if cap(s) != len(s) {
			t.Fatalf("%s cap=%d != len=%d", name, cap(s), len(s))
		}
		if len(s) > 0 {
			p := uintptr(unsafe.Pointer(&s[0]))
			if p < dataStart || p >= dataEnd {
				t.Fatalf("%s does not alias input data slice", name)
			}
		}
	}
	checkSliceAliasing("CIE.InitialInstructions", cie.InitialInstructions)

	h := sha256.New()
	var buf [24]byte
	for i, fde := range fdes {
		if fde.CIE != cie {
			t.Fatalf("FDE %d has different CIE pointer", i)
		}
		if fde.order != binary.LittleEndian {
			t.Fatalf("FDE %d order = %v, want LittleEndian", i, fde.order)
		}
		checkSliceAliasing("FDE.Instructions", fde.Instructions)
		binary.LittleEndian.PutUint32(buf[0:4], fde.Length)
		binary.LittleEndian.PutUint64(buf[4:12], fde.Begin())
		binary.LittleEndian.PutUint64(buf[12:20], fde.End()-fde.Begin())
		binary.LittleEndian.PutUint32(buf[20:24], uint32(len(fde.Instructions)))
		h.Write(buf[:])
		h.Write(fde.Instructions)
	}
	const wantSHA256 = "93baa45ed2be246b1c1dd3dab6d3f79728abec6c2e58598361b9e3b8710a57b9"
	if got := hex.EncodeToString(h.Sum(nil)); got != wantSHA256 {
		t.Fatalf("FDE digest = %s, want %s", got, wantSHA256)
	}

	if fdes[0].Begin() != 0x400c00 || fdes[0].End() != 0x400c30 {
		t.Fatalf("first FDE range = [%#x, %#x), want [0x400c00, 0x400c30)", fdes[0].Begin(), fdes[0].End())
	}
	if last := fdes[len(fdes)-1]; last.Begin() != 0x483440 || last.End() != 0x483450 {
		t.Fatalf("last FDE range = [%#x, %#x), want [0x483440, 0x483450)", last.Begin(), last.End())
	}

	fc, err := fdes[0].EstablishFrame(fdes[0].Begin())
	if err != nil {
		t.Fatalf("EstablishFrame failed: %v", err)
	}
	if fc.CFA.Rule != RuleCFA || fc.CFA.Reg != 7 || fc.CFA.Offset != 8 || fc.RetAddrReg != 16 {
		t.Fatalf("unexpected FrameContext: CFA=%+v RetAddrReg=%d", fc.CFA, fc.RetAddrReg)
	}
}

func TestParse_ByteOrder(t *testing.T) {
	t.Parallel()
	orders := []struct {
		name  string
		order binary.ByteOrder
	}{
		{"LittleEndian", binary.LittleEndian},
		{"BigEndian", binary.BigEndian},
	}

	for _, ord := range orders {
		for _, ptrSize := range []int{4, 8} {
			t.Run(fmt.Sprintf("%s_ptr%d", ord.name, ptrSize), func(t *testing.T) {
				cie1Body := []byte{3, 0, 1, 0x7c, 16, 0x0c, 0x07, 0x08}
				cie1 := buildEntry(ord.order, 0xffffffff, cie1Body)

				fde1Body := appendPtr(nil, ord.order, ptrEncAbs, ptrSize, 0x1000)
				fde1Body = appendPtr(fde1Body, ord.order, ptrEncAbs, ptrSize, 0x40)
				fde1Body = append(fde1Body, 0x41, 0x0e, 0x10)
				fde1 := buildEntry(ord.order, 0, fde1Body)

				zeroTerm := make([]byte, 4)

				cie2Off := uint32(len(cie1) + len(fde1) + len(zeroTerm))
				cie2Body := []byte{3, 0, 4, 0x78, 30, 0x0c, 0x1f, 0x00}
				cie2 := buildEntry(ord.order, 0xffffffff, cie2Body)

				fde2Body := appendPtr(nil, ord.order, ptrEncAbs, ptrSize, 0x2000)
				fde2Body = appendPtr(fde2Body, ord.order, ptrEncAbs, ptrSize, 0x80)
				fde2Body = append(fde2Body, 0x00)
				fde2 := buildEntry(ord.order, cie2Off, fde2Body)

				// Reference the earlier CIE (offset 0) after cie2 was parsed to exercise
				// the ciemap fallback path in lookupCIE.
				fde3Body := appendPtr(nil, ord.order, ptrEncAbs, ptrSize, 0x3000)
				fde3Body = appendPtr(fde3Body, ord.order, ptrEncAbs, ptrSize, 0x20)
				fde3Body = append(fde3Body, 0x42)
				fde3 := buildEntry(ord.order, 0, fde3Body)

				var section []byte
				section = append(section, cie1...)
				section = append(section, fde1...)
				section = append(section, zeroTerm...)
				section = append(section, cie2...)
				section = append(section, fde2...)
				section = append(section, fde3...)
				section = append(section, zeroTerm...)

				const staticBase = uint64(0x10000)
				fdes, err := Parse(section, ord.order, staticBase, ptrSize, 0)
				if err != nil {
					t.Fatalf("Parse(%s, ptrSize=%d) error: %v", ord.name, ptrSize, err)
				}
				if len(fdes) != 3 {
					t.Fatalf("got %d FDEs, want 3", len(fdes))
				}

				if fdes[0].Begin() != staticBase+0x1000 || fdes[0].End() != staticBase+0x1040 {
					t.Fatalf("FDE[0] = [%#x, %#x)", fdes[0].Begin(), fdes[0].End())
				}
				if fdes[0].CIE.ReturnAddressRegister != 16 || !bytes.Equal(fdes[0].Instructions, []byte{0x41, 0x0e, 0x10}) {
					t.Fatalf("FDE[0] CIE/Instructions mismatch: %+v %v", fdes[0].CIE, fdes[0].Instructions)
				}
				if fdes[0].order != ord.order {
					t.Fatalf("FDE[0].order = %v, want %v", fdes[0].order, ord.order)
				}

				if fdes[1].Begin() != staticBase+0x2000 || fdes[1].End() != staticBase+0x2080 {
					t.Fatalf("FDE[1] = [%#x, %#x)", fdes[1].Begin(), fdes[1].End())
				}
				if fdes[1].CIE.ReturnAddressRegister != 30 || fdes[1].CIE.CodeAlignmentFactor != 4 || fdes[1].CIE.DataAlignmentFactor != -8 {
					t.Fatalf("FDE[1] CIE mismatch: %+v", fdes[1].CIE)
				}

				if fdes[2].Begin() != staticBase+0x3000 || fdes[2].End() != staticBase+0x3020 {
					t.Fatalf("FDE[2] = [%#x, %#x)", fdes[2].Begin(), fdes[2].End())
				}
				if fdes[2].CIE != fdes[0].CIE {
					t.Fatalf("FDE[2].CIE = %p, want FDE[0].CIE %p", fdes[2].CIE, fdes[0].CIE)
				}
				if !bytes.Equal(fdes[2].Instructions, []byte{0x42}) {
					t.Fatalf("FDE[2].Instructions = %x, want 42", fdes[2].Instructions)
				}
			})
		}
	}

	// Verify nil byte order defaults to binary.LittleEndian.
	cie := buildEntry(binary.LittleEndian, 0xffffffff, []byte{3, 0, 1, 0x7c, 16})
	fdeBody := appendPtr(nil, binary.LittleEndian, ptrEncAbs, 8, 0x500)
	fdeBody = appendPtr(fdeBody, binary.LittleEndian, ptrEncAbs, 8, 0x20)
	fde := buildEntry(binary.LittleEndian, 0, fdeBody)
	fdes, err := Parse(append(cie, fde...), nil, 0, 8, 0)
	if err != nil {
		t.Fatalf("Parse(nil order) error: %v", err)
	}
	if len(fdes) != 1 || fdes[0].Begin() != 0x500 || fdes[0].End() != 0x520 || fdes[0].order != binary.LittleEndian {
		t.Fatalf("unexpected nil-order result: %+v", fdes)
	}
}

func TestParse_EHFrame_EncodingsAndAugmentations(t *testing.T) {
	t.Parallel()
	const ehAddr = uint64(0x500000)

	cases := []struct {
		name       string
		order      binary.ByteOrder
		ptrSize    int
		staticBase uint64
		cieVer     byte
		retReg     []byte
		wantRet    uint64
		aug        string
		enc        ptrEnc
		rawBegin   uint64
		rawSize    uint64
		wantBegin  func(fdeBodyOff int) uint64
		wantSize   uint64
		fdeAug     []byte
	}{
		{
			name: "LE_zR_sdata4_pcrel_v1", order: binary.LittleEndian, ptrSize: 8, cieVer: 1, retReg: []byte{16}, wantRet: 16,
			aug: "zR", enc: ptrEncSdata4 | ptrEncPCRel, rawBegin: negU64(-0x100), rawSize: 0x50,
			wantBegin: func(off int) uint64 { return ehAddr + uint64(off) - 0x100 }, wantSize: 0x50,
		},
		{
			name: "BE_zR_sdata4_pcrel_v1", order: binary.BigEndian, ptrSize: 8, cieVer: 1, retReg: []byte{30}, wantRet: 30,
			aug: "zR", enc: ptrEncSdata4 | ptrEncPCRel, rawBegin: negU64(-0x200), rawSize: 0x70,
			wantBegin: func(off int) uint64 { return ehAddr + uint64(off) - 0x200 }, wantSize: 0x70,
		},
		{
			name: "LE_zPLR_udata4_v3", order: binary.LittleEndian, ptrSize: 8, cieVer: 3, retReg: []byte{0x80, 0x01}, wantRet: 128,
			aug: "zPLR", enc: ptrEncUdata4, rawBegin: 0x401000, rawSize: 0x30,
			wantBegin: func(int) uint64 { return 0x401000 }, wantSize: 0x30, fdeAug: []byte{0xde, 0xad, 0xbe, 0xef},
		},
		{
			name: "BE_zPLR_udata2_pcrel", order: binary.BigEndian, ptrSize: 4, cieVer: 1, retReg: []byte{14}, wantRet: 14,
			aug: "zPLR", enc: ptrEncUdata2 | ptrEncPCRel, rawBegin: 0x1234, rawSize: 0x44,
			wantBegin: func(off int) uint64 { return ehAddr + uint64(off) + 0x1234 }, wantSize: 0x44, fdeAug: []byte{0xaa, 0xbb},
		},
		{
			name: "LE_zR_sdata2_pcrel", order: binary.LittleEndian, ptrSize: 8, cieVer: 1, retReg: []byte{16}, wantRet: 16,
			aug: "zR", enc: ptrEncSdata2 | ptrEncPCRel, rawBegin: negU64(-0x20), rawSize: 0x10,
			wantBegin: func(off int) uint64 { return ehAddr + uint64(off) - 0x20 }, wantSize: 0x10,
		},
		{
			name: "BE_zR_udata8", order: binary.BigEndian, ptrSize: 8, cieVer: 1, retReg: []byte{16}, wantRet: 16,
			aug: "zR", enc: ptrEncUdata8, rawBegin: 0x1122334455667788, rawSize: 0x90,
			wantBegin: func(int) uint64 { return 0x1122334455667788 }, wantSize: 0x90,
		},
		{
			name: "LE_zR_sdata8_pcrel", order: binary.LittleEndian, ptrSize: 8, cieVer: 1, retReg: []byte{16}, wantRet: 16,
			aug: "zR", enc: ptrEncSdata8 | ptrEncPCRel, rawBegin: negU64(-0x400), rawSize: 0x60,
			wantBegin: func(off int) uint64 { return ehAddr + uint64(off) - 0x400 }, wantSize: 0x60,
		},
		{
			name: "LE_zR_uleb", order: binary.LittleEndian, ptrSize: 8, cieVer: 1, retReg: []byte{16}, wantRet: 16,
			aug: "zR", enc: ptrEncUleb, rawBegin: 0x12345, rawSize: 0x200,
			wantBegin: func(int) uint64 { return 0x12345 }, wantSize: 0x200,
		},
		{
			name: "LE_zR_sleb_pcrel", order: binary.LittleEndian, ptrSize: 8, cieVer: 1, retReg: []byte{16}, wantRet: 16,
			aug: "zR", enc: ptrEncSleb | ptrEncPCRel, rawBegin: negU64(-0x150), rawSize: 0x80,
			wantBegin: func(off int) uint64 { return ehAddr + uint64(off) - 0x150 }, wantSize: 0x80,
		},
		{
			name: "LE_zS_abs", order: binary.LittleEndian, ptrSize: 8, cieVer: 1, retReg: []byte{16}, wantRet: 16,
			aug: "zS", enc: ptrEncAbs, rawBegin: 0x402000, rawSize: 0x28,
			wantBegin: func(int) uint64 { return 0x402000 }, wantSize: 0x28,
		},
		{
			name: "BE_zR_signed_ptr4_pcrel", order: binary.BigEndian, ptrSize: 4, cieVer: 1, retReg: []byte{14}, wantRet: 14,
			aug: "zR", enc: ptrEncSigned | ptrEncPCRel, rawBegin: negU64(-0x40), rawSize: 0x24,
			wantBegin: func(off int) uint64 { return ehAddr + uint64(off) - 0x40 }, wantSize: 0x24,
		},
		{
			name: "LE_zR_signed_ptr8_pcrel", order: binary.LittleEndian, ptrSize: 8, cieVer: 1, retReg: []byte{16}, wantRet: 16,
			aug: "zR", enc: ptrEncSigned | ptrEncPCRel, rawBegin: negU64(-0x80), rawSize: 0x38,
			wantBegin: func(off int) uint64 { return ehAddr + uint64(off) - 0x80 }, wantSize: 0x38,
		},
		{
			name: "LE_zR_abs_ptr8_pcrel", order: binary.LittleEndian, ptrSize: 8, cieVer: 1, retReg: []byte{16}, wantRet: 16,
			aug: "zR", enc: ptrEncAbs | ptrEncPCRel, rawBegin: 0x100, rawSize: 0x40,
			wantBegin: func(off int) uint64 { return ehAddr + uint64(off) + 0x100 }, wantSize: 0x40,
		},
		{
			name: "BE_zR_abs_ptr4_pcrel", order: binary.BigEndian, ptrSize: 4, cieVer: 1, retReg: []byte{14}, wantRet: 14,
			aug: "zR", enc: ptrEncAbs | ptrEncPCRel, rawBegin: 0x200, rawSize: 0x18,
			wantBegin: func(off int) uint64 { return ehAddr + uint64(off) + 0x200 }, wantSize: 0x18,
		},
		{
			name: "LE_zR_sdata4_pcrel_staticBase", order: binary.LittleEndian, ptrSize: 8, staticBase: 0x200000, cieVer: 1, retReg: []byte{16}, wantRet: 16,
			aug: "zR", enc: ptrEncSdata4 | ptrEncPCRel, rawBegin: negU64(-0x100), rawSize: 0x50,
			wantBegin: func(off int) uint64 { return ehAddr + uint64(off) - 0x100 }, wantSize: 0x50,
		},
		{
			name: "LE_zR_omit", order: binary.LittleEndian, ptrSize: 8, cieVer: 1, retReg: []byte{16}, wantRet: 16,
			aug: "zR", enc: ptrEncOmit, rawBegin: 0, rawSize: 0,
			wantBegin: func(int) uint64 { return 0 }, wantSize: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var cieBody []byte
			cieBody = append(cieBody, tc.cieVer)
			cieBody = append(cieBody, tc.aug...)
			cieBody = append(cieBody, 0)    // NUL
			cieBody = append(cieBody, 1)    // code alignment
			cieBody = append(cieBody, 0x78) // data alignment = -8
			cieBody = append(cieBody, tc.retReg...)

			var augData []byte
			for i := 1; i < len(tc.aug); i++ {
				switch tc.aug[i] {
				case 'P':
					// Indirect + PC-relative 4-byte personality pointer
					augData = append(augData, byte(ptrEncIndirect|ptrEncPCRel|ptrEncSdata4))
					augData = appendUint32(augData, tc.order, 0x12345678)
				case 'L':
					augData = append(augData, byte(ptrEncUdata4))
				case 'R':
					augData = append(augData, byte(tc.enc))
				case 'S':
				}
			}
			cieBody = binary.AppendUvarint(cieBody, uint64(len(augData)))
			cieBody = append(cieBody, augData...)
			cieBody = append(cieBody, 0x0c, 0x07, 0x08)

			cie := buildEntry(tc.order, 0, cieBody)

			var fdeBody []byte
			fdeBody = appendPtr(fdeBody, tc.order, tc.enc, tc.ptrSize, tc.rawBegin)
			fdeBody = appendPtr(fdeBody, tc.order, tc.enc&0x0f, tc.ptrSize, tc.rawSize)
			fdeBody = binary.AppendUvarint(fdeBody, uint64(len(tc.fdeAug)))
			fdeBody = append(fdeBody, tc.fdeAug...)
			wantInstr := []byte{0x42, 0x0e, 0x10}
			fdeBody = append(fdeBody, wantInstr...)

			fdeStart := len(cie)
			ciePtr := uint32(fdeStart + 4) // points back to CIE at offset 0
			fde := buildEntry(tc.order, ciePtr, fdeBody)

			section := append(cie, fde...)
			section = append(section, 0, 0, 0, 0) // terminator

			fdes, err := Parse(section, tc.order, tc.staticBase, tc.ptrSize, ehAddr)
			if err != nil {
				t.Fatalf("Parse error: %v", err)
			}
			if len(fdes) != 1 {
				t.Fatalf("got %d FDEs, want 1", len(fdes))
			}
			fdeBodyOff := fdeStart + 8
			wantBegin := tc.wantBegin(fdeBodyOff) + tc.staticBase
			if fdes[0].Begin() != wantBegin || fdes[0].End() != wantBegin+tc.wantSize {
				t.Fatalf("range = [%#x, %#x), want [%#x, %#x)", fdes[0].Begin(), fdes[0].End(), wantBegin, wantBegin+tc.wantSize)
			}
			if fdes[0].CIE.staticBase != tc.staticBase {
				t.Fatalf("CIE.staticBase = %#x, want %#x", fdes[0].CIE.staticBase, tc.staticBase)
			}
			if fdes[0].CIE.ReturnAddressRegister != tc.wantRet {
				t.Fatalf("ReturnAddressRegister = %d, want %d", fdes[0].CIE.ReturnAddressRegister, tc.wantRet)
			}
			if !bytes.Equal(fdes[0].Instructions, wantInstr) {
				t.Fatalf("Instructions = %x, want %x", fdes[0].Instructions, wantInstr)
			}
		})
	}
}

func TestParse_ValidEdgeCases(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"nil", nil},
		{"empty", []byte{}},
		{"zero_terminators", []byte{0, 0, 0, 0, 0, 0, 0, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fdes, err := Parse(tc.data, binary.LittleEndian, 0, 8, 0)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(fdes) != 0 {
				t.Fatalf("got %d FDEs, want 0", len(fdes))
			}
		})
	}

	// CIE with empty InitialInstructions and FDE with empty Instructions.
	cie := buildEntry(binary.LittleEndian, 0xffffffff, []byte{3, 0, 1, 0x7c, 16})
	fdeBody := appendPtr(nil, binary.LittleEndian, ptrEncAbs, 8, 0x1000)
	fdeBody = appendPtr(fdeBody, binary.LittleEndian, ptrEncAbs, 8, 0x20)
	fde := buildEntry(binary.LittleEndian, 0, fdeBody)

	fdes, err := Parse(append(cie, fde...), binary.LittleEndian, 0, 8, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(fdes) != 1 {
		t.Fatalf("got %d FDEs, want 1", len(fdes))
	}
	if fdes[0].CIE.InitialInstructions == nil || len(fdes[0].CIE.InitialInstructions) != 0 || cap(fdes[0].CIE.InitialInstructions) != 0 {
		t.Fatalf("unexpected empty InitialInstructions: nil=%v len=%d cap=%d",
			fdes[0].CIE.InitialInstructions == nil, len(fdes[0].CIE.InitialInstructions), cap(fdes[0].CIE.InitialInstructions))
	}
	if fdes[0].Instructions == nil || len(fdes[0].Instructions) != 0 || cap(fdes[0].Instructions) != 0 {
		t.Fatalf("unexpected empty Instructions: nil=%v len=%d cap=%d",
			fdes[0].Instructions == nil, len(fdes[0].Instructions), cap(fdes[0].Instructions))
	}
}

func TestParse_EHFrameZeroTerminator(t *testing.T) {
	t.Parallel()
	const ehAddr = uint64(0x500000)

	buildEHPrefix := func(order binary.ByteOrder) ([]byte, int, int) {
		cieBody := []byte{1, 'z', 'R', 0, 1, 0x78, 16, 1, byte(ptrEncSdata4 | ptrEncPCRel), 0x0c, 0x07, 0x08}
		cie := buildEntry(order, 0, cieBody)

		fde1Start := len(cie)
		var fde1Body []byte
		fde1Body = appendPtr(fde1Body, order, ptrEncSdata4|ptrEncPCRel, 8, negU64(-0x100))
		fde1Body = appendPtr(fde1Body, order, ptrEncSdata4, 8, 0x40)
		fde1Body = append(fde1Body, 0, 0x41)
		fde1 := buildEntry(order, uint32(fde1Start+4), fde1Body)

		fde2Start := len(cie) + len(fde1)
		var fde2Body []byte
		fde2Body = appendPtr(fde2Body, order, ptrEncSdata4|ptrEncPCRel, 8, 0x200)
		fde2Body = appendPtr(fde2Body, order, ptrEncSdata4, 8, 0x60)
		fde2Body = append(fde2Body, 0, 0x42)
		fde2 := buildEntry(order, uint32(fde2Start+4), fde2Body)

		var sec []byte
		sec = append(sec, cie...)
		sec = append(sec, fde1...)
		sec = append(sec, fde2...)
		sec = append(sec, 0, 0, 0, 0) // zero-length terminator
		return sec, fde1Start + 8, fde2Start + 8
	}

	le := binary.LittleEndian
	extraCIE := buildEntry(le, 0, []byte{1, 'z', 'R', 0, 1, 0x78, 16, 1, byte(ptrEncSdata4 | ptrEncPCRel)})
	extraFDEBody := appendPtr(nil, le, ptrEncSdata4|ptrEncPCRel, 8, 0x300)
	extraFDEBody = appendPtr(extraFDEBody, le, ptrEncSdata4, 8, 0x20)
	extraFDEBody = append(extraFDEBody, 0)
	extraFDE := buildEntry(le, uint32(len(extraCIE)+4), extraFDEBody)

	trailingCases := []struct {
		name     string
		order    binary.ByteOrder
		trailing []byte
	}{
		{"truncated_1_byte", le, []byte{0x01}},
		{"truncated_3_bytes", le, []byte{0x01, 0x02, 0x03}},
		{"huge_length", le, []byte{0xff, 0x00, 0x00, 0x01, 0xde, 0xad}},
		{"small_length", le, []byte{0x01, 0x00, 0x00, 0x00, 0xaa, 0xbb, 0xcc, 0xdd}},
		{"64bit_marker", le, []byte{0xff, 0xff, 0xff, 0xff, 0, 0, 0, 0, 0, 0, 0, 0}},
		{"corrupt_cie_ptr", le, buildEntry(le, 0xdeadbeef, make([]byte, 16))},
		{"valid_entries_after_terminator", le, append(append([]byte{}, extraCIE...), extraFDE...)},
		{"big_endian_trailing_garbage", binary.BigEndian, []byte{0x00, 0x00, 0x00, 0x20, 0xde, 0xad}},
	}

	for _, tc := range trailingCases {
		t.Run(tc.name, func(t *testing.T) {
			prefix, fde1BodyOff, fde2BodyOff := buildEHPrefix(tc.order)
			data := append(prefix, tc.trailing...)

			pctx := parseContext{
				order:        tc.order,
				littleEndian: tc.order == binary.LittleEndian,
				ptrSize:      8,
				ehFrameAddr:  ehAddr,
				lastCIEOff:   -1,
			}
			if got := pctx.countFDEs(data); got != 2 {
				t.Fatalf("countFDEs() = %d, want 2", got)
			}

			fdes, err := Parse(data, tc.order, 0, 8, ehAddr)
			if err != nil {
				t.Fatalf("Parse() unexpected error: %v", err)
			}
			if len(fdes) != 2 {
				t.Fatalf("got %d FDEs, want 2", len(fdes))
			}
			if cap(fdes) != 2 {
				t.Fatalf("cap(fdes) = %d, want 2", cap(fdes))
			}

			wantBegin0 := ehAddr + uint64(fde1BodyOff) - 0x100
			if fdes[0].Begin() != wantBegin0 || fdes[0].End() != wantBegin0+0x40 {
				t.Fatalf("FDE[0] = [%#x, %#x), want [%#x, %#x)", fdes[0].Begin(), fdes[0].End(), wantBegin0, wantBegin0+0x40)
			}
			wantBegin1 := ehAddr + uint64(fde2BodyOff) + 0x200
			if fdes[1].Begin() != wantBegin1 || fdes[1].End() != wantBegin1+0x60 {
				t.Fatalf("FDE[1] = [%#x, %#x), want [%#x, %#x)", fdes[1].Begin(), fdes[1].End(), wantBegin1, wantBegin1+0x60)
			}
		})
	}

	t.Run("terminator_only_with_trailing_garbage", func(t *testing.T) {
		data := []byte{0, 0, 0, 0, 0xde, 0xad, 0xbe, 0xef}
		pctx := parseContext{order: le, littleEndian: true, ptrSize: 8, ehFrameAddr: ehAddr, lastCIEOff: -1}
		if got := pctx.countFDEs(data); got != 0 {
			t.Fatalf("countFDEs() = %d, want 0", got)
		}
		fdes, err := Parse(data, le, 0, 8, ehAddr)
		if err != nil {
			t.Fatalf("Parse() unexpected error: %v", err)
		}
		if fdes == nil || len(fdes) != 0 {
			t.Fatalf("got %v, want empty non-nil FrameDescriptionEntries", fdes)
		}
	})

	t.Run("debug_frame_continues_past_zero_padding", func(t *testing.T) {
		cie := buildEntry(le, 0xffffffff, []byte{3, 0, 1, 0x7c, 16})
		fdeBody := appendPtr(nil, le, ptrEncAbs, 8, 0x1000)
		fdeBody = appendPtr(fdeBody, le, ptrEncAbs, 8, 0x20)
		fde1 := buildEntry(le, 0, fdeBody)
		fde2Body := appendPtr(nil, le, ptrEncAbs, 8, 0x2000)
		fde2Body = appendPtr(fde2Body, le, ptrEncAbs, 8, 0x30)
		fde2 := buildEntry(le, 0, fde2Body)

		var sec []byte
		sec = append(sec, cie...)
		sec = append(sec, fde1...)
		sec = append(sec, 0, 0, 0, 0) // zero padding between entries in .debug_frame
		sec = append(sec, fde2...)

		fdes, err := Parse(sec, le, 0, 8, 0)
		if err != nil {
			t.Fatalf("Parse(.debug_frame) unexpected error: %v", err)
		}
		if len(fdes) != 2 || fdes[0].Begin() != 0x1000 || fdes[1].Begin() != 0x2000 {
			t.Fatalf("unexpected .debug_frame FDEs: len=%d", len(fdes))
		}

		// Trailing malformed bytes after zero padding in .debug_frame must still error.
		malformed := append(append([]byte{}, sec...), 0x00, 0x00, 0x00, 0x00, 0xde, 0xad)
		if _, err := Parse(malformed, le, 0, 8, 0); err == nil {
			t.Fatal("Parse(.debug_frame) with trailing malformed bytes returned nil error, want error")
		}
	})
}

func TestParse_MalformedAndTruncated(t *testing.T) {
	t.Parallel()
	le := binary.LittleEndian
	validDebugCIE := buildEntry(le, 0xffffffff, []byte{3, 0, 1, 0x7c, 16})
	validEHCIER := buildEntry(le, 0, []byte{1, 'z', 'R', 0, 1, 0x78, 16, 1, byte(ptrEncSdata4 | ptrEncPCRel)})

	cases := []struct {
		name        string
		data        []byte
		ptrSize     int
		ehFrameAddr uint64
	}{
		{"trailing_1_byte", []byte{0x01}, 8, 0},
		{"trailing_2_bytes", []byte{0x01, 0x02}, 8, 0},
		{"trailing_3_bytes", []byte{0x01, 0x02, 0x03}, 8, 0},
		{"length_1_underflow", []byte{1, 0, 0, 0, 0, 0, 0, 0}, 8, 0},
		{"length_1_underflow_cie", []byte{1, 0, 0, 0, 0xff, 0xff, 0xff, 0xff}, 8, 0},
		{"length_2_underflow", []byte{2, 0, 0, 0, 0, 0, 0, 0}, 8, 0},
		{"length_3_underflow", []byte{3, 0, 0, 0, 0, 0, 0, 0}, 8, 0},
		{"length_64bit_dwarf", []byte{0xff, 0xff, 0xff, 0xff, 0, 0, 0, 0, 0, 0, 0, 0}, 8, 0},
		{"length_64bit_dwarf_eh", []byte{0xff, 0xff, 0xff, 0xff, 0, 0, 0, 0, 0, 0, 0, 0}, 8, 0x1000},
		{"length_gt_remaining_cieid", []byte{4, 0, 0, 0, 0xff, 0xff}, 8, 0},
		{"length_gt_remaining_body", []byte{20, 0, 0, 0, 0xff, 0xff, 0xff, 0xff, 3, 0}, 8, 0},
		{"unknown_cie_id_debug", buildEntry(le, 0x40, make([]byte, 16)), 8, 0},
		{"eh_cie_ptr_underflow", append(append([]byte{}, validEHCIER...), buildEntry(le, 0x1000, make([]byte, 16))...), 8, 0x1000},
		{"eh_unknown_cie_offset", append(append([]byte{}, validEHCIER...), buildEntry(le, 6, make([]byte, 16))...), 8, 0x1000},
		{"cie_empty_body", buildEntry(le, 0xffffffff, nil), 8, 0},
		{"cie_unterminated_aug", buildEntry(le, 0xffffffff, []byte{3, 'z', 'R'}), 8, 0},
		{"cie_truncated_uleb_code_align", buildEntry(le, 0xffffffff, []byte{3, 0, 0x80}), 8, 0},
		{"cie_truncated_sleb_data_align", buildEntry(le, 0xffffffff, []byte{3, 0, 1, 0x80}), 8, 0},
		{"cie_overlong_uleb", buildEntry(le, 0xffffffff, []byte{3, 0, 0x81, 0x81, 0x81, 0x81, 0x81, 0x81, 0x81, 0x81, 0x81, 0x81, 0x01, 0x7c, 16}), 8, 0},
		{"cie_overlong_sleb", buildEntry(le, 0xffffffff, []byte{3, 0, 1, 0x81, 0x81, 0x81, 0x81, 0x81, 0x81, 0x81, 0x81, 0x81, 0x81, 0x01, 16}), 8, 0},
		{"cie_truncated_retreg_v3", buildEntry(le, 0xffffffff, []byte{3, 0, 1, 0x7c}), 8, 0},
		{"cie_truncated_retreg_eh_v1", buildEntry(le, 0, []byte{1, 0, 1, 0x7c}), 8, 0x1000},
		{"cie_eh_unsupported_eh_aug", buildEntry(le, 0, []byte{1, 'e', 'h', 0, 1, 0x7c, 16}), 8, 0x1000},
		{"cie_eh_unsupported_non_z", buildEntry(le, 0, []byte{1, 'x', 0, 1, 0x7c, 16}), 8, 0x1000},
		{"cie_eh_truncated_aug_len", buildEntry(le, 0, []byte{1, 'z', 'R', 0, 1, 0x7c, 16}), 8, 0x1000},
		{"cie_eh_aug_len_exceeds_body", buildEntry(le, 0, []byte{1, 'z', 'R', 0, 1, 0x7c, 16, 10, 0x1b}), 8, 0x1000},
		{"cie_eh_truncated_L", buildEntry(le, 0, []byte{1, 'z', 'L', 0, 1, 0x7c, 16, 0}), 8, 0x1000},
		{"cie_eh_truncated_R", buildEntry(le, 0, []byte{1, 'z', 'R', 0, 1, 0x7c, 16, 0}), 8, 0x1000},
		{"cie_eh_unsupported_R_enc_textrel", buildEntry(le, 0, []byte{1, 'z', 'R', 0, 1, 0x7c, 16, 1, byte(ptrEncTextRel)}), 8, 0x1000},
		{"cie_eh_unsupported_R_enc_datarel", buildEntry(le, 0, []byte{1, 'z', 'R', 0, 1, 0x7c, 16, 1, byte(ptrEncDataRel | ptrEncUdata4)}), 8, 0x1000},
		{"cie_eh_unsupported_R_enc_funcrel", buildEntry(le, 0, []byte{1, 'z', 'R', 0, 1, 0x7c, 16, 1, byte(ptrEncFuncRel | ptrEncUdata4)}), 8, 0x1000},
		{"cie_eh_unsupported_R_enc_aligned", buildEntry(le, 0, []byte{1, 'z', 'R', 0, 1, 0x7c, 16, 1, byte(ptrEncAligned | ptrEncUdata4)}), 8, 0x1000},
		{"cie_eh_unsupported_R_enc_indirect", buildEntry(le, 0, []byte{1, 'z', 'R', 0, 1, 0x7c, 16, 1, byte(ptrEncIndirect | ptrEncUdata4)}), 8, 0x1000},
		{"cie_eh_truncated_P_enc", buildEntry(le, 0, []byte{1, 'z', 'P', 0, 1, 0x7c, 16, 0}), 8, 0x1000},
		{"cie_eh_truncated_P_ptr", buildEntry(le, 0, []byte{1, 'z', 'P', 0, 1, 0x7c, 16, 3, byte(ptrEncUdata4), 1, 2}), 8, 0x1000},
		{"cie_eh_unsupported_P_enc", buildEntry(le, 0, []byte{1, 'z', 'P', 0, 1, 0x7c, 16, 1, 0x20}), 8, 0x1000},
		{"cie_eh_unsupported_aug_char", buildEntry(le, 0, []byte{1, 'z', 'X', 0, 1, 0x7c, 16, 0}), 8, 0x1000},
		{"fde_truncated_begin_abs8", append(append([]byte{}, validDebugCIE...), buildEntry(le, 0, []byte{1, 2, 3, 4})...), 8, 0},
		{"fde_truncated_size_abs8", append(append([]byte{}, validDebugCIE...), buildEntry(le, 0, make([]byte, 12))...), 8, 0},
		{"fde_truncated_begin_abs4", append(append([]byte{}, validDebugCIE...), buildEntry(le, 0, []byte{1, 2})...), 4, 0},
		{"fde_unsupported_ptrsize", append(append([]byte{}, validDebugCIE...), buildEntry(le, 0, make([]byte, 16))...), 3, 0},
		{"fde_eh_truncated_aug_uleb", append(append([]byte{}, validEHCIER...), buildEntry(le, uint32(len(validEHCIER)+4), []byte{0, 0, 0, 0, 0x10, 0, 0, 0, 0x80})...), 8, 0x1000},
		{"fde_eh_aug_len_past_eof", append(append([]byte{}, validEHCIER...), buildEntry(le, uint32(len(validEHCIER)+4), []byte{0, 0, 0, 0, 0x10, 0, 0, 0, 0x40, 0xaa})...), 8, 0x1000},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("Parse panicked on %s: %v", tc.name, r)
				}
			}()
			_, err := Parse(tc.data, le, 0, tc.ptrSize, tc.ehFrameAddr)
			if err == nil {
				t.Fatalf("Parse(%s) returned nil error, want non-nil", tc.name)
			}
		})
	}
}

func TestLEB128Boundaries(t *testing.T) {
	t.Parallel()

	t.Run("ULEB128", func(t *testing.T) {
		cases := []struct {
			name   string
			in     []byte
			want   uint64
			wantN  int
			wantOK bool
		}{
			{"empty", nil, 0, 0, false},
			{"truncated", []byte{0x80}, 0, 0, false},
			{"zero", []byte{0x00}, 0, 1, true},
			{"127", []byte{0x7f}, 127, 1, true},
			{"128", []byte{0x80, 0x01}, 128, 2, true},
			{"max_uint64", []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01}, math.MaxUint64, 10, true},
			{"bit63", []byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x01}, 1 << 63, 10, true},
			{"zero_10bytes", []byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x00}, 0, 10, true},
			{"overflow_byte9_0x02", []byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x02}, 0, 0, false},
			{"overflow_byte9_0x80", []byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x00}, 0, 0, false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, n, ok := readULEB128(tc.in)
				if ok != tc.wantOK || n != tc.wantN || got != tc.want {
					t.Fatalf("readULEB128(%x) = (%#x, %d, %v), want (%#x, %d, %v)", tc.in, got, n, ok, tc.want, tc.wantN, tc.wantOK)
				}
			})
		}
	})

	t.Run("SLEB128", func(t *testing.T) {
		cases := []struct {
			name   string
			in     []byte
			want   int64
			wantN  int
			wantOK bool
		}{
			{"empty", nil, 0, 0, false},
			{"truncated", []byte{0x80}, 0, 0, false},
			{"zero", []byte{0x00}, 0, 1, true},
			{"63", []byte{0x3f}, 63, 1, true},
			{"minus1", []byte{0x7f}, -1, 1, true},
			{"minus64", []byte{0x40}, -64, 1, true},
			{"64", []byte{0xc0, 0x00}, 64, 2, true},
			{"minus65", []byte{0xbf, 0x7f}, -65, 2, true},
			{"max_int64", []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x00}, math.MaxInt64, 10, true},
			{"min_int64", []byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x7f}, math.MinInt64, 10, true},
			{"minus1_10bytes", []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f}, -1, 10, true},
			{"overflow_byte9_0x01", []byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x01}, 0, 0, false},
			{"overflow_byte9_0x7e", []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7e}, 0, 0, false},
			{"overflow_byte9_0x80", []byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x00}, 0, 0, false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, n, ok := readSLEB128(tc.in)
				if ok != tc.wantOK || n != tc.wantN || got != tc.want {
					t.Fatalf("readSLEB128(%x) = (%d, %d, %v), want (%d, %d, %v)", tc.in, got, n, ok, tc.want, tc.wantN, tc.wantOK)
				}
			})
		}
	})
}

func TestDwarfEndian(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		data []byte
		want binary.ByteOrder
	}{
		{"nil", nil, binary.LittleEndian},
		{"short_3", []byte{0x10, 0x00, 0x00}, binary.LittleEndian},
		{"short_5", []byte{0x10, 0x00, 0x00, 0x00, 0x04}, binary.LittleEndian},
		{"dwarf32_le", []byte{0x10, 0x00, 0x00, 0x00, 0x04, 0x00}, binary.LittleEndian},
		{"dwarf32_be", []byte{0x00, 0x00, 0x00, 0x10, 0x00, 0x04}, binary.BigEndian},
		{"dwarf64_le", []byte{0xff, 0xff, 0xff, 0xff, 0x10, 0, 0, 0, 0, 0, 0, 0, 0x05, 0x00}, binary.LittleEndian},
		{"dwarf64_be", []byte{0xff, 0xff, 0xff, 0xff, 0, 0, 0, 0, 0, 0, 0, 0x10, 0x00, 0x05}, binary.BigEndian},
		{"dwarf64_short", []byte{0xff, 0xff, 0xff, 0xff, 0x10, 0, 0, 0, 0, 0, 0, 0, 0x05}, binary.LittleEndian},
		{"zero_version", []byte{0x10, 0x00, 0x00, 0x00, 0x00, 0x00}, binary.LittleEndian},
		{"debug_frame_cie", []byte{0x10, 0x00, 0x00, 0x00, 0xff, 0xff, 0xff, 0xff}, binary.LittleEndian},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DwarfEndian(tc.data); got != tc.want {
				t.Fatalf("DwarfEndian(%x) = %v, want %v", tc.data, got, tc.want)
			}
		})
	}
}

func FuzzParse(f *testing.F) {
	if data, err := os.ReadFile("testdata/frame"); err == nil {
		f.Add(data, false, uint8(8), uint64(0))
	}
	le := binary.LittleEndian
	be := binary.BigEndian
	ehCIE := buildEntry(le, 0, []byte{1, 'z', 'R', 0, 1, 0x78, 16, 1, byte(ptrEncSdata4 | ptrEncPCRel), 0x0c, 0x07, 0x08})
	ehFDE := buildEntry(le, uint32(len(ehCIE)+4), []byte{0xf0, 0xff, 0xff, 0xff, 0x20, 0, 0, 0, 0, 0x41})
	f.Add(append(ehCIE, ehFDE...), false, uint8(8), uint64(0x400000))

	beCIE := buildEntry(be, 0xffffffff, []byte{3, 0, 1, 0x7c, 16})
	beFDE := buildEntry(be, 0, append(appendPtr(nil, be, ptrEncAbs, 4, 0x1000), appendPtr(nil, be, ptrEncAbs, 4, 0x20)...))
	f.Add(append(beCIE, beFDE...), true, uint8(4), uint64(0))

	f.Fuzz(func(t *testing.T, data []byte, bigEndian bool, ptrSize uint8, ehAddr uint64) {
		var order binary.ByteOrder = binary.LittleEndian
		if bigEndian {
			order = binary.BigEndian
		}
		ps := 8
		if ptrSize%2 == 0 {
			ps = 4
		}
		_, _ = Parse(data, order, 0, ps, ehAddr)
	})
}

func BenchmarkParse(b *testing.B) {
	f, err := os.Open("testdata/frame")
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()

	data, err := io.ReadAll(f)
	if err != nil {
		b.Fatal(err)
	}

	for b.Loop() {
		if _, err := Parse(data, binary.LittleEndian, 0, ptrSizeByRuntimeArch(), 0); err != nil {
			b.Fatal(err)
		}
	}
}
