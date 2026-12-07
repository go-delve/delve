package proc

import (
	"bytes"
	"debug/dwarf"
	"encoding/binary"
	"os"
	"testing"
)

func TestParseModuleDataBounds(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int
	}{
		{"near section end", 0x40},
		{"full window", 0x300},
		{"larger section", 0x400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const offset = 16
			const tableAddr = 0x12345678
			data := bytes.Repeat([]byte{0xff}, offset+tc.size)
			binary.LittleEndian.PutUint64(data[offset:], tableAddr)
			got, err := parseModuleData(data, tableAddr)
			assertNoError(err, t, "parseModuleData")
			want := data[offset : offset+min(tc.size, 0x300)]
			if !bytes.Equal(got, want) {
				t.Fatalf("moduledata: got %d bytes, want %d", len(got), len(want))
			}
		})
	}
}

func TestLoadImageFromDataDebugFrame(t *testing.T) {
	debugFrameBytes, err := os.ReadFile("../dwarf/frame/testdata/frame")
	assertNoError(err, t, "ReadFile")

	bi := NewBinaryInfo("linux", "amd64", false)
	bi.LoadImageFromData(new(dwarf.Data), debugFrameBytes, nil, nil)

	if len(bi.frameEntries) != 1769 {
		t.Fatalf("got %d frame entries, want 1769", len(bi.frameEntries))
	}
	if bi.frameEntries[0].Begin() != 0x400c00 || bi.frameEntries[0].End() != 0x400c30 {
		t.Fatalf("first FDE range = [%#x, %#x), want [0x400c00, 0x400c30)", bi.frameEntries[0].Begin(), bi.frameEntries[0].End())
	}
}
