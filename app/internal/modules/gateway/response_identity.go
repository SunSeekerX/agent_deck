package gateway

import (
	"bytes"
	"encoding/json"
	"net/http"

	"agent_deck/internal/drivers/protocols/ir"
)

const identityProbeLimit = 64 * 1024

type responseIdentityWriter struct {
	http.ResponseWriter
	paths       [][]string
	stream      bool
	buffer      []byte
	discardLine bool
	id          string
}

func newResponseIdentityWriter(w http.ResponseWriter, proto ir.ProtocolID, stream bool) *responseIdentityWriter {
	r := &responseIdentityWriter{ResponseWriter: w, stream: stream}
	if codec, ok := ir.DefaultRegistry.Get(proto); ok {
		if identity, ok := codec.(ir.ResponseIdentityCodec); ok {
			r.paths = identity.ResponseIdentityPaths()
		}
	}
	return r
}

func (w *responseIdentityWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if len(w.paths) == 0 || w.id != "" {
		return n, err
	}
	data := p[:n]
	if !w.stream {
		if len(w.buffer) < identityProbeLimit {
			w.buffer = append(w.buffer, data[:min(len(data), identityProbeLimit-len(w.buffer))]...)
			w.inspect(w.buffer)
		}
		return n, err
	}
	for len(data) > 0 && w.id == "" {
		end := bytes.IndexByte(data, '\n')
		part := data
		if end >= 0 {
			part = data[:end]
		}
		if !w.discardLine {
			if len(w.buffer)+len(part) > identityProbeLimit {
				w.discardLine = true
				w.buffer = nil
			} else {
				w.buffer = append(w.buffer, part...)
			}
		}
		if end < 0 {
			break
		}
		if !w.discardLine {
			line := bytes.TrimSpace(w.buffer)
			if bytes.HasPrefix(line, []byte("data:")) {
				w.inspect(bytes.TrimSpace(line[5:]))
			}
		}
		w.buffer = nil
		w.discardLine = false
		data = data[end+1:]
	}
	return n, err
}

func (w *responseIdentityWriter) inspect(raw []byte) {
	for _, path := range w.paths {
		dec := json.NewDecoder(bytes.NewReader(raw))
		if id := readIdentityPath(dec, path, 0); id != "" {
			w.id = id
			w.buffer = nil
			return
		}
	}
}

func readIdentityPath(dec *json.Decoder, path []string, depth int) string {
	if len(path) == 0 || depth > 8 {
		return ""
	}
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return ""
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return ""
		}
		if key == path[0] {
			if len(path) > 1 {
				return readIdentityPath(dec, path[1:], depth+1)
			}
			var id string
			if dec.Decode(&id) == nil && len(id) <= 512 {
				return id
			}
			return ""
		}
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			return ""
		}
	}
	return ""
}

func (w *responseIdentityWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *responseIdentityWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
