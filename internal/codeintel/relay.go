//go:build linux

package codeintel

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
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

// answer passes on one line of the harness. An error ends everything: an answer that is lost must not look like none.
func (r *relay) answer(line []byte) error {
	var m message
	if err := json.Unmarshal(line, &m); err != nil {
		return fmt.Errorf("the harness said %.200q: %w", line, err)
	}
	if m.ID == nil { // Only this notification concerns Serena, whose questions have other IDs.
		if m.Method == "notifications/initialized" {
			return send(r.serena, message{Method: m.Method})
		}
		return nil
	}
	// Every other question is refused, because one that Serena never finishes answering would stop all later ones. A harness
	// that speaks a newer MCP asks such a one.
	a := message{Error: notHere}
	var err error
	switch m.Method {
	case "initialize":
		// The go-between begins with each side itself. So Serena hears nothing of what the harness can do, and the harness
		// nothing of Serena's own instructions, which name tools that aren't admitted.
		a, err = r.ask(m.Method, json.RawMessage(`{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"prifly-worker","version":"1"}}`))
		if a.Error == nil {
			a.Result = json.RawMessage(`{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"prifly-worker","version":"1"}}`)
		}
	case "ping":
		a, err = r.ask(m.Method, nil)
	case "tools/list":
		a, err = r.list(m.Params)
	case "tools/call":
		a, err = r.call(m.Params)
	}
	if err != nil {
		return err
	}
	a.ID = m.ID
	return send(r.out, a)
}

// list leaves out the tools that aren't this job's.
func (r *relay) list(params json.RawMessage) (message, error) {
	a, err := r.ask("tools/list", params)
	if err != nil || a.Error != nil {
		return a, err
	}
	var l struct {
		Tools []json.RawMessage `json:"tools"`
		Next  string            `json:"nextCursor,omitempty"`
	}
	if err := json.Unmarshal(a.Result, &l); err != nil || l.Tools == nil {
		return a, errors.Join(fmt.Errorf("serena listed no tools: %.200q", a.Result), err)
	}
	l.Tools = slices.DeleteFunc(l.Tools, func(t json.RawMessage) bool {
		var tool struct{ Name string }
		return json.Unmarshal(t, &tool) != nil || !slices.Contains(r.allowed, tool.Name)
	})
	a.Result, err = json.Marshal(l)
	return a, err
}

// call lets Serena answer, if the tool is one of this job's. Serena gets the name that was looked at, the arguments, and nothing else.
func (r *relay) call(params json.RawMessage) (message, error) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments,omitempty"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return message{}, fmt.Errorf("the harness called %.200q: %w", params, err)
	}
	if !slices.Contains(r.allowed, p.Name) {
		return refused("%q isn't a tool of this job", p.Name)
	}
	params, err := json.Marshal(p)
	if err != nil {
		return message{}, err
	}
	a, err := r.ask("tools/call", params)
	if err != nil {
		return a, err
	}
	if a.Error != nil {
		return refused("%s", a.Error)
	}
	var c struct{ Content []json.RawMessage }
	if err := json.Unmarshal(a.Result, &c); err != nil || c.Content == nil {
		return a, errors.Join(fmt.Errorf("serena's answer has no content: %.200q", a.Result), err)
	}
	return a, nil
}

// refused is a tool's answer that says it is an error, which the harness shows to its model.
func refused(format string, args ...any) (message, error) {
	said := map[string]string{"type": "text", "text": fmt.Sprintf(format, args...)}
	raw, err := json.Marshal(map[string]any{"content": []any{said}, "isError": true})
	return message{Result: raw}, err
}
