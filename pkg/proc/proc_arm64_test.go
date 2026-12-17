//go:build darwin || linux

package proc_test

import (
	"slices"
	"testing"

	"github.com/go-delve/delve/pkg/proc"
	protest "github.com/go-delve/delve/pkg/proc/test"
)

func TestSigpanicCallerFrames(t *testing.T) {
	// With optimization, read is frameless and readAfterCall has already
	// overwritten the link register when it faults. Keep inlining disabled.
	for _, tc := range []struct {
		name       string
		flags      protest.BuildFlags
		args       []string
		fault      loc
		callerLine int
	}{
		{"debug/read", 0, nil, loc{6, "main.read"}, 20},
		{"debug/readAfterCall", 0, []string{"aftercall"}, loc{12, "main.readAfterCall"}, 17},
		{"optimized/read", protest.EnableOptimization, nil, loc{6, "main.read"}, 20},
		{"optimized/readAfterCall", protest.EnableOptimization, []string{"aftercall"}, loc{12, "main.readAfterCall"}, 17},
	} {
		t.Run(tc.name, func(t *testing.T) {
			protest.AllowRecording(t)
			withTestProcessArgs("nilptrcaller", t, ".", tc.args, tc.flags, func(p *proc.Target, grp *proc.TargetGroup, fixture protest.Fixture) {
				check := func(panicked bool) {
					t.Helper()
					frames, err := proc.ThreadStacktrace(p, p.CurrentThread(), 40)
					assertNoError(err, t, "ThreadStacktrace")
					first := 0
					if panicked {
						first = slices.IndexFunc(frames, func(f proc.Stackframe) bool {
							return f.Call.Fn != nil && f.Call.Fn.Name == "runtime.sigpanic"
						}) + 1
						if first == 0 {
							logStacktrace(t, p, frames)
							t.Fatal("missing runtime.sigpanic")
						}
					}
					want := []loc{tc.fault, {tc.callerLine, "main.caller"}, {25, "main.main"}, {-1, "runtime.main"}}
					for i, w := range want {
						j := first + i
						if j >= len(frames) || frames[j].Call.Fn == nil || !w.match(frames[j]) {
							logStacktrace(t, p, frames)
							t.Fatalf("frame %d does not match %+v", j, w)
						}
					}

					scope, err := proc.ConvertEvalScope(p, -1, first+1, 0)
					assertNoError(err, t, "ConvertEvalScope")
					id, err := scope.EvalExpression("id", normalLoadConfig)
					assertNoError(err, t, "EvalExpression(id)")
					assertVariable(t, id, varTest{name: "id", value: "42", varType: "int"})
				}

				setFileBreakpoint(p, t, fixture.Source, tc.fault.line)
				assertNoError(grp.Continue(), t, "continue to dereference")
				check(false)

				err := grp.Continue()
				if err != nil && err.Error() == "bad access" {
					err = grp.Continue()
				}
				assertNoError(err, t, "continue to panic")
				if bp := p.CurrentThread().Breakpoint(); bp.Breakpoint == nil || bp.Logical.Name != proc.UnrecoveredPanic {
					t.Fatalf("did not stop at unrecovered panic: %v", bp)
				}
				check(true)
			})
		})
	}
}
