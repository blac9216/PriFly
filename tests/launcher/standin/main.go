// Standin is the program in the stand-in image. It prints one line, and then does what its argument says.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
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
	case "talk": // a Worker that sends progress at intervals, with the real command
		os.WriteFile("/tmp/1", []byte("1"), 0o600)
		for i := 1; ; i++ {
			out, err := exec.Command("/prifly-worker", "-number", strconv.Itoa(i), "send", "progress", "/tmp/1").CombinedOutput()
			fmt.Printf("%s%v\n", out, err)
			time.Sleep(200 * time.Millisecond)
		}
	case "work": // a Worker: it reports what it was given, with the real command
		var file struct{ Identity json.RawMessage } // never the secret
		if all, err := os.ReadFile("/run/prifly/given/credentials"); err == nil {
			json.Unmarshal(all, &file)
		}
		mounts, _ := os.ReadFile("/proc/self/mounts")
		given, _ := os.ReadDir("/run/prifly/given")
		b, _ := json.Marshal(map[string]any{"env": os.Environ(), "mounts": string(mounts), "given": fmt.Sprint(given), "tree": fmt.Sprint(os.WriteFile("/work/tree/x", nil, 0o600)),
			"identity": file.Identity, "over": fmt.Sprint(os.WriteFile("/run/prifly/given/credentials", nil, 0o600))})
		os.WriteFile("/tmp/1", []byte("1"), 0o600)
		os.WriteFile("/tmp/body", b, 0o600)
		for _, args := range [][]string{{"-number", "1", "send", "progress", "/tmp/1"}, {"-status", "completed", "send", "result", "/tmp/body"}} {
			out, err := exec.Command("/prifly-worker", args...).CombinedOutput()
			fmt.Printf("%s%v\n", out, err)
		}
		time.Sleep(time.Hour)
	case "write": // it ignores the request to stop, and leaves a child of its own session that writes
		signal.Ignore(syscall.SIGTERM)
		child := exec.Command(os.Args[0], "child")
		child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		fmt.Println(child.Start())
		time.Sleep(time.Hour)
	case "child":
		_, _ = os.Chmod("/work/tree", 0o755), os.Chmod("/work/tree/child", 0o644) // the test reads it, as another user
		for i := range 1 << 20 {
			os.WriteFile("/work/tree/child", fmt.Append(nil, i), 0o644)
			time.Sleep(20 * time.Millisecond)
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
	case "pilot": // it shows each key and each size of its terminal, until it gets a q
		mode, _ := unix.IoctlGetTermios(0, unix.TCGETS)
		mode.Lflag &^= unix.ICANON | unix.ISIG | unix.ECHO
		unix.IoctlSetTermios(0, unix.TCSETS, mode)
		links, _ := net.Interfaces()
		fmt.Println("I am", os.Getuid(), os.Getgid(), "with", len(links), "way out:", os.WriteFile("/run/prifly/given/x", nil, 0o600))
		sizes := make(chan os.Signal, 9)
		signal.Notify(sizes, unix.SIGWINCH)
		go func() {
			for range sizes {
				size, _ := unix.IoctlGetWinsize(0, unix.TIOCGWINSZ)
				fmt.Println("size", size.Row, size.Col)
			}
		}()
		for b := make([]byte, 1); b[0] != 'q'; fmt.Printf("key %q\n", b) {
			os.Stdin.Read(b)
		}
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
