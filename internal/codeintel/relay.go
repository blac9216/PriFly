//go:build linux

package codeintel

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// message is one line of MCP: a question has a Method and an ID, a notification has no ID, and an answer has no Method.
type message struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   json.RawMessage `json:"error,omitempty"`
}

// notHere refuses a question.
var notHere = json.RawMessage(`{"code":-32601,"message":"not here"}`)

// lines reads messages of up to 32 MiB. A longer one is an error.
func lines(r io.Reader) *bufio.Scanner {
	s := bufio.NewScanner(r)
	s.Buffer(nil, 32<<20)
	return s
}

func send(w io.Writer, m message) error {
	m.Version = "2.0"
	raw, err := json.Marshal(m)
	if err == nil {
		_, err = w.Write(append(raw, '\n'))
	}
	return err
}

// ask asks Serena one question and waits for its answer. What Serena says meanwhile goes on to the harness; what it asks is
// refused, because the harness can't answer while it waits itself.
func (r *relay) ask(method string, params json.RawMessage) (message, error) {
	r.asked++
	id := fmt.Sprint(r.asked)
	if err := send(r.serena, message{ID: json.RawMessage(id), Method: method, Params: params}); err != nil {
		return message{}, fmt.Errorf("serena takes no question: %w", err)
	}
	for r.said.Scan() {
		var m message
		err := json.Unmarshal(r.said.Bytes(), &m)
		switch {
		case err != nil:
		case m.Method != "" && m.ID != nil:
			err = send(r.serena, message{ID: m.ID, Error: notHere})
		case m.Method != "":
			err = send(r.out, m)
		case string(m.ID) == id && (m.Result == nil) != (m.Error == nil) && bytes.HasPrefix(append(m.Result, m.Error...), []byte("{")): // both are objects
			return m, nil
		case string(m.ID) == id, m.ID == nil, string(m.ID) == "null": // the last two may well be about this question
			err = errors.New("that is no answer")
		}
		if err != nil {
			return message{}, fmt.Errorf("serena said %.200q: %w", r.said.Bytes(), err)
		}
	}
	return message{}, errors.Join(errors.New("serena gave no answer"), r.said.Err())
}
