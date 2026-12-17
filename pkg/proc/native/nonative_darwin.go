//go:build darwin

package native

import (
	"errors"

	"github.com/go-delve/delve/pkg/dwarf/op"
	"github.com/go-delve/delve/pkg/proc"
	"github.com/go-delve/delve/pkg/proc/amd64util"
	"github.com/go-delve/delve/pkg/proc/internal/ebpf"
)

// ErrNativeBackendRemoved is returned when the native backend is selected
// on macOS. The macOS native backend (previously available with the
// "macnative" build tag) has been removed: on macOS Delve debugs through
// Apple's debugserver, which is used by the default "lldb" backend.
var ErrNativeBackendRemoved = errors.New("the native backend is not supported on macOS: use the default backend instead, which debugs through Apple's debugserver (see 'dlv help backend')")

// Launch returns ErrNativeBackendRemoved.
func Launch(_ []string, _ string, _ proc.LaunchFlags, _ []string, _ string, _ string, _ proc.OutputRedirect, _ proc.OutputRedirect) (*proc.TargetGroup, error) {
	return nil, ErrNativeBackendRemoved
}

// Attach returns ErrNativeBackendRemoved.
func Attach(_ int, _ string, _ *proc.WaitFor, _ []string) (*proc.TargetGroup, error) {
	return nil, ErrNativeBackendRemoved
}

func waitForSearchProcess(string, map[int]struct{}) (int, error) {
	return 0, proc.ErrWaitForNotImplemented
}

// waitStatus is a synonym for the platform-specific WaitStatus
type waitStatus struct{}

// osSpecificDetails holds information specific to the OSX/Darwin
// operating system / kernel.
type osSpecificDetails struct{}

// osProcessDetails holds Darwin specific information.
type osProcessDetails struct{}

func (os *osProcessDetails) Close() {}

func killProcess(pid int) error {
	panic(ErrNativeBackendRemoved)
}

func registers(thread *nativeThread) (proc.Registers, error) {
	panic(ErrNativeBackendRemoved)
}

func (dbp *nativeProcess) requestManualStop() (err error) {
	panic(ErrNativeBackendRemoved)
}

func (*processGroup) resume() error {
	panic(ErrNativeBackendRemoved)
}

func trapWait(procgrp *processGroup, pid int) (*nativeThread, error) {
	panic(ErrNativeBackendRemoved)
}

func (*processGroup) stop(cctx *proc.ContinueOnceContext, trapthread *nativeThread) (*nativeThread, error) {
	panic(ErrNativeBackendRemoved)
}

func (dbp *nativeProcess) updateThreadList() error {
	panic(ErrNativeBackendRemoved)
}

func (*processGroup) kill(dbp *nativeProcess) (err error) {
	panic(ErrNativeBackendRemoved)
}

func (dbp *nativeProcess) detach(kill bool) error {
	panic(ErrNativeBackendRemoved)
}

// EntryPoint returns the entry point for the process,
// useful for PIEs.
func (dbp *nativeProcess) EntryPoint() (uint64, error) {
	panic(ErrNativeBackendRemoved)
}

func (dbp *nativeProcess) SupportsBPF() bool {
	panic(ErrNativeBackendRemoved)
}

func (dbp *nativeProcess) SetUProbe(fnName string, goidOffset int64, args []ebpf.UProbeArgMap) error {
	panic(ErrNativeBackendRemoved)
}

func (dbp *nativeProcess) GetBufferedTracepoints() []ebpf.RawUProbeParams {
	panic(ErrNativeBackendRemoved)
}

// SetPC sets the value of the PC register.
func (t *nativeThread) setPC(pc uint64) error {
	panic(ErrNativeBackendRemoved)
}

// SetReg changes the value of the specified register.
func (thread *nativeThread) SetReg(regNum uint64, reg *op.DwarfRegister) error {
	panic(ErrNativeBackendRemoved)
}

// ReadMemory reads len(buf) bytes at addr into buf.
func (t *nativeThread) ReadMemory(buf []byte, addr uint64) (int, error) {
	panic(ErrNativeBackendRemoved)
}

// WriteMemory writes the contents of data at addr.
func (t *nativeThread) WriteMemory(addr uint64, data []byte) (int, error) {
	panic(ErrNativeBackendRemoved)
}

func (t *nativeThread) resume() error {
	panic(ErrNativeBackendRemoved)
}

func (*processGroup) singleStep(*nativeThread) error {
	panic(ErrNativeBackendRemoved)
}

func (t *nativeThread) restoreRegisters(sr proc.Registers) error {
	panic(ErrNativeBackendRemoved)
}

func (t *nativeThread) withDebugRegisters(f func(*amd64util.DebugRegisters) error) error {
	return proc.ErrHWBreakUnsupported
}

// Stopped returns whether the thread is stopped at
// the operating system level.
func (t *nativeThread) Stopped() bool {
	panic(ErrNativeBackendRemoved)
}

// SoftExc returns true if this thread received a software exception during the last resume.
func (t *nativeThread) SoftExc() bool {
	panic(ErrNativeBackendRemoved)
}

func initialize(dbp *nativeProcess) (string, error) { return "", nil }
