package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// startViewer runs the app against a fake MediaMTX API. lists has the items of
// the list endpoints and objects everything else, both without the /v3 prefix.
func startViewer(t *testing.T, base string, lists map[string][]string, objects map[string]string) string {
	t.Helper()

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, pass, _ := r.BasicAuth(); user != "user" || pass != "pass" {
			t.Errorf("missing basic auth")
		}
		name := strings.TrimPrefix(r.URL.Path, "/v3")
		if object, ok := objects[name]; ok {
			io.WriteString(w, object)
			return
		}
		items, ok := lists[name]
		if !ok {
			http.Error(w, `{"error":"not found"}`, http.StatusNotFound)
			return
		}
		if r.URL.Query().Get("includeRecordings") == "true" {
			items = append(items[:len(items):len(items)], `{"name":"old","recording":false}`)
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		size, _ := strconv.Atoi(r.URL.Query().Get("itemsPerPage"))
		from, to := min(page*size, len(items)), min((page+1)*size, len(items))
		fmt.Fprintf(w, `{"itemCount":%d,"pageCount":%d,"items":[%s]}`,
			len(items), (len(items)+size-1)/size, strings.Join(items[from:to], ","))
	}))
	t.Cleanup(api.Close)

	mediamtxAPIBase, basePath = api.URL, base
	MEDIAMTX_USERNAME, MEDIAMTX_PASSWORD = "user", "pass"
	MEDIAMTX_WEBRTC_URL, MEDIAMTX_HLS_URL = "http://webrtc", "http://hls/"
	MEDIAMTX_RTSP_URL = "rtsp://rtsp"
	geoIPURL = "http://127.0.0.1:1" // never ask the real service in tests

	router := http.NewServeMux()
	if err := setupRoutes(router, api.Client(), api.Client()); err != nil {
		t.Fatal(err)
	}
	viewer := httptest.NewServer(router)
	t.Cleanup(viewer.Close)
	return viewer.URL
}

func get(t *testing.T, url string, header ...string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	for i := 0; i < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := http.DefaultTransport.RoundTrip(req) // does not follow redirects
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

// getPartial gets a URL like HTMX does and checks that the response has all of want exactly once
func getPartial(t *testing.T, url string, want ...string) string {
	t.Helper()
	resp, body := get(t, url, "HX-Request", "true")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s: status %d: %s", url, resp.StatusCode, body)
	}
	for _, w := range want {
		if n := strings.Count(body, w); n != 1 {
			t.Errorf("%s: found %q %d times", url, w, n)
		}
	}
	return body
}

func parsePath(t *testing.T, data string) Path {
	t.Helper()
	var p Path
	if err := json.Unmarshal([]byte(data), &p); err != nil {
		t.Fatal(err)
	}
	formatPathData(&p)
	return p
}

func TestBuildAPIBase(t *testing.T) {
	for in, want := range map[string]string{
		"example.com":              "http://example.com:9997",
		"http://example.com/":      "http://example.com:9997",
		"https://example.com":      "https://example.com:9997",
		"https://example.com:443":  "https://example.com:443",
		"127.0.0.1:1234":           "http://127.0.0.1:1234",
		"http://[::1]":             "http://[::1]:9997",
		"https://example.com/api/": "https://example.com:9997/api",
	} {
		if got, err := buildAPIBase(in, "9997"); err != nil || got != want {
			t.Errorf("buildAPIBase(%q) = %q, %v, want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"ftp://example.com", "http://", "http://a:b:c"} {
		if got, err := buildAPIBase(in, "9997"); err == nil {
			t.Errorf("buildAPIBase(%q) = %q, want an error", in, got)
		}
	}
}

func TestPathStatus(t *testing.T) {
	const when = `"2026-12-25T10:00:00+01:00"`
	const whenStr = "2026-12-25 10:00:00"
	tests := []struct {
		name, data, status, player, start, track string
		readers                                  int
	}{
		{"live", `{"available":true,"availableTime":` + when + `,"online":true,"onlineTime":` + when + `,
			"source":{"type":"rtspSession"},"readerCount":3,"tracks2":[{"codec":"H264","codecProps":{"width":1920,"height":1080,"profile":"High"}}]}`,
			statusLive, "hls", whenStr, "H264 1920x1080", 3},
		{"always available without publisher", `{"available":true,"availableTime":` + when + `,"online":false,"onlineTime":null,
			"source":null,"tracks2":[{"codec":"AV1","codecProps":{"width":640,"height":360,"profile":0}}],"ready":true}`,
			statusStandby, "hls", whenStr, "AV1 640x360", 0},
		{"on-demand source", `{"available":false,"online":true,"onlineTime":` + when + `,"source":{"type":"rtspSource"},"tracks2":[]}`,
			statusIdle, "", "", "", 0},
		{"offline", `{"available":false,"availableTime":null,"online":false,"onlineTime":null,"source":null,"tracks2":[]}`,
			statusOffline, "", "", "", 0},
		{"published with WebRTC", `{"available":true,"online":true,"source":{"type":"webRTCSession"},"tracks2":[{"codec":"Opus","codecProps":{"channelCount":2}}]}`,
			statusLive, "webrtc", "", "Opus 2ch", 0},
		{"old MediaMTX", `{"ready":true,"readyTime":` + when + `,"source":{"type":"rtmpConn"},"tracks":["H264"],"readers":[{"type":"x"},{"type":"y"}]}`,
			statusLive, "hls", whenStr, "H264", 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := parsePath(t, tt.data)
			track := strings.Join(p.Tracks, ",")
			if p.Status != tt.status || p.Player != tt.player || p.ReadyTimeStr != tt.start || track != tt.track || p.TotalReaders != tt.readers {
				t.Errorf("got status %q player %q start %q track %q readers %d", p.Status, p.Player, p.ReadyTimeStr, track, p.TotalReaders)
			}
		})
	}
}

func TestPrettyNames(t *testing.T) {
	for name, want := range map[string][2]string{
		"cam":              {"", "Cam"},
		"my-cam":           {"", "My-cam"},
		"live/front_door":  {"Live", "Front Door"},
		"a/b_c/__d":        {"A/B_c", "  D"},
		"building/1/cam_2": {"Building/1", "Cam 2"},
	} {
		if parent, pretty := prettyNames(name); parent != want[0] || pretty != want[1] {
			t.Errorf("%s: got %q %q, want %q", name, parent, pretty, want)
		}
	}
}

func TestStreamList(t *testing.T) {
	paths := []string{`{"name":"a/b-c","available":true,"online":true,"recording":true}`, `{"name":"a-b/c","recording":false}`}
	for i := range 2 * itemsPerPage {
		paths = append(paths, fmt.Sprintf(`{"name":"cam/%04d","recording":false}`, i))
	}
	url := startViewer(t, "/monitor", map[string][]string{"/paths/list": paths}, map[string]string{
		"/paths/get/a/b-c": `{"name":"a/b-c","available":true,"readerCount":7}`,
	})

	body := getPartial(t, url+"/monitor/connect-to-server/",
		`data-path="a/b-c"`, `data-path="a-b/c"`, `data-src="http://hls/a/b-c/index.m3u8"`,
		`data-copy="rtsp://rtsp/a/b-c"`, `data-copy="http://hls/a/b-c/index.m3u8"`, `hx-get="/monitor/stream-detail/a/b-c"`, `title="Recording"`)
	if got := strings.Count(body, "data-path="); got != len(paths) {
		t.Errorf("got %d cards, want %d", got, len(paths))
	}
	if strings.Contains(body, "collapse show") || strings.Count(body, `class="collapse"`) != 3 {
		t.Error("want 3 categories, all closed")
	}

	getPartial(t, url+"/monitor/stream-detail/a/b-c", `data-copy="http://hls/a/b-c/index.m3u8"`, `data-src="http://hls/a/b-c/index.m3u8"`)
	if got := getPartial(t, url+"/monitor/viewCount/a/b-c"); got != "7" {
		t.Errorf("got view count %q", got)
	}
	if resp, _ := get(t, url+"/monitor/viewCount/gone", "HX-Request", "true"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("missing path: got status %d", resp.StatusCode)
	}
}

// Streams that are not ready have no player, but the URL to try them
func TestNotReady(t *testing.T) {
	const path = `{"name":"cam","available":false,"online":true,"source":{"type":"rtspSource"},"recording":false}`
	url := startViewer(t, "", map[string][]string{"/paths/list": {path}}, map[string]string{"/paths/get/cam": path})
	for _, page := range []string{"/connect-to-server/", "/stream-detail/cam"} {
		getPartial(t, url+page, `data-player="" data-src="http://hls/cam/index.m3u8"`, "data-connect")
	}
}

func TestSourceURL(t *testing.T) {
	url := startViewer(t, "", nil, map[string]string{
		"/paths/get/cam":           `{"name":"cam","confName":"cam","recording":false,"source":{"type":"hlsSource"}}`,
		"/config/paths/get/cam":    `{"source":"hlss://example.com/live/index.m3u8"}`,
		"/paths/get/secret":        `{"name":"secret","confName":"secret","recording":false,"source":{"type":"rtspSource"}}`,
		"/config/paths/get/secret": `{"source":"rtsp://admin:hunter2@example.com/cam"}`,
	})
	defer func() { MEDIAMTX_SHOW_SOURCES, MEDIAMTX_CENSOR_SOURCES = false, false }()
	MEDIAMTX_CENSOR_SOURCES = true

	if body := getPartial(t, url+"/stream-detail/cam"); strings.Contains(body, "example.com") {
		t.Error("shows the source while it is switched off")
	}
	MEDIAMTX_SHOW_SOURCES = true
	getPartial(t, url+"/stream-detail/cam", `data-copy="https://example.com/live/index.m3u8"`)
	if body := getPartial(t, url+"/stream-detail/secret", `data-copy="rtsp://CENSORED:CENSORED@example.com/cam"`); strings.Contains(body, "hunter2") {
		t.Error("shows a password")
	}
	MEDIAMTX_CENSOR_SOURCES = false
	getPartial(t, url+"/stream-detail/secret", `data-copy="rtsp://admin:hunter2@example.com/cam"`)
}

func TestShareableSource(t *testing.T) {
	for source, want := range map[string]string{
		"rtsp://example.com:554/cam":                       "rtsp://example.com:554/cam",
		"wheps://example.com/cam/whep":                     "https://example.com/cam/whep",
		"rtsp://admin@example.com/cam":                     "rtsp://CENSORED@example.com/cam",
		"rtsp://admin:p@ss@example.com/cam":                "rtsp://CENSORED:CENSORED@example.com/cam",
		"hlss://example.com/a.m3u8?token=s3cret&b=2":       "https://example.com/a.m3u8?token=CENSORED&b=CENSORED",
		"hlss://example.com/a.m3u8?s3cret==":               "https://example.com/a.m3u8?CENSORED",
		"srt://example.com:1?streamid=a&passphrase=s3cret": "srt://example.com:1?streamid=CENSORED&passphrase=CENSORED",
		"https://example.com/a#s3cret":                     "https://example.com/a#CENSORED",
		// Passwords that should have been escaped
		"rtsp://admin:12/34@example.com/cam": "",
		"rtsp://admin:12?34@example.com/cam": "",
		"rtsp://admin:12#34@example.com/cam": "",
		"rtsp://admin:s3/cret@example.com/":  "",
		"rtsp://example.com/$G1":             "",
		"publisher":                          "",
	} {
		if got := shareableSource(source, true); got != want {
			t.Errorf("%q: got %q, want %q", source, got, want)
		}
	}

	const full = "rtsp://admin:hunter2@example.com/cam?token=1"
	if got := shareableSource(full, false); got != full {
		t.Errorf("not censored: got %q", got)
	}
}

func TestRecordingFallback(t *testing.T) {
	url := startViewer(t, "", map[string][]string{
		"/paths/list":      {`{"name":"a"}`, `{"name":"b"}`}, // before v1.22
		"/recordings/list": {`{"name":"b","segments":[]}`},
	}, nil)
	getPartial(t, url+"/connect-to-server/", `title="Recording"`)
}

func TestRecordings(t *testing.T) {
	const recording = `{"name":"live/my-cam","segments":[{"start":"2026-12-25T10:00:00.5+01:00"}]}`
	url := startViewer(t, "", map[string][]string{"/recordings/list": {recording}}, map[string]string{
		"/recordings/get/live/my-cam": recording,
	})
	defer func() { MEDIAMTX_PLAYBACK_URL = "" }()
	playback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `[{"start":"2026-12-25T10:00:00.5+01:00","duration":61.5,"url":"x"}]`)
	}))
	defer playback.Close()
	MEDIAMTX_PLAYBACK_URL = playback.URL

	getPartial(t, url+"/recordings-list/", `hx-get="/recording-detail/live/my-cam"`, "1 segments")
	getPartial(t, url+"/recording-detail/live/my-cam", "1m 1s",
		`/get?duration=61.500000&amp;format=fmp4&amp;path=live%2Fmy-cam&amp;start=2026-12-25T09%3A00%3A00.5Z"`)
}

// TestFindRecordings checks the way used since v1.23
func TestFindRecordings(t *testing.T) {
	const none = `{"segments":[]}`
	const some = `{"name":"camera","segments":[{"start":"2026-12-25T10:00:00Z"}]}`
	url := startViewer(t, "", map[string][]string{
		"/paths/list": {`{"name":"live"}`, `{"name":"camera"}`, `{"name":"now","recording":true}`},
	}, map[string]string{
		"/info": `{"version":"v1.23.0"}`, "/recordings/get/live": none, "/recordings/get/camera": some,
	})
	body := getPartial(t, url+"/recordings-list/", "/recording-detail/camera", "/recording-detail/now", "/recording-detail/old", "1 segments")
	if strings.Contains(body, "/recording-detail/live") {
		t.Error("lists a path without recordings")
	}

	for version, want := range map[string]bool{"v1.22.1": false, "v1.23.0": true, "v2.0.0": true, "": false, "abc": false} {
		if supportsIncludeRecordings(version) != want {
			t.Errorf("version %q: want %v", version, want)
		}
	}
}

func TestMonitoring(t *testing.T) {
	paths := []string{`{"name":"cam","available":true,"online":true,"recording":false}`}
	tests := map[string]map[string][]string{
		"v1.23": {
			"/paths/list":           paths,
			"/webrtc/sessions/list": {`{"path":"cam","state":"read","remoteAddr":"192.168.1.2:1","inboundBytes":1024,"outboundBytes":2048,"inboundRTPPacketsLost":5}`},
			"/rtsps/sessions/list":  {`{"path":"cam","state":"read","transportProtocol":"tcp"}`},
			"/hls/sessions/list":    {`{"path":"cam"}`},
			"/moq/sessions/list":    {`{"path":"cam","state":"read","outboundBytes":1024}`},
		},
		"before v1.17": {
			"/paths/list":          paths,
			"/webrtcsessions/list": {`{"path":"cam","state":"read","bytesReceived":1024,"bytesSent":3072,"rtpPacketsLost":5}`},
			"/rtspssessions/list":  {`{"path":"cam","state":"read","transport":"tcp"}`},
			"/hlssessions/list":    {`{"path":"cam"}`, `{"path":"cam"}`},
		},
	}
	for name, lists := range tests {
		t.Run(name, func(t *testing.T) {
			url := startViewer(t, "", lists, map[string]string{"/info": `{"version":"v1.0.0"}`})
			getPartial(t, url+"/monitoring-list/",
				"<strong>4</strong>",                   // viewers
				`<div class="stat-value">4.0 KB</div>`, // total bandwidth
				"<td>tcp</td>", "<td>5</td>")
		})
	}
}

func TestAPIDown(t *testing.T) {
	url := startViewer(t, "", nil, nil)
	mediamtxAPIBase = "http://127.0.0.1:1"
	for _, path := range []string{"/connect-to-server/", "/recordings-list/", "/monitoring-list/"} {
		if resp, _ := get(t, url+path, "HX-Request", "true"); resp.StatusCode != http.StatusBadGateway {
			t.Errorf("%s: got status %d", path, resp.StatusCode)
		}
	}
}

func TestGeoIP(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		var ips []string
		json.NewDecoder(r.Body).Decode(&ips)
		if len(ips) > 100 {
			t.Errorf("%d IPs in one batch", len(ips))
		}
		results := []GeoIPResult{}
		for _, ip := range ips {
			if !isPublicIP(ip) {
				t.Errorf("asked for %s", ip)
			}
			if ip == "8.8.8.8" {
				results = append(results, GeoIPResult{Status: "success", Country: "Testland", CountryCode: "TL", Query: ip})
			} else {
				results = append(results, GeoIPResult{Status: "fail", Query: ip})
			}
		}
		json.NewEncoder(w).Encode(results)
	}))
	defer server.Close()
	geoIPURL, geoRetryAt = server.URL, time.Time{}

	ips := []string{"8.8.8.8", "192.168.1.2", "127.0.0.1", "::1", "fd00::1", ""}
	for i := range 150 {
		ips = append(ips, fmt.Sprintf("9.9.9.%d", i))
	}
	for range 2 { // the second time everything comes from the cache
		if got := lookupGeoIP(t.Context(), server.Client(), ips); len(got) != 1 || got["8.8.8.8"].Country != "Testland" {
			t.Errorf("got %v", got)
		}
	}
	if requests != 2 {
		t.Errorf("got %d requests, want 2", requests)
	}
}

func TestRoutes(t *testing.T) {
	for _, base := range []string{"", "/monitor"} {
		url := startViewer(t, base, nil, nil)
		for path, want := range map[string]int{
			"/":                                     200,
			"/recordings/":                          200,
			"/monitoring/":                          200,
			"/connect-to-server/":                   303, // only for htmx
			"/nope":                                 404,
			"/static/pictures/icon.png":             200,
			"/static/js/app.js":                     200,
			"/static/js/nope.js":                    404,
			"/static/html_templates/path_list.html": 404,
		} {
			if resp, _ := get(t, url+base+path); resp.StatusCode != want {
				t.Errorf("%s%s: got %d, want %d", base, path, resp.StatusCode, want)
			}
		}
	}

	url := startViewer(t, "/monitor", nil, nil)
	if resp, _ := get(t, url+"/monitor"); resp.Header.Get("Location") != "/monitor/" {
		t.Errorf("/monitor: got status %d to %q", resp.StatusCode, resp.Header.Get("Location"))
	}
}

func TestStaticCaching(t *testing.T) {
	url := startViewer(t, "", nil, nil) + "/static/js/hls.min.js"

	resp, zipped := get(t, url, "Accept-Encoding", "gzip")
	if resp.Header.Get("Content-Encoding") != "gzip" {
		t.Error("not compressed")
	}
	plainResp, plain := get(t, url, "Accept-Encoding", "identity")
	if plainResp.Header.Get("Content-Encoding") != "" || len(plain) <= len(zipped) {
		t.Errorf("identity: %d bytes, gzip: %d bytes", len(plain), len(zipped))
	}
	resp, body := get(t, url, "Accept-Encoding", "gzip", "If-None-Match", resp.Header.Get("ETag"))
	if resp.StatusCode != http.StatusNotModified || body != "" {
		t.Errorf("revalidating: got %d with %d bytes", resp.StatusCode, len(body))
	}
}
