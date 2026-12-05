package pty

import (
	"fmt"
	"os"
	"strconv"
	"syscall"
	"unsafe"
)

// openMaster opens a new terminal's master side, unlocks its other side and
// returns that side's path, /dev/pts/N. The syscall package's own
// TIOCSPTLCK and TIOCGPTN give each architecture its values.
//
// The master is opened non-blocking so the runtime polls it: Close then
// wakes a Read that is blocked on it.
func openMaster() (*os.File, string, error) {
	fd, err := syscall.Open("/dev/ptmx", syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, "", fmt.Errorf("opening /dev/ptmx: %w", err)
	}
	if err := syscall.SetNonblock(fd, true); err != nil {
		_ = syscall.Close(fd) // the SetNonblock error is the one to report
		return nil, "", fmt.Errorf("making /dev/ptmx non-blocking: %w", err)
	}
	master := os.NewFile(uintptr(fd), "/dev/ptmx")
	var unlock int32
	if err := control(master, syscall.TIOCSPTLCK, unsafe.Pointer(&unlock)); err != nil {
		return nil, "", closeWith(master, fmt.Errorf("unlocking the terminal: %w", err))
	}
	var n uint32
	if err := control(master, syscall.TIOCGPTN, unsafe.Pointer(&n)); err != nil {
		return nil, "", closeWith(master, fmt.Errorf("finding the terminal's number: %w", err))
	}
	return master, "/dev/pts/" + strconv.FormatUint(uint64(n), 10), nil
}
