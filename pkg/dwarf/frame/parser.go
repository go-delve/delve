// Package frame contains data structures and
// related functions for parsing and searching
// through Dwarf .debug_frame data.
package frame

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
)

type parseContext struct {
	order        binary.ByteOrder
	littleEndian bool
	staticBase   uint64
	ptrSize      int
	ehFrameAddr  uint64

	// Single-entry CIE cache avoids map allocation and lookups in the common
	// case where all FDEs reference the same CIE.
	lastCIEOff int
	lastCIE    *CommonInformationEntry
	ciemap     map[int]*CommonInformationEntry
}

// Parse takes in data (a byte slice) and returns FrameDescriptionEntries,
// which is a slice of FrameDescriptionEntry. Each FrameDescriptionEntry
// has a pointer to CommonInformationEntry.
// If ehFrameAddr is not zero the .eh_frame format will be used, a minor variant of DWARF described at https://www.airs.com/blog/archives/460.
// The value of ehFrameAddr will be used as the address at which eh_frame will be mapped into memory
func Parse(data []byte, order binary.ByteOrder, staticBase uint64, ptrSize int, ehFrameAddr uint64) (FrameDescriptionEntries, error) {
	if order == nil {
		order = binary.LittleEndian
	}

	pctx := parseContext{
		order:        order,
		littleEndian: order == binary.LittleEndian,
		staticBase:   staticBase,
		ptrSize:      ptrSize,
		ehFrameAddr:  ehFrameAddr,
		lastCIEOff:   -1,
	}

	numFDEs := pctx.countFDEs(data)

	var (
		entries FrameDescriptionEntries
		slab    []FrameDescriptionEntry
		slabIdx int
	)
	if numFDEs > 0 {
		entries = make(FrameDescriptionEntries, 0, numFDEs)
		slab = make([]FrameDescriptionEntry, numFDEs)
	} else {
		entries = FrameDescriptionEntries{}
	}

	off := 0
	for off < len(data) {
		start := off
		if len(data)-off < 4 {
			return nil, fmt.Errorf("truncated length at %#x", start)
		}
		length := pctx.uint32(data[off : off+4])
		off += 4
		if length == 0 {
			// In .eh_frame a zero-length record terminates the table.
			if pctx.parsingEHFrame() {
				break
			}
			continue
		}
		if length == 0xffffffff {
			// TODO(aarzilli): this does not support 64bit DWARF
			return nil, fmt.Errorf("unsupported 64-bit DWARF entry at %#x", start)
		}
		if length < 4 {
			return nil, fmt.Errorf("invalid entry length %d at %#x", length, start)
		}
		if uint64(length) > uint64(len(data)-off) {
			return nil, fmt.Errorf("truncated entry at %#x: need %d bytes, have %d", start, length, len(data)-off)
		}

		cieid := pctx.uint32(data[off : off+4])
		bodyLen := length - 4
		bodyStart := off + 4
		bodyEnd := off + int(length)
		off = bodyEnd

		// Use 3-index slice so cap == len; prevents callers from overwriting
		// adjacent entries while preserving zero-copy aliasing and non-nil empty slices.
		body := data[bodyStart:bodyEnd:bodyEnd]

		if pctx.cieEntry(cieid) {
			cie := &CommonInformationEntry{
				Length:     bodyLen,
				staticBase: staticBase,
				CIE_id:     cieid,
			}
			if err := pctx.parseCIE(cie, body, start); err != nil {
				return nil, err
			}
			pctx.addCIE(start, cie)
			continue
		}

		var cieOff int
		if pctx.parsingEHFrame() {
			if uint64(cieid) > uint64(start+4) {
				return nil, fmt.Errorf("invalid CIE pointer %#x at %#x", cieid, start)
			}
			cieOff = start + 4 - int(cieid)
		} else {
			if uint64(cieid) > uint64(len(data)) {
				return nil, fmt.Errorf("unknown CIE_id %#x at %#x", cieid, start)
			}
			cieOff = int(cieid)
		}

		common := pctx.lookupCIE(cieOff)
		if common == nil {
			return nil, fmt.Errorf("unknown CIE_id %#x at %#x", cieOff, start)
		}

		var fde *FrameDescriptionEntry
		if slabIdx < len(slab) {
			fde = &slab[slabIdx]
			slabIdx++
		} else {
			fde = &FrameDescriptionEntry{}
		}
		fde.Length = bodyLen
		fde.CIE = common
		fde.order = order

		if err := pctx.parseFDE(fde, body, bodyStart); err != nil {
			return nil, err
		}
		entries = append(entries, fde)
	}

	return entries, nil
}

// countFDEs performs a bounds-safe scan over entry headers to count FDEs
// so Parse can pre-allocate the entries slice and FDE backing slab once.
// On any malformed or truncated header it stops early; the main parse loop
// reports the exact error.
func (ctx *parseContext) countFDEs(data []byte) int {
	n := 0
	off := 0
	for len(data)-off >= 4 {
		length := ctx.uint32(data[off : off+4])
		off += 4
		if length == 0 {
			if ctx.parsingEHFrame() {
				break
			}
			continue
		}
		if length == 0xffffffff || length < 4 || uint64(length) > uint64(len(data)-off) {
			break
		}
		cieid := ctx.uint32(data[off : off+4])
		if !ctx.cieEntry(cieid) {
			n++
		}
		off += int(length)
	}
	return n
}

func (ctx *parseContext) uint16(b []byte) uint16 {
	if ctx.littleEndian {
		return binary.LittleEndian.Uint16(b)
	}
	return ctx.order.Uint16(b)
}

func (ctx *parseContext) uint32(b []byte) uint32 {
	if ctx.littleEndian {
		return binary.LittleEndian.Uint32(b)
	}
	return ctx.order.Uint32(b)
}

func (ctx *parseContext) uint64(b []byte) uint64 {
	if ctx.littleEndian {
		return binary.LittleEndian.Uint64(b)
	}
	return ctx.order.Uint64(b)
}

func (ctx *parseContext) parsingEHFrame() bool {
	return ctx.ehFrameAddr > 0
}

func (ctx *parseContext) cieEntry(cieid uint32) bool {
	if ctx.parsingEHFrame() {
		return cieid == 0x00
	}
	return cieid == 0xffffffff
}

func (ctx *parseContext) addCIE(off int, cie *CommonInformationEntry) {
	if ctx.lastCIE == nil {
		ctx.lastCIEOff = off
		ctx.lastCIE = cie
		return
	}
	if ctx.ciemap == nil {
		ctx.ciemap = make(map[int]*CommonInformationEntry, 4)
		ctx.ciemap[ctx.lastCIEOff] = ctx.lastCIE
	}
	ctx.ciemap[off] = cie
	ctx.lastCIEOff = off
	ctx.lastCIE = cie
}

func (ctx *parseContext) lookupCIE(off int) *CommonInformationEntry {
	if ctx.lastCIE != nil && ctx.lastCIEOff == off {
		return ctx.lastCIE
	}
	if ctx.ciemap == nil {
		return nil
	}
	cie := ctx.ciemap[off]
	if cie != nil {
		ctx.lastCIEOff = off
		ctx.lastCIE = cie
	}
	return cie
}

func (ctx *parseContext) parseFDE(fde *FrameDescriptionEntry, body []byte, bodyStart int) error {
	if !ctx.parsingEHFrame() && fde.CIE.ptrEncAddr == ptrEncAbs && ctx.ptrSize == 8 {
		if len(body) < 16 {
			return fmt.Errorf("truncated FDE header at %#x", bodyStart)
		}
		fde.begin = ctx.uint64(body[:8]) + ctx.staticBase
		fde.size = ctx.uint64(body[8:16])
		fde.Instructions = body[16:]
		return nil
	}

	rem := body

	num, n, err := ctx.readEncodedPtr(ctx.ehFrameAddr+uint64(bodyStart), rem, fde.CIE.ptrEncAddr)
	if err != nil {
		return fmt.Errorf("invalid FDE begin address at %#x: %w", bodyStart, err)
	}
	fde.begin = num + ctx.staticBase
	rem = rem[n:]

	// For the size field in .eh_frame only the size encoding portion of the
	// address pointer encoding is considered.
	// See decode_frame_entry_1 in gdb/dwarf2-frame.c.
	// For .debug_frame ptrEncAddr is always ptrEncAbs and never has flags.
	sizePtrEnc := fde.CIE.ptrEncAddr
	if sizePtrEnc != ptrEncOmit {
		sizePtrEnc &= 0x0f
	}
	size, n, err := ctx.readEncodedPtr(0, rem, sizePtrEnc)
	if err != nil {
		return fmt.Errorf("invalid FDE size at %#x: %w", bodyStart, err)
	}
	fde.size = size
	rem = rem[n:]

	if ctx.parsingEHFrame() && len(fde.CIE.Augmentation) > 0 {
		// If we are parsing a .eh_frame and we saw an augmentation string then we
		// need to read the augmentation data, which are encoded as a ULEB128
		// size followed by 'size' bytes.
		augLen, n, ok := readULEB128(rem)
		if !ok {
			return fmt.Errorf("truncated FDE augmentation length at %#x", bodyStart)
		}
		rem = rem[n:]
		if augLen > uint64(len(rem)) {
			return fmt.Errorf("truncated FDE augmentation data at %#x: need %d bytes, have %d", bodyStart, augLen, len(rem))
		}
		rem = rem[int(augLen):]
	}

	// The rest of this entry consists of the instructions.
	fde.Instructions = rem
	return nil
}

func (ctx *parseContext) parseCIE(cie *CommonInformationEntry, body []byte, start int) error {
	rem := body

	// parse version
	if len(rem) < 1 {
		return fmt.Errorf("truncated CIE version at %#x", start)
	}
	cie.Version = rem[0]
	rem = rem[1:]

	// parse augmentation
	aug, n, ok := readCString(rem)
	if !ok {
		return fmt.Errorf("truncated CIE augmentation at %#x", start)
	}
	cie.Augmentation = aug
	rem = rem[n:]

	if ctx.parsingEHFrame() {
		if cie.Augmentation == "eh" {
			return fmt.Errorf("unsupported 'eh' augmentation at %#x", start)
		}
		if len(cie.Augmentation) > 0 && cie.Augmentation[0] != 'z' {
			return fmt.Errorf("unsupported augmentation at %#x (does not start with 'z')", start)
		}
	}

	// parse code alignment factor
	cie.CodeAlignmentFactor, n, ok = readULEB128(rem)
	if !ok {
		return fmt.Errorf("truncated CIE code alignment factor at %#x", start)
	}
	rem = rem[n:]

	// parse data alignment factor
	cie.DataAlignmentFactor, n, ok = readSLEB128(rem)
	if !ok {
		return fmt.Errorf("truncated CIE data alignment factor at %#x", start)
	}
	rem = rem[n:]

	// parse return address register
	if ctx.parsingEHFrame() && cie.Version == 1 {
		if len(rem) < 1 {
			return fmt.Errorf("truncated CIE return address register at %#x", start)
		}
		cie.ReturnAddressRegister = uint64(rem[0])
		rem = rem[1:]
	} else {
		cie.ReturnAddressRegister, n, ok = readULEB128(rem)
		if !ok {
			return fmt.Errorf("truncated CIE return address register at %#x", start)
		}
		rem = rem[n:]
	}

	cie.ptrEncAddr = ptrEncAbs

	if ctx.parsingEHFrame() && len(cie.Augmentation) > 0 {
		augLen, n, ok := readULEB128(rem)
		if !ok {
			return fmt.Errorf("truncated CIE augmentation length at %#x", start)
		}
		rem = rem[n:]
		if augLen > uint64(len(rem)) {
			return fmt.Errorf("truncated CIE augmentation data at %#x: need %d bytes, have %d", start, augLen, len(rem))
		}
		augData := rem[:int(augLen)]
		rem = rem[int(augLen):]

		for i := 1; i < len(cie.Augmentation); i++ {
			switch cie.Augmentation[i] {
			case 'L':
				if len(augData) < 1 {
					return fmt.Errorf("truncated CIE 'L' augmentation at %#x", start)
				}
				augData = augData[1:] // LSDA pointer encoding, we don't support this.
			case 'R':
				// Pointer encoding, describes how begin and size fields of FDEs are encoded.
				if len(augData) < 1 {
					return fmt.Errorf("truncated CIE 'R' augmentation at %#x", start)
				}
				cie.ptrEncAddr = ptrEnc(augData[0])
				augData = augData[1:]
				if !cie.ptrEncAddr.Supported() {
					return fmt.Errorf("pointer encoding not supported %#x at %#x", cie.ptrEncAddr, start)
				}
			case 'S':
				// Signal handler invocation frame, we don't support this but there is no associated data to read.
			case 'P':
				// Personality function encoded as a pointer encoding byte followed by
				// the pointer to the personality function encoded as specified by the
				// pointer encoding.
				// We don't support this but have to read it anyway.
				if len(augData) < 1 {
					return fmt.Errorf("truncated CIE 'P' augmentation at %#x", start)
				}
				e := ptrEnc(augData[0]) &^ ptrEncIndirect
				augData = augData[1:]
				if !e.Supported() {
					return fmt.Errorf("pointer encoding not supported %#x at %#x", e, start)
				}
				_, consumed, err := ctx.readEncodedPtr(0, augData, e)
				if err != nil {
					return fmt.Errorf("invalid CIE 'P' augmentation at %#x: %w", start, err)
				}
				augData = augData[consumed:]
			default:
				return fmt.Errorf("unsupported augmentation character %c at %#x", cie.Augmentation[i], start)
			}
		}
	}

	// parse initial instructions
	// The rest of this entry consists of the instructions.
	cie.InitialInstructions = rem
	return nil
}

// readEncodedPtr reads a pointer from b encoded as specified by enc.
// This function is used to read pointers from a .eh_frame section, when
// used to parse a .debug_frame section enc will always be ptrEncAbs.
// The parameter addr is the address that the first byte of 'b' will be
// mapped to when the executable file containing the eh_frame section being
// parsed is loaded in memory.
func (ctx *parseContext) readEncodedPtr(addr uint64, b []byte, enc ptrEnc) (uint64, int, error) {
	if enc == ptrEncOmit {
		return 0, 0, nil
	}

	var ptr uint64
	var n int

	switch enc & 0x0f {
	case ptrEncAbs:
		switch ctx.ptrSize {
		case 8:
			if len(b) < 8 {
				return 0, 0, io.ErrUnexpectedEOF
			}
			ptr = ctx.uint64(b[:8])
			n = 8
		case 4:
			if len(b) < 4 {
				return 0, 0, io.ErrUnexpectedEOF
			}
			ptr = uint64(ctx.uint32(b[:4]))
			n = 4
		default:
			return 0, 0, fmt.Errorf("unsupported pointer size %d", ctx.ptrSize)
		}
	case ptrEncSigned:
		switch ctx.ptrSize {
		case 8:
			if len(b) < 8 {
				return 0, 0, io.ErrUnexpectedEOF
			}
			ptr = ctx.uint64(b[:8])
			n = 8
		case 4:
			if len(b) < 4 {
				return 0, 0, io.ErrUnexpectedEOF
			}
			ptr = uint64(int32(ctx.uint32(b[:4])))
			n = 4
		default:
			return 0, 0, fmt.Errorf("unsupported pointer size %d", ctx.ptrSize)
		}
	case ptrEncUleb:
		var ok bool
		ptr, n, ok = readULEB128(b)
		if !ok {
			return 0, 0, io.ErrUnexpectedEOF
		}
	case ptrEncUdata2:
		if len(b) < 2 {
			return 0, 0, io.ErrUnexpectedEOF
		}
		ptr = uint64(ctx.uint16(b[:2]))
		n = 2
	case ptrEncSdata2:
		if len(b) < 2 {
			return 0, 0, io.ErrUnexpectedEOF
		}
		ptr = uint64(int16(ctx.uint16(b[:2])))
		n = 2
	case ptrEncUdata4:
		if len(b) < 4 {
			return 0, 0, io.ErrUnexpectedEOF
		}
		ptr = uint64(ctx.uint32(b[:4]))
		n = 4
	case ptrEncSdata4:
		if len(b) < 4 {
			return 0, 0, io.ErrUnexpectedEOF
		}
		ptr = uint64(int32(ctx.uint32(b[:4])))
		n = 4
	case ptrEncUdata8, ptrEncSdata8:
		if len(b) < 8 {
			return 0, 0, io.ErrUnexpectedEOF
		}
		ptr = ctx.uint64(b[:8])
		n = 8
	case ptrEncSleb:
		v, consumed, ok := readSLEB128(b)
		if !ok {
			return 0, 0, io.ErrUnexpectedEOF
		}
		ptr = uint64(v)
		n = consumed
	default:
		return 0, 0, fmt.Errorf("unsupported pointer encoding %#x", enc)
	}

	if enc&0xf0 == ptrEncPCRel {
		ptr += addr
	}

	return ptr, n, nil
}

func readULEB128(b []byte) (uint64, int, bool) {
	if len(b) == 0 {
		return 0, 0, false
	}
	if b[0] < 0x80 {
		return uint64(b[0]), 1, true
	}
	var result uint64
	var shift uint
	for i := 0; i < len(b); i++ {
		c := b[i]
		if i == 9 && c > 1 {
			return 0, 0, false
		}
		result |= uint64(c&0x7f) << shift
		if c&0x80 == 0 {
			return result, i + 1, true
		}
		shift += 7
	}
	return 0, 0, false
}

func readSLEB128(b []byte) (int64, int, bool) {
	if len(b) == 0 {
		return 0, 0, false
	}
	if b[0] < 0x80 {
		v := int64(b[0])
		if v&0x40 != 0 {
			v |= ^int64(0x7f)
		}
		return v, 1, true
	}
	var result uint64
	var shift uint
	for i := 0; i < len(b); i++ {
		c := b[i]
		if i == 9 && c != 0x00 && c != 0x7f {
			return 0, 0, false
		}
		result |= uint64(c&0x7f) << shift
		shift += 7
		if c&0x80 == 0 {
			if shift < 64 && c&0x40 != 0 {
				result |= ^uint64(0) << shift
			}
			return int64(result), i + 1, true
		}
	}
	return 0, 0, false
}

func readCString(b []byte) (string, int, bool) {
	idx := bytes.IndexByte(b, 0)
	if idx < 0 {
		return "", 0, false
	}
	if idx == 0 {
		return "", 1, true
	}
	return string(b[:idx]), idx + 1, true
}

// DwarfEndian determines the endianness of the DWARF by using the version number field in the debug_info section
// Trick borrowed from "debug/dwarf".New()
func DwarfEndian(infoSec []byte) binary.ByteOrder {
	if len(infoSec) < 4 {
		return binary.LittleEndian
	}
	voff := 4
	if binary.LittleEndian.Uint32(infoSec[:4]) == 0xffffffff {
		voff = 12
	}
	if voff+1 >= len(infoSec) {
		return binary.LittleEndian
	}
	x, y := infoSec[voff], infoSec[voff+1]
	switch {
	case x == 0 && y == 0:
		return binary.LittleEndian
	case x == 0:
		return binary.BigEndian
	case y == 0:
		return binary.LittleEndian
	default:
		return binary.LittleEndian
	}
}
