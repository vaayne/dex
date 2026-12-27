package resources

import (
	"encoding/binary"
	"sync"

	"github.com/ebitengine/purego"
	"golang.org/x/net/route"
	"golang.org/x/sys/unix"
)

// Keep one send right for the process. Calling mach_host_self on every
// sample would retain another reference on each call.
var machHost = sync.OnceValues(func() (uint32, func(uint32, int32, *uint32, *uint32) int32) {
	var self func() uint32
	var stats func(uint32, int32, *uint32, *uint32) int32
	purego.RegisterLibFunc(&self, purego.RTLD_DEFAULT, "mach_host_self")
	purego.RegisterLibFunc(&stats, purego.RTLD_DEFAULT, "host_statistics")
	return self(), stats
})

func collect(s *Snapshot) {
	if v, err := unix.Sysctl("kern.osproductversion"); err == nil {
		s.System = "macOS " + v
	}
	s.Processor, _ = unix.Sysctl("machdep.cpu.brand_string")
	host, stats := machHost()
	// HOST_CPU_LOAD_INFO has user, system, idle and nice ticks.
	var ticks [4]uint32
	if stats(host, 3, &ticks[0], new(uint32(len(ticks)))) == 0 {
		busy := uint64(ticks[0]) + uint64(ticks[1]) + uint64(ticks[3])
		s.BusyTicks = new(busy)
		s.TotalTicks = new(busy + uint64(ticks[2]))
	}
	if total, err := unix.SysctlUint64("hw.memsize"); err == nil {
		s.MemoryTotal = new(total)
		// HOST_VM_INFO starts with free, active and inactive page counts.
		var vm [32]uint32
		if stats(host, 2, &vm[0], new(uint32(len(vm)))) == 0 {
			if pageSize := unix.Getpagesize(); pageSize > 0 {
				available := (uint64(vm[0]) + uint64(vm[2])) * uint64(pageSize)
				if available <= total {
					s.MemoryUsed = new(total - available)
				}
			}
		}
	}
	data, err := route.FetchRIB(unix.AF_UNSPEC, unix.NET_RT_IFLIST2, 0)
	if err != nil {
		return
	}
	for len(data) >= 4 {
		size := int(binary.NativeEndian.Uint16(data))
		if size < 4 || size > len(data) {
			return
		}
		msg := data[:size]
		data = data[size:]
		if msg[3] != unix.RTM_IFINFO2 || size < unix.SizeofIfMsghdr2 {
			continue
		}
		// The kernel aligns if_data64 at byte 32 in if_msghdr2.
		if binary.NativeEndian.Uint32(msg[8:])&unix.IFF_LOOPBACK != 0 {
			continue
		}
		var iface unix.IfData64
		if _, err := binary.Decode(msg[32:], binary.NativeEndian, &iface); err == nil {
			s.addTraffic(iface.Ibytes, iface.Obytes)
		}
	}
}
