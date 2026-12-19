package agentrpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
)

const (
	// maxRPCLineBytes caps a single NDJSON line at 32 MiB to prevent unbounded allocation
	// while avoiding bufio.Scanner's 64 KiB token limit on large tool diffs/responses.
	maxRPCLineBytes = 32 << 20
	rpcReadBufSize  = 64 << 10
)

var (
	// ErrConnClosed is returned when calling into a closed JSON-RPC connection.
	ErrConnClosed = errors.New("agentrpc: json-rpc connection closed")
	// ErrLineTooLong is returned when a single NDJSON frame exceeds maxRPCLineBytes.
	ErrLineTooLong = errors.New("agentrpc: json-rpc line exceeds 32 MiB limit")
)

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *rpcError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("json-rpc error %d: %s", e.Code, e.Message)
}

type rpcFrame struct {
	JSONRPC string           `json:"jsonrpc,omitempty"`
	ID      *json.RawMessage `json:"id,omitempty"`
	Method  string           `json:"method,omitempty"`
	Params  json.RawMessage  `json:"params,omitempty"`
	Result  json.RawMessage  `json:"result,omitempty"`
	Error   *rpcError        `json:"error,omitempty"`
}

type rpcNotificationHandler func(method string, params json.RawMessage)
type rpcRequestHandler func(ctx context.Context, id json.RawMessage, method string, params json.RawMessage) (any, error)

// rpcConn is a pure-Go bidirectional NDJSON JSON-RPC 2.0 connection over stdio pipes.
// It accepts incoming frames both with and without `"jsonrpc":"2.0"` so it drives both
// Antigravity ACP and Codex App Server uniformly.
type rpcConn struct {
	r              io.ReadCloser
	w              io.WriteCloser
	includeVersion bool
	onNotify       rpcNotificationHandler
	onRequest      rpcRequestHandler
	onDisconnect   func(err error)

	nextID  atomic.Int64
	writeMu sync.Mutex

	mu      sync.Mutex
	pending map[int64]chan rpcFrame
	closed  bool
	readErr error

	reqCtx    context.Context
	reqCancel context.CancelFunc
	done      chan struct{}
	closeOnce sync.Once
	reqWG     sync.WaitGroup
}

func newRPCConn(
	r io.ReadCloser,
	w io.WriteCloser,
	includeVersion bool,
	onNotify rpcNotificationHandler,
	onRequest rpcRequestHandler,
	onDisconnect func(err error),
) *rpcConn {
	reqCtx, reqCancel := context.WithCancel(context.Background())
	c := &rpcConn{
		r:              r,
		w:              w,
		includeVersion: includeVersion,
		onNotify:       onNotify,
		onRequest:      onRequest,
		onDisconnect:   onDisconnect,
		pending:        make(map[int64]chan rpcFrame),
		reqCtx:         reqCtx,
		reqCancel:      reqCancel,
		done:           make(chan struct{}),
	}
	go c.readLoop()
	return c
}

// Call invokes a JSON-RPC method and decodes the result into out (if non-nil).
func (c *rpcConn) Call(ctx context.Context, method string, params, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	id := c.nextID.Add(1)
	ch := make(chan rpcFrame, 1)

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return fmt.Errorf("%s: %w", method, ErrConnClosed)
	}
	c.pending[id] = ch
	c.mu.Unlock()

	msg := make(map[string]any, 4)
	if c.includeVersion {
		msg["jsonrpc"] = "2.0"
	}
	msg["id"] = id
	msg["method"] = method
	if params != nil {
		msg["params"] = params
	}

	if err := c.writeJSON(msg); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return fmt.Errorf("%s: %w", method, err)
	}

	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return fmt.Errorf("%s: %w", method, ctx.Err())

	case frame, ok := <-ch:
		if !ok {
			if rerr := c.Err(); rerr != nil {
				return fmt.Errorf("%s: %w: %v", method, ErrConnClosed, rerr)
			}
			return fmt.Errorf("%s: %w", method, ErrConnClosed)
		}
		if frame.Error != nil {
			return fmt.Errorf("%s: %w", method, frame.Error)
		}
		if out != nil && len(frame.Result) > 0 && !bytes.Equal(bytes.TrimSpace(frame.Result), []byte("null")) {
			if err := json.Unmarshal(frame.Result, out); err != nil {
				return fmt.Errorf("%s: decode result: %w", method, err)
			}
		}
		return nil
	}
}

// Notify sends a fire-and-forget JSON-RPC notification (no id).
func (c *rpcConn) Notify(method string, params any) error {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return fmt.Errorf("%s: %w", method, ErrConnClosed)
	}
	msg := make(map[string]any, 3)
	if c.includeVersion {
		msg["jsonrpc"] = "2.0"
	}
	msg["method"] = method
	if params != nil {
		msg["params"] = params
	}
	if err := c.writeJSON(msg); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	return nil
}

// Done returns a channel closed when the reader loop terminates.
func (c *rpcConn) Done() <-chan struct{} { return c.done }

// Err returns the non-EOF error that ended the reader loop, if any.
func (c *rpcConn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.readErr
}

// CloseWrite closes the outbound stream to signal graceful EOF to the peer.
func (c *rpcConn) CloseWrite() error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.w == nil {
		return nil
	}
	return c.w.Close()
}

// Close cancels in-flight handlers and closes both underlying streams.
func (c *rpcConn) Close() error {
	var firstErr error
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()

		c.reqCancel()
		c.writeMu.Lock()
		if c.w != nil {
			if err := c.w.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		c.writeMu.Unlock()
		if c.r != nil {
			if err := c.r.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	})
	<-c.done
	c.reqWG.Wait()
	return firstErr
}

func (c *rpcConn) writeJSON(v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode json-rpc frame: %w", err)
	}
	payload = append(payload, '\n')

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.w == nil {
		return ErrConnClosed
	}
	_, err = c.w.Write(payload)
	return err
}

func (c *rpcConn) readLoop() {
	var loopErr error
	defer func() {
		c.reqCancel()
		c.mu.Lock()
		wasClosed := c.closed
		c.closed = true
		pending := c.pending
		c.pending = nil
		onDisconnect := c.onDisconnect
		c.mu.Unlock()
		if !wasClosed && onDisconnect != nil {
			onDisconnect(loopErr)
		}
		for _, ch := range pending {
			close(ch)
		}
		close(c.done)
	}()

	br := bufio.NewReaderSize(c.r, rpcReadBufSize)
	for {
		line, err := readLineLimited(br, maxRPCLineBytes)
		if err != nil {
			loopErr = err
			if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
				c.mu.Lock()
				c.readErr = err
				c.mu.Unlock()
			}
			return
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			continue
		}

		var frame rpcFrame
		if err := json.Unmarshal(trimmed, &frame); err != nil {
			continue
		}

		hasID := frame.ID != nil && len(bytes.TrimSpace(*frame.ID)) > 0 && !bytes.Equal(bytes.TrimSpace(*frame.ID), []byte("null"))
		switch {
		case hasID && frame.Method != "":
			rawID := append(json.RawMessage(nil), *frame.ID...)
			rawParams := append(json.RawMessage(nil), frame.Params...)
			method := frame.Method
			c.reqWG.Add(1)
			go func() {
				defer c.reqWG.Done()
				c.dispatchServerRequest(rawID, method, rawParams)
			}()

		case hasID:
			c.deliverResponse(frame)

		case frame.Method != "":
			if c.onNotify != nil {
				c.onNotify(frame.Method, frame.Params)
			}
		}
	}
}

func (c *rpcConn) deliverResponse(frame rpcFrame) {
	id, ok := parsePendingID(*frame.ID)
	if !ok {
		return
	}
	c.mu.Lock()
	ch, exists := c.pending[id]
	if exists {
		delete(c.pending, id)
	}
	c.mu.Unlock()
	if exists {
		ch <- frame
	}
}

func (c *rpcConn) dispatchServerRequest(id json.RawMessage, method string, params json.RawMessage) {
	var (
		res any
		err error
	)
	if c.onRequest == nil {
		err = &rpcError{Code: -32601, Message: fmt.Sprintf("method not found: %s", method)}
	} else {
		res, err = c.onRequest(c.reqCtx, id, method, params)
	}

	reply := make(map[string]any, 3)
	if c.includeVersion {
		reply["jsonrpc"] = "2.0"
	}
	reply["id"] = id
	if err != nil {
		var rerr *rpcError
		if errors.As(err, &rerr) {
			reply["error"] = rerr
		} else {
			reply["error"] = &rpcError{Code: -32000, Message: err.Error()}
		}
	} else {
		reply["result"] = res
	}
	_ = c.writeJSON(reply)
}

func parsePendingID(raw json.RawMessage) (int64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, false
	}
	var num int64
	if err := json.Unmarshal(trimmed, &num); err == nil {
		return num, true
	}
	var str string
	if err := json.Unmarshal(trimmed, &str); err == nil {
		if parsed, perr := strconv.ParseInt(str, 10, 64); perr == nil {
			return parsed, true
		}
	}
	return 0, false
}

// readLineLimited reads one newline-delimited frame using bufio.Reader with a hard cap.
func readLineLimited(br *bufio.Reader, limit int) ([]byte, error) {
	var buf []byte
	for {
		frag, err := br.ReadSlice('\n')
		if len(buf)+len(frag) > limit {
			return nil, ErrLineTooLong
		}
		if err == nil {
			if len(buf) == 0 {
				out := make([]byte, len(frag))
				copy(out, frag)
				return trimCRLF(out), nil
			}
			buf = append(buf, frag...)
			return trimCRLF(buf), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			buf = append(buf, frag...)
			continue
		}
		if errors.Is(err, io.EOF) && (len(buf) > 0 || len(frag) > 0) {
			buf = append(buf, frag...)
			return trimCRLF(buf), nil
		}
		return nil, err
	}
}

func trimCRLF(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	return b
}

func formatDisconnectError(harness string, err error, proc *managedProc) string {
	detail := "unexpected EOF"
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
		detail = err.Error()
	}
	msg := fmt.Sprintf("%s subprocess exited unexpectedly (%s)", harness, detail)
	if proc != nil {
		if stderr := proc.stderrTail(); stderr != "" {
			msg += ": " + stderr
		}
	}
	return msg
}
