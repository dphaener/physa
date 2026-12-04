package pty

import (
	"bytes"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

// macOS's terminal ioctls, from <sys/ttycom.h>; the syscall package does
// not carry them.
const (
	tiocptygrant = 0x20007454 // TIOCPTYGRANT: grantpt(3)
	tiocptyunlk  = 0x20007452 // TIOCPTYUNLK: unlockpt(3)
	tiocptygname = 0x40807453 // TIOCPTYGNAME: ptsname(3), into 128 bytes
)

// openMaster opens a new terminal's master side, grants and unlocks its
// other side and returns that side's path.
//
// The master stays blocking, so the runtime does not poll it: kqueue does
// not report a terminal's master reliably on macOS. A Read blocked on it
// returns once the process side closes, not when Close is called.
func openMaster() (*os.File, string, error) {
	master, err := openFile("/dev/ptmx", syscall.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC)
	if err != nil {
		return nil, "", fmt.Errorf("opening /dev/ptmx: %w", err)
	}
	if err := control(master, tiocptygrant, nil); err != nil {
		return nil, "", closeWith(master, fmt.Errorf("granting the terminal: %w", err))
	}
	if err := control(master, tiocptyunlk, nil); err != nil {
		return nil, "", closeWith(master, fmt.Errorf("unlocking the terminal: %w", err))
	}
	var name [128]byte
	if err := control(master, tiocptygname, unsafe.Pointer(&name)); err != nil {
		return nil, "", closeWith(master, fmt.Errorf("finding the terminal's name: %w", err))
	}
	n := bytes.IndexByte(name[:], 0)
	if n < 0 {
		n = len(name)
	}
	return master, string(name[:n]), nil
}
