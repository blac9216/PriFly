//go:build linux

package launcher

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

func TestQuietTerminal(t *testing.T) {
	master := must(os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0))
	defer master.Close()
	fd := int(master.Fd())
	Quiet(fd)
	mode, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil || mode.Lflag&(unix.ISIG|unix.ICANON|unix.ECHO) != 0 || mode.Iflag&unix.IXON != 0 || mode.Oflag&unix.OPOST == 0 {
		t.Errorf("got %+v, %v", mode, err)
	}
}
