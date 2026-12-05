package termemu

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// Zmodem 协议核心控制与帧类型常量（兼容标准 lrzsz rz/sz）
const (
	ZPAD   byte = 0x2a // '*' 帧起始填充字节
	ZDLE   byte = 0x18 // Ctrl-X Zmodem 转义控制字节
	ZDLEE  byte = 0x58 // 转义后的 ZDLE (ZDLE ^ 0x40)
	ZBIN   byte = 'A'  // 二进制帧（CRC-16）
	ZHEX   byte = 'B'  // 十六进制 ASCII 帧（CRC-16）
	ZBIN32 byte = 'C'  // 二进制帧（CRC-32）

	ZRQINIT    byte = 0  // 请求接收初始化（远端 sz 发起）
	ZRINIT     byte = 1  // 接收方就绪（远端 rz 发起或本地回复 sz）
	ZSINIT     byte = 2  // 发送方附加初始化序列
	ZACK       byte = 3  // 应答帧
	ZFILE      byte = 4  // 文件元信息帧
	ZSKIP      byte = 5  // 跳过当前文件
	ZNAK       byte = 6  // 校验错误请求重发
	ZABORT     byte = 7  // 中止批传输
	ZFIN       byte = 8  // 结束会话
	ZRPOS      byte = 9  // 指定续传/接收偏移量
	ZDATA      byte = 10 // 后续紧跟数据子包
	ZEOF       byte = 11 // 当前文件结束
	ZFERR      byte = 12 // 文件读写致命错误
	ZCRC       byte = 13 // 文件 CRC 查询/应答
	ZCHALLENGE byte = 14 // 接收方挑战
	ZCOMPL     byte = 15 // 命令完成
	ZCAN       byte = 16 // 对端发送 5xCAN 取消
	ZFREECNT   byte = 17 // 查询剩余磁盘空间
	ZCOMMAND   byte = 18 // 远端命令帧

	ZCRCE byte = 'h' // 数据子包结束，CRC 紧随，本帧结束，后续为新帧头
	ZCRCG byte = 'i' // 数据子包结束，CRC 紧随，无须 ACK 连续发送下一子包
	ZCRCQ byte = 'j' // 数据子包结束，CRC 紧随，期待 ZACK 后继续子包
	ZCRCW byte = 'k' // 数据子包结束，CRC 紧随，期待 ZACK 且本帧结束
	ZRUB0 byte = 'l' // 转义表示 0x7f
	ZRUB1 byte = 'm' // 转义表示 0xff

	// ZRINIT 能力位（存放在 Header[3] / ZF0）
	CANFDX  byte = 0x01 // 支持全双工
	CANOVIO byte = 0x02 // 支持磁盘 I/O 期间并发接收
	CANBRK  byte = 0x04 // 支持发送 Break
	CANCRY  byte = 0x08 // 支持加密
	CANLZW  byte = 16   // 支持压缩
	CANFC32 byte = 0x20 // 支持 32 位 CRC
	ESCCTL  byte = 0x40 // 要求转义控制字符
	ESC8    byte = 0x80 // 要求转义第 8 位

	zmXON  byte = 0x11
	zmXOFF byte = 0x13
	zmDLE  byte = 0x10
	zmCR   byte = 0x0d
	zmLF   byte = 0x0a
	zmBS   byte = 0x08
)

const (
	zmodemMaxSubpacketSize = 4096
	zmodemMaxDataBufSize   = 64 * 1024
)

var (
	// ErrZmodemCancelled 表示本端或对端主动取消了 Zmodem 文件传输
	ErrZmodemCancelled = errors.New("zmodem transfer cancelled")
	// ErrZmodemSkipped 表示文件被跳过未传输
	ErrZmodemSkipped = errors.New("zmodem file skipped")
	// ErrZmodemBadCRC 表示 Zmodem 帧或数据子包校验失败
	ErrZmodemBadCRC = errors.New("zmodem CRC mismatch")
	// ErrZmodemMalformed 表示非法或不完整的 Zmodem 转义序列
	ErrZmodemMalformed = errors.New("zmodem malformed escape sequence")
)

var (
	zmTriggerSZ = []byte{ZPAD, ZPAD, ZDLE, ZHEX, '0', '0'}
	zmTriggerRZ = []byte{ZPAD, ZPAD, ZDLE, ZHEX, '0', '1'}
)

// ZmodemCancelSequence 返回标准 5xCAN + 5xBS 取消字节序列副本
func ZmodemCancelSequence() []byte {
	return []byte{
		ZDLE, ZDLE, ZDLE, ZDLE, ZDLE,
		zmBS, zmBS, zmBS, zmBS, zmBS,
	}
}

// ZmodemCallbacks 定义 Zmodem 文件收发交互与状态通知回调
type ZmodemCallbacks struct {
	OnDownloadStart func(fileName string, size int64) (savePath string, ok bool)
	OnUploadRequest func() (localPaths []string, ok bool)
	OnProgress      func(dir string, fileName string, done, total int64)
	OnComplete      func(dir string, fileName string, savePath string, err error)
}

func (cb ZmodemCallbacks) isZero() bool {
	return cb.OnDownloadStart == nil && cb.OnUploadRequest == nil && cb.OnProgress == nil && cb.OnComplete == nil
}

// ZmodemFrame 表示一条已解码或待编码的 Zmodem 控制帧头
type ZmodemFrame struct {
	Format byte
	Type   byte
	Header [4]byte
}

// Position 以小端序读取帧头中的 32 位文件偏移量（ZP0..ZP3）
func (f ZmodemFrame) Position() uint32 {
	return binary.LittleEndian.Uint32(f.Header[:])
}

// SetPosition 以小端序写入帧头中的 32 位文件偏移量（ZP0..ZP3）
func (f *ZmodemFrame) SetPosition(pos uint32) {
	binary.LittleEndian.PutUint32(f.Header[:], pos)
}

// ZmodemCRC16 计算标准 CCITT-XMODEM CRC-16（多项式 0x1021，初值 0x0000，大端输出）
func ZmodemCRC16(data []byte) uint16 {
	var crc uint16
	for _, b := range data {
		crc = zmodemCRC16Update(crc, b)
	}
	return crc
}

func zmodemCRC16Update(crc uint16, b byte) uint16 {
	crc ^= uint16(b) << 8
	for i := 0; i < 8; i++ {
		if crc&0x8000 != 0 {
			crc = (crc << 1) ^ 0x1021
		} else {
			crc <<= 1
		}
	}
	return crc
}

// ZmodemCRC32 计算标准 IEEE CRC-32（Zmodem ZBIN32 小端输出）
func ZmodemCRC32(data []byte) uint32 {
	return crc32.ChecksumIEEE(data)
}

// ZDLEEncode 对二进制负载执行 Zmodem ZDLE 转义编码
func ZDLEEncode(data []byte) []byte {
	out := make([]byte, 0, len(data)+len(data)/16+8)
	var prev byte
	for _, b := range data {
		out = appendZDLEByte(out, b, prev)
		prev = b
	}
	return out
}

func appendZDLEByte(out []byte, b byte, prev byte) []byte {
	if needsZDLEEscape(b, prev) {
		return append(out, ZDLE, b^0x40)
	}
	return append(out, b)
}

func needsZDLEEscape(b byte, prev byte) bool {
	switch b {
	case ZDLE, zmDLE, zmXON, zmXOFF, zmDLE | 0x80, zmXON | 0x80, zmXOFF | 0x80:
		return true
	case zmCR, zmCR | 0x80:
		// 紧跟 '@' 后转义 CR 以规避 Telnet/SSH 吃序列
		return (prev & 0x7f) == '@'
	default:
		return false
	}
}

// ZDLEDecode 解码经 ZDLE 转义编码的字节流
func ZDLEDecode(data []byte) ([]byte, error) {
	out := make([]byte, 0, len(data))
	canRun := 0
	for i := 0; i < len(data); i++ {
		b := data[i]
		if b != ZDLE {
			canRun = 0
			if isIgnoredFlowByte(b) {
				continue
			}
			out = append(out, b)
			continue
		}
		canRun++
		if canRun >= 5 {
			return nil, ErrZmodemCancelled
		}
		if i+1 >= len(data) {
			return nil, ErrZmodemMalformed
		}
		i++
		next := data[i]
		if next == ZDLE {
			canRun++
			if canRun >= 5 {
				return nil, ErrZmodemCancelled
			}
			for canRun < 5 && i+1 < len(data) && data[i+1] == ZDLE {
				i++
				canRun++
			}
			if canRun >= 5 {
				return nil, ErrZmodemCancelled
			}
			return nil, ErrZmodemMalformed
		}
		canRun = 0
		decoded, ok := decodeZDLEEscaped(next)
		if !ok {
			return nil, ErrZmodemMalformed
		}
		out = append(out, decoded)
	}
	return out, nil
}

func isIgnoredFlowByte(b byte) bool {
	return b == zmXON || b == zmXOFF || b == (zmXON|0x80) || b == (zmXOFF|0x80)
}

func decodeZDLEEscaped(b byte) (byte, bool) {
	switch b {
	case ZRUB0:
		return 0x7f, true
	case ZRUB1:
		return 0xff, true
	default:
		if (b & 0x60) == 0x40 {
			return b ^ 0x40, true
		}
		return 0, false
	}
}

func isFrameEndByte(b byte) bool {
	return b == ZCRCE || b == ZCRCG || b == ZCRCQ || b == ZCRCW
}

// EncodeZmodemHeader 将 Zmodem 帧头编码为线上字节（支持 ZHEX / ZBIN / ZBIN32）
func EncodeZmodemHeader(frame ZmodemFrame) []byte {
	var raw [5]byte
	raw[0] = frame.Type
	copy(raw[1:], frame.Header[:])

	switch frame.Format {
	case ZBIN:
		crc := ZmodemCRC16(raw[:])
		var payload [7]byte
		copy(payload[:5], raw[:])
		binary.BigEndian.PutUint16(payload[5:], crc)
		out := make([]byte, 0, 20)
		out = append(out, ZPAD, ZDLE, ZBIN)
		var prev byte
		for _, b := range payload {
			out = appendZDLEByte(out, b, prev)
			prev = b
		}
		return out

	case ZBIN32:
		crc := ZmodemCRC32(raw[:])
		var payload [9]byte
		copy(payload[:5], raw[:])
		binary.LittleEndian.PutUint32(payload[5:], crc)
		out := make([]byte, 0, 24)
		out = append(out, ZPAD, ZDLE, ZBIN32)
		var prev byte
		for _, b := range payload {
			out = appendZDLEByte(out, b, prev)
			prev = b
		}
		return out

	default:
		// ZHEX 帧固定使用 CRC-16 与小写十六进制编码
		crc := ZmodemCRC16(raw[:])
		var payload [7]byte
		copy(payload[:5], raw[:])
		binary.BigEndian.PutUint16(payload[5:], crc)
		const hexDigits = "0123456789abcdef"
		out := make([]byte, 0, 22)
		out = append(out, ZPAD, ZPAD, ZDLE, ZHEX)
		for _, b := range payload {
			out = append(out, hexDigits[b>>4], hexDigits[b&0x0f])
		}
		out = append(out, zmCR, zmLF)
		if frame.Type != ZFIN && frame.Type != ZACK {
			out = append(out, zmXON)
		}
		return out
	}
}

// EncodeZmodemSubpacket 编码一条带帧尾标识与 CRC 校验的 Zmodem 数据子包
func EncodeZmodemSubpacket(data []byte, frameEnd byte, useCRC32 bool) []byte {
	out := make([]byte, 0, len(data)+len(data)/16+16)
	var prev byte
	for _, b := range data {
		out = appendZDLEByte(out, b, prev)
		prev = b
	}
	out = append(out, ZDLE, frameEnd)
	prev = frameEnd

	if useCRC32 {
		h := crc32.NewIEEE()
		_, _ = h.Write(data)
		_, _ = h.Write([]byte{frameEnd})
		var crcBytes [4]byte
		binary.LittleEndian.PutUint32(crcBytes[:], h.Sum32())
		for _, b := range crcBytes {
			out = appendZDLEByte(out, b, prev)
			prev = b
		}
	} else {
		crc := ZmodemCRC16(data)
		crc = zmodemCRC16Update(crc, frameEnd)
		var crcBytes [2]byte
		binary.BigEndian.PutUint16(crcBytes[:], crc)
		for _, b := range crcBytes {
			out = appendZDLEByte(out, b, prev)
			prev = b
		}
	}
	return out
}

type zmSessionState uint8

const (
	zmStateIdle zmSessionState = iota
	zmStateRecvWaitInit
	zmStateRecvWaitFile
	zmStateRecvWaitData
	zmStateSendWaitInit
	zmStateSendWaitRpos
	zmStateSendWaitAck
	zmStateSendWaitEOFInit
	zmStateSendWaitFin
)

type zmWireMode uint8

const (
	zmWireSeekPad zmWireMode = iota
	zmWireAfterPad
	zmWireAfterZDLE
	zmWireReadHex
	zmWireReadBin
	zmWireReadBin32
	zmWireSubpktLeadStrip
	zmWireSubpktData
	zmWireSubpktCRC
)

type zmSubpktKind uint8

const (
	zmSubpktNone zmSubpktKind = iota
	zmSubpktZFile
	zmSubpktZSInit
	zmSubpktZData
)

// ZmodemInterceptor 透明拦截终端入站字节流并驱动纯 Go Zmodem 收发状态机
type ZmodemInterceptor struct {
	mu        sync.Mutex
	active    atomic.Bool
	cb        ZmodemCallbacks
	writeBack func([]byte) error
	gen       uint64

	// 空闲态零分配检测与跨分块前缀缓存
	probeBuf      []byte
	probeVirtual  int
	trailingStars int
	absorbOO      int
	absorbBS      int

	// 会话状态机
	state zmSessionState
	dir   string // "download" | "upload"

	// 底层线协议帧/子包解析状态
	wireMode        zmWireMode
	canCount        int
	zdlePending     bool
	hexBuf          [14]byte
	hexLen          int
	binBuf          [9]byte
	binLen          int
	subpktKind      zmSubpktKind
	subpktCRC32     bool
	subpktData      []byte
	subpktFrameEnd  byte
	subpktCRCBuf    [4]byte
	subpktCRCLen    int
	subpktLeadCount int

	// 当前下载文件状态
	dlFile     *os.File
	dlName     string
	dlSavePath string
	dlSize     int64
	dlPos      int64

	// 当前上传文件队列与流式发送状态
	ulQueue       []string
	ulIdx         int
	ulFile        *os.File
	ulPath        string
	ulName        string
	ulSize        int64
	ulPos         int64
	ulUseCRC32    bool
	ulRemoteBufSz int
	ulSentInWin   int
}

// NewZmodemInterceptor 创建绑定回调的 Zmodem 协议拦截器
func NewZmodemInterceptor(cb ZmodemCallbacks) *ZmodemInterceptor {
	return &ZmodemInterceptor{cb: cb}
}

// SetCallbacks 动态更新 Zmodem 回调配置
func (z *ZmodemInterceptor) SetCallbacks(cb ZmodemCallbacks) {
	if z == nil {
		return
	}
	z.mu.Lock()
	z.cb = cb
	z.mu.Unlock()
}

// IsActive 返回当前是否正处于 Zmodem 接管传输会话中
func (z *ZmodemInterceptor) IsActive() bool {
	if z == nil {
		return false
	}
	return z.active.Load()
}

// Cancel 发送 5xCAN + 5xBS 取消当前 Zmodem 会话并恢复正常终端透传
func (z *ZmodemInterceptor) Cancel() {
	if z == nil {
		return
	}
	z.mu.Lock()
	wasActive := z.state != zmStateIdle
	dir := z.dir
	name := z.currentFileNameLocked()
	path := z.currentFilePathLocked()
	cb := z.cb
	wb := z.writeBack
	z.gen++
	z.resetLocked(false)
	z.mu.Unlock()

	if wb != nil && wasActive {
		_ = wb(ZmodemCancelSequence())
	}
	if wasActive && name != "" && cb.OnComplete != nil {
		cb.OnComplete(dir, name, path, ErrZmodemCancelled)
	}
}

// closeQuiet 在终端关闭时静默释放内部打开文件句柄，不再向底层流回写取消字节
func (z *ZmodemInterceptor) closeQuiet() {
	if z == nil {
		return
	}
	z.mu.Lock()
	z.gen++
	z.resetLocked(false)
	z.writeBack = nil
	z.mu.Unlock()
}

func (z *ZmodemInterceptor) currentFileNameLocked() string {
	if z.dir == "download" {
		return z.dlName
	}
	if z.dir == "upload" {
		return z.ulName
	}
	return ""
}

func (z *ZmodemInterceptor) currentFilePathLocked() string {
	if z.dir == "download" {
		return z.dlSavePath
	}
	if z.dir == "upload" {
		return z.ulPath
	}
	return ""
}

func (z *ZmodemInterceptor) closeFilesLocked() {
	if z.dlFile != nil {
		_ = z.dlFile.Close()
		z.dlFile = nil
	}
	if z.ulFile != nil {
		_ = z.ulFile.Close()
		z.ulFile = nil
	}
}

func (z *ZmodemInterceptor) resetLocked(keepAbsorb bool) {
	z.closeFilesLocked()
	z.state = zmStateIdle
	z.active.Store(false)
	z.dir = ""
	z.probeBuf = z.probeBuf[:0]
	z.probeVirtual = 0
	z.trailingStars = 0
	if !keepAbsorb {
		z.absorbOO = 0
		z.absorbBS = 0
	}
	z.wireMode = zmWireSeekPad
	z.canCount = 0
	z.zdlePending = false
	z.hexLen = 0
	z.binLen = 0
	z.subpktKind = zmSubpktNone
	z.subpktCRC32 = false
	z.subpktData = z.subpktData[:0]
	z.subpktFrameEnd = 0
	z.subpktCRCLen = 0
	z.subpktLeadCount = 0
	z.dlName = ""
	z.dlSavePath = ""
	z.dlSize = 0
	z.dlPos = 0
	z.ulQueue = nil
	z.ulIdx = 0
	z.ulPath = ""
	z.ulName = ""
	z.ulSize = 0
	z.ulPos = 0
	z.ulUseCRC32 = false
	z.ulRemoteBufSz = 0
	z.ulSentInWin = 0
}

// ProcessInbound 扫描并处理入站字节流；非 Zmodem 流量零分配直接透传，进入协议后接管流并驱动收发状态机
func (z *ZmodemInterceptor) ProcessInbound(chunk []byte, writeBack func([]byte) error) (passthrough []byte, active bool) {
	if z == nil || len(chunk) == 0 {
		return chunk, false
	}

	z.mu.Lock()
	if writeBack != nil {
		z.writeBack = writeBack
	}

	// 快速路径：空闲态无残留前缀且无 '*' 或 0x18 时零分配直接透传
	if z.state == zmStateIdle && len(z.probeBuf) == 0 && z.trailingStars == 0 && z.absorbOO == 0 && z.absorbBS == 0 {
		if bytes.IndexByte(chunk, ZPAD) < 0 && bytes.IndexByte(chunk, ZDLE) < 0 {
			z.mu.Unlock()
			return chunk, false
		}
	}

	// 空闲态吸收会话结束后的 "OO" 或取消后的 5xBS，防止残留杂字符污染屏幕
	if z.state == zmStateIdle && (z.absorbOO > 0 || z.absorbBS > 0) {
		skip := 0
		for skip < len(chunk) && z.absorbOO > 0 {
			b := chunk[skip]
			if b == 'O' {
				skip++
				z.absorbOO--
			} else if z.absorbOO == 2 && (b == zmCR || b == zmLF || b == zmXON) {
				skip++
			} else {
				z.absorbOO = 0
				break
			}
		}
		for skip < len(chunk) && z.absorbBS > 0 {
			if chunk[skip] == zmBS || chunk[skip] == ZDLE {
				skip++
				if chunk[skip-1] == zmBS {
					z.absorbBS--
				}
			} else {
				z.absorbBS = 0
				break
			}
		}
		chunk = chunk[skip:]
		if len(chunk) == 0 {
			z.mu.Unlock()
			return nil, false
		}
	}

	var out []byte
	work := chunk

	// 空闲态检测 Zmodem 触发签名（支持跨任意字节边界拆包）
	if z.state == zmStateIdle {
		pass, triggered, remainder, startDir := z.scanIdleTriggerLocked(work)
		if !triggered {
			z.mu.Unlock()
			return pass, false
		}
		if len(pass) > 0 {
			out = append(out, pass...)
		}
		z.enterActiveLocked(startDir)
		work = remainder
	}

	// 活跃态逐字节推进帧与子包状态机
	remaining := z.feedActiveLocked(work)
	if len(remaining) > 0 && z.state == zmStateIdle {
		// 会话在本块中途正常结束或取消，将剩余普通终端输出透传出去
		if z.absorbOO > 0 || z.absorbBS > 0 {
			skip := 0
			for skip < len(remaining) && z.absorbOO > 0 {
				b := remaining[skip]
				if b == 'O' {
					skip++
					z.absorbOO--
				} else if z.absorbOO == 2 && (b == zmCR || b == zmLF || b == zmXON) {
					skip++
				} else {
					z.absorbOO = 0
					break
				}
			}
			for skip < len(remaining) && z.absorbBS > 0 {
				if remaining[skip] == zmBS || remaining[skip] == ZDLE {
					skip++
					if remaining[skip-1] == zmBS {
						z.absorbBS--
					}
				} else {
					z.absorbBS = 0
					break
				}
			}
			remaining = remaining[skip:]
		}
		if len(remaining) > 0 {
			out = append(out, remaining...)
		}
	}

	isAct := z.state != zmStateIdle
	z.mu.Unlock()
	return out, isAct
}

func (z *ZmodemInterceptor) enterActiveLocked(dir string) {
	z.dir = dir
	if dir == "download" {
		z.state = zmStateRecvWaitInit
	} else {
		z.state = zmStateSendWaitInit
	}
	z.active.Store(true)
	z.wireMode = zmWireSeekPad
	z.canCount = 0
	z.zdlePending = false
	z.hexLen = 0
	z.binLen = 0
	z.subpktKind = zmSubpktNone
	z.probeBuf = z.probeBuf[:0]
	z.probeVirtual = 0
	z.trailingStars = 0
}

// scanIdleTriggerLocked 在空闲态精准识别 **\x18B00 (sz) 或 **\x18B01 (rz)，同时不吞普通星号文本
func (z *ZmodemInterceptor) scanIdleTriggerLocked(chunk []byte) (pass []byte, triggered bool, remainder []byte, dir string) {
	var buf []byte
	virtualPrefixLen := 0

	if len(z.probeBuf) > 0 {
		virtualPrefixLen = z.probeVirtual
		buf = make([]byte, 0, len(z.probeBuf)+len(chunk))
		buf = append(buf, z.probeBuf...)
		buf = append(buf, chunk...)
		z.probeBuf = z.probeBuf[:0]
		z.probeVirtual = 0
	} else if z.trailingStars > 0 && (chunk[0] == ZPAD || chunk[0] == ZDLE) {
		// 上一块尾部已透传 1~2 个 '*'，这里仅用于跨块匹配检测
		stars := z.trailingStars
		if stars > 2 {
			stars = 2
		}
		virtualPrefixLen = stars
		buf = make([]byte, 0, stars+len(chunk))
		for i := 0; i < stars; i++ {
			buf = append(buf, ZPAD)
		}
		buf = append(buf, chunk...)
		z.trailingStars = 0
	} else {
		z.trailingStars = 0
		buf = chunk
	}

	// 检查完整触发签名 **\x18B00 / **\x18B01
	idxSZ := bytes.Index(buf, zmTriggerSZ)
	idxRZ := bytes.Index(buf, zmTriggerRZ)
	hitIdx := -1
	if idxSZ >= 0 && (idxRZ < 0 || idxSZ < idxRZ) {
		hitIdx = idxSZ
		dir = "download"
	} else if idxRZ >= 0 {
		hitIdx = idxRZ
		dir = "upload"
	}
	if hitIdx >= 0 {
		if hitIdx > virtualPrefixLen {
			pass = append([]byte(nil), buf[virtualPrefixLen:hitIdx]...)
		}
		remainder = append([]byte(nil), buf[hitIdx:]...)
		return pass, true, remainder, dir
	}

	// 检查末尾是否命中包含 ZDLE(0x18) 的合法触发前缀（如 **\x18、**\x18B、**\x18B0）
	// 仅在已经出现不可见控制符 0x18 后才暂存，确保普通 `ls *` 输出零延迟显示
	maxCheck := len(zmTriggerSZ) - 1
	if len(buf) < maxCheck {
		maxCheck = len(buf)
	}
	for plen := maxCheck; plen >= 3; plen-- {
		tail := buf[len(buf)-plen:]
		if bytes.Equal(tail, zmTriggerSZ[:plen]) || bytes.Equal(tail, zmTriggerRZ[:plen]) {
			z.probeBuf = append(z.probeBuf[:0], tail...)
			cut := len(buf) - plen
			if cut > virtualPrefixLen {
				pass = append([]byte(nil), buf[virtualPrefixLen:cut]...)
				z.probeVirtual = 0
			} else {
				z.probeVirtual = virtualPrefixLen - cut
			}
			return pass, false, nil, ""
		}
	}

	// 记录块尾连续 '*' 数量（最多 2 个），透传全部未发送过的真实字节
	stars := 0
	for i := len(buf) - 1; i >= 0 && stars < 2; i-- {
		if buf[i] == ZPAD {
			stars++
		} else {
			break
		}
	}
	z.trailingStars = stars

	if virtualPrefixLen > 0 {
		return append([]byte(nil), buf[virtualPrefixLen:]...), false, nil, ""
	}
	return buf, false, nil, ""
}

func (z *ZmodemInterceptor) feedActiveLocked(data []byte) []byte {
	for i := 0; i < len(data); i++ {
		if z.state == zmStateIdle {
			return data[i:]
		}
		b := data[i]

		// 任意时刻连续收到 5 个 ZDLE (0x18) 表示对端取消传输
		if b == ZDLE {
			z.canCount++
			if z.canCount >= 5 {
				z.handleRemoteCancelLocked()
				return data[i+1:]
			}
		} else {
			z.canCount = 0
		}

		switch z.wireMode {
		case zmWireSeekPad:
			if b == ZPAD {
				z.wireMode = zmWireAfterPad
			}

		case zmWireAfterPad:
			if b == ZPAD {
				// HEX 帧允许两个 ZPAD
				continue
			}
			if b == ZDLE {
				z.wireMode = zmWireAfterZDLE
			} else {
				z.wireMode = zmWireSeekPad
			}

		case zmWireAfterZDLE:
			switch b {
			case ZHEX:
				z.wireMode = zmWireReadHex
				z.hexLen = 0
			case ZBIN:
				z.wireMode = zmWireReadBin
				z.binLen = 0
				z.zdlePending = false
			case ZBIN32:
				z.wireMode = zmWireReadBin32
				z.binLen = 0
				z.zdlePending = false
			case ZPAD:
				z.wireMode = zmWireAfterPad
			default:
				z.wireMode = zmWireSeekPad
			}

		case zmWireReadHex:
			if isHexDigit(b) {
				z.hexBuf[z.hexLen] = b
				z.hexLen++
				if z.hexLen == 14 {
					frame, ok := decodeHexFrame(z.hexBuf[:])
					z.hexLen = 0
					z.wireMode = zmWireSeekPad
					if ok {
						z.dispatchFrameLocked(frame)
					} else {
						z.handleBadFrameLocked()
					}
				}
			} else if b == ZPAD {
				z.hexLen = 0
				z.wireMode = zmWireAfterPad
			} else {
				z.hexLen = 0
				z.wireMode = zmWireSeekPad
			}

		case zmWireReadBin:
			val, ready, malformed := z.feedZDLEByteLocked(b)
			if malformed {
				z.binLen = 0
				z.wireMode = zmWireSeekPad
				z.handleBadFrameLocked()
				continue
			}
			if !ready {
				continue
			}
			z.binBuf[z.binLen] = val
			z.binLen++
			if z.binLen == 7 {
				frame, ok := decodeBin16Frame(z.binBuf[:7])
				z.binLen = 0
				z.wireMode = zmWireSeekPad
				if ok {
					z.dispatchFrameLocked(frame)
				} else {
					z.handleBadFrameLocked()
				}
			}

		case zmWireReadBin32:
			val, ready, malformed := z.feedZDLEByteLocked(b)
			if malformed {
				z.binLen = 0
				z.wireMode = zmWireSeekPad
				z.handleBadFrameLocked()
				continue
			}
			if !ready {
				continue
			}
			z.binBuf[z.binLen] = val
			z.binLen++
			if z.binLen == 9 {
				frame, ok := decodeBin32Frame(z.binBuf[:9])
				z.binLen = 0
				z.wireMode = zmWireSeekPad
				if ok {
					z.dispatchFrameLocked(frame)
				} else {
					z.handleBadFrameLocked()
				}
			}

		case zmWireSubpktLeadStrip:
			// ZHEX 带子包帧头尾部最多跳过 \r、\n/0x8a、XON 三个字节
			if z.subpktLeadCount < 3 && (b == zmCR || b == zmLF || b == (zmLF|0x80) || b == zmXON) {
				z.subpktLeadCount++
				continue
			}
			z.wireMode = zmWireSubpktData
			// 当前字节作为子包首字节重放
			i--

		case zmWireSubpktData:
			if z.zdlePending {
				z.zdlePending = false
				if b == ZDLE {
					continue
				}
				z.canCount = 0
				if isFrameEndByte(b) {
					z.subpktFrameEnd = b
					z.subpktCRCLen = 0
					z.wireMode = zmWireSubpktCRC
					continue
				}
				decoded, ok := decodeZDLEEscaped(b)
				if !ok {
					z.abortSubpacketLocked()
					continue
				}
				if len(z.subpktData) < zmodemMaxDataBufSize {
					z.subpktData = append(z.subpktData, decoded)
				} else {
					z.abortSubpacketLocked()
				}
				continue
			}
			if b == ZDLE {
				z.zdlePending = true
				continue
			}
			z.canCount = 0
			if isIgnoredFlowByte(b) {
				continue
			}
			if len(z.subpktData) < zmodemMaxDataBufSize {
				z.subpktData = append(z.subpktData, b)
			} else {
				z.abortSubpacketLocked()
			}

		case zmWireSubpktCRC:
			val, ready, malformed := z.feedZDLEByteLocked(b)
			if malformed {
				z.abortSubpacketLocked()
				continue
			}
			if !ready {
				continue
			}
			z.subpktCRCBuf[z.subpktCRCLen] = val
			z.subpktCRCLen++
			need := 2
			if z.subpktCRC32 {
				need = 4
			}
			if z.subpktCRCLen == need {
				crcOK := z.verifySubpacketCRCLocked()
				kind := z.subpktKind
				frameEnd := z.subpktFrameEnd
				payload := append([]byte(nil), z.subpktData...)
				z.subpktData = z.subpktData[:0]
				z.subpktCRCLen = 0
				z.zdlePending = false
				z.canCount = 0

				if !crcOK {
					z.subpktKind = zmSubpktNone
					z.wireMode = zmWireSeekPad
					z.handleBadSubpacketLocked(kind)
					continue
				}
				z.handleSubpacketLocked(kind, payload, frameEnd)
			}
		}
	}
	return nil
}

func (z *ZmodemInterceptor) feedZDLEByteLocked(b byte) (val byte, ready bool, malformed bool) {
	if z.zdlePending {
		z.zdlePending = false
		if b == ZDLE {
			// 由外层 canCount 统计连续 5xCAN
			return 0, false, false
		}
		z.canCount = 0
		decoded, ok := decodeZDLEEscaped(b)
		if !ok {
			return 0, false, true
		}
		return decoded, true, false
	}
	if b == ZDLE {
		z.zdlePending = true
		return 0, false, false
	}
	z.canCount = 0
	if isIgnoredFlowByte(b) {
		return 0, false, false
	}
	return b, true, false
}

func (z *ZmodemInterceptor) verifySubpacketCRCLocked() bool {
	if z.subpktCRC32 {
		h := crc32.NewIEEE()
		_, _ = h.Write(z.subpktData)
		_, _ = h.Write([]byte{z.subpktFrameEnd})
		got := binary.LittleEndian.Uint32(z.subpktCRCBuf[:4])
		return h.Sum32() == got
	}
	crc := ZmodemCRC16(z.subpktData)
	crc = zmodemCRC16Update(crc, z.subpktFrameEnd)
	got := binary.BigEndian.Uint16(z.subpktCRCBuf[:2])
	return crc == got
}

func (z *ZmodemInterceptor) abortSubpacketLocked() {
	kind := z.subpktKind
	z.subpktData = z.subpktData[:0]
	z.subpktCRCLen = 0
	z.subpktKind = zmSubpktNone
	z.zdlePending = false
	z.canCount = 0
	z.wireMode = zmWireSeekPad
	z.handleBadSubpacketLocked(kind)
}

func (z *ZmodemInterceptor) startReadSubpacketLocked(kind zmSubpktKind, frameFormat byte) {
	z.subpktKind = kind
	z.subpktCRC32 = frameFormat == ZBIN32
	z.subpktData = z.subpktData[:0]
	z.subpktCRCLen = 0
	z.subpktFrameEnd = 0
	z.zdlePending = false
	z.canCount = 0
	if frameFormat == ZHEX {
		z.subpktLeadCount = 0
		z.wireMode = zmWireSubpktLeadStrip
	} else {
		z.wireMode = zmWireSubpktData
	}
}

func (z *ZmodemInterceptor) writeLocked(data []byte) bool {
	wb := z.writeBack
	gen := z.gen
	if wb == nil || len(data) == 0 {
		return false
	}
	z.mu.Unlock()
	err := wb(data)
	z.mu.Lock()
	if z.gen != gen || err != nil {
		return false
	}
	return true
}

func (z *ZmodemInterceptor) sendFrameLocked(frame ZmodemFrame) bool {
	return z.writeLocked(EncodeZmodemHeader(frame))
}

func (z *ZmodemInterceptor) sendZRINITLocked() bool {
	var f ZmodemFrame
	f.Format = ZHEX
	f.Type = ZRINIT
	// ZF0 (Header[3]) 声明全双工、磁盘 I/O 并发接收与 CRC-32 能力
	f.Header[3] = CANFDX | CANOVIO | CANFC32
	return z.sendFrameLocked(f)
}

func (z *ZmodemInterceptor) sendPosFrameLocked(frameType byte, pos int64) bool {
	var f ZmodemFrame
	f.Format = ZHEX
	f.Type = frameType
	f.SetPosition(uint32(pos))
	return z.sendFrameLocked(f)
}

func (z *ZmodemInterceptor) notifyProgressLocked(dir, name string, done, total int64) {
	cb := z.cb.OnProgress
	if cb == nil {
		return
	}
	z.mu.Unlock()
	cb(dir, name, done, total)
	z.mu.Lock()
}

func (z *ZmodemInterceptor) notifyCompleteLocked(dir, name, path string, err error) {
	cb := z.cb.OnComplete
	if cb == nil {
		return
	}
	z.mu.Unlock()
	cb(dir, name, path, err)
	z.mu.Lock()
}

func (z *ZmodemInterceptor) handleRemoteCancelLocked() {
	dir := z.dir
	name := z.currentFileNameLocked()
	path := z.currentFilePathLocked()
	z.absorbBS = 5
	z.resetLocked(true)
	if name != "" {
		z.notifyCompleteLocked(dir, name, path, ErrZmodemCancelled)
	}
}

func (z *ZmodemInterceptor) handleBadFrameLocked() {
	if z.dir == "download" {
		if z.state == zmStateRecvWaitData && z.dlFile != nil {
			z.sendPosFrameLocked(ZRPOS, z.dlPos)
		} else {
			z.sendFrameLocked(ZmodemFrame{Format: ZHEX, Type: ZNAK})
		}
	}
}

func (z *ZmodemInterceptor) handleBadSubpacketLocked(kind zmSubpktKind) {
	if z.dir != "download" {
		return
	}
	switch kind {
	case zmSubpktZData:
		if z.dlFile != nil {
			z.sendPosFrameLocked(ZRPOS, z.dlPos)
		}
	case zmSubpktZFile, zmSubpktZSInit:
		z.sendFrameLocked(ZmodemFrame{Format: ZHEX, Type: ZNAK})
	}
}

func (z *ZmodemInterceptor) dispatchFrameLocked(frame ZmodemFrame) {
	if frame.Type == ZABORT || frame.Type == ZCAN {
		z.handleRemoteCancelLocked()
		return
	}

	if z.dir == "download" {
		z.dispatchDownloadFrameLocked(frame)
		return
	}
	z.dispatchUploadFrameLocked(frame)
}

func (z *ZmodemInterceptor) dispatchDownloadFrameLocked(frame ZmodemFrame) {
	switch frame.Type {
	case ZRQINIT:
		z.state = zmStateRecvWaitFile
		z.sendZRINITLocked()

	case ZSINIT:
		z.startReadSubpacketLocked(zmSubpktZSInit, frame.Format)

	case ZFILE:
		z.startReadSubpacketLocked(zmSubpktZFile, frame.Format)

	case ZDATA:
		if z.dlFile == nil {
			z.sendFrameLocked(ZmodemFrame{Format: ZHEX, Type: ZSKIP})
			return
		}
		if int64(frame.Position()) != z.dlPos {
			z.sendPosFrameLocked(ZRPOS, z.dlPos)
			return
		}
		z.startReadSubpacketLocked(zmSubpktZData, frame.Format)

	case ZEOF:
		if z.dlFile == nil {
			z.state = zmStateRecvWaitFile
			z.sendZRINITLocked()
			return
		}
		if int64(frame.Position()) != z.dlPos {
			z.sendPosFrameLocked(ZRPOS, z.dlPos)
			return
		}
		err := z.dlFile.Close()
		z.dlFile = nil
		name := z.dlName
		savePath := z.dlSavePath
		done := z.dlPos
		total := z.dlSize
		if total <= 0 {
			total = done
		}
		z.dlName = ""
		z.dlSavePath = ""
		z.dlSize = 0
		z.dlPos = 0
		z.state = zmStateRecvWaitFile

		z.notifyProgressLocked("download", name, done, total)
		z.notifyCompleteLocked("download", name, savePath, err)
		if z.state == zmStateRecvWaitFile {
			z.sendZRINITLocked()
		}

	case ZFIN:
		if z.dlFile != nil {
			_ = z.dlFile.Close()
			z.dlFile = nil
		}
		gen := z.gen
		z.sendFrameLocked(ZmodemFrame{Format: ZHEX, Type: ZFIN})
		if z.gen == gen {
			z.absorbOO = 2
			z.resetLocked(true)
		}
	}
}

func (z *ZmodemInterceptor) handleSubpacketLocked(kind zmSubpktKind, data []byte, frameEnd byte) {
	switch kind {
	case zmSubpktZSInit:
		z.subpktKind = zmSubpktNone
		z.wireMode = zmWireSeekPad
		z.sendPosFrameLocked(ZACK, 0)

	case zmSubpktZFile:
		z.subpktKind = zmSubpktNone
		z.wireMode = zmWireSeekPad
		fileName, fileSize := parseZFileMeta(data)
		z.startDownloadFileLocked(fileName, fileSize)

	case zmSubpktZData:
		if z.dlFile == nil {
			z.subpktKind = zmSubpktNone
			z.wireMode = zmWireSeekPad
			return
		}
		if len(data) > 0 {
			if _, err := z.dlFile.Write(data); err != nil {
				_ = z.dlFile.Close()
				z.dlFile = nil
				name, savePath := z.dlName, z.dlSavePath
				z.dlName, z.dlSavePath, z.dlSize, z.dlPos = "", "", 0, 0
				z.subpktKind = zmSubpktNone
				z.wireMode = zmWireSeekPad
				z.state = zmStateRecvWaitFile
				z.sendFrameLocked(ZmodemFrame{Format: ZHEX, Type: ZFERR})
				z.notifyCompleteLocked("download", name, savePath, err)
				return
			}
			z.dlPos += int64(len(data))
			total := z.dlSize
			if total < z.dlPos {
				total = z.dlPos
			}
			z.notifyProgressLocked("download", z.dlName, z.dlPos, total)
		}

		// 若回调期间会话被取消，停止后续流转
		if z.state != zmStateRecvWaitData || z.dlFile == nil {
			z.subpktKind = zmSubpktNone
			z.wireMode = zmWireSeekPad
			return
		}

		switch frameEnd {
		case ZCRCG:
			// 无 ACK 连续读取下一数据子包
			z.wireMode = zmWireSubpktData
		case ZCRCQ:
			z.sendPosFrameLocked(ZACK, z.dlPos)
			if z.state == zmStateRecvWaitData {
				z.wireMode = zmWireSubpktData
			}
		case ZCRCW:
			z.subpktKind = zmSubpktNone
			z.wireMode = zmWireSeekPad
			z.sendPosFrameLocked(ZACK, z.dlPos)
		default:
			// ZCRCE：数据子包流结束，等待下一帧头（通常是 ZEOF）
			z.subpktKind = zmSubpktNone
			z.wireMode = zmWireSeekPad
		}
	}
}

func (z *ZmodemInterceptor) startDownloadFileLocked(fileName string, fileSize int64) {
	if z.dlFile != nil {
		_ = z.dlFile.Close()
		z.dlFile = nil
	}
	onStart := z.cb.OnDownloadStart
	gen := z.gen
	if onStart == nil {
		z.state = zmStateRecvWaitFile
		z.sendFrameLocked(ZmodemFrame{Format: ZHEX, Type: ZSKIP})
		return
	}

	z.mu.Unlock()
	savePath, ok := onStart(fileName, fileSize)
	z.mu.Lock()
	if z.gen != gen {
		return
	}

	savePath = strings.TrimSpace(savePath)
	if !ok || savePath == "" {
		z.state = zmStateRecvWaitFile
		z.sendFrameLocked(ZmodemFrame{Format: ZHEX, Type: ZSKIP})
		z.notifyCompleteLocked("download", fileName, "", ErrZmodemSkipped)
		return
	}

	if dir := filepath.Dir(savePath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			z.state = zmStateRecvWaitFile
			z.sendFrameLocked(ZmodemFrame{Format: ZHEX, Type: ZFERR})
			z.notifyCompleteLocked("download", fileName, savePath, err)
			return
		}
	}
	f, err := os.Create(savePath)
	if err != nil {
		z.state = zmStateRecvWaitFile
		z.sendFrameLocked(ZmodemFrame{Format: ZHEX, Type: ZFERR})
		z.notifyCompleteLocked("download", fileName, savePath, err)
		return
	}

	z.dlFile = f
	z.dlName = fileName
	z.dlSavePath = savePath
	z.dlSize = fileSize
	z.dlPos = 0
	z.state = zmStateRecvWaitData

	z.notifyProgressLocked("download", fileName, 0, fileSize)
	if z.gen == gen && z.state == zmStateRecvWaitData {
		z.sendPosFrameLocked(ZRPOS, 0)
	}
}

func (z *ZmodemInterceptor) dispatchUploadFrameLocked(frame ZmodemFrame) {
	switch frame.Type {
	case ZRINIT:
		z.ulUseCRC32 = (frame.Header[3] & CANFC32) != 0
		z.ulRemoteBufSz = int(binary.LittleEndian.Uint16(frame.Header[0:2]))

		if z.state == zmStateSendWaitInit {
			onUpload := z.cb.OnUploadRequest
			gen := z.gen
			if onUpload == nil {
				z.resetLocked(false)
				z.writeLocked(ZmodemCancelSequence())
				return
			}
			z.mu.Unlock()
			paths, ok := onUpload()
			z.mu.Lock()
			if z.gen != gen {
				return
			}
			if !ok || len(paths) == 0 {
				z.resetLocked(false)
				z.writeLocked(ZmodemCancelSequence())
				return
			}
			z.ulQueue = append([]string(nil), paths...)
			z.ulIdx = 0
			z.sendNextUploadFileLocked()
			return
		}

		if z.state == zmStateSendWaitEOFInit {
			// 远端发来下一轮 ZRINIT，确认上一个文件完整接收
			name := z.ulName
			path := z.ulPath
			if z.ulFile != nil {
				_ = z.ulFile.Close()
				z.ulFile = nil
			}
			z.ulName = ""
			z.ulPath = ""
			z.ulIdx++
			z.notifyCompleteLocked("upload", name, path, nil)
			if z.state == zmStateSendWaitEOFInit {
				z.sendNextUploadFileLocked()
			}
		}

	case ZSKIP:
		if z.state == zmStateSendWaitRpos || z.state == zmStateSendWaitEOFInit || z.state == zmStateSendWaitAck {
			name := z.ulName
			path := z.ulPath
			if z.ulFile != nil {
				_ = z.ulFile.Close()
				z.ulFile = nil
			}
			z.ulName = ""
			z.ulPath = ""
			z.ulIdx++
			z.notifyCompleteLocked("upload", name, path, ErrZmodemSkipped)
			if z.state != zmStateIdle {
				z.sendNextUploadFileLocked()
			}
		}

	case ZRPOS:
		if z.ulFile == nil {
			z.sendNextUploadFileLocked()
			return
		}
		offset := int64(frame.Position())
		if offset < 0 {
			offset = 0
		}
		if offset > z.ulSize {
			offset = z.ulSize
		}
		if _, err := z.ulFile.Seek(offset, io.SeekStart); err != nil {
			name, path := z.ulName, z.ulPath
			_ = z.ulFile.Close()
			z.ulFile = nil
			z.ulIdx++
			z.notifyCompleteLocked("upload", name, path, err)
			if z.state != zmStateIdle {
				z.sendNextUploadFileLocked()
			}
			return
		}
		z.ulPos = offset
		z.ulSentInWin = 0
		z.streamUploadDataLocked()

	case ZACK:
		if z.state == zmStateSendWaitAck && z.ulFile != nil {
			z.ulSentInWin = 0
			z.streamUploadDataLocked()
		}

	case ZFIN:
		if z.state == zmStateSendWaitFin {
			gen := z.gen
			z.writeLocked([]byte{'O', 'O'})
			if z.gen == gen {
				z.resetLocked(false)
			}
		}
	}
}

func (z *ZmodemInterceptor) sendNextUploadFileLocked() {
	gen := z.gen
	for z.ulIdx < len(z.ulQueue) {
		localPath := strings.TrimSpace(z.ulQueue[z.ulIdx])
		if localPath == "" {
			z.ulIdx++
			continue
		}
		info, err := os.Stat(localPath)
		if err != nil || info.IsDir() {
			if err == nil {
				err = fmt.Errorf("zmodem cannot upload directory: %s", localPath)
			}
			z.ulIdx++
			z.notifyCompleteLocked("upload", filepath.Base(localPath), localPath, err)
			if z.gen != gen || z.state == zmStateIdle {
				return
			}
			continue
		}
		f, err := os.Open(localPath)
		if err != nil {
			z.ulIdx++
			z.notifyCompleteLocked("upload", filepath.Base(localPath), localPath, err)
			if z.gen != gen || z.state == zmStateIdle {
				return
			}
			continue
		}

		z.ulFile = f
		z.ulPath = localPath
		z.ulName = filepath.Base(localPath)
		z.ulSize = info.Size()
		z.ulPos = 0
		z.ulSentInWin = 0
		z.state = zmStateSendWaitRpos

		filesLeft := len(z.ulQueue) - z.ulIdx
		meta := fmt.Sprintf("%s\x00%d %o 0 0 %d %d\x00", z.ulName, z.ulSize, info.ModTime().Unix(), filesLeft, z.ulSize)
		headerFmt := byte(ZBIN)
		if z.ulUseCRC32 {
			headerFmt = ZBIN32
		}
		hdr := EncodeZmodemHeader(ZmodemFrame{Format: headerFmt, Type: ZFILE})
		sub := EncodeZmodemSubpacket([]byte(meta), ZCRCW, z.ulUseCRC32)
		pkt := make([]byte, 0, len(hdr)+len(sub))
		pkt = append(pkt, hdr...)
		pkt = append(pkt, sub...)
		z.notifyProgressLocked("upload", z.ulName, 0, z.ulSize)
		if z.gen == gen && z.state == zmStateSendWaitRpos {
			z.writeLocked(pkt)
		}
		return
	}

	// 全部文件发送完毕，发送 ZFIN 等待对端确认
	z.state = zmStateSendWaitFin
	z.sendFrameLocked(ZmodemFrame{Format: ZHEX, Type: ZFIN})
}

func (z *ZmodemInterceptor) streamUploadDataLocked() {
	if z.ulFile == nil {
		return
	}
	gen := z.gen
	// 空文件或已定位至末尾时直接发送 ZEOF
	if z.ulPos >= z.ulSize {
		z.state = zmStateSendWaitEOFInit
		z.sendPosFrameLocked(ZEOF, z.ulPos)
		return
	}

	headerFmt := byte(ZBIN)
	if z.ulUseCRC32 {
		headerFmt = ZBIN32
	}
	var dataHdr ZmodemFrame
	dataHdr.Format = headerFmt
	dataHdr.Type = ZDATA
	dataHdr.SetPosition(uint32(z.ulPos))
	if !z.sendFrameLocked(dataHdr) {
		return
	}

	buf := make([]byte, zmodemMaxSubpacketSize)
	for z.gen == gen && z.ulFile != nil && z.state != zmStateIdle {
		chunkSize := len(buf)
		if z.ulRemoteBufSz > 0 {
			remWin := z.ulRemoteBufSz - z.ulSentInWin
			if remWin <= 0 {
				z.state = zmStateSendWaitAck
				return
			}
			if remWin < chunkSize {
				chunkSize = remWin
			}
		}

		n, rerr := z.ulFile.Read(buf[:chunkSize])
		if n > 0 {
			nextPos := z.ulPos + int64(n)
			eofNow := rerr == io.EOF || nextPos >= z.ulSize
			hitWindow := z.ulRemoteBufSz > 0 && (z.ulSentInWin+n) >= z.ulRemoteBufSz

			frameEnd := byte(ZCRCG)
			if eofNow {
				frameEnd = ZCRCE
			} else if hitWindow {
				frameEnd = ZCRCW
			}

			sub := EncodeZmodemSubpacket(buf[:n], frameEnd, z.ulUseCRC32)
			if !z.writeLocked(sub) {
				return
			}
			z.ulPos = nextPos
			z.ulSentInWin += n
			z.notifyProgressLocked("upload", z.ulName, z.ulPos, z.ulSize)
			if z.gen != gen || z.state == zmStateIdle {
				return
			}

			if eofNow {
				z.state = zmStateSendWaitEOFInit
				z.sendPosFrameLocked(ZEOF, z.ulPos)
				return
			}
			if hitWindow {
				z.state = zmStateSendWaitAck
				return
			}
		}

		if rerr != nil {
			if rerr == io.EOF {
				z.state = zmStateSendWaitEOFInit
				z.sendPosFrameLocked(ZEOF, z.ulPos)
				return
			}
			name, path := z.ulName, z.ulPath
			_ = z.ulFile.Close()
			z.ulFile = nil
			z.ulIdx++
			z.sendFrameLocked(ZmodemFrame{Format: ZHEX, Type: ZFERR})
			z.notifyCompleteLocked("upload", name, path, rerr)
			if z.gen == gen && z.state != zmStateIdle {
				z.sendNextUploadFileLocked()
			}
			return
		}
	}
}

func parseZFileMeta(data []byte) (fileName string, size int64) {
	nul := bytes.IndexByte(data, 0)
	var rawName string
	var rest string
	if nul >= 0 {
		rawName = string(data[:nul])
		rest = string(data[nul+1:])
	} else {
		rawName = string(data)
	}
	fileName = sanitizeZmodemFileName(rawName)

	rest = strings.TrimSpace(strings.TrimRight(rest, "\x00"))
	if rest != "" {
		fields := strings.Fields(rest)
		if len(fields) > 0 {
			if v, err := strconv.ParseInt(fields[0], 10, 64); err == nil && v >= 0 {
				size = v
			}
		}
	}
	return fileName, size
}

func sanitizeZmodemFileName(raw string) string {
	s := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if idx := strings.LastIndex(s, "/"); idx >= 0 {
		s = s[idx+1:]
	}
	var out strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			continue
		}
		out.WriteRune(r)
	}
	clean := strings.TrimSpace(out.String())
	if clean == "" || clean == "." || clean == ".." {
		return "download.bin"
	}
	return clean
}

func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func hexVal(b byte) byte {
	switch {
	case b >= '0' && b <= '9':
		return b - '0'
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10
	default:
		return 0
	}
}

func decodeHexFrame(hexBytes []byte) (ZmodemFrame, bool) {
	if len(hexBytes) != 14 {
		return ZmodemFrame{}, false
	}
	var raw [7]byte
	for i := 0; i < 7; i++ {
		raw[i] = (hexVal(hexBytes[i*2]) << 4) | hexVal(hexBytes[i*2+1])
	}
	want := ZmodemCRC16(raw[:5])
	got := binary.BigEndian.Uint16(raw[5:7])
	if want != got {
		return ZmodemFrame{}, false
	}
	var f ZmodemFrame
	f.Format = ZHEX
	f.Type = raw[0]
	copy(f.Header[:], raw[1:5])
	return f, true
}

func decodeBin16Frame(raw []byte) (ZmodemFrame, bool) {
	if len(raw) != 7 {
		return ZmodemFrame{}, false
	}
	want := ZmodemCRC16(raw[:5])
	got := binary.BigEndian.Uint16(raw[5:7])
	if want != got {
		return ZmodemFrame{}, false
	}
	var f ZmodemFrame
	f.Format = ZBIN
	f.Type = raw[0]
	copy(f.Header[:], raw[1:5])
	return f, true
}

func decodeBin32Frame(raw []byte) (ZmodemFrame, bool) {
	if len(raw) != 9 {
		return ZmodemFrame{}, false
	}
	want := ZmodemCRC32(raw[:5])
	got := binary.LittleEndian.Uint32(raw[5:9])
	if want != got {
		return ZmodemFrame{}, false
	}
	var f ZmodemFrame
	f.Format = ZBIN32
	f.Type = raw[0]
	copy(f.Header[:], raw[1:5])
	return f, true
}
