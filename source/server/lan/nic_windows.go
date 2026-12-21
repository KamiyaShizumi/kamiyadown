//go:build windows

package lan

import (
	"net"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	ifTypeEthernetCsmacd = 6
	ifTypeSoftwareLoop   = 24
	ifTypePropVirtual    = 53
	ifTypeIEEE80211     = 71
	ifTypeTunnel         = 131

	ndisPhysMediumWirelessLAN  = 1
	ndisPhysMediumNative80211  = 9

	wlanIntfOpcodeCurrentConnection = 7
	wlanInterfaceStateConnected     = 1

	maxSaneLinkSpeedBps = uint64(1_000_000_000_000) // 1 Tbps sanity guard against sentinel values
)

var (
	modWlanAPI             = windows.NewLazySystemDLL("wlanapi.dll")
	procWlanOpenHandle     = modWlanAPI.NewProc("WlanOpenHandle")
	procWlanCloseHandle    = modWlanAPI.NewProc("WlanCloseHandle")
	procWlanQueryInterface = modWlanAPI.NewProc("WlanQueryInterface")
	procWlanFreeMemory     = modWlanAPI.NewProc("WlanFreeMemory")
)

type dot11SSID struct {
	uSSIDLength uint32
	ucSSID      [32]byte
}

type wlanAssociationAttributes struct {
	dot11Ssid         dot11SSID
	dot11BssType      uint32
	dot11Bssid        [6]byte
	dot11PhyType      uint32
	uDot11PhyIndex    uint32
	wlanSignalQuality uint32
	ulRxRate          uint32
	ulTxRate          uint32
}

type wlanSecurityAttributes struct {
	bSecurityEnabled     int32
	bOneXEnabled         int32
	dot11AuthAlgorithm   uint32
	dot11CipherAlgorithm uint32
}

type wlanConnectionAttributes struct {
	isState                   uint32
	wlanConnectionMode        uint32
	strProfileName            [256]uint16
	wlanAssociationAttributes wlanAssociationAttributes
	wlanSecurityAttributes    wlanSecurityAttributes
}

func saneLinkSpeedMbps(bps uint64) float64 {
	if bps == 0 || bps == ^uint64(0) || bps > maxSaneLinkSpeedBps {
		return 0
	}
	return float64(bps) / 1_000_000.0
}

func inspectInterfaceMetadata(iface net.Interface) interfaceMetadata {
	if iface.Flags&net.FlagLoopback != 0 {
		return interfaceMetadata{
			NetworkName:    "本机回环",
			ConnectionType: "loopback",
		}
	}
	row := windows.MibIfRow2{
		InterfaceIndex: uint32(iface.Index),
	}
	if err := windows.GetIfEntry2Ex(windows.MibIfEntryNormalWithoutStatistics, &row); err != nil {
		return interfaceMetadata{
			NetworkName:    iface.Name,
			ConnectionType: "unknown",
		}
	}

	alias := strings.TrimSpace(windows.UTF16ToString(row.Alias[:]))
	desc := strings.TrimSpace(windows.UTF16ToString(row.Description[:]))
	if alias == "" {
		alias = iface.Name
	}

	meta := interfaceMetadata{
		NetworkName:    alias,
		Description:    desc,
		ConnectionType: "unknown",
	}

	switch {
	case row.Type == ifTypeSoftwareLoop:
		meta.ConnectionType = "loopback"
		meta.NetworkName = "本机回环"
		return meta
	case row.Type == ifTypeTunnel || row.Type == ifTypePropVirtual || row.TunnelType != 0:
		meta.ConnectionType = "virtual"
		return meta
	case row.Type == ifTypeIEEE80211 || row.PhysicalMediumType == ndisPhysMediumNative80211 || row.PhysicalMediumType == ndisPhysMediumWirelessLAN:
		meta.ConnectionType = "wifi"
		meta.RxLinkSpeedMbps = saneLinkSpeedMbps(row.ReceiveLinkSpeed)
		meta.TxLinkSpeedMbps = saneLinkSpeedMbps(row.TransmitLinkSpeed)
		ssid, profile, rxKbps, txKbps := queryWiFiInfo(row.InterfaceGuid)
		if ssid != "" {
			meta.NetworkName = ssid
		} else if profile != "" {
			meta.NetworkName = profile
		} else {
			meta.NetworkName = "未知"
		}
		if meta.RxLinkSpeedMbps == 0 && rxKbps > 0 {
			meta.RxLinkSpeedMbps = float64(rxKbps) / 1000.0
		}
		if meta.TxLinkSpeedMbps == 0 && txKbps > 0 {
			meta.TxLinkSpeedMbps = float64(txKbps) / 1000.0
		}
		return meta
	case row.Type == ifTypeEthernetCsmacd:
		descLower := strings.ToLower(desc)
		isHardware := row.InterfaceAndOperStatusFlags&0x01 != 0
		if !isHardware && (strings.Contains(descLower, "hyper-v") || strings.Contains(descLower, "virtual") || strings.Contains(descLower, "tap") || strings.Contains(descLower, "loopback")) {
			meta.ConnectionType = "virtual"
		} else {
			meta.ConnectionType = "wired"
		}
		meta.RxLinkSpeedMbps = saneLinkSpeedMbps(row.ReceiveLinkSpeed)
		meta.TxLinkSpeedMbps = saneLinkSpeedMbps(row.TransmitLinkSpeed)
		return meta
	default:
		meta.RxLinkSpeedMbps = saneLinkSpeedMbps(row.ReceiveLinkSpeed)
		meta.TxLinkSpeedMbps = saneLinkSpeedMbps(row.TransmitLinkSpeed)
		return meta
	}
}

func queryWiFiInfo(guid windows.GUID) (ssid, profile string, rxKbps, txKbps uint32) {
	if err := modWlanAPI.Load(); err != nil {
		return "", "", 0, 0
	}
	var negotiatedVersion uint32
	var clientHandle uintptr
	ret, _, _ := procWlanOpenHandle.Call(
		uintptr(2),
		0,
		uintptr(unsafe.Pointer(&negotiatedVersion)),
		uintptr(unsafe.Pointer(&clientHandle)),
	)
	if ret != 0 || clientHandle == 0 {
		return "", "", 0, 0
	}
	defer procWlanCloseHandle.Call(clientHandle, 0)

	var dataSize uint32
	var attrs *wlanConnectionAttributes
	var opcodeValueType uint32
	ret, _, _ = procWlanQueryInterface.Call(
		clientHandle,
		uintptr(unsafe.Pointer(&guid)),
		uintptr(wlanIntfOpcodeCurrentConnection),
		0,
		uintptr(unsafe.Pointer(&dataSize)),
		uintptr(unsafe.Pointer(&attrs)),
		uintptr(unsafe.Pointer(&opcodeValueType)),
	)
	if ret != 0 || attrs == nil {
		return "", "", 0, 0
	}
	defer procWlanFreeMemory.Call(uintptr(unsafe.Pointer(attrs)))

	if uintptr(dataSize) < unsafe.Sizeof(wlanConnectionAttributes{}) {
		return "", "", 0, 0
	}
	if attrs.isState != wlanInterfaceStateConnected {
		return "", "", 0, 0
	}
	assoc := attrs.wlanAssociationAttributes
	if assoc.dot11Ssid.uSSIDLength > 0 && assoc.dot11Ssid.uSSIDLength <= 32 {
		ssid = strings.TrimSpace(string(assoc.dot11Ssid.ucSSID[:assoc.dot11Ssid.uSSIDLength]))
	}
	profile = strings.TrimSpace(windows.UTF16ToString(attrs.strProfileName[:]))
	return ssid, profile, assoc.ulRxRate, assoc.ulTxRate
}
