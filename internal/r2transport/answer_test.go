package r2transport

import (
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
)

type zeros struct{ io.Reader }

func (zeros) Read(p []byte) (int, error) { return len(p), nil }

// read reads all of an answer with this status, and says what was recorded and how often it ended.
func read(from io.Reader, status int) (rec Record, ended []error, err error) {
	rec.Status = status
	a := &answer{watched: watched{from, time.NewTimer(stall)}, body: io.NopCloser(nil), rec: &rec, end: func(err error) { ended = append(ended, err) }}
	_, err = io.Copy(io.Discard, a)
	a.Close()
	return rec, ended, err
}

func TestAnAnswerIsRecordedAsItCame(t *testing.T) {
	broken := errors.New("broken")
	cut := func(s string) io.Reader { return io.MultiReader(strings.NewReader(s), iotest.ErrReader(broken)) }
	for name, c := range map[string]struct {
		from     io.Reader
		status   int
		received int64
		code     string
		whole    bool
	}{
		"whole":                {strings.NewReader("stored"), 200, 6, "", true},
		"an error":             {io.MultiReader(strings.NewReader("<Error><Code>Slow"), strings.NewReader("Down</Code>")), 503, 28, "SlowDown", true},
		"no code in an object": {strings.NewReader("<Code>Fine</Code>"), 200, 17, "", true},
		"no odd code":          {strings.NewReader("<Code>a b</Code>"), 400, 16, "", true},
		"a code far down":      {strings.NewReader(strings.Repeat(" ", 4096) + "<Code>Late</Code>"), 500, 4113, "", true},
		"cut short":            {cut("half"), 200, 4, "", false},
		"exactly the limit":    {io.LimitReader(zeros{}, 128<<20), 200, 128 << 20, "", true},
		"over it with its end": {iotest.DataErrReader(io.LimitReader(zeros{}, 128<<20+1)), 200, 128<<20 + 1, "", false},
		"over the limit":       {io.LimitReader(zeros{}, 128<<20+1), 200, 128<<20 + 1, "", false},
	} {
		rec, ended, err := read(c.from, c.status)
		if rec.Received != c.received || rec.Code != c.code || (err == nil) != c.whole || len(ended) != 1 || (ended[0] == nil) != c.whole {
			t.Errorf("%s: %+v, ended %v, %v", name, rec, ended, err)
		}
	}
	rec, ended := Record{}, []error(nil)
	a := &answer{watched: watched{strings.NewReader("stored"), time.NewTimer(stall)}, body: io.NopCloser(nil), rec: &rec, end: func(err error) { ended = append(ended, err) }}
	a.Read(make([]byte, 3))
	if a.Close(); len(ended) != 1 || ended[0] == nil || rec.Received != 3 {
		t.Errorf("closed too early: %v, %+v", ended, rec)
	}
}

func TestOnlyBytesCountAsProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var gone []time.Duration
		start := time.Now()
		w := &watched{io.MultiReader(strings.NewReader("a"), strings.NewReader("b")), time.AfterFunc(stall, func() { gone = append(gone, time.Since(start)) })}
		for range 3 { // two bytes, and then nothing
			time.Sleep(40 * time.Second)
			w.Read(make([]byte, 1))
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		if !slices.Equal(gone, []time.Duration{140 * time.Second}) {
			t.Errorf("ended after %v", gone)
		}
	})
}
