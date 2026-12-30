// Standin is the program in the stand-in image. It prints one line, and then does what its argument says.
package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func main() {
	fmt.Println("first line")
	switch append(os.Args, "")[1] {
	case "stay":
		time.Sleep(time.Hour)
	case "tick": // it says who it is, then a new number at intervals, and what it receives
		fmt.Println("I am", os.Getuid(), os.Getgid())
		go io.Copy(os.Stdout, os.Stdin)
		for i := range 1 << 20 {
			fmt.Println("tick", i)
			time.Sleep(100 * time.Millisecond)
		}
	case "kill":
		pid, _ := strconv.Atoi(os.Args[2])
		syscall.Kill(pid, syscall.SIGKILL)
	case "read": // it prints what it receives
		go func() {
			for in := bufio.NewScanner(os.Stdin); in.Scan(); {
				fmt.Println("received", in.Text())
			}
		}()
		time.Sleep(2 * time.Second)
	case "dial": // it says who answers at each address
		for _, at := range os.Args[2:] {
			c, err := net.DialTimeout("tcp", at, 2*time.Second)
			if err == nil {
				c.Close()
			}
			fmt.Println(at, err == nil)
		}
	case "look": // it tries what its settings allow, and what they do not
		self, _ := os.ReadFile(os.Args[0])
		for _, path := range []string{"/x", "/secret/x", "/work/x", "/tmp/x"} {
			fmt.Println(path, os.WriteFile(path, self, 0o700)) // the reason tells a read-only mount from file permissions
		}
		mounts, _ := os.ReadFile("/proc/self/mounts")
		for line := range strings.Lines(string(mounts)) {
			if strings.Contains(line, " /tmp ") {
				fmt.Print(line)
			}
		}
		size, err := unix.IoctlGetWinsize(1, unix.TIOCGWINSZ)
		fmt.Println("terminal", size.Row, size.Col, err)
		out, _ := exec.Command("/tmp/x").Output()
		fmt.Printf("from /tmp: %s", out)
	}
}
