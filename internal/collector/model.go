package collector

import (
	"time"

	"github.com/westridaz/unifi-dashboard/internal/version"
)

// Snapshot is everything the UI shows. It is rebuilt on every poll and sent
// to browsers as JSON.
type Snapshot struct {
	UpdatedAt time.Time         `json:"updatedAt"`
	Mode      string            `json:"mode"`
	Site      string            `json:"site"`
	Sources   map[string]string `json:"sources"` // section → "ok" or an error
	Threshold float64           `json:"speedtestThreshold"`
	Version   version.Info      `json:"version"`

	WAN     WAN     `json:"wan"`
	Gateway Gateway `json:"gateway"`
	Counts  Counts  `json:"counts"`

	Clients    []Client    `json:"clients"`
	Networks   []Network   `json:"networks"`
	Devices    []Device    `json:"devices"`
	Events     []Event     `json:"events"`
	Alerts     []Alert     `json:"alerts"`
	Threats    Threats     `json:"threats"`
	Apps       []App       `json:"apps"`
	SpeedTests []SpeedTest `json:"speedTests"`
	Blocks     *Blocks     `json:"blocks,omitempty"`
	DNS        *DNS        `json:"dns,omitempty"`
}

type WAN struct {
	Status   string  `json:"status"` // ok | down | unknown
	IP       string  `json:"ip"`
	IPv6     bool    `json:"ipv6"`
	ISP      string  `json:"isp"`
	Uptime   int64   `json:"uptime"` // seconds
	RxBps    float64 `json:"rxBps"`  // download, bits/s
	TxBps    float64 `json:"txBps"`  // upload, bits/s
	PeakRx   float64 `json:"peakRx"` // today
	PeakTx   float64 `json:"peakTx"`
	Latency  float64 `json:"latency"` // ms, -1 when unknown
	Drops    float64 `json:"drops"`
	HasRates bool    `json:"hasRates"`
	Links    []Link  `json:"links"` // every internet connection: WAN1, WAN2, LTE …
	LTE      *LTE    `json:"lte,omitempty"`
}

// Link is one internet connection of the gateway.
type Link struct {
	Name         string  `json:"name"` // WAN, WAN2, LTE …
	Kind         string  `json:"kind"` // ethernet | lte
	Up           bool    `json:"up"`
	Active       bool    `json:"active"` // carrying traffic right now
	IP           string  `json:"ip"`
	ISP          string  `json:"isp"`
	Latency      float64 `json:"latency"`      // ms, -1 unknown
	Availability float64 `json:"availability"` // %, -1 unknown
}

// LTE is a UniFi LTE/5G backup device (U-LTE, U-LTE Pro, U5G Max …).
type LTE struct {
	Name      string          `json:"name"`
	Model     string          `json:"model"`
	Connected bool            `json:"connected"`
	Active    bool            `json:"active"` // failover in use
	Operator  string          `json:"operator"`
	Mode      string          `json:"mode"` // LTE, 5G NSA …
	Band      string          `json:"band"`
	Bars      int             `json:"bars"` // 0–5, -1 unknown
	RSSI      float64         `json:"rssi"`
	RSRP      float64         `json:"rsrp"`
	RSRQ      float64         `json:"rsrq"`
	SINR      float64         `json:"sinr"`
	IP        string          `json:"ip"`
	Has       map[string]bool `json:"has"` // which signal values were reported
}

type Gateway struct {
	Name    string  `json:"name"`
	Model   string  `json:"model"`
	Version string  `json:"version"`
	CPU     float64 `json:"cpu"` // % or -1
	Mem     float64 `json:"mem"`
	Temp    float64 `json:"temp"` // °C or -1
	Uptime  int64   `json:"uptime"`
}

type Counts struct {
	Clients       int `json:"clients"`
	Wifi          int `json:"wifi"`
	Wired         int `json:"wired"`
	Known         int `json:"known"`
	Devices       int `json:"devices"`
	DevicesOnline int `json:"devicesOnline"`
	Updates       int `json:"updates"`
}

type Client struct {
	Name     string  `json:"name"`
	MAC      string  `json:"mac"`
	IP       string  `json:"ip"`
	Network  string  `json:"network"`
	VLAN     int     `json:"vlan"`
	Wired    bool    `json:"wired"`
	Via      string  `json:"via"`
	DeviceID string  `json:"deviceId,omitempty"` // the AP or switch it is on
	Port     int     `json:"port,omitempty"`
	Band     string  `json:"band,omitempty"`
	Signal   int     `json:"signal"` // dBm, 0 when wired/unknown
	RxBps    float64 `json:"rxBps"`  // from the client's point of view: download
	TxBps    float64 `json:"txBps"`
	Bytes24h float64 `json:"bytes"` // total traffic this session
	Uptime   int64   `json:"uptime"`
	// DNS queries in AdGuard's stats period; 0 when not among its top clients.
	DNSQueries float64 `json:"dnsQueries,omitempty"`
}

type Network struct {
	Name    string  `json:"name"`
	VLAN    int     `json:"vlan"`
	Purpose string  `json:"purpose"` // corporate, guest, …
	Subnet  string  `json:"subnet"`
	Clients int     `json:"clients"`
	Wifi    int     `json:"wifi"`
	Wired   int     `json:"wired"`
	RxBps   float64 `json:"rxBps"` // clients' download right now
	TxBps   float64 `json:"txBps"`
	Bytes   float64 `json:"bytes"` // clients' traffic this session
}

type Device struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Model     string  `json:"model"`
	Type      string  `json:"type"` // gateway | switch | ap | lte | other
	MAC       string  `json:"mac"`
	IP        string  `json:"ip"`
	Version   string  `json:"version"`
	Online    bool    `json:"online"`
	Upgrade   string  `json:"upgrade"` // target firmware when one is available
	Uptime    int64   `json:"uptime"`
	CPU       float64 `json:"cpu"`
	Mem       float64 `json:"mem"`
	Clients   int     `json:"clients"`
	Ports     []Port  `json:"ports,omitempty"`
	Radios    []Radio `json:"radios,omitempty"`
	SSIDs     []SSID  `json:"ssids,omitempty"`
	Uplink    string  `json:"uplink,omitempty"` // "Core switch · port 3"
	UplinkID  string  `json:"uplinkId,omitempty"`
	PoEUsed   float64 `json:"poeUsed"`
	PoEBudget float64 `json:"poeBudget"`
}

type Port struct {
	Idx     int        `json:"idx"`
	Name    string     `json:"name"`
	Up      bool       `json:"up"`
	Speed   int        `json:"speed"` // Mbps
	Duplex  bool       `json:"fullDuplex"`
	PoE     float64    `json:"poe"` // W being delivered
	SFP     bool       `json:"sfp"`
	Uplink  bool       `json:"uplink"`
	RxBps   float64    `json:"rxBps"` // into the switch
	TxBps   float64    `json:"txBps"` // out of the switch
	Errors  float64    `json:"errors"`
	Dropped float64    `json:"dropped"`
	Peers   []PortPeer `json:"peers,omitempty"` // what is plugged in
}

type PortPeer struct {
	Name string `json:"name"`
	MAC  string `json:"mac"`
	Kind string `json:"kind"` // client | device
	ID   string `json:"id,omitempty"`
}

// Radio is one band of an access point.
type Radio struct {
	Band         string  `json:"band"` // 2.4 GHz, 5 GHz, 6 GHz
	Channel      int     `json:"channel"`
	Width        string  `json:"width"` // MHz
	Utilisation  float64 `json:"utilisation"`
	TxPower      float64 `json:"txPower"` // dBm
	Clients      int     `json:"clients"`
	Satisfaction float64 `json:"satisfaction"` // %, -1 unknown
}

type SSID struct {
	Name    string `json:"name"`
	Band    string `json:"band"`
	Clients int    `json:"clients"`
}

type Event struct {
	Time     int64  `json:"time"` // unix ms
	Message  string `json:"message"`
	Category string `json:"category"`
	Level    string `json:"level"` // info | warn | alert | ok
}

type Alert struct {
	Time      int64  `json:"time"`
	Severity  string `json:"severity"` // High | Medium | Low
	Signature string `json:"signature"`
	Source    string `json:"source"`
	Country   string `json:"country"`
	Dest      string `json:"dest"`
	Action    string `json:"action"`
}

type Threats struct {
	Count7d    int    `json:"count7d"`
	TopCountry string `json:"topCountry"`
	Mode       string `json:"mode"`
}

type App struct {
	Name  string  `json:"name"`
	Bytes float64 `json:"bytes"`
}

type SpeedTest struct {
	Time    int64   `json:"time"` // unix ms
	Down    float64 `json:"down"` // Mbps
	Up      float64 `json:"up"`
	Latency float64 `json:"latency"`
}
