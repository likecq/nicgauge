package main

import (
	"fmt"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

// MIB_IF_ROW2 on Windows amd64 is 1352 bytes. Go's amd64 alignment matches
// the MSVC layout, so InOctets/OutOctets are the same 64-bit counters Windows
// shows for the adapter. A 32-bit build inserts different padding and would
// read the wrong fields.

type mibIfRow2 struct {
	InterfaceLuid               uint64
	InterfaceIndex              uint32
	InterfaceGUID               [16]byte
	Alias                       [257]uint16
	Description                 [257]uint16
	PhysicalAddressLength       uint32
	PhysicalAddress             [32]byte
	PermanentPhysicalAddress    [32]byte
	Mtu                         uint32
	Type                        uint32
	TunnelType                  uint32
	MediaType                   uint32
	PhysicalMediumType          uint32
	AccessType                  uint32
	DirectionType               uint32
	InterfaceAndOperStatusFlags uint8
	OperStatus                  uint32
	AdminStatus                 uint32
	MediaConnectState           uint32
	NetworkGUID                 [16]byte
	ConnectionType              uint32
	TransmitLinkSpeed           uint64
	ReceiveLinkSpeed            uint64
	InOctets                    uint64
	InUcastPkts                 uint64
	InNUcastPkts                uint64
	InDiscards                  uint64
	InErrors                    uint64
	InUnknownProtos             uint64
	InUcastOctets               uint64
	InMulticastOctets           uint64
	InBroadcastOctets           uint64
	OutOctets                   uint64
	OutUcastPkts                uint64
	OutNUcastPkts               uint64
	OutDiscards                 uint64
	OutErrors                   uint64
	OutUcastOctets              uint64
	OutMulticastOctets          uint64
	OutBroadcastOctets          uint64
	OutQLen                     uint64
}

const (
	mibIfRow2Size   = 1352
	ifOperStatusUp  = 1
	inOctetsOffset  = 1208
	outOctetsOffset = 1280
)

var (
	iphlpapi         = syscall.NewLazyDLL("iphlpapi.dll")
	procGetIfTable2  = iphlpapi.NewProc("GetIfTable2")
	procFreeMibTable = iphlpapi.NewProc("FreeMibTable")
)

func init() {
	if unsafe.Sizeof(mibIfRow2{}) != mibIfRow2Size {
		panic(fmt.Sprintf("MIB_IF_ROW2 size %d, want %d; build with GOARCH=amd64", unsafe.Sizeof(mibIfRow2{}), mibIfRow2Size))
	}
	if unsafe.Offsetof(mibIfRow2{}.InOctets) != inOctetsOffset || unsafe.Offsetof(mibIfRow2{}.OutOctets) != outOctetsOffset {
		panic(fmt.Sprintf("counter offset mismatch in=%d out=%d", unsafe.Offsetof(mibIfRow2{}.InOctets), unsafe.Offsetof(mibIfRow2{}.OutOctets)))
	}
}

type nicSnapshot struct {
	Index       uint32
	Alias       string
	Description string
	MAC         [6]byte
	MACLen      uint32
	Flags       uint8
	OperUp      bool
	LinkBits    uint64
	InOctets    uint64
	OutOctets   uint64
}

func readNICTable() ([]nicSnapshot, error) {
	var table uintptr
	r, _, callErr := procGetIfTable2.Call(uintptr(unsafe.Pointer(&table)))
	if r != 0 {
		if callErr != syscall.Errno(0) {
			return nil, fmt.Errorf("GetIfTable2: %d (%v)", r, callErr)
		}
		return nil, fmt.Errorf("GetIfTable2: %d", r)
	}
	defer procFreeMibTable.Call(table)

	num := *(*uint32)(unsafe.Pointer(table))
	if num == 0 || num > 4096 {
		return nil, fmt.Errorf("GetIfTable2 returned %d interfaces", num)
	}
	// NumEntries is 4 bytes; the row array is 8-byte aligned.
	base := table + 8
	out := make([]nicSnapshot, 0, num)
	for i := uint32(0); i < num; i++ {
		row := *(*mibIfRow2)(unsafe.Pointer(base + uintptr(i)*mibIfRow2Size))
		snap := nicSnapshot{
			Index:       row.InterfaceIndex,
			Alias:       utf16Z(row.Alias[:]),
			Description: utf16Z(row.Description[:]),
			MACLen:      row.PhysicalAddressLength,
			Flags:       row.InterfaceAndOperStatusFlags,
			OperUp:      row.OperStatus == ifOperStatusUp,
			LinkBits:    row.ReceiveLinkSpeed,
			InOctets:    row.InOctets,
			OutOctets:   row.OutOctets,
		}
		if snap.MACLen > 0 && snap.MACLen <= 6 {
			copy(snap.MAC[:], row.PhysicalAddress[:snap.MACLen])
		}
		out = append(out, snap)
	}
	return out, nil
}

func utf16Z(chars []uint16) string {
	n := 0
	for n < len(chars) && chars[n] != 0 {
		n++
	}
	return string(utf16.Decode(chars[:n]))
}

func findActiveNIC(rows []nicSnapshot) (nicSnapshot, error) {
	if idx, ok := bestInterfaceIndex(); ok {
		if row, ok := hardwareByIndex(rows, idx); ok {
			return row, nil
		}
	}
	for i := range rows {
		row := &rows[i]
		if !isRealAdapter(row) || row.LinkBits == 0 {
			continue
		}
		if ipv4ForNIC(*row) != nil {
			return *row, nil
		}
	}
	return nicSnapshot{}, fmt.Errorf("没有找到正在使用的上网网卡")
}

func hardwareByIndex(rows []nicSnapshot, index uint32) (nicSnapshot, bool) {
	var loose *nicSnapshot
	for i := range rows {
		row := &rows[i]
		if row.Index != index {
			continue
		}
		if isRealAdapter(row) {
			return *row, true
		}
		if loose == nil && row.OperUp && row.Flags&0x2 == 0 {
			loose = row
		}
	}
	if loose != nil {
		return *loose, true
	}
	return nicSnapshot{}, false
}

func isRealAdapter(row *nicSnapshot) bool {
	if !row.OperUp || row.Flags&0x1 == 0 || row.Flags&0x2 != 0 {
		return false
	}
	if strings.Contains(row.Alias, "-") {
		return false
	}
	text := strings.ToLower(row.Alias + " " + row.Description)
	for _, skip := range []string{
		"loopback", "teredo", "isatap", "tunnel", "miniport",
		"bluetooth", "debug", "virtual", "vpn", "pseudo",
	} {
		if strings.Contains(text, skip) {
			return false
		}
	}
	return true
}

func bestInterfaceIndex() (uint32, bool) {
	proc := iphlpapi.NewProc("GetBestInterface")
	// IPAddr is network byte order. On little-endian this is the inet_addr layout.
	targets := []uint32{
		ip4(223, 5, 5, 5),
		ip4(119, 29, 29, 29),
		ip4(8, 8, 8, 8),
	}
	for _, dest := range targets {
		var idx uint32
		r, _, _ := proc.Call(uintptr(dest), uintptr(unsafe.Pointer(&idx)))
		if r == 0 && idx != 0 {
			return idx, true
		}
	}
	return 0, false
}

func ip4(a, b, c, d byte) uint32 {
	return uint32(a) | uint32(b)<<8 | uint32(c)<<16 | uint32(d)<<24
}

func counterByIndex(index uint32) (inOctets, outOctets uint64, err error) {
	rows, err := readNICTable()
	if err != nil {
		return 0, 0, err
	}
	for _, row := range rows {
		if row.Index == index {
			return row.InOctets, row.OutOctets, nil
		}
	}
	return 0, 0, fmt.Errorf("网卡 index %d 不在 GetIfTable2 里", index)
}
