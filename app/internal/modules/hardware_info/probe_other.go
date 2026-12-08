//go:build !windows

package hardwareinfo

import (
	"context"
	"net"
	"os"
	"runtime"
	"strings"
	"time"
)

type fallbackHardwareProber struct{}

func newPlatformProber() platformProber {
	return &fallbackHardwareProber{}
}

func (p *fallbackHardwareProber) Scan(_ context.Context) (HardwareSnapshot, error) {
	hostName, _ := os.Hostname()
	var nics []NetworkAdapterInfo
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if (iface.Flags & net.FlagLoopback) != 0 {
				continue
			}
			status := "down"
			if (iface.Flags & net.FlagUp) != 0 {
				status = "up"
			}
			var ipv4, ipv6 []string
			if addrs, err := iface.Addrs(); err == nil {
				for _, a := range addrs {
					if ipNet, ok := a.(*net.IPNet); ok {
						if ip4 := ipNet.IP.To4(); ip4 != nil {
							ipv4 = append(ipv4, ip4.String())
						} else if !ipNet.IP.IsLinkLocalUnicast() {
							ipv6 = append(ipv6, ipNet.IP.String())
						}
					}
				}
			}
			nics = append(nics, NetworkAdapterInfo{
				Name:     iface.Name,
				Type:     "ethernet",
				Status:   status,
				MAC:      strings.ToUpper(iface.HardwareAddr.String()),
				IPv4:     ipv4,
				IPv6:     ipv6,
				Physical: true,
			})
		}
	}
	return HardwareSnapshot{
		ScannedAt: time.Now(),
		ElapsedMs: 1,
		HostName:  hostName,
		Platform:  runtime.GOOS + "/" + runtime.GOARCH,
		OS: OSInfo{
			ProductName: runtime.GOOS,
			Arch:        runtime.GOARCH,
		},
		CPU: CPUInfo{
			Name:          runtime.GOARCH + " CPU",
			Architecture:  runtime.GOARCH,
			PhysicalCores: runtime.NumCPU(),
			LogicalCores:  runtime.NumCPU(),
		},
		Networks: nics,
		Battery:  BatteryInfo{ACOnline: true},
	}, nil
}

func (p *fallbackHardwareProber) SampleLive(_ context.Context) LiveTelemetry {
	return LiveTelemetry{
		SampledAt: time.Now(),
		Battery:   BatteryInfo{ACOnline: true},
	}
}
