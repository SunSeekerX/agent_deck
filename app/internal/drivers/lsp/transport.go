package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string {
	return fmt.Sprintf("lsp rpc error %d: %s", e.Code, e.Message)
}

type rpcPending struct {
	ch chan rpcEnvelope
}

// RPCConn implements bidirectional LSP 3.17 JSON-RPC 2.0 framing (Content-Length header) over stdio pipes.
type RPCConn struct {
	r      *bufio.Reader
	w      io.WriteCloser
	rClose io.Closer

	writeMu   sync.Mutex
	nextID    atomic.Int64
	pendingMu sync.Mutex
	pending   map[string]*rpcPending

	handlerMu sync.RWMutex
	onNotify  func(method string, params json.RawMessage)
	onRequest func(method string, params json.RawMessage) (any, error)

	closed atomic.Bool
	doneCh chan struct{}
}

// NewRPCConn creates a framed JSON-RPC 2.0 connection and starts its background read pump.
func NewRPCConn(r io.ReadCloser, w io.WriteCloser) *RPCConn {
	c := &RPCConn{
		r:       bufio.NewReaderSize(r, 64*1024),
		w:       w,
		rClose:  r,
		pending: map[string]*rpcPending{},
		doneCh:  make(chan struct{}),
	}
	go c.readLoop()
	return c
}

func (c *RPCConn) SetHandlers(onNotify func(string, json.RawMessage), onRequest func(string, json.RawMessage) (any, error)) {
	c.handlerMu.Lock()
	c.onNotify = onNotify
	c.onRequest = onRequest
	c.handlerMu.Unlock()
}

func (c *RPCConn) Done() <-chan struct{} { return c.doneCh }

func (c *RPCConn) Close() error {
	if !c.closed.CompareAndSwap(false, true) {
		return nil
	}
	if c.w != nil {
		_ = c.w.Close()
	}
	if c.rClose != nil {
		_ = c.rClose.Close()
	}
	c.failAllPending(io.EOF)
	return nil
}

func (c *RPCConn) writeFramed(payload []byte) error {
	if c.closed.Load() {
		return io.ErrClosedPipe
	}
	header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(payload))
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if _, err := io.WriteString(c.w, header); err != nil {
		return err
	}
	_, err := c.w.Write(payload)
	return err
}

func (c *RPCConn) Notify(method string, params any) error {
	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		rawParams = b
	}
	env := rpcEnvelope{JSONRPC: "2.0", Method: method, Params: rawParams}
	body, err := json.Marshal(env)
	if err != nil {
		return err
	}
	return c.writeFramed(body)
}

func (c *RPCConn) Call(ctx context.Context, method string, params any, result any) error {
	if c.closed.Load() {
		return io.ErrClosedPipe
	}
	idNum := c.nextID.Add(1)
	idKey := strconv.FormatInt(idNum, 10)
	idRaw := json.RawMessage(idKey)

	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		rawParams = b
	}
	env := rpcEnvelope{JSONRPC: "2.0", ID: idRaw, Method: method, Params: rawParams}
	body, err := json.Marshal(env)
	if err != nil {
		return err
	}

	pend := &rpcPending{ch: make(chan rpcEnvelope, 1)}
	c.pendingMu.Lock()
	c.pending[idKey] = pend
	c.pendingMu.Unlock()

	if err := c.writeFramed(body); err != nil {
		c.pendingMu.Lock()
		delete(c.pending, idKey)
		c.pendingMu.Unlock()
		return err
	}

	select {
	case resp, ok := <-pend.ch:
		if !ok {
			return io.EOF
		}
		if resp.Error != nil {
			return resp.Error
		}
		if result != nil && len(resp.Result) > 0 && string(resp.Result) != "null" {
			return json.Unmarshal(resp.Result, result)
		}
		return nil
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, idKey)
		c.pendingMu.Unlock()
		_ = c.Notify("$/cancelRequest", map[string]any{"id": idNum})
		return ctx.Err()
	case <-c.doneCh:
		return io.EOF
	}
}

func (c *RPCConn) readMessage() ([]byte, error) {
	contentLen := -1
	for {
		line, err := c.r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if contentLen >= 0 {
				break
			}
			continue
		}
		if colon := strings.IndexByte(trimmed, ':'); colon > 0 {
			k := strings.ToLower(strings.TrimSpace(trimmed[:colon]))
			v := strings.TrimSpace(trimmed[colon+1:])
			if k == "content-length" {
				if n, nerr := strconv.Atoi(v); nerr == nil && n >= 0 {
					contentLen = n
				}
			}
		}
	}
	if contentLen <= 0 || contentLen > 64*1024*1024 {
		return nil, fmt.Errorf("invalid lsp content-length: %d", contentLen)
	}
	buf := make([]byte, contentLen)
	if _, err := io.ReadFull(c.r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func (c *RPCConn) readLoop() {
	defer func() {
		_ = c.Close()
		close(c.doneCh)
	}()
	for {
		raw, err := c.readMessage()
		if err != nil {
			return
		}
		var env rpcEnvelope
		if uerr := json.Unmarshal(raw, &env); uerr != nil {
			continue
		}
		// Response to a client Call
		if env.Method == "" && len(env.ID) > 0 {
			idKey := normalizeRPCID(env.ID)
			c.pendingMu.Lock()
			pend := c.pending[idKey]
			delete(c.pending, idKey)
			c.pendingMu.Unlock()
			if pend != nil {
				pend.ch <- env
			}
			continue
		}
		// Server-to-client Request (has both Method and ID)
		if env.Method != "" && len(env.ID) > 0 {
			go c.handleServerRequest(env)
			continue
		}
		// Server Notification (Method without ID)
		if env.Method != "" {
			c.handlerMu.RLock()
			fn := c.onNotify
			c.handlerMu.RUnlock()
			if fn != nil {
				fn(env.Method, env.Params)
			}
		}
	}
}

func (c *RPCConn) handleServerRequest(env rpcEnvelope) {
	c.handlerMu.RLock()
	fn := c.onRequest
	c.handlerMu.RUnlock()

	var res any
	var err error
	if fn != nil {
		res, err = fn(env.Method, env.Params)
	} else {
		// Default safe acknowledgements for standard LSP server queries
		switch env.Method {
		case "workspace/configuration":
			res = []any{}
		default:
			res = nil
		}
	}

	reply := rpcEnvelope{JSONRPC: "2.0", ID: env.ID}
	if err != nil {
		reply.Error = &rpcError{Code: -32603, Message: err.Error()}
	} else {
		b, merr := json.Marshal(res)
		if merr != nil {
			reply.Result = json.RawMessage("null")
		} else {
			reply.Result = b
		}
	}
	if body, merr := json.Marshal(reply); merr == nil {
		_ = c.writeFramed(body)
	}
}

func (c *RPCConn) failAllPending(err error) {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	for k, p := range c.pending {
		select {
		case p.ch <- rpcEnvelope{Error: &rpcError{Code: -32000, Message: errors.Join(err).Error()}}:
		default:
		}
		delete(c.pending, k)
	}
}

func normalizeRPCID(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	return strings.Trim(s, `"`)
}
