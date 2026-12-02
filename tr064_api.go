package main

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

// Typed wrappers of the TR-064 actions the plugin uses. Each returns what it
// reads; deciding what a missing value means is up to the caller.

// linkProps: GetCommonLinkProperties (maximum link rates in bit/s).
type linkProps struct {
	maxDown, maxUp int64
	hasMax         bool
	physicalStatus string
}

func (t *tr64) linkProperties(ctx context.Context) (linkProps, error) {
	v, err := t.call(ctx, svcWANCommon, "GetCommonLinkProperties")
	if err != nil {
		return linkProps{}, err
	}
	var p linkProps
	down, ok1 := v.int("Layer1DownstreamMaxBitRate")
	up, ok2 := v.int("Layer1UpstreamMaxBitRate")
	p.maxDown, p.maxUp, p.hasMax = down, up, ok1 && ok2
	p.physicalStatus = v["PhysicalLinkStatus"]
	return p, nil
}

// addonInfo: GetAddonInfos (current byte rates and byte totals).
type addonInfo struct {
	sendRate, recvRate   int64 // byte/s
	hasRates             bool
	totalSent, totalRecv int64 // byte
	hasTotals            bool
}

func (t *tr64) addonInfos(ctx context.Context) (addonInfo, error) {
	v, err := t.call(ctx, svcWANCommon, "GetAddonInfos")
	if err != nil {
		return addonInfo{}, err
	}
	var a addonInfo
	s, ok1 := v.int("ByteSendRate")
	r, ok2 := v.int("ByteReceiveRate")
	a.sendRate, a.recvRate, a.hasRates = s, r, ok1 && ok2
	// The 64-bit counters do not wrap at 4 GiB; the 32-bit ones do.
	sent, okS := firstInt(v, "X_AVM_DE_TotalBytesSent64", "X_AVM-DE_TotalBytesSent64")
	recv, okR := firstInt(v, "X_AVM_DE_TotalBytesReceived64", "X_AVM-DE_TotalBytesReceived64")
	if okS && okR {
		a.totalSent, a.totalRecv, a.hasTotals = sent, recv, true
	}
	return a, nil
}

func firstInt(v values, names ...string) (int64, bool) {
	for _, n := range names {
		if x, ok := v.int(n); ok {
			return x, true
		}
	}
	return 0, false
}

// totalBytes: GetTotalBytesSent and GetTotalBytesReceived (32-bit counters).
func (t *tr64) totalBytes(ctx context.Context) (sent, recv int64, err error) {
	vs, err := t.call(ctx, svcWANCommon, "GetTotalBytesSent")
	if err != nil {
		return 0, 0, err
	}
	vr, err := t.call(ctx, svcWANCommon, "GetTotalBytesReceived")
	if err != nil {
		return 0, 0, err
	}
	s, ok1 := vs.int("TotalBytesSent")
	r, ok2 := vr.int("TotalBytesReceived")
	if !ok1 || !ok2 {
		return 0, 0, errInvalidReply
	}
	return s, r, nil
}

// wanInfo: GetStatusInfo of the WAN connection service.
type wanInfo struct {
	status    string // Connected, Disconnected, Connecting, ...
	uptime    int64  // seconds
	hasUptime bool
	lastError string
}

func (t *tr64) wanStatus(ctx context.Context, svc string) (wanInfo, error) {
	v, err := t.call(ctx, svc, "GetStatusInfo")
	if err != nil {
		return wanInfo{}, err
	}
	up, ok := v.int("Uptime")
	return wanInfo{status: v["ConnectionStatus"], uptime: up, hasUptime: ok, lastError: v["LastConnectionError"]}, nil
}

func (t *tr64) externalIP(ctx context.Context, svc string) (string, error) {
	v, err := t.call(ctx, svc, "GetExternalIPAddress")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(v["ExternalIPAddress"]), nil
}

// externalIPv6: X_AVM-DE_GetExternalIPv6Address (not in AVM's public service
// documents, known from the box's own service description).
func (t *tr64) externalIPv6(ctx context.Context, svc string) (string, error) {
	v, err := t.call(ctx, svc, "X_AVM-DE_GetExternalIPv6Address")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(v["ExternalIPv6Address"]), nil
}

// forceTermination makes the box drop and re-establish its internet
// connection (reconnect with a new IP address).
func (t *tr64) forceTermination(ctx context.Context, svc string) error {
	_, err := t.call(ctx, svc, "ForceTermination")
	return err
}

// deviceInfo: DeviceInfo GetInfo.
type deviceInfo struct {
	model, firmware, serial string
	uptime                  int64
	hasUptime               bool
}

func (t *tr64) deviceInfo(ctx context.Context) (deviceInfo, error) {
	v, err := t.call(ctx, svcDeviceInfo, "GetInfo")
	if err != nil {
		return deviceInfo{}, err
	}
	up, ok := v.int("UpTime")
	return deviceInfo{model: v["ModelName"], firmware: v["SoftwareVersion"], serial: v["SerialNumber"], uptime: up, hasUptime: ok}, nil
}

// upgradeAvailable: UserInterface GetInfo.
func (t *tr64) upgradeAvailable(ctx context.Context) (bool, error) {
	v, err := t.call(ctx, svcUserInterface, "GetInfo")
	if err != nil {
		return false, err
	}
	if _, ok := v["UpgradeAvailable"]; !ok {
		return false, errInvalidReply
	}
	return v.flag("UpgradeAvailable"), nil
}

func (t *tr64) reboot(ctx context.Context) error {
	_, err := t.call(ctx, svcDeviceConfig, "Reboot")
	return err
}

// dslInfo: WANDSLInterfaceConfig GetInfo (rates in kbit/s, margins and
// attenuation in 1/10 dB).
type dslInfo struct {
	status                       string
	downRate, upRate             int64
	downMargin, upMargin         int64
	downAttenuation, upAttenuate int64
}

func (t *tr64) dsl(ctx context.Context) (dslInfo, error) {
	v, err := t.call(ctx, svcWANDSL, "GetInfo")
	if err != nil {
		return dslInfo{}, err
	}
	var d dslInfo
	d.status = v["Status"]
	d.downRate, _ = v.int("DownstreamCurrRate")
	d.upRate, _ = v.int("UpstreamCurrRate")
	d.downMargin, _ = v.int("DownstreamNoiseMargin")
	d.upMargin, _ = v.int("UpstreamNoiseMargin")
	d.downAttenuation, _ = v.int("DownstreamAttenuation")
	d.upAttenuate, _ = v.int("UpstreamAttenuation")
	return d, nil
}

func wlanSvc(n int) string { return svcWLANPrefix + strconv.Itoa(n) }

// wlanState: WLANConfiguration:n GetInfo.
type wlanState struct {
	enabled bool
	status  string
	band    string // "2400", "5000", "6000" or ""
}

func (t *tr64) wlan(ctx context.Context, n int) (wlanState, error) {
	v, err := t.call(ctx, wlanSvc(n), "GetInfo")
	if err != nil {
		return wlanState{}, err
	}
	if _, ok := v["Enable"]; !ok {
		return wlanState{}, errInvalidReply
	}
	return wlanState{enabled: v.flag("Enable"), status: v["Status"], band: v["X_AVM-DE_FrequencyBand"]}, nil
}

// wlanKind: X_AVM-DE_GetWLANExtInfo says whether the access point is the
// guest network and which band it uses.
func (t *tr64) wlanKind(ctx context.Context, n int) (guest bool, band string, err error) {
	v, err := t.call(ctx, wlanSvc(n), "X_AVM-DE_GetWLANExtInfo")
	if err != nil {
		return false, "", err
	}
	return strings.EqualFold(strings.TrimSpace(v["X_AVM-DE_APType"]), "guest"), v["X_AVM-DE_FrequencyBand"], nil
}

func (t *tr64) setWLAN(ctx context.Context, n int, on bool) error {
	arg := "0"
	if on {
		arg = "1"
	}
	_, err := t.call(ctx, wlanSvc(n), "SetEnable", "NewEnable", arg)
	return err
}

// hostEntry is what the box knows about one LAN/WLAN host.
type hostEntry struct {
	mac, ip, name, iface string
	active               bool
}

// errNoSuchHost: the box has no entry for the host.
var errNoSuchHost = errors.New("no such host")

func hostFromValues(v values) hostEntry {
	return hostEntry{mac: v["MACAddress"], ip: v["IPAddress"], name: v["HostName"], iface: v["InterfaceType"], active: v.flag("Active")}
}

func isFault(err error, codes ...int) bool {
	var f *soapError
	if errors.As(err, &f) {
		for _, c := range codes {
			if f.code == c {
				return true
			}
		}
	}
	return false
}

// hostByMAC: Hosts GetSpecificHostEntry. Error 714 (no such entry) is
// errNoSuchHost.
func (t *tr64) hostByMAC(ctx context.Context, mac string) (hostEntry, error) {
	v, err := t.call(ctx, svcHosts, "GetSpecificHostEntry", "NewMACAddress", mac)
	if err != nil {
		if isFault(err, 714, 713) {
			return hostEntry{}, errNoSuchHost
		}
		return hostEntry{}, err
	}
	h := hostFromValues(v)
	h.mac = mac
	return h, nil
}

func (t *tr64) hostCount(ctx context.Context) (int, error) {
	v, err := t.call(ctx, svcHosts, "GetHostNumberOfEntries")
	if err != nil {
		return 0, err
	}
	n, ok := v.int("HostNumberOfEntries")
	if !ok || n < 0 {
		return 0, errInvalidReply
	}
	return int(n), nil
}

// hostByIndex: Hosts GetGenericHostEntry.
func (t *tr64) hostByIndex(ctx context.Context, i int) (hostEntry, error) {
	v, err := t.call(ctx, svcHosts, "GetGenericHostEntry", "NewIndex", strconv.Itoa(i))
	if err != nil {
		if isFault(err, 713, 714) {
			return hostEntry{}, errNoSuchHost
		}
		return hostEntry{}, err
	}
	return hostFromValues(v), nil
}
