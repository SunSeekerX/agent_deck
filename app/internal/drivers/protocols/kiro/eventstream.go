package kiro

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
)

const (
	// EventStreamMinFrameBytes 为单个 AWS EventStream 帧最小长度（12 字节前导 + 4 字节尾 CRC）。
	EventStreamMinFrameBytes = 16
	// EventStreamMaxFrameBytes 限制单帧最大 16 MiB，防止畸形流触发异常内存分配。
	EventStreamMaxFrameBytes = 16 << 20
	// EventStreamContentType 为 AWS EventStream 标准 MIME 类型。
	EventStreamContentType = "application/vnd.amazon.eventstream"
)

var (
	// ErrPreludeCRCMismatch 表示 AWS EventStream 12 字节前导区 CRC32 校验失败。
	ErrPreludeCRCMismatch = errors.New("aws eventstream prelude crc32 mismatch")
	// ErrMessageCRCMismatch 表示 AWS EventStream 整帧尾部 CRC32 校验失败。
	ErrMessageCRCMismatch = errors.New("aws eventstream message crc32 mismatch")
	// ErrInvalidFrameLength 表示 AWS EventStream 帧长度或头部长度字段非法。
	ErrInvalidFrameLength = errors.New("aws eventstream invalid frame length")
)

// EventStreamHeaderType 定义 AWS EventStream 二进制头的 10 种官方值类型编码。
type EventStreamHeaderType uint8

const (
	HeaderTypeBoolTrue  EventStreamHeaderType = 0
	HeaderTypeBoolFalse EventStreamHeaderType = 1
	HeaderTypeByte      EventStreamHeaderType = 2
	HeaderTypeShort     EventStreamHeaderType = 3
	HeaderTypeInt32     EventStreamHeaderType = 4
	HeaderTypeInt64     EventStreamHeaderType = 5
	HeaderTypeBytes     EventStreamHeaderType = 6
	HeaderTypeString    EventStreamHeaderType = 7
	HeaderTypeTimestamp EventStreamHeaderType = 8
	HeaderTypeUUID      EventStreamHeaderType = 9
)

// EventStreamHeader 表示单条 AWS EventStream 二进制消息头。
type EventStreamHeader struct {
	Name  string
	Type  EventStreamHeaderType
	Value any
}

// StringHeader 构造字符串类型 EventStream 头（如 :message-type / :event-type / :content-type）。
func StringHeader(name, value string) EventStreamHeader {
	return EventStreamHeader{Name: name, Type: HeaderTypeString, Value: value}
}

// EventStreamFrame 表示解码或待编码的单帧 AWS EventStream 二进制消息。
type EventStreamFrame struct {
	Headers []EventStreamHeader
	Payload []byte
}

// Header 查找指定名称的字符串头值。
func (f *EventStreamFrame) Header(name string) (string, bool) {
	if f == nil {
		return "", false
	}
	for _, h := range f.Headers {
		if h.Name == name {
			if s, ok := h.Value.(string); ok {
				return s, true
			}
			return fmt.Sprint(h.Value), true
		}
	}
	return "", false
}

// MessageType 返回 :message-type 头（常见值 event / exception / error）。
func (f *EventStreamFrame) MessageType() string {
	v, _ := f.Header(":message-type")
	return v
}

// EventType 返回 :event-type 头（如 assistantResponseEvent / toolUseEvent / meteringEvent）。
func (f *EventStreamFrame) EventType() string {
	v, _ := f.Header(":event-type")
	return v
}

// ContentType 返回 :content-type 头（通常为 application/json）。
func (f *EventStreamFrame) ContentType() string {
	v, _ := f.Header(":content-type")
	return v
}

// ExceptionType 返回 :exception-type 或 :error-code 头。
func (f *EventStreamFrame) ExceptionType() string {
	if v, ok := f.Header(":exception-type"); ok && v != "" {
		return v
	}
	v, _ := f.Header(":error-code")
	return v
}

// ErrorMessage 返回 :error-message 头（若缺省则回退至去空白后的 Payload 文本）。
func (f *EventStreamFrame) ErrorMessage() string {
	if v, ok := f.Header(":error-message"); ok && v != "" {
		return v
	}
	if f == nil {
		return ""
	}
	return string(bytes.TrimSpace(f.Payload))
}

// EncodeEventStreamFrame 按 AWS EventStream 官方二进制协议编码单帧（含 Prelude CRC32 与整帧 CRC32）。
func EncodeEventStreamFrame(frame EventStreamFrame) ([]byte, error) {
	var hdrBuf bytes.Buffer
	for _, h := range frame.Headers {
		if len(h.Name) == 0 || len(h.Name) > 255 {
			return nil, fmt.Errorf("invalid eventstream header name length %d", len(h.Name))
		}
		hdrBuf.WriteByte(byte(len(h.Name)))
		hdrBuf.WriteString(h.Name)
		hdrBuf.WriteByte(byte(h.Type))

		switch h.Type {
		case HeaderTypeBoolTrue, HeaderTypeBoolFalse:
			// 无附加值字节
		case HeaderTypeByte:
			var v int8
			switch tv := h.Value.(type) {
			case int8:
				v = tv
			case byte:
				v = int8(tv)
			case int:
				v = int8(tv)
			default:
				return nil, fmt.Errorf("header %q expects byte value", h.Name)
			}
			hdrBuf.WriteByte(byte(v))
		case HeaderTypeShort:
			var v int16
			switch tv := h.Value.(type) {
			case int16:
				v = tv
			case int:
				v = int16(tv)
			default:
				return nil, fmt.Errorf("header %q expects int16 value", h.Name)
			}
			var tmp [2]byte
			binary.BigEndian.PutUint16(tmp[:], uint16(v))
			hdrBuf.Write(tmp[:])
		case HeaderTypeInt32:
			var v int32
			switch tv := h.Value.(type) {
			case int32:
				v = tv
			case int:
				v = int32(tv)
			default:
				return nil, fmt.Errorf("header %q expects int32 value", h.Name)
			}
			var tmp [4]byte
			binary.BigEndian.PutUint32(tmp[:], uint32(v))
			hdrBuf.Write(tmp[:])
		case HeaderTypeInt64, HeaderTypeTimestamp:
			var v int64
			switch tv := h.Value.(type) {
			case int64:
				v = tv
			case int:
				v = int64(tv)
			default:
				return nil, fmt.Errorf("header %q expects int64 value", h.Name)
			}
			var tmp [8]byte
			binary.BigEndian.PutUint64(tmp[:], uint64(v))
			hdrBuf.Write(tmp[:])
		case HeaderTypeBytes:
			b, ok := h.Value.([]byte)
			if !ok {
				return nil, fmt.Errorf("header %q expects []byte value", h.Name)
			}
			if len(b) > 65535 {
				return nil, fmt.Errorf("header %q byte payload exceeds 65535 bytes", h.Name)
			}
			var lenTmp [2]byte
			binary.BigEndian.PutUint16(lenTmp[:], uint16(len(b)))
			hdrBuf.Write(lenTmp[:])
			hdrBuf.Write(b)
		case HeaderTypeString:
			s, ok := h.Value.(string)
			if !ok {
				return nil, fmt.Errorf("header %q expects string value", h.Name)
			}
			if len(s) > 65535 {
				return nil, fmt.Errorf("header %q string payload exceeds 65535 bytes", h.Name)
			}
			var lenTmp [2]byte
			binary.BigEndian.PutUint16(lenTmp[:], uint16(len(s)))
			hdrBuf.Write(lenTmp[:])
			hdrBuf.WriteString(s)
		case HeaderTypeUUID:
			var u [16]byte
			switch tv := h.Value.(type) {
			case [16]byte:
				u = tv
			case []byte:
				if len(tv) != 16 {
					return nil, fmt.Errorf("header %q uuid must be 16 bytes", h.Name)
				}
				copy(u[:], tv)
			default:
				return nil, fmt.Errorf("header %q expects [16]byte uuid", h.Name)
			}
			hdrBuf.Write(u[:])
		default:
			return nil, fmt.Errorf("unsupported eventstream header type %d", h.Type)
		}
	}

	headersBytes := hdrBuf.Bytes()
	totalLen := uint64(EventStreamMinFrameBytes) + uint64(len(headersBytes)) + uint64(len(frame.Payload))
	if totalLen > EventStreamMaxFrameBytes {
		return nil, fmt.Errorf("%w: total length %d exceeds limit", ErrInvalidFrameLength, totalLen)
	}

	buf := make([]byte, totalLen)
	binary.BigEndian.PutUint32(buf[0:4], uint32(totalLen))
	binary.BigEndian.PutUint32(buf[4:8], uint32(len(headersBytes)))
	preludeCRC := crc32.ChecksumIEEE(buf[0:8])
	binary.BigEndian.PutUint32(buf[8:12], preludeCRC)

	pos := 12
	copy(buf[pos:pos+len(headersBytes)], headersBytes)
	pos += len(headersBytes)
	copy(buf[pos:pos+len(frame.Payload)], frame.Payload)
	pos += len(frame.Payload)

	msgCRC := crc32.ChecksumIEEE(buf[0:pos])
	binary.BigEndian.PutUint32(buf[pos:pos+4], msgCRC)
	return buf, nil
}

// DecodeEventStreamFrame 从字节流读取并严格校验单帧 AWS EventStream 二进制消息。
func DecodeEventStreamFrame(r io.Reader) (*EventStreamFrame, error) {
	var prelude [12]byte
	if _, err := io.ReadFull(r, prelude[:]); err != nil {
		return nil, err
	}

	totalLen := binary.BigEndian.Uint32(prelude[0:4])
	headersLen := binary.BigEndian.Uint32(prelude[4:8])
	gotPreludeCRC := binary.BigEndian.Uint32(prelude[8:12])
	wantPreludeCRC := crc32.ChecksumIEEE(prelude[0:8])
	if gotPreludeCRC != wantPreludeCRC {
		return nil, fmt.Errorf("%w: got 0x%08x want 0x%08x", ErrPreludeCRCMismatch, gotPreludeCRC, wantPreludeCRC)
	}

	if totalLen < EventStreamMinFrameBytes || totalLen > EventStreamMaxFrameBytes {
		return nil, fmt.Errorf("%w: total length %d", ErrInvalidFrameLength, totalLen)
	}
	if headersLen > totalLen-EventStreamMinFrameBytes {
		return nil, fmt.Errorf("%w: headers length %d exceeds frame capacity %d", ErrInvalidFrameLength, headersLen, totalLen-EventStreamMinFrameBytes)
	}

	frameBuf := make([]byte, totalLen)
	copy(frameBuf[0:12], prelude[:])
	if _, err := io.ReadFull(r, frameBuf[12:]); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}

	crcOffset := totalLen - 4
	gotMsgCRC := binary.BigEndian.Uint32(frameBuf[crcOffset:])
	wantMsgCRC := crc32.ChecksumIEEE(frameBuf[0:crcOffset])
	if gotMsgCRC != wantMsgCRC {
		return nil, fmt.Errorf("%w: got 0x%08x want 0x%08x", ErrMessageCRCMismatch, gotMsgCRC, wantMsgCRC)
	}

	headers, err := decodeEventStreamHeaders(frameBuf[12 : 12+headersLen])
	if err != nil {
		return nil, err
	}

	payloadStart := 12 + headersLen
	payloadLen := crcOffset - payloadStart
	var payload []byte
	if payloadLen > 0 {
		payload = make([]byte, payloadLen)
		copy(payload, frameBuf[payloadStart:crcOffset])
	}

	return &EventStreamFrame{
		Headers: headers,
		Payload: payload,
	}, nil
}

// DecodeEventStreamAll 解码完整二进制缓冲区内的全部 AWS EventStream 帧。
func DecodeEventStreamAll(data []byte) ([]*EventStreamFrame, error) {
	r := bytes.NewReader(data)
	frames := make([]*EventStreamFrame, 0, 8)
	for {
		f, err := DecodeEventStreamFrame(r)
		if errors.Is(err, io.EOF) {
			return frames, nil
		}
		if err != nil {
			return frames, err
		}
		frames = append(frames, f)
	}
}

func decodeEventStreamHeaders(buf []byte) ([]EventStreamHeader, error) {
	var headers []EventStreamHeader
	pos := 0
	for pos < len(buf) {
		nameLen := int(buf[pos])
		pos++
		if nameLen == 0 || pos+nameLen+1 > len(buf) {
			return nil, fmt.Errorf("%w: truncated header name", ErrInvalidFrameLength)
		}
		name := string(buf[pos : pos+nameLen])
		pos += nameLen
		hType := EventStreamHeaderType(buf[pos])
		pos++

		var val any
		switch hType {
		case HeaderTypeBoolTrue:
			val = true
		case HeaderTypeBoolFalse:
			val = false
		case HeaderTypeByte:
			if pos+1 > len(buf) {
				return nil, fmt.Errorf("%w: truncated byte header %q", ErrInvalidFrameLength, name)
			}
			val = int8(buf[pos])
			pos++
		case HeaderTypeShort:
			if pos+2 > len(buf) {
				return nil, fmt.Errorf("%w: truncated short header %q", ErrInvalidFrameLength, name)
			}
			val = int16(binary.BigEndian.Uint16(buf[pos : pos+2]))
			pos += 2
		case HeaderTypeInt32:
			if pos+4 > len(buf) {
				return nil, fmt.Errorf("%w: truncated int32 header %q", ErrInvalidFrameLength, name)
			}
			val = int32(binary.BigEndian.Uint32(buf[pos : pos+4]))
			pos += 4
		case HeaderTypeInt64, HeaderTypeTimestamp:
			if pos+8 > len(buf) {
				return nil, fmt.Errorf("%w: truncated int64 header %q", ErrInvalidFrameLength, name)
			}
			val = int64(binary.BigEndian.Uint64(buf[pos : pos+8]))
			pos += 8
		case HeaderTypeBytes:
			if pos+2 > len(buf) {
				return nil, fmt.Errorf("%w: truncated bytes header length %q", ErrInvalidFrameLength, name)
			}
			n := int(binary.BigEndian.Uint16(buf[pos : pos+2]))
			pos += 2
			if pos+n > len(buf) {
				return nil, fmt.Errorf("%w: truncated bytes header payload %q", ErrInvalidFrameLength, name)
			}
			cp := make([]byte, n)
			copy(cp, buf[pos:pos+n])
			val = cp
			pos += n
		case HeaderTypeString:
			if pos+2 > len(buf) {
				return nil, fmt.Errorf("%w: truncated string header length %q", ErrInvalidFrameLength, name)
			}
			n := int(binary.BigEndian.Uint16(buf[pos : pos+2]))
			pos += 2
			if pos+n > len(buf) {
				return nil, fmt.Errorf("%w: truncated string header payload %q", ErrInvalidFrameLength, name)
			}
			val = string(buf[pos : pos+n])
			pos += n
		case HeaderTypeUUID:
			if pos+16 > len(buf) {
				return nil, fmt.Errorf("%w: truncated uuid header %q", ErrInvalidFrameLength, name)
			}
			var u [16]byte
			copy(u[:], buf[pos:pos+16])
			val = u
			pos += 16
		default:
			return nil, fmt.Errorf("unsupported eventstream header type %d for %q", hType, name)
		}

		headers = append(headers, EventStreamHeader{
			Name:  name,
			Type:  hType,
			Value: val,
		})
	}
	return headers, nil
}
