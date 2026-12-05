package termemu

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestZmodemCRC16AndCRC32(t *testing.T) {
	// 标准测试向量 "123456789"
	vec := []byte("123456789")
	if got := ZmodemCRC16(vec); got != 0x31c3 {
		t.Fatalf("ZmodemCRC16(%q) = 0x%04x, want 0x31c3", string(vec), got)
	}
	if got := ZmodemCRC32(vec); got != 0xcbf43926 {
		t.Fatalf("ZmodemCRC32(%q) = 0x%08x, want 0xcbf43926", string(vec), got)
	}
	if got := ZmodemCRC16([]byte{0, 0, 0, 0, 0}); got != 0 {
		t.Fatalf("expected CRC16 of 5 zero bytes to be 0, got 0x%04x", got)
	}
}

func TestZmodemZDLEEncodeDecode(t *testing.T) {
	// 覆盖 0x00..0xFF 全部字节及 "@\r" / "@\x8d" 组合
	orig := make([]byte, 0, 300)
	for i := 0; i < 256; i++ {
		orig = append(orig, byte(i))
	}
	orig = append(orig, '@', zmCR, '@', zmCR|0x80, ZDLE, ZDLE, zmXON, zmXOFF, zmDLE, 0x7f, 0xff)

	enc := ZDLEEncode(orig)
	// 确认控制流字符不会以未转义形式出现
	for i := 0; i < len(enc); i++ {
		b := enc[i]
		if b == ZDLE {
			i++ // 跳过紧随的转义载荷
			continue
		}
		if b == zmDLE || b == zmXON || b == zmXOFF || b == (zmDLE|0x80) || b == (zmXON|0x80) || b == (zmXOFF|0x80) {
			t.Fatalf("unescaped control byte 0x%02x found at index %d", b, i)
		}
		if i > 0 && (enc[i-1]&0x7f) == '@' && (b == zmCR || b == (zmCR|0x80)) {
			t.Fatalf("unescaped CR after '@' at index %d", i)
		}
	}

	dec, err := ZDLEDecode(enc)
	if err != nil {
		t.Fatalf("ZDLEDecode failed: %v", err)
	}
	if !bytes.Equal(dec, orig) {
		t.Fatalf("ZDLE roundtrip mismatch: len(dec)=%d len(orig)=%d", len(dec), len(orig))
	}

	// 验证 ZRUB0 / ZRUB1 解码
	rub, err := ZDLEDecode([]byte{ZDLE, ZRUB0, ZDLE, ZRUB1})
	if err != nil || !bytes.Equal(rub, []byte{0x7f, 0xff}) {
		t.Fatalf("ZRUB decode mismatch: got=%x err=%v", rub, err)
	}

	// 验证 5xCAN 触发取消错误，尾随孤立 ZDLE 报格式错误
	if _, err := ZDLEDecode([]byte{ZDLE, ZDLE, ZDLE, ZDLE, ZDLE}); !errors.Is(err, ErrZmodemCancelled) {
		t.Fatalf("expected ErrZmodemCancelled for 5xCAN, got %v", err)
	}
	if _, err := ZDLEDecode([]byte{'A', ZDLE}); !errors.Is(err, ErrZmodemMalformed) {
		t.Fatalf("expected ErrZmodemMalformed for trailing ZDLE, got %v", err)
	}
}

func TestZmodemFrameHeaderEncodingAndValidation(t *testing.T) {
	// ZHEX ZRQINIT 触发前缀核对
	zrq := EncodeZmodemHeader(ZmodemFrame{Format: ZHEX, Type: ZRQINIT})
	if !bytes.HasPrefix(zrq, []byte("**\x18B00000000000000\r\n")) {
		t.Fatalf("unexpected ZRQINIT hex encoding: %q", string(zrq))
	}
	fHex, ok := decodeHexFrame(zrq[4:18])
	if !ok || fHex.Type != ZRQINIT || fHex.Format != ZHEX {
		t.Fatalf("decodeHexFrame failed: ok=%v frame=%+v", ok, fHex)
	}

	// 篡改单字节后 CRC16 校验必须失败
	badHex := append([]byte(nil), zrq[4:18]...)
	badHex[13] = 'f'
	if _, ok := decodeHexFrame(badHex); ok {
		t.Fatalf("expected corrupted ZHEX frame to fail CRC16")
	}

	// ZBIN 与 ZBIN32 编码校验（带 32 位小端 Position）
	var f16 ZmodemFrame
	f16.Format = ZBIN
	f16.Type = ZDATA
	f16.SetPosition(0x12345678)
	b16 := EncodeZmodemHeader(f16)
	if !bytes.HasPrefix(b16, []byte{ZPAD, ZDLE, ZBIN}) {
		t.Fatalf("unexpected ZBIN prefix: %x", b16)
	}
	dec16, err := ZDLEDecode(b16[3:])
	if err != nil {
		t.Fatalf("ZDLEDecode(ZBIN) failed: %v", err)
	}
	parsed16, ok := decodeBin16Frame(dec16)
	if !ok || parsed16.Type != ZDATA || parsed16.Position() != 0x12345678 {
		t.Fatalf("decodeBin16Frame mismatch: ok=%v frame=%+v pos=0x%x", ok, parsed16, parsed16.Position())
	}

	var f32 ZmodemFrame
	f32.Format = ZBIN32
	f32.Type = ZRPOS
	f32.SetPosition(0x00111813) // 刻意包含 0x11(XON) / 0x18(ZDLE) / 0x13(XOFF) 测试转义
	b32 := EncodeZmodemHeader(f32)
	if !bytes.HasPrefix(b32, []byte{ZPAD, ZDLE, ZBIN32}) {
		t.Fatalf("unexpected ZBIN32 prefix: %x", b32)
	}
	dec32, err := ZDLEDecode(b32[3:])
	if err != nil {
		t.Fatalf("ZDLEDecode(ZBIN32) failed: %v", err)
	}
	parsed32, ok := decodeBin32Frame(dec32)
	if !ok || parsed32.Type != ZRPOS || parsed32.Position() != 0x00111813 {
		t.Fatalf("decodeBin32Frame mismatch: ok=%v frame=%+v pos=0x%x", ok, parsed32, parsed32.Position())
	}
}

func TestZmodemIdleZeroOverheadAndSplitTrigger(t *testing.T) {
	zm := NewZmodemInterceptor(ZmodemCallbacks{})

	// 普通文本零分配原样透传
	plain := []byte("INFO server listening on 0.0.0.0:8080\r\n")
	pass, active := zm.ProcessInbound(plain, func([]byte) error { return nil })
	if active || len(pass) != len(plain) || &pass[0] != &plain[0] {
		t.Fatalf("expected zero-copy passthrough for plain text, active=%v", active)
	}

	// 普通星号文本绝不被吞掉
	stars := []byte("ls *.go && echo **")
	pass2, active2 := zm.ProcessInbound(stars, func([]byte) error { return nil })
	if active2 || !bytes.Equal(pass2, stars) {
		t.Fatalf("expected star text passthrough without buffering, got %q active=%v", string(pass2), active2)
	}
	more := []byte(" done\r\n")
	pass3, active3 := zm.ProcessInbound(more, func([]byte) error { return nil })
	if active3 || !bytes.Equal(pass3, more) {
		t.Fatalf("expected trailing text passthrough, got %q active=%v", string(pass3), active3)
	}

	// 跨块假前缀 "**" + "\x18" + "foo" 不得丢字节也不得重复输出 "*"
	var falseAlarm bytes.Buffer
	for _, seg := range [][]byte{[]byte("hello **"), {ZDLE}, []byte("foo")} {
		p, act := zm.ProcessInbound(seg, func([]byte) error { return nil })
		if act {
			t.Fatalf("unexpected Zmodem activation on false alarm prefix")
		}
		falseAlarm.Write(p)
	}
	if falseAlarm.String() != "hello **\x18foo" {
		t.Fatalf("false alarm passthrough mismatch: got %q, want %q", falseAlarm.String(), "hello **\x18foo")
	}

	// 整块触发时前缀 "rz\r" 完整透传且不泄漏 "**\x18B00"
	zmWhole := NewZmodemInterceptor(ZmodemCallbacks{})
	var wholeReply bytes.Buffer
	zrq := append([]byte("rz\r"), EncodeZmodemHeader(ZmodemFrame{Format: ZHEX, Type: ZRQINIT})...)
	wholePass, wholeActive := zmWhole.ProcessInbound(zrq, func(b []byte) error {
		wholeReply.Write(b)
		return nil
	})
	if !wholeActive || string(wholePass) != "rz\r" {
		t.Fatalf("whole-chunk ZRQINIT mismatch: active=%v pass=%q", wholeActive, string(wholePass))
	}
	if !bytes.Contains(wholeReply.Bytes(), []byte("**\x18B01")) {
		t.Fatalf("expected ZRINIT reply on whole-chunk ZRQINIT, got %q", wholeReply.String())
	}

	// 逐字节拆包触发 **\x18B00 (sz) 应精准激活并回复 ZRINIT
	var replied bytes.Buffer
	var passAll bytes.Buffer
	for i := 0; i < len(zrq); i++ {
		p, _ := zm.ProcessInbound(zrq[i:i+1], func(b []byte) error {
			replied.Write(b)
			return nil
		})
		passAll.Write(p)
	}
	if !zm.IsActive() {
		t.Fatalf("expected ZmodemInterceptor to enter active state on 1-byte split ZRQINIT")
	}
	if !bytes.HasPrefix(passAll.Bytes(), []byte("rz\r")) || bytes.Contains(passAll.Bytes(), []byte{ZDLE}) {
		t.Fatalf("unexpected 1-byte split passthrough: %q", passAll.String())
	}
	if !bytes.Contains(replied.Bytes(), []byte("**\x18B01")) {
		t.Fatalf("expected ZRINIT reply after ZRQINIT, got %q", replied.String())
	}
}

func TestZmodemEndToEndDownloadMultiFileAndRecovery(t *testing.T) {
	saveDir := t.TempDir()

	// 构造测试载荷：二进制全字节文件（9KB）、空文件
	binData := make([]byte, 9000)
	for i := range binData {
		binData[i] = byte(i * 37)
	}
	emptyData := []byte{}

	type completeEvent struct {
		dir, name, path string
		err             error
	}
	var (
		mu          sync.Mutex
		progressLog []int64
		completes   []completeEvent
		sentFrames  []byte
	)

	zm := NewZmodemInterceptor(ZmodemCallbacks{
		OnDownloadStart: func(fileName string, size int64) (string, bool) {
			return filepath.Join(saveDir, fileName), true
		},
		OnProgress: func(dir, fileName string, done, total int64) {
			mu.Lock()
			progressLog = append(progressLog, done)
			mu.Unlock()
		},
		OnComplete: func(dir, fileName, savePath string, err error) {
			mu.Lock()
			completes = append(completes, completeEvent{dir: dir, name: fileName, path: savePath, err: err})
			mu.Unlock()
		},
	})

	writeBack := func(b []byte) error {
		mu.Lock()
		sentFrames = append(sentFrames, b...)
		mu.Unlock()
		return nil
	}
	drainReplies := func() []byte {
		mu.Lock()
		defer mu.Unlock()
		cp := append([]byte(nil), sentFrames...)
		sentFrames = sentFrames[:0]
		return cp
	}

	// 1. 远端 sz 发送 ZRQINIT
	pass, active := zm.ProcessInbound(EncodeZmodemHeader(ZmodemFrame{Format: ZHEX, Type: ZRQINIT}), writeBack)
	if !active || len(pass) != 0 {
		t.Fatalf("expected active after ZRQINIT, active=%v pass=%q", active, string(pass))
	}
	if r := drainReplies(); !bytes.Contains(r, []byte("**\x18B01")) {
		t.Fatalf("expected ZRINIT reply, got %q", string(r))
	}

	// 2. 文件 1：故意带路径穿越 "../evil/payload.bin" 测试文件名清洗 + ZBIN32
	meta1 := fmt.Sprintf("../../evil/payload.bin\x00%d 14000000000 0 0 2 %d\x00", len(binData), len(binData))
	zfile1 := append(
		EncodeZmodemHeader(ZmodemFrame{Format: ZBIN32, Type: ZFILE}),
		EncodeZmodemSubpacket([]byte(meta1), ZCRCW, true)...,
	)
	zm.ProcessInbound(zfile1, writeBack)
	if r := drainReplies(); !bytes.Contains(r, []byte("**\x18B09")) {
		t.Fatalf("expected ZRPOS(0) after ZFILE, got %q", string(r))
	}

	// 3. 发送前 4096 字节（ZCRCG）+ 故意损坏的第二子包以验证 CRC 错误重传请求 ZRPOS(4096)
	var zdataHdr ZmodemFrame
	zdataHdr.Format = ZBIN32
	zdataHdr.Type = ZDATA
	zdataHdr.SetPosition(0)
	goodPart1 := EncodeZmodemSubpacket(binData[:4096], ZCRCG, true)
	badPart2 := EncodeZmodemSubpacket(binData[4096:8192], ZCRCG, true)
	badPart2[len(badPart2)-1] ^= 0xff // 篡改 CRC 尾字节
	pkt := append(EncodeZmodemHeader(zdataHdr), goodPart1...)
	pkt = append(pkt, badPart2...)
	zm.ProcessInbound(pkt, writeBack)

	// 应回复 ZRPOS(4096) (4096 = 0x00001000 -> 小端 00 10 00 00 -> hex "00100000")
	if r := drainReplies(); !bytes.Contains(r, []byte("**\x18B0900100000")) {
		t.Fatalf("expected ZRPOS(4096) after corrupted subpacket, got %q", string(r))
	}

	// 4. 从偏移 4096 重发剩余字节（ZCRCG + ZCRCE）并紧跟 ZEOF(9000)
	zdataHdr.SetPosition(4096)
	var eof1 ZmodemFrame
	eof1.Format = ZHEX
	eof1.Type = ZEOF
	eof1.SetPosition(uint32(len(binData)))
	resumePkt := EncodeZmodemHeader(zdataHdr)
	resumePkt = append(resumePkt, EncodeZmodemSubpacket(binData[4096:8192], ZCRCG, true)...)
	resumePkt = append(resumePkt, EncodeZmodemSubpacket(binData[8192:], ZCRCE, true)...)
	resumePkt = append(resumePkt, EncodeZmodemHeader(eof1)...)
	zm.ProcessInbound(resumePkt, writeBack)

	if r := drainReplies(); !bytes.Contains(r, []byte("**\x18B01")) {
		t.Fatalf("expected ZRINIT after first file ZEOF, got %q", string(r))
	}

	// 5. 文件 2：0 字节空文件（使用 ZBIN CRC-16）+ 直接 ZEOF(0) + ZFIN + "OO" + shell 提示符
	meta2 := "empty.txt\x000 0 0 0 1 0\x00"
	zfile2 := append(
		EncodeZmodemHeader(ZmodemFrame{Format: ZBIN, Type: ZFILE}),
		EncodeZmodemSubpacket([]byte(meta2), ZCRCW, false)...,
	)
	zm.ProcessInbound(zfile2, writeBack)
	if r := drainReplies(); !bytes.Contains(r, []byte("**\x18B09")) {
		t.Fatalf("expected ZRPOS(0) for empty file, got %q", string(r))
	}

	var eof2 ZmodemFrame
	eof2.Format = ZHEX
	eof2.Type = ZEOF
	eof2.SetPosition(0)
	zm.ProcessInbound(EncodeZmodemHeader(eof2), writeBack)
	if r := drainReplies(); !bytes.Contains(r, []byte("**\x18B01")) {
		t.Fatalf("expected ZRINIT after empty file ZEOF, got %q", string(r))
	}

	tailShell := "OOuser@prod:~# "
	finAndShell := append(EncodeZmodemHeader(ZmodemFrame{Format: ZHEX, Type: ZFIN}), []byte(tailShell)...)
	passAfter, activeAfter := zm.ProcessInbound(finAndShell, writeBack)
	if activeAfter || zm.IsActive() {
		t.Fatalf("expected inactive after ZFIN")
	}
	if r := drainReplies(); !bytes.Contains(r, []byte("**\x18B08")) {
		t.Fatalf("expected ZFIN reply, got %q", string(r))
	}
	if string(passAfter) != "user@prod:~# " {
		t.Fatalf("expected 'OO' absorbed and shell prompt passed through, got %q", string(passAfter))
	}

	// 核验磁盘落盘文件内容与清洗后文件名
	gotBin, err := os.ReadFile(filepath.Join(saveDir, "payload.bin"))
	if err != nil {
		t.Fatalf("ReadFile payload.bin failed: %v", err)
	}
	if !bytes.Equal(gotBin, binData) {
		t.Fatalf("downloaded payload.bin mismatch: got %d bytes, want %d", len(gotBin), len(binData))
	}
	gotEmpty, err := os.ReadFile(filepath.Join(saveDir, "empty.txt"))
	if err != nil {
		t.Fatalf("ReadFile empty.txt failed: %v", err)
	}
	if !bytes.Equal(gotEmpty, emptyData) {
		t.Fatalf("expected empty file, got %d bytes", len(gotEmpty))
	}

	mu.Lock()
	defer mu.Unlock()
	if len(completes) != 2 || completes[0].err != nil || completes[1].err != nil {
		t.Fatalf("unexpected complete events: %+v", completes)
	}
	if completes[0].name != "payload.bin" || completes[1].name != "empty.txt" {
		t.Fatalf("unexpected sanitized names: %+v", completes)
	}
	if len(progressLog) < 2 {
		t.Fatalf("expected progress callbacks, got %v", progressLog)
	}
}

func TestZmodemEndToEndPipeUploadWithPeerReceiver(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := t.TempDir()

	file1Path := filepath.Join(srcDir, "alpha.bin")
	file2Path := filepath.Join(srcDir, "beta.txt")
	content1 := make([]byte, 10500)
	for i := range content1 {
		content1[i] = byte((i*13 + 7) & 0xff)
	}
	content2 := []byte("hello zmodem upload 中文测试\nline 2\n")
	if err := os.WriteFile(file1Path, content1, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file2Path, content2, 0o644); err != nil {
		t.Fatal(err)
	}

	var (
		mu          sync.Mutex
		uploadDone  []string
		receiveDone []string
	)

	// 本地发送方（响应远端 rz 的 ZRINIT）
	localSender := NewZmodemInterceptor(ZmodemCallbacks{
		OnUploadRequest: func() ([]string, bool) {
			return []string{file1Path, file2Path}, true
		},
		OnComplete: func(dir, fileName, savePath string, err error) {
			if err != nil {
				t.Errorf("upload complete error for %s: %v", fileName, err)
			}
			mu.Lock()
			uploadDone = append(uploadDone, dir+":"+fileName)
			mu.Unlock()
		},
	})

	// 远端 rz 接收方（直接复用 ZmodemInterceptor 接收状态机，通过内存通道闭环对敲！）
	remoteReceiver := NewZmodemInterceptor(ZmodemCallbacks{
		OnDownloadStart: func(fileName string, size int64) (string, bool) {
			return filepath.Join(dstDir, fileName), true
		},
		OnComplete: func(dir, fileName, savePath string, err error) {
			if err != nil {
				t.Errorf("remote receive error for %s: %v", fileName, err)
			}
			mu.Lock()
			receiveDone = append(receiveDone, dir+":"+fileName)
			mu.Unlock()
		},
	})

	// 通过有界消息队列串联双端，彻底模拟异步双向字节管道且无递归栈溢出
	type wireMsg struct {
		toLocal bool
		data    []byte
	}
	queue := make([]wireMsg, 0, 16)
	enqueue := func(toLocal bool) func([]byte) error {
		return func(b []byte) error {
			queue = append(queue, wireMsg{toLocal: toLocal, data: append([]byte(nil), b...)})
			return nil
		}
	}

	// 启动远端 rz：先以 ZRQINIT 引导 remoteReceiver 进入接收态，由其产出 ZRINIT 发给 localSender！
	remoteReceiver.ProcessInbound(EncodeZmodemHeader(ZmodemFrame{Format: ZHEX, Type: ZRQINIT}), enqueue(true))

	// 驱动双端内存管道直至协议收尾静默
	for step := 0; len(queue) > 0 && step < 200; step++ {
		msg := queue[0]
		queue = queue[1:]
		if msg.toLocal {
			localSender.ProcessInbound(msg.data, enqueue(false))
		} else {
			remoteReceiver.ProcessInbound(msg.data, enqueue(true))
		}
	}

	if localSender.IsActive() {
		t.Fatalf("expected localSender to return idle after upload completion")
	}
	if remoteReceiver.IsActive() {
		t.Fatalf("expected remoteReceiver to return idle after receiving ZFIN")
	}

	got1, err := os.ReadFile(filepath.Join(dstDir, "alpha.bin"))
	if err != nil || !bytes.Equal(got1, content1) {
		t.Fatalf("uploaded alpha.bin mismatch: err=%v len=%d want=%d", err, len(got1), len(content1))
	}
	got2, err := os.ReadFile(filepath.Join(dstDir, "beta.txt"))
	if err != nil || !bytes.Equal(got2, content2) {
		t.Fatalf("uploaded beta.txt mismatch: err=%v got=%q", err, string(got2))
	}

	mu.Lock()
	defer mu.Unlock()
	if len(uploadDone) != 2 || len(receiveDone) != 2 {
		t.Fatalf("expected 2 uploaded and 2 received files, got upload=%v recv=%v", uploadDone, receiveDone)
	}
}

func TestZmodemUploadWindowedZACKAndCancelRecovery(t *testing.T) {
	// 1. 测试有限接收窗口（remoteBufSz=2048 触发 ZCRCW -> ZACK 分窗发送）
	srcPath := filepath.Join(t.TempDir(), "win.bin")
	payload := bytes.Repeat([]byte("ABCDEFGH"), 600) // 4800 bytes
	if err := os.WriteFile(srcPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	var sent bytes.Buffer
	zm := NewZmodemInterceptor(ZmodemCallbacks{
		OnUploadRequest: func() ([]string, bool) {
			return []string{srcPath}, true
		},
	})
	wb := func(b []byte) error {
		sent.Write(b)
		return nil
	}

	// 远端 ZRINIT 声明 bufsize=2048 且支持 CANFC32
	var zrinit ZmodemFrame
	zrinit.Format = ZHEX
	zrinit.Type = ZRINIT
	binary.LittleEndian.PutUint16(zrinit.Header[0:2], 2048)
	zrinit.Header[3] = CANFDX | CANOVIO | CANFC32
	zm.ProcessInbound(EncodeZmodemHeader(zrinit), wb)

	if !zm.IsActive() {
		t.Fatalf("expected active after ZRINIT")
	}

	// 发送 ZRPOS(0) -> 发送方应只发送 2048 字节并以 ZCRCW 暂停等待 ZACK
	sent.Reset()
	zm.ProcessInbound(EncodeZmodemHeader(ZmodemFrame{Format: ZHEX, Type: ZRPOS}), wb)
	if !bytes.Contains(sent.Bytes(), []byte{ZDLE, ZCRCW}) {
		t.Fatalf("expected ZCRCW when remote buffer window reached")
	}
	if bytes.Contains(sent.Bytes(), []byte("**\x18B0b")) {
		t.Fatalf("did not expect ZEOF before receiving ZACK")
	}

	// 2. 中途主动 Cancel()：应写出 5xCAN + 5xBS 并立即恢复普通终端透传
	var cancelErr error
	zm.SetCallbacks(ZmodemCallbacks{
		OnComplete: func(dir, fileName, savePath string, err error) {
			cancelErr = err
		},
	})
	sent.Reset()
	zm.Cancel()

	if zm.IsActive() {
		t.Fatalf("expected inactive immediately after Cancel()")
	}
	if !bytes.Equal(sent.Bytes(), ZmodemCancelSequence()) {
		t.Fatalf("Cancel() wire sequence mismatch: got %x, want %x", sent.Bytes(), ZmodemCancelSequence())
	}
	if !errors.Is(cancelErr, ErrZmodemCancelled) {
		t.Fatalf("expected OnComplete with ErrZmodemCancelled, got %v", cancelErr)
	}

	// 取消后常规终端输出应直接恢复透传
	normal := []byte("root@host:~# ls\r\n")
	pass, active := zm.ProcessInbound(normal, wb)
	if active || !bytes.Equal(pass, normal) {
		t.Fatalf("expected normal passthrough after cancel, active=%v pass=%q", active, string(pass))
	}

	// 3. 对端发起 5xCAN + 5xBS 取消并紧跟 shell 提示符
	var remoteCancelErr error
	zm2 := NewZmodemInterceptor(ZmodemCallbacks{
		OnDownloadStart: func(fileName string, size int64) (string, bool) {
			return filepath.Join(t.TempDir(), fileName), true
		},
		OnComplete: func(dir, fileName, savePath string, err error) {
			remoteCancelErr = err
		},
	})
	zm2.ProcessInbound(EncodeZmodemHeader(ZmodemFrame{Format: ZHEX, Type: ZRQINIT}), wb)
	meta := "abort_me.bin\x001024 0\x00"
	zm2.ProcessInbound(append(
		EncodeZmodemHeader(ZmodemFrame{Format: ZBIN32, Type: ZFILE}),
		EncodeZmodemSubpacket([]byte(meta), ZCRCW, true)...,
	), wb)

	abortChunk := append(ZmodemCancelSequence(), []byte("shell$ ")...)
	passAfterAbort, activeAfterAbort := zm2.ProcessInbound(abortChunk, wb)
	if activeAfterAbort || zm2.IsActive() {
		t.Fatalf("expected inactive after remote 5xCAN abort")
	}
	if !errors.Is(remoteCancelErr, ErrZmodemCancelled) {
		t.Fatalf("expected remote cancel callback ErrZmodemCancelled, got %v", remoteCancelErr)
	}
	if string(passAfterAbort) != "shell$ " {
		t.Fatalf("expected prompt passthrough after 5xCAN+5xBS, got %q", string(passAfterAbort))
	}
}
