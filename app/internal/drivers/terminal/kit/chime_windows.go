//go:build windows

package termkit

import (
	"encoding/binary"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	sndAsync     = 0x0001
	sndNoDefault = 0x0002
	sndMemory    = 0x0004
	sndFilename  = 0x00020000
)

var (
	winmmDLL            = windows.NewLazySystemDLL("winmm.dll")
	procPlaySoundW      = winmmDLL.NewProc("PlaySoundW")
	gentleChimeOnce     sync.Once
	gentleChimeWAVBytes []byte
)

// BuildGentleChimeWAV 在内存中合成一段 ~190ms、低音量柔和双音风铃 WAV（零磁盘依赖、护耳不刺耳）
func BuildGentleChimeWAV() []byte {
	const (
		sampleRate = 22050
		durationMs = 190
		numSamples = sampleRate * durationMs / 1000
		dataBytes  = numSamples * 2
		amp        = 0.16
	)

	buf := make([]byte, 44+dataBytes)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataBytes))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1)
	binary.LittleEndian.PutUint16(buf[22:24], 1)
	binary.LittleEndian.PutUint32(buf[24:28], sampleRate)
	binary.LittleEndian.PutUint32(buf[28:32], sampleRate*2)
	binary.LittleEndian.PutUint16(buf[32:34], 2)
	binary.LittleEndian.PutUint16(buf[34:36], 16)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataBytes))

	// 温润双音风铃：C6 (1046.5Hz) -> E6 (1318.5Hz) 轻柔叠韵，带快速平滑起音与自然指数余韵
	const (
		freq1     = 1046.50
		freq2     = 1318.51
		note2At   = 0.068
		twoPi     = 2 * math.Pi
		attackSec = 0.008
	)

	for i := 0; i < numSamples; i++ {
		t := float64(i) / float64(sampleRate)
		var sample float64

		env1 := math.Exp(-t * 22.0)
		if t < attackSec {
			env1 *= t / attackSec
		}
		sample += (0.82*math.Sin(twoPi*freq1*t) + 0.18*math.Sin(twoPi*freq1*2*t)) * env1

		if t >= note2At {
			dt := t - note2At
			env2 := math.Exp(-dt * 19.0)
			if dt < attackSec {
				env2 *= dt / attackSec
			}
			sample += (0.85*math.Sin(twoPi*freq2*dt) + 0.15*math.Sin(twoPi*freq2*2*dt)) * env2
		}

		remain := float64(numSamples-1-i) / float64(sampleRate)
		if remain < 0.012 {
			sample *= remain / 0.012
		}

		v := sample * amp
		if v > 0.95 {
			v = 0.95
		} else if v < -0.95 {
			v = -0.95
		}
		binary.LittleEndian.PutUint16(buf[44+i*2:44+i*2+2], uint16(int16(v*32767)))
	}
	return buf
}

// PlayGentleChime 异步播放一段极轻柔的内存风铃提示音（永不阻塞 UI 线程）
func PlayGentleChime() {
	gentleChimeOnce.Do(func() {
		gentleChimeWAVBytes = BuildGentleChimeWAV()
	})
	if len(gentleChimeWAVBytes) < 44 {
		return
	}
	go func() {
		if procPlaySoundW.Find() != nil {
			return
		}
		ptr := uintptr(unsafe.Pointer(&gentleChimeWAVBytes[0]))
		_, _, _ = procPlaySoundW.Call(ptr, 0, sndMemory|sndAsync|sndNoDefault)
	}()
}

// PlayBellSound 从用户配置的自定义本地 WAV 音效数组中过滤出有效文件并随机异步播放一条；
// 若数组为空或所有路径均不存在，则无缝回退至内置柔和风铃 PlayGentleChime（永不阻塞 UI 线程）。
func PlayBellSound(customWAVs []string) {
	valid := filterValidLocalWAVPaths(customWAVs, os.LookupEnv)
	if len(valid) == 0 {
		PlayGentleChime()
		return
	}
	chosen := valid[rand.IntN(len(valid))]
	go func(wavPath string) {
		if procPlaySoundW.Find() != nil {
			PlayGentleChime()
			return
		}
		utf16Ptr, err := windows.UTF16PtrFromString(wavPath)
		if err != nil {
			PlayGentleChime()
			return
		}
		r, _, _ := procPlaySoundW.Call(uintptr(unsafe.Pointer(utf16Ptr)), 0, sndFilename|sndAsync|sndNoDefault)
		runtime.KeepAlive(utf16Ptr)
		if r == 0 {
			PlayGentleChime()
		}
	}(chosen)
}

func filterValidLocalWAVPaths(paths []string, lookupEnv func(string) (string, bool)) []string {
	if len(paths) == 0 {
		return nil
	}
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	valid := make([]string, 0, len(paths))
	seen := make(map[string]bool, len(paths))
	for _, raw := range paths {
		s := strings.TrimSpace(strings.Trim(raw, `"'`))
		if s == "" {
			continue
		}
		expanded := expandWindowsEnvVars(s, lookupEnv)
		if strings.Contains(expanded, "$") {
			expanded = os.Expand(expanded, func(k string) string {
				if v, ok := lookupEnv(k); ok {
					return v
				}
				return ""
			})
		}
		expanded = strings.TrimSpace(expanded)
		if expanded == "" || isUNCPath(expanded) {
			continue
		}
		clean := filepath.Clean(expanded)
		if !strings.EqualFold(filepath.Ext(clean), ".wav") {
			continue
		}
		key := strings.ToLower(clean)
		if seen[key] {
			continue
		}
		info, err := os.Stat(clean)
		if err != nil || info.IsDir() {
			continue
		}
		seen[key] = true
		valid = append(valid, clean)
	}
	return valid
}
