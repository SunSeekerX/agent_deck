//go:build windows

package winclean

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestMSIEnumerationThreadAffinity(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var firstThread uint32
	references := 0
	err := collectMSIApiReferences(ctx, func(string) {
		thread := windows.GetCurrentThreadId()
		if firstThread == 0 {
			firstThread = thread
		} else if thread != firstThread {
			t.Errorf("MSI enumeration moved from thread %d to %d", firstThread, thread)
		}
		references++
		runtime.Gosched()
		time.Sleep(time.Millisecond)
		if after := windows.GetCurrentThreadId(); after != thread {
			t.Errorf("MSI enumeration resumed on a different thread: %d -> %d", thread, after)
		}
	})
	if err != nil {
		if strings.Contains(err.Error(), "MsiEnumProductsExW code 5") {
			t.Skip("all-user MSI enumeration requires elevation")
		}
		t.Fatal(err)
	}
	if references < 2 {
		t.Skipf("not enough registered MSI references: %d", references)
	}
	t.Logf("enumerated %d MSI references on Windows thread %d", references, firstThread)
}

func TestMSIMutexProbeReleasesOwnership(t *testing.T) {
	name := fmt.Sprintf(`Local\agent_deck_msi_test_%d_%d`, os.Getpid(), time.Now().UnixNano())
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		t.Fatal(err)
	}
	mutex, err := windows.CreateMutex(nil, false, ptr)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(mutex)
	if blocked, reason := checkMSIMutex(name); blocked {
		t.Fatalf("idle mutex rejected: %s", reason)
	}

	ready := make(chan error, 1)
	release, exited := make(chan struct{}), make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(exited)
		status, err := windows.WaitForSingleObject(mutex, 2000)
		if err != nil || status != windows.WAIT_OBJECT_0 {
			ready <- fmt.Errorf("acquire mutex: status=%d error=%v", status, err)
			return
		}
		ready <- nil
		<-release
		_, _, _ = procReleaseMutex.Call(uintptr(mutex))
	}()
	if err := <-ready; err != nil {
		close(release)
		t.Fatal(err)
	}
	blocked, _ := checkMSIMutex(name)
	close(release)
	<-exited
	if !blocked {
		t.Fatal("mutex owned by another thread was not blocked")
	}
	if blocked, reason := checkMSIMutex(name); blocked {
		t.Fatalf("probe retained mutex ownership after returning: %s", reason)
	}
}

func TestMSIMutexAbandonedOwner(t *testing.T) {
	if name := os.Getenv("AGENT_DECK_TEST_ABANDON_MUTEX"); name != "" {
		runtime.LockOSThread()
		ptr, _ := windows.UTF16PtrFromString(name)
		h, _, _ := procOpenMutexW.Call(synchronizeAccess, 0, uintptr(unsafe.Pointer(ptr)))
		if h == 0 {
			os.Exit(2)
		}
		status, err := windows.WaitForSingleObject(windows.Handle(h), 3000)
		if err != nil || status != windows.WAIT_OBJECT_0 {
			os.Exit(3)
		}
		os.Exit(0)
	}
	name := fmt.Sprintf(`Local\agent_deck_msi_abandoned_%d_%d`, os.Getpid(), time.Now().UnixNano())
	ptr, _ := windows.UTF16PtrFromString(name)
	mutex, err := windows.CreateMutex(nil, false, ptr)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(mutex)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestMSIMutexAbandonedOwner$")
	cmd.Env = append(os.Environ(), "AGENT_DECK_TEST_ABANDON_MUTEX="+name)
	if err := cmd.Run(); err != nil {
		t.Fatalf("mutex owner helper failed: %v", err)
	}
	if blocked, reason := checkMSIMutex(name); !blocked || !strings.Contains(reason, "abandoned") {
		t.Fatalf("abandoned mutex was not reported: %v %q", blocked, reason)
	}
	if blocked, reason := checkMSIMutex(name); blocked {
		t.Fatalf("probe retained abandoned mutex ownership: %s", reason)
	}
}
