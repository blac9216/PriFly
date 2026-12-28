//go:build linux

package launcher

import "golang.org/x/sys/unix"

// Quiet makes the pane's terminal pass typed keys on as they are, to a program that never reads them. Else Ctrl-C
// would end the attach mode, and Ctrl-S would stop the output, and the attempt with it.
func Quiet(terminal int) {
	mode, err := unix.IoctlGetTermios(terminal, unix.TCGETS)
	if err != nil {
		return // not a terminal
	}
	mode.Iflag &^= unix.IXON
	mode.Lflag &^= unix.ISIG | unix.ICANON | unix.ECHO
	unix.IoctlSetTermios(terminal, unix.TCSETS, mode)
}
