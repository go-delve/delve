package proc_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/go-delve/delve/pkg/dwarf/op"
	"github.com/go-delve/delve/pkg/dwarf/regnum"
	"github.com/go-delve/delve/pkg/proc"
	protest "github.com/go-delve/delve/pkg/proc/test"
)

type countingMem struct {
	proc.MemoryReadWriter
	reads int
}

func (m *countingMem) ReadMemory(data []byte, addr uint64) (int, error) {
	m.reads++
	return m.MemoryReadWriter.ReadMemory(data, addr)
}

type failAfterMem struct {
	proc.MemoryReadWriter
	reads int
	limit int
	err   error
}

func (m *failAfterMem) ReadMemory(data []byte, addr uint64) (int, error) {
	m.reads++
	if m.reads > m.limit {
		return 0, m.err
	}
	return m.MemoryReadWriter.ReadMemory(data, addr)
}

type badRegs struct {
	proc.Registers
}

func (r badRegs) PC() uint64 { return 0x100 }
func (r badRegs) SP() uint64 { return 0x100 }
func (r badRegs) BP() uint64 { return 0x100 }
func (r badRegs) LR() uint64 { return 0x100 }

func (r badRegs) Slice(floatingPoint bool) ([]proc.Register, error) {
	orig, err := r.Registers.Slice(floatingPoint)
	if err != nil {
		return nil, err
	}
	out := make([]proc.Register, len(orig))
	for i, reg := range orig {
		out[i] = proc.Register{Name: reg.Name, Reg: op.DwarfRegisterFromUint64(0x100)}
	}
	return out, nil
}

type badPCThread struct {
	proc.Thread
	regs proc.Registers
}

func (t *badPCThread) Registers() (proc.Registers, error) { return t.regs, nil }

func TestGoroutineStacktraceCache(t *testing.T) {
	protest.AllowRecording(t)
	withTestProcess("deepstack", t, func(p *proc.Target, grp *proc.TargetGroup, fixture protest.Fixture) {
		assertNoError(grp.Continue(), t, "Continue()")

		g, err := proc.GetG(p.CurrentThread())
		assertNoError(err, t, "GetG()")
		if g == nil || g.Thread == nil || g.Thread.ThreadID() == 0 {
			t.Fatalf("expected running goroutine with non-zero ThreadID, got %#v", g)
		}

		var cm *countingMem
		restore := proc.WrapGMemory(g, func(m proc.MemoryReadWriter) proc.MemoryReadWriter {
			cm = &countingMem{MemoryReadWriter: m}
			return cm
		})
		defer restore()

		f1, err := proc.GoroutineStacktrace(p, g, 5, 0)
		assertNoError(err, t, "GoroutineStacktrace(5)")
		if len(f1) != 6 || cm.reads == 0 {
			t.Fatalf("initial unwind: len=%d reads=%d", len(f1), cm.reads)
		}

		// Same depth and shallower depth must hit cache with 0 reads.
		cm.reads = 0
		f2, err := proc.GoroutineStacktrace(p, g, 5, 0)
		assertNoError(err, t, "GoroutineStacktrace(5) cached")
		if cm.reads != 0 || len(f2) != len(f1) {
			t.Fatalf("cached hit: len=%d (want %d) reads=%d", len(f2), len(f1), cm.reads)
		}
		for i := range f1 {
			if f2[i].Current.PC != f1[i].Current.PC || f2[i].Regs.SP() != f1[i].Regs.SP() {
				t.Fatalf("frame %d mismatch on cache hit", i)
			}
		}

		cm.reads = 0
		f3, err := proc.GoroutineStacktrace(p, g, 3, 0)
		assertNoError(err, t, "GoroutineStacktrace(3) cached")
		if cm.reads != 0 || len(f3) != 4 {
			t.Fatalf("shallower hit: len=%d (want 4) reads=%d", len(f3), cm.reads)
		}
		for i := range f3 {
			if f3[i].Current.PC != f1[i].Current.PC {
				t.Fatalf("frame %d PC mismatch on shallower hit", i)
			}
		}

		// Deeper call must unwind incrementally using fewer reads than a fresh unwind.
		cm.reads = 0
		f4, err := proc.GoroutineStacktrace(p, g, 20, 0)
		assertNoError(err, t, "GoroutineStacktrace(20) incremental")
		incReads := cm.reads
		if incReads == 0 || len(f4) != 21 {
			t.Fatalf("incremental unwind: len=%d reads=%d", len(f4), incReads)
		}

		// Non-zero opts must bypass cache without corrupting the cached entry.
		for _, opt := range []proc.StacktraceOptions{proc.StacktraceReadDefers, proc.StacktraceSimple} {
			cm.reads = 0
			_, err := proc.GoroutineStacktrace(p, g, 5, opt)
			assertNoError(err, t, "GoroutineStacktrace with opt")
			if cm.reads == 0 {
				t.Fatalf("opt=%#x unexpectedly hit cache", opt)
			}
			cm.reads = 0
			after, err := proc.GoroutineStacktrace(p, g, 5, 0)
			assertNoError(err, t, "GoroutineStacktrace(5) after opt")
			if cm.reads != 0 || len(after) != len(f1) {
				t.Fatalf("opt=%#x corrupted cache: len=%d reads=%d", opt, len(after), cm.reads)
			}
		}

		p.ClearCaches()
		cm.reads = 0
		uncached, err := proc.GoroutineStacktrace(p, g, 20, 0)
		assertNoError(err, t, "GoroutineStacktrace(20) uncached")
		if incReads >= cm.reads {
			t.Fatalf("expected incremental reads (%d) < uncached reads (%d)", incReads, cm.reads)
		}
		if len(uncached) != len(f4) {
			t.Fatalf("uncached len %d != cached len %d", len(uncached), len(f4))
		}
		for i := range uncached {
			if uncached[i].Current.PC != f4[i].Current.PC || uncached[i].Regs.SP() != f4[i].Regs.SP() {
				t.Fatalf("frame %d mismatch between cached and uncached unwind", i)
			}
		}
	})

	t.Run("AtEnd", func(t *testing.T) {
		protest.AllowRecording(t)
		withTestProcess("stacktraceprog", t, func(p *proc.Target, grp *proc.TargetGroup, fixture protest.Fixture) {
			setFunctionBreakpoint(p, t, "main.stacktraceme")
			assertNoError(grp.Continue(), t, "Continue()")

			g, err := proc.GetG(p.CurrentThread())
			assertNoError(err, t, "GetG()")

			var cm *countingMem
			restore := proc.WrapGMemory(g, func(m proc.MemoryReadWriter) proc.MemoryReadWriter {
				cm = &countingMem{MemoryReadWriter: m}
				return cm
			})
			defer restore()

			f1, err := proc.GoroutineStacktrace(p, g, 20, 0)
			assertNoError(err, t, "GoroutineStacktrace(20)")
			if len(f1) == 0 || !f1[len(f1)-1].Bottom {
				t.Fatalf("expected completed stacktrace with Bottom=true, got len=%d", len(f1))
			}

			for _, depth := range []int{20, 50} {
				cm.reads = 0
				f2, err := proc.GoroutineStacktrace(p, g, depth, 0)
				assertNoError(err, t, "GoroutineStacktrace repeat")
				if cm.reads != 0 || len(f2) != len(f1) {
					t.Fatalf("depth=%d: got len=%d reads=%d, want len=%d reads=0", depth, len(f2), cm.reads, len(f1))
				}
			}
		})
	})
}

func TestGoroutineStacktraceCacheErrorNoDuplicate(t *testing.T) {
	protest.AllowRecording(t)
	withTestProcess("deepstack", t, func(p *proc.Target, grp *proc.TargetGroup, fixture protest.Fixture) {
		assertNoError(grp.Continue(), t, "Continue()")

		g, err := proc.GetG(p.CurrentThread())
		assertNoError(err, t, "GetG()")

		restore := proc.WrapGMemory(g, func(m proc.MemoryReadWriter) proc.MemoryReadWriter {
			return &failAfterMem{MemoryReadWriter: m, limit: 4, err: errors.New("injected read failure")}
		})
		defer restore()

		countErrs := func(frames []proc.Stackframe) int {
			n := 0
			for _, fr := range frames {
				if fr.Err != nil {
					n++
				}
			}
			return n
		}

		f1, err := proc.GoroutineStacktrace(p, g, 10, 0)
		assertNoError(err, t, "GoroutineStacktrace(10)")
		if len(f1) < 2 || f1[len(f1)-1].Err == nil || countErrs(f1) != 1 {
			t.Fatalf("expected >=2 frames ending with 1 error frame, got len=%d errs=%d", len(f1), countErrs(f1))
		}

		for _, depth := range []int{10, 20} {
			f2, err := proc.GoroutineStacktrace(p, g, depth, 0)
			assertNoError(err, t, "GoroutineStacktrace repeat")
			if len(f2) != len(f1) || countErrs(f2) != 1 {
				t.Fatalf("depth=%d: got len=%d errs=%d, want len=%d errs=1", depth, len(f2), countErrs(f2), len(f1))
			}
		}
	})
}

func TestGoroutineStacktraceCacheInvalidation(t *testing.T) {
	t.Run("SetNextExecutionPoint", func(t *testing.T) {
		withTestProcess("setnextstatement", t, func(p *proc.Target, grp *proc.TargetGroup, fixture protest.Fixture) {
			setFileBreakpoint(p, t, fixture.Source, 8)
			assertNoError(grp.Continue(), t, "Continue()")

			g, err := proc.GetG(p.CurrentThread())
			assertNoError(err, t, "GetG()")

			f1, err := proc.GoroutineStacktrace(p, g, 10, 0)
			assertNoError(err, t, "GoroutineStacktrace before")
			if len(f1) == 0 || f1[0].Current.Line != 8 {
				t.Fatalf("expected top frame at line 8, got %+v", f1)
			}

			pcs, err := proc.FindFileLocation(p, fixture.Source, 6)
			assertNoError(err, t, "FindFileLocation(:6)")
			assertNoError(p.SetNextExecutionPoint(pcs[0]), t, "SetNextExecutionPoint")

			g, err = proc.GetG(p.CurrentThread())
			assertNoError(err, t, "GetG() after")
			f2, err := proc.GoroutineStacktrace(p, g, 10, 0)
			assertNoError(err, t, "GoroutineStacktrace after")
			if len(f2) == 0 || f2[0].Current.PC != pcs[0] || f2[0].Current.Line != 6 {
				t.Fatalf("expected top frame at line 6 (%#x), got line %d (%#x)", pcs[0], f2[0].Current.Line, f2[0].Current.PC)
			}
		})
	})

	t.Run("RegisterWrite", func(t *testing.T) {
		withTestProcess("deepstack", t, func(p *proc.Target, grp *proc.TargetGroup, fixture protest.Fixture) {
			assertNoError(grp.Continue(), t, "Continue()")

			g, err := proc.GetG(p.CurrentThread())
			assertNoError(err, t, "GetG()")

			f1, err := proc.GoroutineStacktrace(p, g, 2, 0)
			assertNoError(err, t, "GoroutineStacktrace before")

			var regNum uint64
			switch p.BinInfo().Arch.Name {
			case "amd64":
				regNum = regnum.AMD64_Rax
			case "arm64":
				regNum = regnum.ARM64_X0
			case "386":
				regNum = regnum.I386_Edx
			case "ppc64le":
				regNum = regnum.PPC64LE_R0 + 3
			case "riscv64":
				regNum = regnum.RISCV64_A0
			case "loong64":
				regNum = regnum.LOONG64_R0 + 4
			default:
				t.Skipf("unsupported arch %s", p.BinInfo().Arch.Name)
			}

			origVal := f1[0].Regs.Reg(regNum).Uint64Val
			newVal := origVal ^ 0x1234
			if err := f1[0].Regs.ChangeFunc(regNum, op.DwarfRegisterFromUint64(newVal)); err != nil {
				if strings.Contains(err.Error(), "not implemented") {
					t.Skipf("SetReg not implemented: %v", err)
				}
				t.Fatalf("ChangeFunc failed: %v", err)
			}
			defer f1[0].Regs.ChangeFunc(regNum, op.DwarfRegisterFromUint64(origVal))

			f2, err := proc.GoroutineStacktrace(p, g, 2, 0)
			assertNoError(err, t, "GoroutineStacktrace after")
			if got := f2[0].Regs.Reg(regNum).Uint64Val; got != newVal {
				t.Fatalf("reg %d: got stale cached value %#x, want %#x", regNum, got, newVal)
			}
		})
	})
}

func TestStackCacheScopeMutations(t *testing.T) {
	t.Run("StepOutReturnValues", func(t *testing.T) {
		withTestProcess("stepoutret", t, func(p *proc.Target, grp *proc.TargetGroup, fixture protest.Fixture) {
			setFunctionBreakpoint(p, t, "main.stepout")
			assertNoError(grp.Continue(), t, "Continue()")
			assertNoError(grp.StepOut(), t, "StepOut()")

			if ret := p.CurrentThread().Common().ReturnValues(normalLoadConfig); len(ret) != 2 {
				t.Fatalf("expected 2 return values, got %d", len(ret))
			}

			regs, err := p.CurrentThread().Registers()
			assertNoError(err, t, "Registers()")
			g, err := proc.GetG(p.CurrentThread())
			assertNoError(err, t, "GetG()")

			frames, err := proc.GoroutineStacktrace(p, g, 5, 0)
			assertNoError(err, t, "GoroutineStacktrace after StepOut")
			if frames[0].Regs.PC() != regs.PC() || frames[0].Regs.SP() != regs.SP() {
				t.Fatalf("StepOut corrupted cached frame[0].Regs: got (PC=%#x, SP=%#x), want (PC=%#x, SP=%#x)",
					frames[0].Regs.PC(), frames[0].Regs.SP(), regs.PC(), regs.SP())
			}
		})
	})

	t.Run("DeferEvalScope", func(t *testing.T) {
		withTestProcess("deferstack", t, func(p *proc.Target, grp *proc.TargetGroup, fixture protest.Fixture) {
			assertNoError(grp.Continue(), t, "Continue()")

			g, err := proc.GetG(p.CurrentThread())
			assertNoError(err, t, "GetG()")

			f1, err := proc.GoroutineStacktrace(p, g, 5, 0)
			assertNoError(err, t, "GoroutineStacktrace before")
			origPC, origSP := f1[0].Regs.PC(), f1[0].Regs.SP()

			scope, err := proc.ConvertEvalScope(p, g.ID, 1, 1)
			assertNoError(err, t, "ConvertEvalScope")
			if scope == nil {
				t.Fatal("expected non-nil defer EvalScope")
			}

			f2, err := proc.GoroutineStacktrace(p, g, 5, 0)
			assertNoError(err, t, "GoroutineStacktrace after")
			if f2[0].Regs.PC() != origPC || f2[0].Regs.SP() != origSP {
				t.Fatalf("Defer.EvalScope corrupted cached frame[0].Regs: got (PC=%#x, SP=%#x), want (PC=%#x, SP=%#x)",
					f2[0].Regs.PC(), f2[0].Regs.SP(), origPC, origSP)
			}

			if p.BinInfo().Arch.Name == "amd64" {
				// Simulate a value copy (as in GoroutineScope) triggering loadMore before
				// the cached frame itself triggers loadMore via Copy().
				regsCopy := f2[0].Regs
				if xmm1 := regsCopy.Reg(regnum.AMD64_XMM0); xmm1 != nil {
					origLen := len(xmm1.Bytes)
					_ = f2[0].Regs.Copy()
					xmm2 := f2[0].Regs.Reg(regnum.AMD64_XMM0)
					if xmm2 == nil || len(xmm2.Bytes) != origLen {
						t.Fatalf("XMM0 bytes length changed across loadMore calls: got %v, want len %d", xmm2, origLen)
					}
				}
			}
		})
	})
}

func TestGoroutineStacktraceCacheWERFallbackResume(t *testing.T) {
	protest.AllowRecording(t)
	withTestProcess("deepstack", t, func(p *proc.Target, grp *proc.TargetGroup, fixture protest.Fixture) {
		assertNoError(grp.Continue(), t, "Continue()")

		g, err := proc.GetG(p.CurrentThread())
		assertNoError(err, t, "GetG()")
		regs, err := p.CurrentThread().Registers()
		assertNoError(err, t, "Registers()")

		gFallback := *g
		gFallback.PC = regs.PC()
		gFallback.SP = regs.SP()
		gFallback.BP = regs.BP()
		if p.BinInfo().Arch.Name == "arm64" || p.BinInfo().Arch.Name == "ppc64le" || p.BinInfo().Arch.Name == "riscv64" || p.BinInfo().Arch.Name == "loong64" {
			gFallback.LR = regs.LR()
		}
		gFallback.SystemStack = true
		gFallback.Thread = &badPCThread{
			Thread: p.CurrentThread(),
			regs:   badRegs{Registers: regs},
		}

		f1, err := proc.GoroutineStacktrace(p, &gFallback, 2, 0)
		assertNoError(err, t, "GoroutineStacktrace(2)")
		if len(f1) < 2 || !f1[0].SystemStack || f1[1].SystemStack {
			t.Fatalf("expected SystemStack frame followed by goroutine frame, got %+v", f1)
		}

		f2, err := proc.GoroutineStacktrace(p, &gFallback, 5, 0)
		assertNoError(err, t, "GoroutineStacktrace(5)")
		if len(f2) <= len(f1) {
			t.Fatalf("expected deeper stacktrace (>%d frames), got %d", len(f1), len(f2))
		}
		p.ClearCaches()
		uncached, err := proc.GoroutineStacktrace(p, &gFallback, 5, 0)
		assertNoError(err, t, "GoroutineStacktrace(5) uncached")
		if len(f2) != len(uncached) {
			t.Fatalf("resumed len %d != uncached len %d", len(f2), len(uncached))
		}
		for i := range uncached {
			if f2[i].Current.PC != uncached[i].Current.PC || f2[i].Regs.SP() != uncached[i].Regs.SP() {
				t.Fatalf("frame %d mismatch after WER resume: got (PC=%#x, SP=%#x), want (PC=%#x, SP=%#x)",
					i, f2[i].Current.PC, f2[i].Regs.SP(), uncached[i].Current.PC, uncached[i].Regs.SP())
			}
		}
	})
}
