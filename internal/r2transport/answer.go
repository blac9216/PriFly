package r2transport

import (
	"errors"
	"io"
	"regexp"
	"time"
)

// stall ends a send that makes no progress for so long.
const stall = 60 * time.Second

// Record says how one request ended. It holds no header but the storage's own names for its answer.
type Record struct {
	Client, Method, Key string
	Sent, Received      int64
	Status              int    // 0: no answer
	Code                string // of an S3 error
	ETag, ID            string
	Took                time.Duration
	Err                 error // the answer is missing or was cut short
}

var code = regexp.MustCompile(`<Code>([A-Za-z0-9]{1,64})</Code>`)

// watched starts the time without progress again at each read that gives bytes.
type watched struct {
	io.Reader
	timer *time.Timer
}

func (w *watched) Read(p []byte) (int, error) {
	n, err := w.Reader.Read(p)
	if n > 0 {
		w.timer.Reset(stall)
	}
	return n, err
}

// answer is an answer's body, which records what came.
type answer struct {
	watched
	body  io.Closer
	rec   *Record
	first []byte // of an error, for its code
	end   func(error)
	over  bool
}

func (a *answer) Read(p []byte) (int, error) {
	n, err := a.watched.Read(p)
	a.rec.Received += int64(n)
	if a.rec.Status >= 300 {
		a.first = append(a.first, p[:min(n, 4096-len(a.first))]...)
	}
	if (err == nil || err == io.EOF) && a.rec.Received > Largest {
		err = errors.New("the answer is over the limit")
	}
	if err != nil {
		a.finish(err)
	}
	return n, err
}

func (a *answer) finish(err error) {
	if a.over {
		return
	}
	a.over = true
	if m := code.FindSubmatch(a.first); m != nil {
		a.rec.Code = string(m[1])
	}
	if err == io.EOF {
		err = nil
	}
	a.end(err)
}

func (a *answer) Close() error {
	a.finish(errors.New("the answer was not read to its end"))
	return a.body.Close()
}
