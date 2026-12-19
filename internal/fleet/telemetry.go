package fleet

import (
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/process"
)

// UsagePair matches the controller's api/status shape for memory, disk, and swap.
type UsagePair struct {
	Current uint64 `json:"current"`
	Total   uint64 `json:"total"`
}

// NetCounters matches the controller's api/status shape for network counters.
type NetCounters struct {
	Sent  uint64 `json:"sent"`
	Recv  uint64 `json:"recv"`
	PSent uint64 `json:"psent"`
	PRecv uint64 `json:"precv"`
}

// DiskIOCounters matches the controller's api/status shape for disk I/O counters.
type DiskIOCounters struct {
	Read  uint64 `json:"read"`
	Write uint64 `json:"write"`
}

// SystemTelemetry carries host identity and version metadata.
type SystemTelemetry struct {
	HostName    string   `json:"hostName,omitempty"`
	CPUType     string   `json:"cpuType,omitempty"`
	CPUCount    int      `json:"cpuCount,omitempty"`
	IPv4        []string `json:"ipv4,omitempty"`
	IPv6        []string `json:"ipv6,omitempty"`
	AppVersion  string   `json:"appVersion,omitempty"`
	CoreVersion string   `json:"coreVersion,omitempty"`
	BootTime    uint64   `json:"bootTime,omitempty"`
}

// SingBoxStats matches the controller's api/status sbd.stats shape.
type SingBoxStats struct {
	NumGoroutine uint32 `json:"NumGoroutine,omitempty"`
	Alloc        uint64 `json:"Alloc,omitempty"`
	Uptime       uint32 `json:"Uptime,omitempty"`
}

// SingBoxTelemetry reports the node's sing-box runtime status.
type SingBoxTelemetry struct {
	Running     bool          `json:"running"`
	Maintenance bool          `json:"maintenance,omitempty"`
	Mode        string        `json:"mode,omitempty"`
	Stats       *SingBoxStats `json:"stats,omitempty"`
}

// Telemetry holds on-demand host and core metrics reported while a controller
// watch lease is active. Fields match the Home dashboard's api/status shape.
type Telemetry struct {
	CPU *float64          `json:"cpu,omitempty"`
	Mem *UsagePair        `json:"mem,omitempty"`
	Dsk *UsagePair        `json:"dsk,omitempty"`
	Swp *UsagePair        `json:"swp,omitempty"`
	Net *NetCounters      `json:"net,omitempty"`
	DIO *DiskIOCounters   `json:"dio,omitempty"`
	Sys *SystemTelemetry  `json:"sys,omitempty"`
	SBD *SingBoxTelemetry `json:"sbd,omitempty"`
	At  int64             `json:"at,omitempty"`
}

// TelemetryRequest is returned by the controller in Response while an operator
// is actively viewing this node on the dashboard.
type TelemetryRequest struct {
	Fields      []string `json:"fields,omitempty"`
	IntervalSec int      `json:"intervalSec,omitempty"`
}

var allowedTelemetryFields = map[string]bool{
	"cpu": true,
	"mem": true,
	"dsk": true,
	"dio": true,
	"swp": true,
	"net": true,
	"sys": true,
	"sbd": true,
}

// NormalizeTelemetryFields filters, deduplicates, and validates requested fields.
func NormalizeTelemetryFields(fields []string) []string {
	seen := make(map[string]bool, len(fields))
	out := make([]string, 0, len(fields))
	for _, raw := range fields {
		f := strings.TrimSpace(raw)
		if !allowedTelemetryFields[f] || seen[f] {
			continue
		}
		seen[f] = true
		out = append(out, f)
	}
	return out
}

// CollectTelemetry samples only the requested host metrics and attaches the
// caller-supplied sing-box runtime snapshot.
func CollectTelemetry(fields []string, sb SingBoxTelemetry, appVersion, coreVersion string) *Telemetry {
	norm := NormalizeTelemetryFields(fields)
	if len(norm) == 0 {
		return nil
	}
	out := &Telemetry{At: time.Now().Unix()}
	for _, f := range norm {
		switch f {
		case "cpu":
			if percents, err := cpu.Percent(0, false); err == nil && len(percents) > 0 {
				v := percents[0]
				out.CPU = &v
			}
		case "mem":
			if info, err := mem.VirtualMemory(); err == nil {
				out.Mem = &UsagePair{Current: info.Used, Total: info.Total}
			}
		case "dsk":
			if info, err := disk.Usage("/"); err == nil {
				out.Dsk = &UsagePair{Current: info.Used, Total: info.Total}
			}
		case "swp":
			if info, err := mem.SwapMemory(); err == nil {
				out.Swp = &UsagePair{Current: info.Used, Total: info.Total}
			}
		case "dio":
			if stats, err := disk.IOCounters(); err == nil && len(stats) > 0 {
				var readBytes, writeBytes uint64
				for _, s := range stats {
					readBytes += s.ReadBytes
					writeBytes += s.WriteBytes
				}
				out.DIO = &DiskIOCounters{Read: readBytes, Write: writeBytes}
			}
		case "net":
			if stats, err := net.IOCounters(false); err == nil && len(stats) > 0 {
				s := stats[0]
				out.Net = &NetCounters{
					Sent:  s.BytesSent,
					Recv:  s.BytesRecv,
					PSent: s.PacketsSent,
					PRecv: s.PacketsRecv,
				}
			}
		case "sys":
			sys := &SystemTelemetry{
				CPUCount:    runtime.NumCPU(),
				AppVersion:  appVersion,
				CoreVersion: coreVersion,
			}
			sys.HostName, _ = os.Hostname()
			if cpuInfo, err := cpu.Info(); err == nil && len(cpuInfo) > 0 {
				sys.CPUType = cpuInfo[0].ModelName
			}
			sys.BootTime, _ = host.BootTime()
			ipv4 := make([]string, 0)
			ipv6 := make([]string, 0)
			if ifaces, err := net.Interfaces(); err == nil {
				for _, iface := range ifaces {
					isUp := false
					isLoop := false
					for _, flag := range iface.Flags {
						if flag == "up" {
							isUp = true
						}
						if flag == "loopback" {
							isLoop = true
						}
					}
					if !isUp || isLoop {
						continue
					}
					for _, addr := range iface.Addrs {
						if strings.Contains(addr.Addr, ".") {
							ipv4 = append(ipv4, addr.Addr)
						} else if !strings.HasPrefix(addr.Addr, "fe80::") {
							ipv6 = append(ipv6, addr.Addr)
						}
					}
				}
			}
			sys.IPv4 = ipv4
			sys.IPv6 = ipv6
			out.Sys = sys
		case "sbd":
			copySB := sb
			out.SBD = &copySB
		}
	}
	return out
}

// ProcessMemoryRSS returns the resident set size (bytes) of pid if readable.
func ProcessMemoryRSS(pid int) uint64 {
	if pid <= 0 {
		return 0
	}
	p, err := process.NewProcess(int32(pid))
	if err != nil {
		return 0
	}
	info, err := p.MemoryInfo()
	if err != nil || info == nil {
		return 0
	}
	return info.RSS
}
