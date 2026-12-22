package terminal

import (
	"errors"
	"net/rpc"
	"testing"

	"github.com/go-delve/delve/service"
	"github.com/go-delve/delve/service/api"
	"github.com/go-delve/liner"
)

func TestIsErrProcessExited(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		result bool
	}{
		{"empty error", errors.New(""), false},
		{"non-ServerError", errors.New("Process 33122 has exited with status 0"), false},
		{"ServerError with zero status", rpc.ServerError("Process 33122 has exited with status 0"), true},
		{"ServerError with non-zero status", rpc.ServerError("Process 2 has exited with status 25"), true},
	}
	for _, test := range tests {
		if isErrProcessExited(test.err) != test.result {
			t.Error(test.name)
		}
	}
}

// fakeExitClient implements just the service.Client methods that handleExit
// needs; the rest are nil and must not be called by the test.
type fakeExitClient struct {
	service.Client
	multiclient bool
	attached    bool
	detachKill  *bool
}

func (c *fakeExitClient) GetState() (*api.DebuggerState, error) { return &api.DebuggerState{}, nil }
func (c *fakeExitClient) IsMulticlient() bool                   { return c.multiclient }
func (c *fakeExitClient) AttachedToExistingProcess() bool       { return c.attached }
func (c *fakeExitClient) Detach(kill bool) error                { c.detachKill = &kill; return nil }

func TestExitDetachWithoutKill(t *testing.T) {
	oldYesNo := yesno
	defer func() { yesno = oldYesNo }()
	yesnoCalled := false
	yesno = func(_ *liner.State, _, _ string) (bool, error) {
		yesnoCalled = true
		return true, nil // the interactive default kills the process
	}

	fc := &fakeExitClient{attached: true}
	term := &Term{client: fc}

	// "exit -d" records the intent to detach without killing.
	if err := exitCommand(term, callContext{}, "-d"); err == nil {
		t.Fatal("exitCommand should return an ExitRequestError")
	}

	status, err := term.handleExit()
	if err != nil {
		t.Fatalf("handleExit returned error: %v", err)
	}
	if status != 0 {
		t.Errorf("exit status = %d, want 0", status)
	}
	if yesnoCalled {
		t.Error("exit -d must not prompt whether to kill the process")
	}
	if fc.detachKill == nil {
		t.Fatal("Detach was not called")
	}
	if *fc.detachKill {
		t.Error("exit -d must detach without killing the process (kill=false)")
	}
}

type rebuildTestClient struct {
	service.Client
	plain, trimpath int
}

func (c *rebuildTestClient) Restart(rebuild bool) ([]api.DiscardedBreakpoint, error) {
	if rebuild {
		c.plain++
	}
	return nil, nil
}

func (c *rebuildTestClient) RebuildWithTrimpath() ([]api.DiscardedBreakpoint, error) {
	c.trimpath++
	return nil, nil
}

func (c *rebuildTestClient) GetState() (*api.DebuggerState, error) { return nil, nil }

func TestRebuildTrimpath(t *testing.T) {
	for _, tc := range []struct {
		name        string
		command     string
		legacy      bool
		wantError   bool
		plain, trim int
	}{
		{name: "plain", command: "rebuild", plain: 1},
		{name: "trimpath", command: "rebuild -trimpath", trim: 1},
		{name: "legacy plain", command: "rebuild", legacy: true, plain: 1},
		{name: "legacy trimpath", command: "rebuild -trimpath", legacy: true, wantError: true},
		{name: "unknown flag", command: "rebuild -other", wantError: true},
		{name: "extra flag", command: "rebuild -trimpath -other", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &rebuildTestClient{}
			term := &Term{client: client, cmds: DebugCommands(nil)}
			if tc.legacy {
				term.client = struct{ service.Client }{client}
			}
			err := term.cmds.Call(tc.command, term)
			if (err != nil) != tc.wantError {
				t.Errorf("Call(%q) returned %v, want error: %t", tc.command, err, tc.wantError)
			}
			if client.plain != tc.plain || client.trimpath != tc.trim {
				t.Errorf("plain rebuilds = %d, trimpath rebuilds = %d, want %d and %d", client.plain, client.trimpath, tc.plain, tc.trim)
			}
		})
	}
}
