package canon

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
	"time"

	"airshutter/pkg/ptpip"
)

// Standard ISO-15740 Storage & Canon EOS Event opcodes (100% read-only).
const (
	OpGetStorageIDs      uint16 = 0x1004
	OpGetStorageInfo     uint16 = 0x1005
	OpGetDevicePropValue uint16 = 0x1015
	OpCanonSetRemoteMode uint16 = 0x9114
	OpCanonSetEventMode  uint16 = 0x9115
	OpCanonGetEvent      uint16 = 0x9116

	EventCanonPropValueChanged uint32 = 0xC189
)

// Documented read-only MPU addresses from openshuttercounter PROTOCOL.md.
const (
	AddrTotalCounter uint32 = 0x1015
	AddrErrorLog     uint32 = 0x1198
	ErrorLogReadLen  uint32 = 0x20 // 32 bytes
)

// Known Canon EOS property codes returned in 0x9116 (GetEvent) PropValueChanged records.
const (
	PropBatteryPower        uint32 = 0xD111
	PropCameraTime          uint32 = 0xD113
	PropAutoPowerOff        uint32 = 0xD114
	PropOwner               uint32 = 0xD115
	PropModelID             uint32 = 0xD116
	PropAvailableShots      uint32 = 0xD11B
	PropLensExchangeHistory uint32 = 0xD16A
	PropBatteryInfo         uint32 = 0xD1A6
	PropLensStatus          uint32 = 0xD1A8
	PropTempStatus          uint32 = 0xD1AB
	PropShutterCounter      uint32 = 0xD1AC // Legacy DIGIC 5+ shutter count (e.g. EOS 6D, 70D)
	PropSerialNumber        uint32 = 0xD1AF
	PropArtist              uint32 = 0xD1D0
	PropCopyright           uint32 = 0xD1D1
	PropLensName            uint32 = 0xD1D8
	PropLensID              uint32 = 0xD1DD
	PropBatteryInfoEx       uint32 = 0xD21C
)

// StorageInfo holds parsed ISO-15740 GetStorageInfo (0x1005) details.
type StorageInfo struct {
	ID              uint32
	StorageType     uint16
	FilesystemType  uint16
	AccessCap       uint16
	MaxCapacity     uint64
	FreeSpaceBytes  uint64
	FreeSpaceImages uint32
	Description     string
	VolumeLabel     string
}

// InspectReport aggregates all safely readable camera hardware, storage, event, and MPU info.
type InspectReport struct {
	DeviceInfo      *ptpip.DeviceInfo
	Storages        []StorageInfo
	EOSProps        map[uint32][]byte
	HasShutter      bool
	ShutterCount    uint32
	ShutterRaw      []byte
	ShutterSource   string // "0x9052/0x1001" or "legacy-0xD1AC"
	MirrorCount     uint32
	MirrorRaw       []byte
	HasMirror       bool
	TotalCount      uint32
	TotalRaw        []byte
	HasTotal        bool
	ErrorLogRaw     []byte
	ErrorSnapshots  []uint32
	HasErrorLog     bool
	TamperWarning   bool
}

// DecodeErrorLogCounts parses Canon's 32-byte 0x1198 error log into non-zero big-endian uint32 shutter snapshots.
func DecodeErrorLogCounts(raw []byte) []uint32 {
	var counts []uint32
	for i := 0; i+4 <= len(raw); i += 4 {
		v := binary.BigEndian.Uint32(raw[i : i+4])
		if v > 0 {
			counts = append(counts, v)
		}
	}
	return counts
}

// LiveViewPercent returns the estimated percentage of non-mirror (Live View / video) shutter actuations.
// Returns false for mirrorless bodies where MirrorCount is 0 or unavailable.
func (r *InspectReport) LiveViewPercent() (float64, bool) {
	if !r.HasMirror || r.MirrorCount == 0 || r.ShutterCount == 0 || r.ShutterCount < r.MirrorCount {
		return 0, false
	}
	diff := float64(r.ShutterCount - r.MirrorCount)
	return diff * 100.0 / float64(r.ShutterCount), true
}

// LensName returns the attached lens name from EOS prop 0xD1D8 if present.
func (r *InspectReport) LensName() string {
	if v, ok := r.EOSProps[PropLensName]; ok {
		return cleanASCII(v)
	}
	return ""
}

// OwnerName returns the owner name from EOS prop 0xD115 if present.
func (r *InspectReport) OwnerName() string {
	if v, ok := r.EOSProps[PropOwner]; ok {
		return cleanASCII(v)
	}
	return ""
}

// ModelIDHex returns the internal Canon hardware ModelID (0xD116) formatted as hex.
func (r *InspectReport) ModelIDHex() string {
	if v, ok := r.EOSProps[PropModelID]; ok && len(v) >= 4 {
		return fmt.Sprintf("0x%08x", binary.LittleEndian.Uint32(v[:4]))
	}
	return ""
}

// BatteryLevel returns the EOS battery level (0xD111) if present.
func (r *InspectReport) BatteryLevel() (uint32, bool) {
	if v, ok := r.EOSProps[PropBatteryPower]; ok && len(v) >= 4 {
		return binary.LittleEndian.Uint32(v[:4]), true
	}
	return 0, false
}

// TempStatus returns the EOS camera temperature status (0xD1AB, 0 = normal) if present.
func (r *InspectReport) TempStatus() (uint32, bool) {
	if v, ok := r.EOSProps[PropTempStatus]; ok && len(v) >= 4 {
		return binary.LittleEndian.Uint32(v[:4]), true
	}
	return 0, false
}

// AvailableShots returns the remaining shots estimate (0xD11B) if present.
func (r *InspectReport) AvailableShots() (uint32, bool) {
	if v, ok := r.EOSProps[PropAvailableShots]; ok && len(v) >= 4 {
		return binary.LittleEndian.Uint32(v[:4]), true
	}
	return 0, false
}

// CameraTimeString returns the camera's internal clock (0xD113) formatted as YYYY-MM-DD HH:MM:SS.
func (r *InspectReport) CameraTimeString() string {
	if v, ok := r.EOSProps[PropCameraTime]; ok && len(v) >= 4 {
		ts := int64(binary.LittleEndian.Uint32(v[:4]))
		if ts > 0 {
			return time.Unix(ts, 0).UTC().Format("2006-01-02 15:04:05")
		}
	}
	return ""
}

// StorageSummary returns a concise summary of the first detected storage card.
func (r *InspectReport) StorageSummary() string {
	if len(r.Storages) == 0 {
		return ""
	}
	st := r.Storages[0]
	maxGB := float64(st.MaxCapacity) / (1024 * 1024 * 1024)
	freeGB := float64(st.FreeSpaceBytes) / (1024 * 1024 * 1024)
	desc := strings.TrimSpace(st.Description)
	if desc == "" {
		desc = "SD"
	}
	return fmt.Sprintf("%s %.2f GB (%.2f GB free)", desc, maxGB, freeGB)
}

// InspectCamera performs a strictly read-only inspection of storage, EOS event properties,
// and documented MPU addresses (0x1001, 0x100B, 0x1015, 0x1198).
func InspectCamera(client *ptpip.Client, info *ptpip.DeviceInfo) (*InspectReport, error) {
	rep := &InspectReport{
		DeviceInfo: info,
		EOSProps:   make(map[uint32][]byte),
	}

	// 1. Standard PTP Storage info (SD card status/capacity)
	if info.SupportsOperation(OpGetStorageIDs) && info.SupportsOperation(OpGetStorageInfo) {
		if storages, err := readStorages(client); err == nil {
			rep.Storages = storages
		}
	}

	// 2. Standard Canon EOS GetEvent (0x9114/0x9115/0x9116) to dump read-only camera properties
	if info.SupportsOperation(OpCanonSetRemoteMode) {
		_, _, _ = client.SendOperation(OpCanonSetRemoteMode, nil, 1)
	}
	if info.SupportsOperation(OpCanonSetEventMode) {
		_, _, _ = client.SendOperation(OpCanonSetEventMode, nil, 1)
	}
	if info.SupportsOperation(OpCanonGetEvent) {
		// Poll GetEvent up to 2 times to collect initial property snapshot
		for i := 0; i < 2; i++ {
			code, data, err := client.SendOperation(OpCanonGetEvent, nil)
			if err != nil || code != ptpip.RespOK || len(data) <= 8 {
				break
			}
			for k, v := range ParseEOSEventProps(data) {
				rep.EOSProps[k] = v
			}
		}
	}

	// 3. Strictly read-only MPU monitor reads (only MonOpen / MonReadAndGetData / MonClose)
	if info.SupportsOperation(OpCanonFactorySend) && info.SupportsOperation(OpCanonFactoryRecv) {
		if err := SendFactoryCommand(client, CmdMonOpen); err != nil {
			return rep, fmt.Errorf("MonOpen: %w", err)
		}
		defer func() {
			_ = SendFactoryCommand(client, CmdMonClose)
		}()

		if raw, err := readMemoryAddress(client, AddrShutterCount, DefaultReadLen); err == nil {
			rep.ShutterRaw = raw
			if v, err := DecodeCounterBytes(raw); err == nil {
				rep.ShutterCount = v
				rep.HasShutter = true
				rep.ShutterSource = "0x9052/0x1001"
			}
		}
		if raw, err := readMemoryAddress(client, AddrMirrorCount, DefaultReadLen); err == nil {
			rep.MirrorRaw = raw
			if v, err := DecodeCounterBytes(raw); err == nil && v > 0 {
				rep.MirrorCount = v
				rep.HasMirror = true
			}
		}
		if raw, err := readMemoryAddress(client, AddrTotalCounter, DefaultReadLen); err == nil {
			rep.TotalRaw = raw
			if v, err := DecodeCounterBytes(raw); err == nil && v > 0 {
				rep.TotalCount = v
				rep.HasTotal = true
			}
		}
		if raw, err := readMemoryAddress(client, AddrErrorLog, ErrorLogReadLen); err == nil {
			rep.ErrorLogRaw = raw
			rep.ErrorSnapshots = DecodeErrorLogCounts(raw)
			rep.HasErrorLog = true
			for _, snap := range rep.ErrorSnapshots {
				if rep.ShutterCount > 0 && snap > rep.ShutterCount {
					rep.TamperWarning = true
					break
				}
			}
		}
	}

	// 4. Legacy DIGIC 5+ fallback (e.g. Canon EOS 6D, 70D): read PTP property 0xD1AC if factory channel did not yield a count.
	if !rep.HasShutter {
		ApplyLegacyShutterFallback(rep, client, info)
	}

	return rep, nil
}

// ApplyLegacyShutterFallback checks EOS GetEvent prop 0xD1AC or standard GetDevicePropValue(0xD1AC).
func ApplyLegacyShutterFallback(rep *InspectReport, client *ptpip.Client, info *ptpip.DeviceInfo) {
	if v, ok := rep.EOSProps[PropShutterCounter]; ok && len(v) >= 4 {
		rep.ShutterCount = binary.LittleEndian.Uint32(v[:4])
		rep.ShutterRaw = v[:4]
		rep.HasShutter = true
		rep.ShutterSource = "legacy-0xD1AC"
		return
	}
	if client != nil && info != nil && info.SupportsOperation(OpGetDevicePropValue) {
		code, data, err := client.SendOperation(OpGetDevicePropValue, nil, PropShutterCounter)
		if err == nil && code == ptpip.RespOK && len(data) >= 4 {
			rep.ShutterCount = binary.LittleEndian.Uint32(data[:4])
			rep.ShutterRaw = data[:4]
			rep.HasShutter = true
			rep.ShutterSource = "legacy-0xD1AC"
		}
	}
}

func readStorages(client *ptpip.Client) ([]StorageInfo, error) {
	code, data, err := client.SendOperation(OpGetStorageIDs, nil)
	if err != nil || code != ptpip.RespOK || len(data) < 4 {
		return nil, fmt.Errorf("GetStorageIDs failed")
	}
	r := bytes.NewReader(data)
	var count uint32
	if err := binary.Read(r, binary.LittleEndian, &count); err != nil || count > 16 {
		return nil, fmt.Errorf("invalid storage count")
	}
	ids := make([]uint32, count)
	if err := binary.Read(r, binary.LittleEndian, &ids); err != nil {
		return nil, err
	}

	var out []StorageInfo
	for _, id := range ids {
		code, sdata, err := client.SendOperation(OpGetStorageInfo, nil, id)
		if err != nil || code != ptpip.RespOK {
			continue
		}
		if st, err := ParseStorageInfo(id, sdata); err == nil {
			out = append(out, st)
		}
	}
	return out, nil
}

// ParseStorageInfo parses a standard ISO-15740 StorageInfo dataset.
func ParseStorageInfo(id uint32, data []byte) (StorageInfo, error) {
	r := bytes.NewReader(data)
	st := StorageInfo{ID: id}
	if err := binary.Read(r, binary.LittleEndian, &st.StorageType); err != nil {
		return st, err
	}
	if err := binary.Read(r, binary.LittleEndian, &st.FilesystemType); err != nil {
		return st, err
	}
	if err := binary.Read(r, binary.LittleEndian, &st.AccessCap); err != nil {
		return st, err
	}
	if err := binary.Read(r, binary.LittleEndian, &st.MaxCapacity); err != nil {
		return st, err
	}
	if err := binary.Read(r, binary.LittleEndian, &st.FreeSpaceBytes); err != nil {
		return st, err
	}
	if err := binary.Read(r, binary.LittleEndian, &st.FreeSpaceImages); err != nil {
		return st, err
	}
	st.Description, _ = ptpip.ReadPTPString(r)
	st.VolumeLabel, _ = ptpip.ReadPTPString(r)
	return st, nil
}

// ParseEOSEventProps extracts PropValueChanged (0xC189) records from a Canon 0x9116 GetEvent stream.
func ParseEOSEventProps(data []byte) map[uint32][]byte {
	props := make(map[uint32][]byte)
	offset := 0
	for offset+8 <= len(data) {
		recLen := int(binary.LittleEndian.Uint32(data[offset : offset+4]))
		evtType := binary.LittleEndian.Uint32(data[offset+4 : offset+8])
		if recLen < 8 || offset+recLen > len(data) {
			break
		}
		if evtType == 0 && recLen == 8 {
			break
		}
		if evtType == EventCanonPropValueChanged && recLen >= 12 {
			propCode := binary.LittleEndian.Uint32(data[offset+8 : offset+12])
			val := make([]byte, recLen-12)
			copy(val, data[offset+12:offset+recLen])
			props[propCode] = val
		}
		offset += recLen
	}
	return props
}

// FormatInspectReport renders a clean, human-readable inspection summary (with masked serial).
func FormatInspectReport(rep *InspectReport) string {
	var b strings.Builder
	b.WriteString("=== AirShutter 全维度只读验机探测报告 ===\n")
	if rep.DeviceInfo != nil {
		fmt.Fprintf(&b, "相机型号:     %s\n", rep.DeviceInfo.Model)
		fmt.Fprintf(&b, "固件版本:     %s\n", rep.DeviceInfo.DeviceVersion)
		fmt.Fprintf(&b, "序列号(脱敏): %s\n", MaskSerialNumber(rep.DeviceInfo.SerialNumber))
	}

	b.WriteString("\n--- [1] 佳能底层只读计数与日志 (0x9052/0x9053) ---\n")
	fmt.Fprintf(&b, "快门次数 (0x1001):   %d  (raw: %s)\n", rep.ShutterCount, FormatRawHex(rep.ShutterRaw))
	if rep.HasMirror {
		fmt.Fprintf(&b, "反光板次数 (0x100B): %d  (raw: %s)\n", rep.MirrorCount, FormatRawHex(rep.MirrorRaw))
	}
	if rep.HasTotal {
		fmt.Fprintf(&b, "扩展总计数 (0x1015): %d  (raw: %s)\n", rep.TotalCount, FormatRawHex(rep.TotalRaw))
	}
	if rep.HasErrorLog {
		fmt.Fprintf(&b, "历史错误日志 (0x1198, %dB): %s\n", len(rep.ErrorLogRaw), FormatRawHex(rep.ErrorLogRaw))
		if len(rep.ErrorSnapshots) > 0 {
			fmt.Fprintf(&b, "历史异常快门快照: %v (防篡改预警: %v)\n", rep.ErrorSnapshots, rep.TamperWarning)
		}
	}

	b.WriteString("\n--- [2] 机身状态与扩展信息 (EOS GetEvent 0x9116) ---\n")
	fmt.Fprintf(&b, "共捕获只读属性数: %d 项\n", len(rep.EOSProps))

	if v, ok := rep.EOSProps[PropLensName]; ok {
		fmt.Fprintf(&b, "当前挂载镜头 (0xD1D8): %s\n", cleanASCII(v))
	}
	if v, ok := rep.EOSProps[PropLensStatus]; ok && len(v) >= 4 {
		fmt.Fprintf(&b, "镜头状态 (0xD1A8):     %d\n", binary.LittleEndian.Uint32(v[:4]))
	}
	if v, ok := rep.EOSProps[PropLensID]; ok && len(v) >= 4 {
		fmt.Fprintf(&b, "镜头 ID (0xD1DD):      0x%x (%d)\n", binary.LittleEndian.Uint32(v[:4]), binary.LittleEndian.Uint32(v[:4]))
	}
	if v, ok := rep.EOSProps[PropBatteryPower]; ok && len(v) >= 4 {
		fmt.Fprintf(&b, "电池电量档位 (0xD111): %d (raw: %s)\n", binary.LittleEndian.Uint32(v[:4]), FormatRawHex(v))
	}
	if v, ok := rep.EOSProps[PropBatteryInfo]; ok {
		fmt.Fprintf(&b, "电池信息 (0xD1A6):     %s\n", FormatRawHex(v))
	}
	if v, ok := rep.EOSProps[PropBatteryInfoEx]; ok {
		fmt.Fprintf(&b, "扩展电池信息 (0xD21C): %s\n", FormatRawHex(v))
	}
	if v, ok := rep.EOSProps[PropTempStatus]; ok && len(v) >= 4 {
		fmt.Fprintf(&b, "机身温度状态 (0xD1AB): %d\n", binary.LittleEndian.Uint32(v[:4]))
	}
	if v, ok := rep.EOSProps[PropCameraTime]; ok && len(v) >= 4 {
		ts := int64(binary.LittleEndian.Uint32(v[:4]))
		fmt.Fprintf(&b, "机身系统时钟 (0xD113): %s (unix=%d)\n", time.Unix(ts, 0).UTC().Format("2006-01-02 15:04:05"), ts)
	}
	if v, ok := rep.EOSProps[PropAvailableShots]; ok && len(v) >= 4 {
		fmt.Fprintf(&b, "剩余可拍张数 (0xD11B): %d\n", binary.LittleEndian.Uint32(v[:4]))
	}
	if v, ok := rep.EOSProps[PropOwner]; ok {
		fmt.Fprintf(&b, "机主姓名 (0xD115):     %q\n", cleanASCII(v))
	}
	if v, ok := rep.EOSProps[PropArtist]; ok {
		fmt.Fprintf(&b, "作者名称 (0xD1D0):     %q\n", cleanASCII(v))
	}
	if v, ok := rep.EOSProps[PropCopyright]; ok {
		fmt.Fprintf(&b, "版权信息 (0xD1D1):     %q\n", cleanASCII(v))
	}
	if v, ok := rep.EOSProps[PropLensExchangeHistory]; ok {
		fmt.Fprintf(&b, "镜头更换记录 (0xD16A): %s\n", FormatRawHex(v))
	}
	if v, ok := rep.EOSProps[PropModelID]; ok && len(v) >= 4 {
		fmt.Fprintf(&b, "内部机型 ID (0xD116):  0x%08x\n", binary.LittleEndian.Uint32(v[:4]))
	}

	b.WriteString("\n--- [3] 存储卡状态 (PTP Storage 0x1004/0x1005) ---\n")
	if len(rep.Storages) == 0 {
		b.WriteString("未检测到存储卡或未返回存储信息\n")
	} else {
		for _, st := range rep.Storages {
			maxGB := float64(st.MaxCapacity) / (1024 * 1024 * 1024)
			freeGB := float64(st.FreeSpaceBytes) / (1024 * 1024 * 1024)
			fmt.Fprintf(&b, "卡槽 0x%08x: %s (%s) | 总容量 %.2f GB | 剩余 %.2f GB\n",
				st.ID, st.Description, st.VolumeLabel, maxGB, freeGB)
		}
	}
	b.WriteString("==========================================\n")
	return b.String()
}

func cleanASCII(b []byte) string {
	b = bytes.TrimRight(b, "\x00")
	return strings.TrimSpace(string(b))
}
