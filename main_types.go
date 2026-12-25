package main

import "time"

// HTMLdata is the data for the pages and the stream list
type HTMLdata struct {
	BaseURL   string
	ItemCount int
	Groups    []PathGroup
	Version   string
}

// PathDetailData is the data for the stream detail modal
type PathDetailData struct {
	Path
	BaseURL   string
	SourceURL string // empty when it is not shown
}

type PathGroup struct {
	GroupName string
	Paths     []Path
}

type Path struct {
	Name          string      `json:"name"`     // shows the actual url path
	ConfName      string      `json:"confName"` // shows the path in the config, so for non-defined path's this shows up as: "all_others"
	Source        Session     `json:"source"`
	Available     bool        `json:"available"` // the path can be read
	AvailableTime time.Time   `json:"availableTime"`
	Online        *bool       `json:"online"` // the publisher or source is connected, missing before v1.16
	OnlineTime    time.Time   `json:"onlineTime"`
	Recording     *bool       `json:"recording"` // missing before v1.22
	Tracks2       []PathTrack `json:"tracks2"`
	ReaderCount   int         `json:"readerCount"`
	InboundBytes  uint64      `json:"inboundBytes"`

	InboundFramesInError uint64 `json:"inboundFramesInError"`

	// Deprecated fields, kept for fallback against older MediaMTX servers
	LegacyReady         bool      `json:"ready"`
	LegacyReadyTime     time.Time `json:"readyTime"`
	LegacyTracks        []string  `json:"tracks"`
	LegacyReaders       []Session `json:"readers"`
	LegacyBytesReceived uint64    `json:"bytesReceived"`

	// Added internally
	PrettyName   string   `json:"-"`
	PathName     string   `json:"-"`
	Ready        bool     `json:"-"` // derived from Available (fallback LegacyReady)
	Status       string   `json:"-"` // one of the status* constants
	Tracks       []string `json:"-"`
	IsRecording  bool     `json:"-"`
	ReadyTimeStr string   `json:"-"`
	TotalReaders int      `json:"-"`
	Player       string   `json:"-"` // "webrtc", "hls" or empty when there is nothing to play
	PlayerUrl    string   `json:"-"`
	StreamHls    string   `json:"-"`
	StreamWebRTC string   `json:"-"`
	StreamRtmp   string   `json:"-"`
	StreamRtsp   string   `json:"-"`
	StreamMoq    string   `json:"-"`
	StreamSrt    string   `json:"-"`
}

const (
	statusLive    = "live"    // a publisher or source is connected
	statusStandby = "standby" // no publisher, but MediaMTX serves placeholder video (alwaysAvailable)
	statusIdle    = "idle"    // a source is configured but delivers nothing, like on-demand sources nobody watches
	statusOffline = "offline"
)

// PathTrack is a single track of a path
type PathTrack struct {
	Codec string          `json:"codec"`
	Props *PathTrackProps `json:"codecProps"`
}

// PathTrackProps are the codec details we display, which ones are set depends on the codec
type PathTrackProps struct {
	Width        int `json:"width"`
	Height       int `json:"height"`
	SampleRate   int `json:"sampleRate"`
	ChannelCount int `json:"channelCount"`
}

type Session struct {
	Type string `json:"type"`
	Id   string `json:"id"`
}

// Recording types

type Recording struct {
	Name     string    `json:"name"`
	Segments []Segment `json:"segments"`
	// Derived fields
	PrettyName    string
	PathName      string
	SegmentCount  int
	OldestSegment string
	NewestSegment string
}

type Segment struct {
	Start time.Time `json:"start"`
}

type PlaybackSegment struct {
	Start    time.Time `json:"start"`
	Duration float64   `json:"duration"`
	Url      string    `json:"url"`
	// Derived
	StartStr    string
	DurationStr string
	PlayUrl     string
}

type RecordingGroup struct {
	GroupName  string
	Recordings []Recording
}

type RecordingsHTMLdata struct {
	BaseURL   string
	ItemCount int
	Groups    []RecordingGroup
}

type RecordingDetailData struct {
	Recording
	BaseURL     string
	PlaybackURL string
	Segments    []PlaybackSegment
}

// Monitoring types

type ServerInfo struct {
	Version string `json:"version"`
	Started string `json:"started"`
	// Derived
	UptimeStr string
}

type HLSMuxer struct {
	Path            string    `json:"path"`
	Created         time.Time `json:"created"`
	LastRequest     time.Time `json:"lastRequest"`
	OutboundBytes   uint64    `json:"outboundBytes"`
	LegacyBytesSent uint64    `json:"bytesSent"` // deprecated, for older servers
	// Derived
	BytesSentStr   string
	CreatedStr     string
	LastRequestStr string
}

type RTSPSession struct {
	ID              string `json:"id"`
	Created         string `json:"created"`
	RemoteAddr      string `json:"remoteAddr"`
	State           string `json:"state"`
	Path            string `json:"path"`
	Query           string `json:"query"`
	User            string `json:"user"`
	UserAgent       string `json:"userAgent"`
	Transport       string `json:"transportProtocol"`
	InboundBytes    uint64 `json:"inboundBytes"`
	OutboundBytes   uint64 `json:"outboundBytes"`
	PacketsReceived uint64 `json:"inboundRTPPackets"`

	// Deprecated fields, kept for fallback against older MediaMTX servers
	LegacyBytesReceived   uint64 `json:"bytesReceived"`
	LegacyBytesSent       uint64 `json:"bytesSent"`
	LegacyPacketsReceived uint64 `json:"rtpPacketsReceived"`
	LegacyTransport       string `json:"transport"`

	// Derived
	BytesReceivedStr string
	BytesSentStr     string
	Country          string
	CountryCode      string
}

type RTMPConn struct {
	ID            string `json:"id"`
	Created       string `json:"created"`
	RemoteAddr    string `json:"remoteAddr"`
	State         string `json:"state"`
	Path          string `json:"path"`
	Query         string `json:"query"`
	User          string `json:"user"`
	UserAgent     string `json:"userAgent"`
	InboundBytes  uint64 `json:"inboundBytes"`
	OutboundBytes uint64 `json:"outboundBytes"`

	// Deprecated fields, kept for fallback against older MediaMTX servers
	LegacyBytesReceived uint64 `json:"bytesReceived"`
	LegacyBytesSent     uint64 `json:"bytesSent"`

	// Derived
	BytesReceivedStr string
	BytesSentStr     string
	Country          string
	CountryCode      string
}

type SRTConn struct {
	ID            string `json:"id"`
	Created       string `json:"created"`
	RemoteAddr    string `json:"remoteAddr"`
	State         string `json:"state"`
	Path          string `json:"path"`
	Query         string `json:"query"`
	User          string `json:"user"`
	BytesReceived uint64 `json:"bytesReceived"`
	BytesSent     uint64 `json:"bytesSent"`
	// v1.19.2 SRT telemetry
	MsRTT                   float64 `json:"msRTT"`
	MbpsReceiveRate         float64 `json:"mbpsReceiveRate"`
	MbpsSendRate            float64 `json:"mbpsSendRate"`
	MbpsLinkCapacity        float64 `json:"mbpsLinkCapacity"`
	PacketsReceivedLossRate float64 `json:"packetsReceivedLossRate"`
	// Derived
	BytesReceivedStr string
	BytesSentStr     string
	RTTStr           string
	ReceiveRateStr   string
	SendRateStr      string
	LinkCapacityStr  string
	LossRateStr      string
	Country          string
	CountryCode      string
}

type WebRTCSession struct {
	ID                        string  `json:"id"`
	Created                   string  `json:"created"`
	RemoteAddr                string  `json:"remoteAddr"`
	PeerConnectionEstablished bool    `json:"peerConnectionEstablished"`
	LocalCandidate            string  `json:"localCandidate"`
	RemoteCandidate           string  `json:"remoteCandidate"`
	State                     string  `json:"state"`
	Path                      string  `json:"path"`
	Query                     string  `json:"query"`
	User                      string  `json:"user"`
	UserAgent                 string  `json:"userAgent"`
	InboundBytes              uint64  `json:"inboundBytes"`
	OutboundBytes             uint64  `json:"outboundBytes"`
	PacketsLost               uint64  `json:"inboundRTPPacketsLost"`
	Jitter                    float64 `json:"inboundRTPPacketsJitter"`

	// Deprecated fields, kept for fallback against older MediaMTX servers
	LegacyBytesReceived uint64  `json:"bytesReceived"`
	LegacyBytesSent     uint64  `json:"bytesSent"`
	LegacyPacketsLost   uint64  `json:"rtpPacketsLost"`
	LegacyJitter        float64 `json:"rtpPacketsJitter"`

	// Derived
	JitterStr        string
	BytesReceivedStr string
	BytesSentStr     string
	Country          string
	CountryCode      string
}

// MoQSession represents a Media-over-QUIC session (new in MediaMTX v1.19.0).
type MoQSession struct {
	ID            string `json:"id"`
	Created       string `json:"created"`
	RemoteAddr    string `json:"remoteAddr"`
	State         string `json:"state"`
	Path          string `json:"path"`
	Query         string `json:"query"`
	User          string `json:"user"`
	UserAgent     string `json:"userAgent"`
	InboundBytes  uint64 `json:"inboundBytes"`
	OutboundBytes uint64 `json:"outboundBytes"`
	// Derived
	BytesReceivedStr string
	BytesSentStr     string
	Country          string
	CountryCode      string
}

// HLSSession represents an HLS reader session (new in MediaMTX v1.18.0).
// Unlike HLSMuxer it carries a remoteAddr, so HLS viewers can be geo-located.
type HLSSession struct {
	ID            string `json:"id"`
	Created       string `json:"created"`
	RemoteAddr    string `json:"remoteAddr"`
	Path          string `json:"path"`
	Query         string `json:"query"`
	User          string `json:"user"`
	UserAgent     string `json:"userAgent"`
	IsCDN         bool   `json:"isCDN"`
	OutboundBytes uint64 `json:"outboundBytes"`
	// Derived
	BytesSentStr string
	Country      string
	CountryCode  string
}

// GeoIPResult represents the response from ip-api.com
type GeoIPResult struct {
	Status      string `json:"status"`
	Country     string `json:"country"`
	CountryCode string `json:"countryCode"`
	Query       string `json:"query"`
}

// CountrySummary shows viewer count per country
type CountrySummary struct {
	Country     string
	CountryCode string
	Count       int
}

type StreamSummary struct {
	Name          string
	SourceType    string
	Tracks        []string
	WebRTCViewers int
	RTSPViewers   int
	RTMPViewers   int
	HLSViewers    int
	SRTViewers    int
	MoQViewers    int
	TotalViewers  int
	BandwidthStr  string
	TotalBytes    uint64
}

// MonitoringHTMLdata has the lists of all protocols embedded, see Monitoring
type MonitoringHTMLdata struct {
	Monitoring
	BaseURL           string
	ServerInfo        ServerInfo
	TotalStreams      int
	TotalViewers      int
	TotalBandwidthStr string
	StreamSummaries   []StreamSummary
	CountrySummaries  []CountrySummary
}
