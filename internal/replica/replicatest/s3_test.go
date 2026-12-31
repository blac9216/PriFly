package replicatest

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// An upload that breaks off, as when Litestream is stopped, stores nothing, and nobody is told that it did.
func TestHalfAnUpload(t *testing.T) {
	s := &S3{Objects: map[string][]byte{}, Page: 10}
	server := httptest.NewServer(s)
	for sent, want := range map[string]int{"hal": 0, "whole!": 1} {
		c, err := net.Dial("tcp", server.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(c, "PUT /b/%d HTTP/1.1\r\nHost: x\r\nConnection: close\r\nContent-Length: 6\r\n\r\n%s", len(sent), sent)
		c.(*net.TCPConn).CloseWrite()
		answer, _ := io.ReadAll(c)
		c.Close()
		if (len(answer) > 0) != (want == 1) {
			t.Errorf("%q was answered with %q", sent, answer)
		}
		s.Lock()
		if _, there := s.Objects[fmt.Sprint(len(sent))]; there != (want == 1) {
			t.Errorf("%q: %v", sent, s.Objects)
		}
		s.Unlock()
	}
	server.Close()
}

// One that reads a large file slowly keeps nobody else waiting, as Litestream needs when it reads several at once.
func TestASlowReaderHoldsNobodyUp(t *testing.T) {
	server := httptest.NewServer(&S3{Objects: map[string][]byte{"large": make([]byte, 64<<20), "small": {1}}, Page: 10})
	defer server.Close()
	slow, err := http.Get(server.URL + "/b/large")
	if err != nil {
		t.Fatal(err)
	}
	defer slow.Body.Close()
	quick := http.Client{Timeout: 10 * time.Second}
	if r, err := quick.Get(server.URL + "/b/small"); err != nil {
		t.Error(err)
	} else {
		r.Body.Close()
	}
}
