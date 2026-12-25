package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	log "github.com/s00500/env_logger"
)

const (
	itemsPerPage = 1000
	timeFormat   = "2006-01-02 15:04:05"
)

// errNotFound is returned when the API answers with 404: the item is gone, the
// protocol is disabled on the server or the server is too old for the endpoint
var errNotFound = errors.New("not found")

// buildAPIBase turns the configured API address and port into a base URL.
// A port or scheme that is part of the address wins over the defaults.
func buildAPIBase(address, defaultPort string) (string, error) {
	if !strings.Contains(address, "://") {
		address = "http://" + address
	}

	u, err := url.Parse(address)
	if err != nil {
		return "", err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("unsupported scheme %q, use http or https", u.Scheme)
	}
	if u.Hostname() == "" {
		return "", fmt.Errorf("missing host in %q", address)
	}

	port := cmp.Or(u.Port(), defaultPort)
	return u.Scheme + "://" + net.JoinHostPort(u.Hostname(), port) + strings.TrimRight(u.Path, "/"), nil
}

// mediamtxAPIRequest gets an API endpoint and decodes the JSON response into target
func mediamtxAPIRequest(ctx context.Context, client *http.Client, endpoint string, target any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mediamtxAPIBase+endpoint, nil)
	if err != nil {
		return err
	}

	if MEDIAMTX_USERNAME != "" || MEDIAMTX_PASSWORD != "" {
		req.SetBasicAuth(MEDIAMTX_USERNAME, MEDIAMTX_PASSWORD)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		err := fmt.Errorf("MediaMTX API returned status %d for %s: %s", resp.StatusCode, endpoint, body)
		if resp.StatusCode == http.StatusNotFound {
			err = fmt.Errorf("%w: %w", errNotFound, err)
		}
		return err
	}

	return json.NewDecoder(resp.Body).Decode(target)
}

// getList fetches all items of a list endpoint, following the pagination.
// MediaMTX v1.21 renamed most of them, legacyEndpoint is tried when the new name is not found.
func getList[T any](ctx context.Context, client *http.Client, endpoint, legacyEndpoint string) ([]T, error) {
	var items []T

	separator := "?"
	if strings.Contains(endpoint, "?") {
		separator = "&"
	}

	for page := 0; ; page++ {
		var data struct {
			PageCount int `json:"pageCount"`
			Items     []T `json:"items"`
		}

		err := mediamtxAPIRequest(ctx, client, fmt.Sprintf("%s%spage=%d&itemsPerPage=%d", endpoint, separator, page, itemsPerPage), &data)
		if errors.Is(err, errNotFound) && page == 0 && legacyEndpoint != "" {
			return getList[T](ctx, client, legacyEndpoint, "")
		}
		if err != nil {
			return nil, err
		}

		items = append(items, data.Items...)
		if page+1 >= data.PageCount || len(data.Items) == 0 {
			return items, nil
		}
	}
}

func getMediamtxPaths(ctx context.Context, client *http.Client) ([]Path, error) {
	paths, err := getList[Path](ctx, client, "/v3/paths/list", "")
	if err != nil {
		return nil, err
	}

	for i := range paths {
		formatPathData(&paths[i])
	}
	slices.SortFunc(paths, func(a, b Path) int {
		return cmp.Or(cmp.Compare(a.PathName, b.PathName), cmp.Compare(a.PrettyName, b.PrettyName), cmp.Compare(a.Name, b.Name))
	})
	return paths, nil
}

func getMediamtxPath(ctx context.Context, client *http.Client, name string) (Path, error) {
	path := Path{}
	if err := mediamtxAPIRequest(ctx, client, "/v3/paths/get/"+escapePath(name), &path); err != nil {
		return path, err
	}
	formatPathData(&path)
	return path, nil
}

// getSourceURL returns where MediaMTX pulls a path from. It is empty when the path is
// published to MediaMTX, or when the URL can't be shown.
func getSourceURL(ctx context.Context, client *http.Client, path Path) string {
	if !MEDIAMTX_SHOW_SOURCES || !strings.HasSuffix(path.Source.Type, "Source") {
		return ""
	}

	var conf struct {
		Source string `json:"source"`
	}
	if err := mediamtxAPIRequest(ctx, client, "/v3/config/paths/get/"+escapePath(path.ConfName), &conf); err != nil {
		log.Debugf("Getting the source of %s: %s", path.Name, err)
		return ""
	}
	return shareableSource(conf.Source, MEDIAMTX_CENSOR_SOURCES)
}

const censored = "CENSORED"

// shareableSource converts a source from the MediaMTX config to a normal URL.
// It returns an empty string for sources that are not a URL or that can't be censored safely.
func shareableSource(source string, censor bool) string {
	u, err := url.Parse(source)
	if err != nil || u.Host == "" || strings.Contains(source, "$") { // $ is a placeholder that MediaMTX fills in
		return ""
	}

	// MediaMTX has its own schemes for these
	switch u.Scheme {
	case "hls", "whep":
		u.Scheme = "http"
	case "hlss", "wheps":
		u.Scheme = "https"
	}
	if !censor {
		return u.String()
	}

	// An @ after the host is most likely a password with an unescaped / ? or #,
	// parts of it are then in the wrong place
	if strings.Contains(u.Path+u.RawQuery+u.Fragment, "@") {
		return ""
	}
	if u.User != nil {
		if _, hasPassword := u.User.Password(); hasPassword {
			u.User = url.UserPassword(censored, censored)
		} else {
			u.User = url.User(censored)
		}
	}
	if u.RawQuery != "" {
		// We can't know which values are secret, so none of them is shown
		params := strings.Split(u.RawQuery, "&")
		for i, param := range params {
			key, value, _ := strings.Cut(param, "=")
			if strings.Trim(value, "=") == "" {
				params[i] = censored // can be a token without a name
			} else {
				params[i] = key + "=" + censored
			}
		}
		u.RawQuery = strings.Join(params, "&")
	}
	if u.Fragment != "" {
		u.Fragment, u.RawFragment = censored, ""
	}
	return u.String()
}

// markRecordings fills IsRecording. MediaMTX reports it since v1.22, on older
// versions every path that has recordings is marked.
func markRecordings(ctx context.Context, client *http.Client, paths []Path) {
	hasRecordings := map[string]bool{}
	if slices.ContainsFunc(paths, func(p Path) bool { return p.Recording == nil }) {
		recordings, err := getList[Recording](ctx, client, "/v3/recordings/list", "")
		if err != nil {
			log.Debugf("Skipping recordings: %s", err)
		}
		for _, rec := range recordings {
			hasRecordings[rec.Name] = true
		}
	}

	for i, path := range paths {
		if path.Recording != nil {
			paths[i].IsRecording = *path.Recording
		} else {
			paths[i].IsRecording = hasRecordings[path.Name]
		}
	}
}

// formatPathData derives everything the templates need. The fields that MediaMTX
// deprecated are only used when an older server does not send the new ones.
func formatPathData(path *Path) {
	path.Ready = path.Available || path.LegacyReady
	online := path.Ready
	if path.Online != nil {
		online = *path.Online
	}

	startTime := path.AvailableTime
	switch {
	case online && path.Ready:
		path.Status = statusLive
		if !path.OnlineTime.IsZero() {
			startTime = path.OnlineTime
		}
	case path.Ready:
		path.Status = statusStandby
	case online:
		path.Status = statusIdle
	default:
		path.Status = statusOffline
	}
	if startTime.IsZero() {
		startTime = path.LegacyReadyTime
	}
	if !startTime.IsZero() {
		path.ReadyTimeStr = startTime.Format(timeFormat)
	}

	path.Tracks = path.LegacyTracks
	if len(path.Tracks2) > 0 {
		path.Tracks = nil
		for _, track := range path.Tracks2 {
			path.Tracks = append(path.Tracks, track.String())
		}
	}

	path.TotalReaders = cmp.Or(path.ReaderCount, len(path.LegacyReaders))
	path.InboundBytes = cmp.Or(path.InboundBytes, path.LegacyBytesReceived)

	path.StreamWebRTC = streamURL(MEDIAMTX_WEBRTC_URL, path.Name)
	path.StreamHls = streamURL(MEDIAMTX_HLS_URL, path.Name)
	path.StreamRtmp = streamURL(MEDIAMTX_RTMP_URL, path.Name)
	path.StreamRtsp = streamURL(MEDIAMTX_RTSP_URL, path.Name)
	path.StreamMoq = streamURL(MEDIAMTX_MOQ_URL, path.Name)
	if MEDIAMTX_SRT_URL != "" {
		// SRT uses a streamid query parameter instead of a URL path
		path.StreamSrt = fmt.Sprintf("%s?streamid=read:%s", MEDIAMTX_SRT_URL, path.Name)
	}

	// The URL is also set when the path is not ready, requesting it starts on-demand sources
	path.PlayerUrl = path.StreamHls + "/index.m3u8"
	if path.Ready {
		path.Player = "hls"
		if path.Source.Type == "webRTCSession" {
			path.Player = "webrtc"
			path.PlayerUrl = path.StreamWebRTC + "/"
		}
	}

	path.PathName, path.PrettyName = prettyNames(path.Name)
}

func streamURL(base, name string) string {
	if base == "" {
		return ""
	}
	return strings.TrimRight(base, "/") + "/" + name
}

// escapePath escapes a path name for use in a URL, keeping the slashes
func escapePath(name string) string {
	return (&url.URL{Path: name}).EscapedPath()
}

// prettyNames splits a path name into the parent path, which is empty for root paths, and a display name
func prettyNames(name string) (parent, pretty string) {
	parts := strings.Split(name, "/")
	for i := range parts {
		parts[i] = upperFirst(parts[i])
	}
	last := len(parts) - 1

	words := strings.Split(parts[last], "_")
	for i := range words {
		words[i] = upperFirst(words[i])
	}
	return strings.Join(parts[:last], "/"), strings.Join(words, " ")
}

// upperFirst upper cases the first letter, MediaMTX only allows ASCII in path names
func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// String describes the track, for example "H264 1920x1080" or "Opus 2ch"
func (t PathTrack) String() string {
	s := t.Codec
	if t.Props == nil {
		return s
	}
	if t.Props.Width > 0 && t.Props.Height > 0 {
		s += fmt.Sprintf(" %dx%d", t.Props.Width, t.Props.Height)
	}
	if t.Props.SampleRate > 0 {
		s += fmt.Sprintf(" %gkHz", float64(t.Props.SampleRate)/1000)
	}
	if t.Props.ChannelCount > 0 {
		s += fmt.Sprintf(" %dch", t.Props.ChannelCount)
	}
	return s
}

// Recording API functions

// getMediamtxRecordings returns the paths that have recordings. /v3/recordings/list opens
// every segment to get its duration, which can take minutes, so it is only used when
// the server is too old for the includeRecordings option (before v1.23).
func getMediamtxRecordings(ctx context.Context, client *http.Client) ([]Recording, error) {
	info, err := getMediamtxInfo(ctx, client)
	if err != nil && !errors.Is(err, errNotFound) {
		return nil, err
	}

	var recordings []Recording
	if supportsIncludeRecordings(info.Version) {
		recordings, err = findRecordings(ctx, client)
	} else {
		recordings, err = getList[Recording](ctx, client, "/v3/recordings/list", "")
	}
	if err != nil {
		return nil, err
	}

	for i := range recordings {
		formatRecordingData(&recordings[i])
	}
	slices.SortFunc(recordings, func(a, b Recording) int {
		return cmp.Or(cmp.Compare(a.PathName, b.PathName), cmp.Compare(a.PrettyName, b.PrettyName), cmp.Compare(a.Name, b.Name))
	})
	return recordings, nil
}

func supportsIncludeRecordings(version string) bool {
	var major, minor int
	if _, err := fmt.Sscanf(version, "v%d.%d", &major, &minor); err != nil {
		return false
	}
	return major > 1 || (major == 1 && minor >= 23)
}

// findRecordings compares the active paths with the list that includes recordings.
// The difference has recordings for sure, but MediaMTX does not tell which of the
// active paths have some, so those are checked one by one.
func findRecordings(ctx context.Context, client *http.Client) ([]Recording, error) {
	active, err := getList[Path](ctx, client, "/v3/paths/list", "")
	if err != nil {
		return nil, err
	}
	all, err := getList[Path](ctx, client, "/v3/paths/list?includeRecordings=true", "")
	if err != nil {
		return nil, err
	}

	isActive := map[string]bool{}
	for _, path := range active {
		isActive[path.Name] = true
	}

	found := make([]*Recording, len(all))
	limit := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, path := range all {
		if !isActive[path.Name] || (path.Recording != nil && *path.Recording) {
			found[i] = &Recording{Name: path.Name}
			continue
		}

		wg.Go(func() {
			limit <- struct{}{}
			defer func() { <-limit }()

			ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			recording := Recording{}
			err := mediamtxAPIRequest(ctx, client, "/v3/recordings/get/"+escapePath(path.Name), &recording)
			switch {
			case err == nil && len(recording.Segments) > 0:
				found[i] = &recording
			case errors.Is(err, context.DeadlineExceeded):
				// Paths without recordings answer right away, so there is something to scan
				found[i] = &Recording{Name: path.Name}
			case err != nil:
				log.Debugf("Checking recordings of %s: %s", path.Name, err)
			}
		})
	}
	wg.Wait()

	var recordings []Recording
	for _, recording := range found {
		if recording != nil {
			recordings = append(recordings, *recording)
		}
	}
	return recordings, ctx.Err()
}

func getMediamtxRecording(ctx context.Context, client *http.Client, name string) (Recording, error) {
	recording := Recording{}
	if err := mediamtxAPIRequest(ctx, client, "/v3/recordings/get/"+escapePath(name), &recording); err != nil {
		return recording, err
	}
	formatRecordingData(&recording)
	return recording, nil
}

func getPlaybackSegments(ctx context.Context, client *http.Client, pathName string) ([]PlaybackSegment, error) {
	if MEDIAMTX_PLAYBACK_URL == "" {
		return nil, nil
	}

	listURL := fmt.Sprintf("%s/list?path=%s", MEDIAMTX_PLAYBACK_URL, url.QueryEscape(pathName))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, listURL, nil)
	if err != nil {
		return nil, err
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("playback server returned status %d: %s", resp.StatusCode, string(body))
	}

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	var segments []PlaybackSegment
	err = json.Unmarshal(respBody, &segments)
	if err != nil {
		return nil, err
	}

	for i, seg := range segments {
		segments[i].StartStr = seg.Start.Format(timeFormat)
		segments[i].PlayUrl = fmt.Sprintf("%s/get?%s", MEDIAMTX_PLAYBACK_URL, url.Values{
			"path":     {pathName},
			"start":    {seg.Start.UTC().Format(time.RFC3339Nano)},
			"duration": {fmt.Sprintf("%f", seg.Duration)},
			"format":   {"fmp4"},
		}.Encode())

		totalSeconds := int(seg.Duration)
		hours := totalSeconds / 3600
		minutes := (totalSeconds % 3600) / 60
		seconds := totalSeconds % 60
		if hours > 0 {
			segments[i].DurationStr = fmt.Sprintf("%dh %dm %ds", hours, minutes, seconds)
		} else if minutes > 0 {
			segments[i].DurationStr = fmt.Sprintf("%dm %ds", minutes, seconds)
		} else {
			segments[i].DurationStr = fmt.Sprintf("%ds", seconds)
		}
	}

	return segments, nil
}

func formatRecordingData(rec *Recording) {
	rec.SegmentCount = len(rec.Segments)
	rec.PathName, rec.PrettyName = prettyNames(rec.Name)

	if len(rec.Segments) > 0 {
		rec.OldestSegment = rec.Segments[0].Start.Format(timeFormat)
		rec.NewestSegment = rec.Segments[len(rec.Segments)-1].Start.Format(timeFormat)
	}
}

func groupRecordings(recordings []Recording) []RecordingGroup {
	groupMap := make(map[string][]Recording)
	var groupOrder []string

	for _, r := range recordings {
		name := r.PathName
		if name == "" {
			name = "Recordings"
		}
		if _, exists := groupMap[name]; !exists {
			groupOrder = append(groupOrder, name)
		}
		groupMap[name] = append(groupMap[name], r)
	}

	groups := make([]RecordingGroup, 0, len(groupOrder))
	for _, name := range groupOrder {
		groups = append(groups, RecordingGroup{
			GroupName:  name,
			Recordings: groupMap[name],
		})
	}
	return groups
}

// Monitoring API functions

// GeoIP cache
var (
	geoCache   = make(map[string]GeoIPResult)
	geoRetryAt time.Time
	geoCacheMu sync.Mutex
	geoIPURL   = "http://ip-api.com/batch?fields=status,country,countryCode,query"
)

// extractIP strips the port from a remoteAddr string (e.g., "1.2.3.4:5678" -> "1.2.3.4")
func extractIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return remoteAddr
	}
	return host
}

// isPublicIP tells if an address can be located, the others never leave the server
func isPublicIP(ip string) bool {
	addr, err := netip.ParseAddr(ip)
	return err == nil && addr.IsGlobalUnicast() && !addr.Unmap().IsPrivate()
}

// lookupGeoIP does a GeoIP lookup via ip-api.com for any public IPs not already cached.
// It returns a map from IP to GeoIPResult.
func lookupGeoIP(ctx context.Context, client *http.Client, ips []string) map[string]GeoIPResult {
	geoCacheMu.Lock()
	defer geoCacheMu.Unlock()

	var toLookup []string
	for _, ip := range ips {
		if _, cached := geoCache[ip]; !cached && isPublicIP(ip) {
			toLookup = append(toLookup, ip)
		}
	}

	if time.Now().After(geoRetryAt) {
		// ip-api.com allows up to 100 IPs per batch
		for batch := range slices.Chunk(toLookup, 100) {
			results, err := requestGeoIP(ctx, client, batch)
			if err != nil {
				// Most likely the rate limit, which is counted per minute
				log.Debugf("GeoIP lookup failed: %s", err)
				geoRetryAt = time.Now().Add(time.Minute)
				break
			}
			// Also keep the failed ones, asking again does not help
			for _, r := range results {
				geoCache[r.Query] = r
			}
		}
	}

	result := make(map[string]GeoIPResult)
	for _, ip := range ips {
		if cached, ok := geoCache[ip]; ok && cached.Status == "success" {
			result[ip] = cached
		}
	}
	return result
}

func requestGeoIP(ctx context.Context, client *http.Client, ips []string) ([]GeoIPResult, error) {
	body, err := json.Marshal(ips)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, geoIPURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}

	var results []GeoIPResult
	err = json.NewDecoder(resp.Body).Decode(&results)
	return results, err
}

// collectRemoteIPs extracts unique IPs from all connection types
func collectRemoteIPs(
	webrtcSessions []WebRTCSession,
	rtspSessions []RTSPSession,
	rtmpConns []RTMPConn,
	srtConns []SRTConn,
	hlsSessions []HLSSession,
	moqSessions []MoQSession,
) []string {
	seen := make(map[string]bool)
	var ips []string

	addIP := func(remoteAddr string) {
		ip := extractIP(remoteAddr)
		if ip != "" && !seen[ip] {
			seen[ip] = true
			ips = append(ips, ip)
		}
	}

	for _, s := range webrtcSessions {
		addIP(s.RemoteAddr)
	}
	for _, s := range rtspSessions {
		addIP(s.RemoteAddr)
	}
	for _, c := range rtmpConns {
		addIP(c.RemoteAddr)
	}
	for _, c := range srtConns {
		addIP(c.RemoteAddr)
	}
	for _, s := range hlsSessions {
		addIP(s.RemoteAddr)
	}
	for _, s := range moqSessions {
		addIP(s.RemoteAddr)
	}

	return ips
}

// applyGeoData enriches connection structs with country info and returns a country summary
func applyGeoData(
	geoMap map[string]GeoIPResult,
	webrtcSessions []WebRTCSession,
	rtspSessions []RTSPSession,
	rtmpConns []RTMPConn,
	srtConns []SRTConn,
	hlsSessions []HLSSession,
	moqSessions []MoQSession,
) []CountrySummary {
	countryCount := make(map[string]*CountrySummary)
	var countryOrder []string

	addCountry := func(ip string) {
		geo, ok := geoMap[ip]
		if !ok || geo.Country == "" {
			return
		}
		if _, exists := countryCount[geo.CountryCode]; !exists {
			countryCount[geo.CountryCode] = &CountrySummary{
				Country:     geo.Country,
				CountryCode: geo.CountryCode,
			}
			countryOrder = append(countryOrder, geo.CountryCode)
		}
		countryCount[geo.CountryCode].Count++
	}

	for i, s := range webrtcSessions {
		ip := extractIP(s.RemoteAddr)
		if geo, ok := geoMap[ip]; ok {
			webrtcSessions[i].Country = geo.Country
			webrtcSessions[i].CountryCode = geo.CountryCode
		}
		if s.State == "read" {
			addCountry(ip)
		}
	}
	for i, s := range rtspSessions {
		ip := extractIP(s.RemoteAddr)
		if geo, ok := geoMap[ip]; ok {
			rtspSessions[i].Country = geo.Country
			rtspSessions[i].CountryCode = geo.CountryCode
		}
		if s.State == "read" {
			addCountry(ip)
		}
	}
	for i, c := range rtmpConns {
		ip := extractIP(c.RemoteAddr)
		if geo, ok := geoMap[ip]; ok {
			rtmpConns[i].Country = geo.Country
			rtmpConns[i].CountryCode = geo.CountryCode
		}
		if c.State == "read" {
			addCountry(ip)
		}
	}
	for i, c := range srtConns {
		ip := extractIP(c.RemoteAddr)
		if geo, ok := geoMap[ip]; ok {
			srtConns[i].Country = geo.Country
			srtConns[i].CountryCode = geo.CountryCode
		}
		if c.State == "read" {
			addCountry(ip)
		}
	}
	// HLS reader sessions are always viewers (no publish state).
	for i, s := range hlsSessions {
		ip := extractIP(s.RemoteAddr)
		if geo, ok := geoMap[ip]; ok {
			hlsSessions[i].Country = geo.Country
			hlsSessions[i].CountryCode = geo.CountryCode
		}
		addCountry(ip)
	}
	for i, s := range moqSessions {
		ip := extractIP(s.RemoteAddr)
		if geo, ok := geoMap[ip]; ok {
			moqSessions[i].Country = geo.Country
			moqSessions[i].CountryCode = geo.CountryCode
		}
		if s.State == "read" {
			addCountry(ip)
		}
	}

	// Build sorted summary (by count descending)
	summaries := make([]CountrySummary, 0, len(countryOrder))
	for _, code := range countryOrder {
		summaries = append(summaries, *countryCount[code])
	}
	slices.SortFunc(summaries, func(a, b CountrySummary) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Country, b.Country))
	})

	return summaries
}

func formatBytes(b uint64) string {
	const (
		KB = 1024
		MB = KB * 1024
		GB = MB * 1024
	)
	switch {
	case b >= GB:
		return fmt.Sprintf("%.1f GB", float64(b)/float64(GB))
	case b >= MB:
		return fmt.Sprintf("%.1f MB", float64(b)/float64(MB))
	case b >= KB:
		return fmt.Sprintf("%.1f KB", float64(b)/float64(KB))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func getMediamtxInfo(ctx context.Context, client *http.Client) (ServerInfo, error) {
	data := ServerInfo{}
	err := mediamtxAPIRequest(ctx, client, "/v3/info", &data)
	if err != nil {
		return data, err
	}

	started, parseErr := time.Parse(time.RFC3339Nano, data.Started)
	if parseErr == nil {
		uptime := time.Since(started)
		days := int(uptime.Hours()) / 24
		hours := int(uptime.Hours()) % 24
		minutes := int(uptime.Minutes()) % 60
		if days > 0 {
			data.UptimeStr = fmt.Sprintf("%dd %dh %dm", days, hours, minutes)
		} else if hours > 0 {
			data.UptimeStr = fmt.Sprintf("%dh %dm", hours, minutes)
		} else {
			data.UptimeStr = fmt.Sprintf("%dm", minutes)
		}
	} else {
		data.UptimeStr = "Unknown"
	}

	return data, nil
}

// Monitoring holds the sessions and connections of all protocols
type Monitoring struct {
	WebRTC      []WebRTCSession
	RTSP        []RTSPSession // including RTSPS
	RTMP        []RTMPConn    // including RTMPS
	SRT         []SRTConn
	MoQ         []MoQSession
	HLSMuxers   []HLSMuxer
	HLSSessions []HLSSession
}

// getMediamtxMonitoring fetches the lists of all protocols at the same time.
// Protocols that fail or are disabled on the server stay empty.
func getMediamtxMonitoring(ctx context.Context, client *http.Client) Monitoring {
	var data Monitoring
	var rtsps []RTSPSession
	var rtmps []RTMPConn

	var wg sync.WaitGroup
	fetchList(&wg, ctx, client, &data.WebRTC, "/v3/webrtc/sessions/list", "/v3/webrtcsessions/list")
	fetchList(&wg, ctx, client, &data.RTSP, "/v3/rtsp/sessions/list", "/v3/rtspsessions/list")
	fetchList(&wg, ctx, client, &rtsps, "/v3/rtsps/sessions/list", "/v3/rtspssessions/list")
	fetchList(&wg, ctx, client, &data.RTMP, "/v3/rtmp/conns/list", "/v3/rtmpconns/list")
	fetchList(&wg, ctx, client, &rtmps, "/v3/rtmps/conns/list", "/v3/rtmpsconns/list")
	fetchList(&wg, ctx, client, &data.SRT, "/v3/srt/conns/list", "/v3/srtconns/list")
	fetchList(&wg, ctx, client, &data.MoQ, "/v3/moq/sessions/list", "/v3/moqsessions/list")
	fetchList(&wg, ctx, client, &data.HLSMuxers, "/v3/hls/muxers/list", "/v3/hlsmuxers/list")
	fetchList(&wg, ctx, client, &data.HLSSessions, "/v3/hls/sessions/list", "/v3/hlssessions/list")
	wg.Wait()

	data.RTSP = append(data.RTSP, rtsps...)
	data.RTMP = append(data.RTMP, rtmps...)
	data.format()
	return data
}

func fetchList[T any](wg *sync.WaitGroup, ctx context.Context, client *http.Client, target *[]T, endpoint, legacyEndpoint string) {
	wg.Go(func() {
		items, err := getList[T](ctx, client, endpoint, legacyEndpoint)
		if errors.Is(err, errNotFound) {
			log.Debugf("Skipping %s, the protocol is probably disabled", endpoint)
		} else if err != nil {
			log.Errorf("Error getting %s: %s", endpoint, err)
		}
		*target = items
	})
}

// format derives the display strings, falling back to the names that were used before MediaMTX v1.17
func (m *Monitoring) format() {
	for i := range m.WebRTC {
		s := &m.WebRTC[i]
		s.InboundBytes = cmp.Or(s.InboundBytes, s.LegacyBytesReceived)
		s.OutboundBytes = cmp.Or(s.OutboundBytes, s.LegacyBytesSent)
		s.PacketsLost = cmp.Or(s.PacketsLost, s.LegacyPacketsLost)
		s.BytesReceivedStr = formatBytes(s.InboundBytes)
		s.BytesSentStr = formatBytes(s.OutboundBytes)
		s.JitterStr = fmt.Sprintf("%.2f ms", cmp.Or(s.Jitter, s.LegacyJitter))
	}
	for i := range m.RTSP {
		s := &m.RTSP[i]
		s.InboundBytes = cmp.Or(s.InboundBytes, s.LegacyBytesReceived)
		s.OutboundBytes = cmp.Or(s.OutboundBytes, s.LegacyBytesSent)
		s.PacketsReceived = cmp.Or(s.PacketsReceived, s.LegacyPacketsReceived)
		s.Transport = cmp.Or(s.Transport, s.LegacyTransport)
		s.BytesReceivedStr = formatBytes(s.InboundBytes)
		s.BytesSentStr = formatBytes(s.OutboundBytes)
	}
	for i := range m.RTMP {
		c := &m.RTMP[i]
		c.InboundBytes = cmp.Or(c.InboundBytes, c.LegacyBytesReceived)
		c.OutboundBytes = cmp.Or(c.OutboundBytes, c.LegacyBytesSent)
		c.BytesReceivedStr = formatBytes(c.InboundBytes)
		c.BytesSentStr = formatBytes(c.OutboundBytes)
	}
	for i := range m.SRT {
		c := &m.SRT[i]
		c.BytesReceivedStr = formatBytes(c.BytesReceived)
		c.BytesSentStr = formatBytes(c.BytesSent)
		c.RTTStr = fmt.Sprintf("%.1f ms", c.MsRTT)
		c.ReceiveRateStr = fmt.Sprintf("%.2f Mbps", c.MbpsReceiveRate)
		c.SendRateStr = fmt.Sprintf("%.2f Mbps", c.MbpsSendRate)
		c.LinkCapacityStr = fmt.Sprintf("%.2f Mbps", c.MbpsLinkCapacity)
		c.LossRateStr = fmt.Sprintf("%.2f%%", c.PacketsReceivedLossRate)
	}
	for i := range m.MoQ {
		s := &m.MoQ[i]
		s.BytesReceivedStr = formatBytes(s.InboundBytes)
		s.BytesSentStr = formatBytes(s.OutboundBytes)
	}
	for i := range m.HLSMuxers {
		h := &m.HLSMuxers[i]
		h.OutboundBytes = cmp.Or(h.OutboundBytes, h.LegacyBytesSent)
		h.BytesSentStr = formatBytes(h.OutboundBytes)
		h.CreatedStr = h.Created.Format(timeFormat)
		h.LastRequestStr = h.LastRequest.Format(timeFormat)
	}
	for i := range m.HLSSessions {
		m.HLSSessions[i].BytesSentStr = formatBytes(m.HLSSessions[i].OutboundBytes)
	}
}

func buildStreamSummaries(
	paths []Path,
	webrtcSessions []WebRTCSession,
	rtspSessions []RTSPSession,
	rtmpConns []RTMPConn,
	hlsMuxers []HLSMuxer,
	srtConns []SRTConn,
	hlsSessions []HLSSession,
	moqSessions []MoQSession,
) []StreamSummary {
	summaryMap := make(map[string]*StreamSummary)
	var order []string

	for _, p := range paths {
		s := &StreamSummary{
			Name:       p.Name,
			SourceType: p.Source.Type,
			Tracks:     p.Tracks,
		}
		summaryMap[p.Name] = s
		order = append(order, p.Name)
	}

	for _, sess := range webrtcSessions {
		if s, ok := summaryMap[sess.Path]; ok {
			if sess.State == "read" {
				s.WebRTCViewers++
			}
			s.TotalBytes += sess.InboundBytes + sess.OutboundBytes
		}
	}
	for _, sess := range rtspSessions {
		if s, ok := summaryMap[sess.Path]; ok {
			if sess.State == "read" {
				s.RTSPViewers++
			}
			s.TotalBytes += sess.InboundBytes + sess.OutboundBytes
		}
	}
	for _, conn := range rtmpConns {
		if s, ok := summaryMap[conn.Path]; ok {
			if conn.State == "read" {
				s.RTMPViewers++
			}
			s.TotalBytes += conn.InboundBytes + conn.OutboundBytes
		}
	}
	// HLS muxers contribute cumulative per-path bandwidth (one muxer per path).
	for _, muxer := range hlsMuxers {
		if s, ok := summaryMap[muxer.Path]; ok {
			s.TotalBytes += muxer.OutboundBytes
		}
	}
	// HLS viewer count comes from per-viewer sessions (v1.18.0+), which are more accurate.
	for _, sess := range hlsSessions {
		if s, ok := summaryMap[sess.Path]; ok {
			s.HLSViewers++
		}
	}
	for _, conn := range srtConns {
		if s, ok := summaryMap[conn.Path]; ok {
			if conn.State == "read" {
				s.SRTViewers++
			}
			s.TotalBytes += conn.BytesReceived + conn.BytesSent
		}
	}
	for _, sess := range moqSessions {
		if s, ok := summaryMap[sess.Path]; ok {
			if sess.State == "read" {
				s.MoQViewers++
			}
			s.TotalBytes += sess.InboundBytes + sess.OutboundBytes
		}
	}

	result := make([]StreamSummary, 0, len(order))
	for _, name := range order {
		s := summaryMap[name]
		s.TotalViewers = s.WebRTCViewers + s.RTSPViewers + s.RTMPViewers + s.HLSViewers + s.SRTViewers + s.MoQViewers
		s.BandwidthStr = formatBytes(s.TotalBytes)
		result = append(result, *s)
	}
	return result
}

// groupPaths takes a sorted list of paths and groups them by their PathName
func groupPaths(paths []Path) []PathGroup {
	groupMap := make(map[string][]Path)
	var groupOrder []string

	for _, p := range paths {
		name := p.PathName
		if name == "" {
			name = "Streams"
		}
		if _, exists := groupMap[name]; !exists {
			groupOrder = append(groupOrder, name)
		}
		groupMap[name] = append(groupMap[name], p)
	}

	groups := make([]PathGroup, 0, len(groupOrder))
	for _, name := range groupOrder {
		groups = append(groups, PathGroup{
			GroupName: name,
			Paths:     groupMap[name],
		})
	}
	return groups
}
