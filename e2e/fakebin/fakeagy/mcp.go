package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

// The stdio MCP servers a session was given (session/new's mcpServers), run
// as agy runs them: the command as a child on stdio pipes, JSON-RPC 2.0 one
// message per line, initialize, notifications/initialized and tools/list.

type mcpClient struct {
	name  string
	stdin io.WriteCloser
	cmd   *exec.Cmd
	tools []string

	mu      sync.Mutex
	next    int
	waiting map[int]chan json.RawMessage
}

type mcpSpec struct {
	Type    string `json:"type"`
	Name    string `json:"name"`
	Command string `json:"command"`
	Args    []string
	Env     []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"env"`
	URL string `json:"url"`
}

func startMCP(spec mcpSpec) (*mcpClient, error) {
	cmd := exec.Command(spec.Command, spec.Args...)
	cmd.Stderr = os.Stderr
	cmd.Env = os.Environ()
	for _, kv := range spec.Env {
		cmd.Env = append(cmd.Env, kv.Name+"="+kv.Value)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &mcpClient{name: spec.Name, stdin: stdin, cmd: cmd, waiting: map[int]chan json.RawMessage{}}
	go c.read(stdout)
	if _, err := c.request("initialize", map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "antigravity", "version": version}}, 10*time.Second); err != nil {
		return nil, err
	}
	c.notify("notifications/initialized")
	list, err := c.request("tools/list", map[string]any{}, 10*time.Second)
	if err != nil {
		return nil, err
	}
	var lr struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	_ = json.Unmarshal(list, &lr)
	for _, t := range lr.Result.Tools {
		c.tools = append(c.tools, t.Name)
	}
	return c, nil
}

func (c *mcpClient) read(stdout io.Reader) {
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		var msg struct {
			ID     *int   `json:"id"`
			Method string `json:"method"`
		}
		line := append([]byte(nil), sc.Bytes()...)
		if json.Unmarshal(line, &msg) != nil || msg.ID == nil || msg.Method != "" {
			continue
		}
		c.mu.Lock()
		ch := c.waiting[*msg.ID]
		delete(c.waiting, *msg.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- line
		}
	}
	c.mu.Lock()
	for id, ch := range c.waiting {
		close(ch)
		delete(c.waiting, id)
	}
	c.mu.Unlock()
}

func (c *mcpClient) write(v any) {
	raw, _ := json.Marshal(v)
	c.mu.Lock()
	defer c.mu.Unlock()
	_, _ = c.stdin.Write(append(raw, '\n'))
}

func (c *mcpClient) notify(method string) {
	c.write(map[string]any{"jsonrpc": "2.0", "method": method})
}

var errMCPClosed = errors.New("MCP error -32000: Connection closed")

func (c *mcpClient) request(method string, params any, wait time.Duration) (json.RawMessage, error) {
	c.mu.Lock()
	c.next++
	id := c.next
	ch := make(chan json.RawMessage, 1)
	c.waiting[id] = ch
	c.mu.Unlock()
	c.write(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	select {
	case raw, ok := <-ch:
		if !ok {
			return nil, errMCPClosed
		}
		return raw, nil
	case <-time.After(wait):
		return nil, errors.New("MCP request timed out")
	}
}

// call calls a tool and answers its text.
func (c *mcpClient) call(tool string, args any) (string, error) {
	raw, err := c.request("tools/call", map[string]any{"name": tool, "arguments": args}, time.Minute)
	if err != nil {
		return "", err
	}
	var res struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &res)
	if res.Error != nil {
		return "", errors.New(res.Error.Message)
	}
	text := ""
	for _, c := range res.Result.Content {
		text += c.Text
	}
	return text, nil
}

func (c *mcpClient) close() {
	_ = c.stdin.Close()
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	_, _ = c.cmd.Process.Wait()
}
