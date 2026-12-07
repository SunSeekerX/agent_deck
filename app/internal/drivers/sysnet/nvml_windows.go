//go:build windows

package sysnet

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	nvmlSuccess        uintptr = 0
	nvmlTemperatureGPU uintptr = 0
)

type nvmlMemory struct {
	Total uint64
	Free  uint64
	Used  uint64
}

type nvmlUtilization struct {
	GPU    uint32
	Memory uint32
}

type nvmlRuntime struct {
	mu           sync.Mutex
	initOnce     sync.Once
	ready        bool
	smiOnce      sync.Once
	smiFallback  GPUSnapshot
	procCount    *windows.LazyProc
	procHandle   *windows.LazyProc
	procName     *windows.LazyProc
	procMemInfo  *windows.LazyProc
	procUtil     *windows.LazyProc
	procTemp     *windows.LazyProc
	cachedDevice uintptr
	hasDevice    bool
}

var winNVML nvmlRuntime

func (n *nvmlRuntime) ensureInit() bool {
	n.initOnce.Do(func() {
		dll := loadNVMLDLL()
		if dll == nil {
			return
		}
		initProc := dll.NewProc("nvmlInit_v2")
		if initProc.Find() != nil {
			initProc = dll.NewProc("nvmlInit")
			if initProc.Find() != nil {
				return
			}
		}
		procCount := dll.NewProc("nvmlDeviceGetCount_v2")
		procHandle := dll.NewProc("nvmlDeviceGetHandleByIndex_v2")
		procName := dll.NewProc("nvmlDeviceGetName")
		procMemInfo := dll.NewProc("nvmlDeviceGetMemoryInfo")
		procUtil := dll.NewProc("nvmlDeviceGetUtilizationRates")
		procTemp := dll.NewProc("nvmlDeviceGetTemperature")
		if procCount.Find() != nil || procHandle.Find() != nil || procMemInfo.Find() != nil {
			return
		}
		if ret, _, _ := initProc.Call(); ret != nvmlSuccess {
			return
		}
		n.procCount = procCount
		n.procHandle = procHandle
		n.procName = procName
		n.procMemInfo = procMemInfo
		n.procUtil = procUtil
		n.procTemp = procTemp
		n.ready = true
	})
	return n.ready
}

func loadNVMLDLL() *windows.LazyDLL {
	sysDLL := windows.NewLazySystemDLL("nvml.dll")
	if sysDLL.Load() == nil {
		return sysDLL
	}
	if pf := os.Getenv("ProgramFiles"); pf != "" {
		cand := filepath.Join(pf, "NVIDIA Corporation", "NVSMI", "nvml.dll")
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			alt := windows.NewLazyDLL(cand)
			if alt.Load() == nil {
				return alt
			}
		}
	}
	return nil
}

func (n *nvmlRuntime) probe() (GPUSnapshot, bool) {
	if !n.ensureInit() {
		return GPUSnapshot{}, false
	}

	n.mu.Lock()
	defer n.mu.Unlock()

	var dev uintptr
	if n.hasDevice {
		dev = n.cachedDevice
	} else {
		var count uint32
		if ret, _, _ := n.procCount.Call(uintptr(unsafe.Pointer(&count))); ret != nvmlSuccess || count == 0 {
			return GPUSnapshot{}, true
		}
		if ret, _, _ := n.procHandle.Call(0, uintptr(unsafe.Pointer(&dev))); ret != nvmlSuccess || dev == 0 {
			return GPUSnapshot{}, true
		}
		n.cachedDevice = dev
		n.hasDevice = true
	}

	var mem nvmlMemory
	if ret, _, _ := n.procMemInfo.Call(dev, uintptr(unsafe.Pointer(&mem))); ret != nvmlSuccess {
		// Device handle may have been invalidated (e.g. driver reset); drop cached handle for next probe.
		n.hasDevice = false
		n.cachedDevice = 0
		return GPUSnapshot{}, false
	}

	var name string
	if n.procName != nil && n.procName.Find() == nil {
		var nameBuf [96]byte
		if ret, _, _ := n.procName.Call(dev, uintptr(unsafe.Pointer(&nameBuf[0])), uintptr(len(nameBuf))); ret == nvmlSuccess {
			name = parseCStringBytes(nameBuf[:])
		}
	}

	var util nvmlUtilization
	if n.procUtil != nil && n.procUtil.Find() == nil {
		_, _, _ = n.procUtil.Call(dev, uintptr(unsafe.Pointer(&util)))
	}

	var tempC uint32
	if n.procTemp != nil && n.procTemp.Find() == nil {
		_, _, _ = n.procTemp.Call(dev, nvmlTemperatureGPU, uintptr(unsafe.Pointer(&tempC)))
	}

	return buildGPUSnapshotFromNVML(name, mem.Used, mem.Total, util.GPU, tempC), true
}

func probeNvidiaGPUWin(parent context.Context) GPUSnapshot {
	if snap, ok := winNVML.probe(); ok {
		return snap
	}
	// One-shot fallback to nvidia-smi.exe only when nvml.dll fails to load or initialize.
	winNVML.smiOnce.Do(func() {
		winNVML.smiFallback = probeNvidiaGPUViaSMIWin(parent)
	})
	return winNVML.smiFallback
}

func probeNvidiaGPUViaSMIWin(parent context.Context) GPUSnapshot {
	exe, err := exec.LookPath("nvidia-smi")
	if err != nil {
		return GPUSnapshot{}
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 2500*time.Millisecond)
	defer cancel()

	cmd := exec.CommandContext(ctx, exe,
		"--query-gpu=name,memory.used,memory.total,utilization.gpu,temperature.gpu",
		"--format=csv,noheader,nounits",
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return GPUSnapshot{}
	}
	return ParseNvidiaSMIOutput(out.String())
}
