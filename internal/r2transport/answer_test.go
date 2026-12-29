package r2transport

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
)

type zeros struct{ io.Reader }

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil } // p can hold another case's text

// read reads all of an answer with this status, and says what was recorded and how often it ended.
func read(from io.Reader, status int) (rec Record, ended []error, err error) {
	rec.Status = status
	a := &answer{watched: watched{from, time.NewTimer(stall)}, body: io.NopCloser(nil), rec: &rec, end: func(err error) { ended = append(ended, err) }}
	_, err = io.Copy(io.Discard, a)
	a.Close()
	return rec, ended, err
}

func TestAnAnswerIsRecordedAsItCame(t *testing.T) {
	const whole, over = "<nil>", "the answer is over the limit"
	for name, c := range map[string]struct {
		from     io.Reader
		status   int
		received int64
		code     string
		why      string // it ended
	}{
		"whole":                   {strings.NewReader("stored"), 200, 6, "", whole},
		"an error":                {io.MultiReader(strings.NewReader("<Error><Code>Slow"), strings.NewReader("Down</Code>")), 503, 28, "SlowDown", whole},
		"a failed condition":      {strings.NewReader("<Code>PreconditionFailed</Code>"), 412, 31, "PreconditionFailed", whole},
		"a redirect":              {strings.NewReader("<Code>Moved</Code>"), 301, 18, "Moved", whole},
		"no code in an object":    {strings.NewReader("<Code>Fine</Code>"), 200, 17, "", whole},
		"no odd code":             {strings.NewReader("<Code>a b</Code>"), 400, 16, "", whole},
		"a code far down":         {strings.NewReader(strings.Repeat(" ", 4096) + "<Code>Late</Code>"), 500, 4113, "", whole},
		"cut short":               {io.MultiReader(strings.NewReader("half"), iotest.ErrReader(io.ErrUnexpectedEOF)), 200, 4, "", "unexpected EOF"},
		"exactly the limit":       {io.LimitReader(zeros{}, 128<<20), 200, 128 << 20, "", whole},
		"over it with its end":    {iotest.DataErrReader(io.LimitReader(zeros{}, 128<<20+1)), 200, 128<<20 + 1, "", over},
		"over the limit":          {io.LimitReader(zeros{}, 128<<20+1), 200, 128<<20 + 1, "", over},
		"an error over the limit": {io.LimitReader(zeros{}, 128<<20+1), 500, 128<<20 + 1, "", over},
	} {
		rec, ended, err := read(c.from, c.status)
		if rec.Received != c.received || rec.Code != c.code || fmt.Sprint(err) != c.why || fmt.Sprint(ended) != "["+c.why+"]" {
			t.Errorf("%s: %+v, ended %v, %v", name, rec, ended, err)
		}
	}
	rec, ended := Record{}, []error(nil)
	body, _ := os.Open(os.DevNull)
	a := &answer{watched: watched{strings.NewReader("stored"), time.NewTimer(stall)}, body: body, rec: &rec, end: func(err error) { ended = append(ended, err) }}
	a.Read(make([]byte, 3))
	a.Close()
	if err := a.Close(); !errors.Is(err, os.ErrClosed) || fmt.Sprint(ended) != "[the answer was not read to its end]" || rec.Received != 3 {
		t.Errorf("closed too early: %v, %+v, %v", ended, rec, err)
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
