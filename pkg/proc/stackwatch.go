package proc

import (
	"errors"
	"fmt"
	"go/ast"
	"go/token"

	"github.com/go-delve/delve/pkg/astutil"
	"github.com/go-delve/delve/pkg/logflags"
)

// This file implements most of the details needed to support stack
// watchpoints. Some of the remaining details are in breakpoints, along with
// the code to support non-stack allocated watchpoints.
//
// In Go goroutine stacks start small and are frequently resized by the
// runtime according to the needs of the goroutine.
// To support this behavior we create a StackResizeBreakpoint, deep inside
// the Go runtime, when this breakpoint is hit all the stack watchpoints on
// the goroutine being resized are adjusted for the new stack.
// Furthermore, we need to detect when a goroutine leaves the stack frame
// where the variable we are watching was declared, so that we can notify
// the user that the variable went out of scope and clear the watchpoint.
//
// These breakpoints are created by setStackWatchBreakpoints and cleared by
// clearStackWatchBreakpoints.

// setStackWatchBreakpoints sets the out of scope sentinel breakpoints for
// watchpoint and a stack resize breakpoint.
func (t *Target) setStackWatchBreakpoints(scope *EvalScope, watchpoint *Breakpoint) error {
	// Watchpoint Out-of-scope Sentinel

	setOutOfScope := func(pc uint64, cond ast.Expr) error {
		bp, err := t.SetBreakpoint(0, pc, WatchOutOfScopeBreakpoint, cond)
		if err != nil {
			return err
		}
		bl := bp.Breaklets[len(bp.Breaklets)-1]
		bl.watchpoint = watchpoint
		bl.callback = func(_ Thread, _ *Target) (bool, error) {
			t.Breakpoints().WatchOutOfScope = append(t.Breakpoints().WatchOutOfScope, watchpoint)
			return true, nil
		}
		return nil
	}

	topframe, retframe, err := topframe(t, scope.g, nil)
	if err != nil {
		return err
	}

	sameGCond := sameGoroutineCondition(scope.BinInfo, scope.g, 0)
	retFrameCond := astutil.And(sameGCond, frameoffCondition(&retframe))

	// Goexit runs all defers before calling goexit1. Any of those defers
	// may still write to the watched variable, even in the owning frame.
	exitpcs, err := findCalls(t, "runtime.Goexit", "runtime.goexit1")
	if err != nil {
		return err
	}
	for _, pc := range exitpcs {
		if err := setOutOfScope(pc, sameGCond); err != nil {
			return err
		}
	}

	// Recovery can bypass the return breakpoint. Just before recovery calls
	// gogo, g.sched.sp is the SP that will be restored. Only expire the
	// watchpoint if recovery actually discards the watched frame. Compare
	// offsets from stack.hi so the check survives stack copies.
	recoverpcs, err := findCalls(t, "runtime.recovery", "runtime.gogo")
	if err != nil {
		return err
	}
	curg := astutil.PkgVar("runtime", "curg")
	sp := astutil.Sel(astutil.Sel(curg, "sched"), "sp")
	hi := astutil.Sel(astutil.Sel(curg, "stack"), "hi")
	cfa := &ast.BinaryExpr{X: hi, Op: token.SUB, Y: astutil.Int(-topframe.FrameOffset())}
	unwound := &ast.BinaryExpr{X: sp, Op: token.GEQ, Y: cfa}
	for _, pc := range recoverpcs {
		if err := setOutOfScope(pc, astutil.And(sameGCond, unwound)); err != nil {
			return err
		}
	}

	if err := setOutOfScope(retframe.Current.PC, retFrameCond); err != nil {
		return err
	}

	if recorded, _ := t.recman.Recorded(); recorded && retframe.Current.Fn != nil {
		// Must also set a breakpoint on the call instruction immediately
		// preceding retframe.Current.PC, because the watchpoint could also go out
		// of scope while we are running backwards.
		callerText, err := disassemble(t.Memory(), nil, t.Breakpoints(), t.BinInfo(), retframe.Current.Fn.Entry, retframe.Current.Fn.End, false)
		if err != nil {
			return err
		}
		for i, instr := range callerText {
			if instr.Loc.PC == retframe.Current.PC && i > 0 {
				if err := setOutOfScope(callerText[i-1].Loc.PC, retFrameCond); err != nil {
					return err
				}
				break
			}
		}
	}

	// Stack Resize Sentinel

	retpcs, err := findRetPC(t, "runtime.copystack")
	if err != nil {
		return err
	}
	if len(retpcs) > 1 {
		return errors.New("runtime.copystack has too many return instructions")
	}

	rszbp, err := t.SetBreakpoint(0, retpcs[0], StackResizeBreakpoint, sameGCond)
	if err != nil {
		return err
	}

	rszbreaklet := rszbp.Breaklets[len(rszbp.Breaklets)-1]
	rszbreaklet.watchpoint = watchpoint
	rszbreaklet.callback = func(th Thread, _ *Target) (bool, error) {
		adjustStackWatchpoint(t, th, watchpoint)
		return false, nil // we never want this breakpoint to be shown to the user
	}

	return nil
}

// findCalls returns the PCs of direct calls from caller to callee.
func findCalls(t *Target, caller, callee string) ([]uint64, error) {
	fn := t.BinInfo().lookupOneFunc(caller)
	if fn == nil {
		// The linker can omit unused runtime functions (notably Goexit).
		return nil, nil
	}
	text, err := Disassemble(t.Memory(), nil, t.Breakpoints(), t.BinInfo(), fn.Entry, fn.End)
	if err != nil {
		return nil, err
	}
	var pcs []uint64
	for _, instr := range text {
		if instr.IsCall() && instr.DestLoc != nil && instr.DestLoc.Fn != nil && instr.DestLoc.Fn.Name == callee {
			pcs = append(pcs, instr.Loc.PC)
		}
	}
	if len(pcs) == 0 {
		return nil, fmt.Errorf("could not find call to %s in %s", callee, caller)
	}
	return pcs, nil
}

// clearStackWatchBreakpoints clears all accessory breakpoints for
// watchpoint.
func (t *Target) clearStackWatchBreakpoints(watchpoint *Breakpoint) error {
	bpmap := t.Breakpoints()
	for _, bp := range bpmap.M {
		changed := false
		for i, breaklet := range bp.Breaklets {
			if breaklet.watchpoint == watchpoint {
				bp.Breaklets[i] = nil
				changed = true
			}
		}
		if changed {
			_, err := t.finishClearBreakpoint(bp)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// adjustStackWatchpoint is called when the goroutine of watchpoint resizes
// its stack. It is used as a breaklet callback function.
// Its responsibility is to move the watchpoint to a its new address.
func adjustStackWatchpoint(t *Target, th Thread, watchpoint *Breakpoint) {
	g, _ := GetG(th)
	if g == nil {
		return
	}
	err := t.proc.EraseBreakpoint(watchpoint)
	if err != nil {
		log := logflags.DebuggerLogger()
		log.Errorf("could not adjust watchpoint at %#x: %v", watchpoint.Addr, err)
		return
	}
	delete(t.Breakpoints().M, watchpoint.Addr)
	watchpoint.Addr = uint64(int64(g.stack.hi) + watchpoint.watchStackOff)
	err = t.proc.WriteBreakpoint(watchpoint)
	if err != nil {
		log := logflags.DebuggerLogger()
		log.Errorf("could not adjust watchpoint at %#x: %v", watchpoint.Addr, err)
		return
	}
	t.Breakpoints().M[watchpoint.Addr] = watchpoint
}
