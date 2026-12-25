package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"embed"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"mediamtx-path-viewer/version"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/joho/godotenv"
	log "github.com/s00500/env_logger"
)

//go:generate sh injectGitVars.sh

const (
	appName         = "mediamtx-path-viewer"
	appFriendlyName = "MediaMTX Path Viewer"
	maker           = "McHauge"

	// The timeout in recordings_list.html has to be longer than this
	recordingTimeout = 2 * time.Minute
)

var (
	//go:embed static
	res embed.FS
)

var (
	// Environment Variables
	mediamtxAPIBase   string // built from MEDIAMTX_API_URL and MEDIAMTX_API_PORT
	MEDIAMTX_USERNAME string
	MEDIAMTX_PASSWORD string

	MEDIAMTX_WEBRTC_URL     string
	MEDIAMTX_HLS_URL        string
	MEDIAMTX_RTMP_URL       string
	MEDIAMTX_RTSP_URL       string
	MEDIAMTX_MOQ_URL        string
	MEDIAMTX_SRT_URL        string
	MEDIAMTX_PLAYBACK_URL   string
	MEDIAMTX_SHOW_SOURCES   bool // show where MediaMTX pulls streams from, to everyone
	MEDIAMTX_CENSOR_SOURCES bool // hide logins and tokens in them

	// Default values
	basePath = ""     // Default to /monitor
	port     = "8080" // Default to 8080

	// Boot Params
	// Version flag
	Version = flag.Bool("version", false, "Print version and exit")
	v       = flag.Bool("v", false, "Print version and exit")
)

func main() {
	branch := ""
	if gitBranch != "master" && gitBranch != "main" {
		branch = "- branch: " + gitBranch + " "
	}

	flag.Parse()
	if *Version || *v {
		// Version contains version and Git commit information.
		//
		// The placeholders are replaced on `git archive` using the `export-subst` attribute.
		var intVersion = version.Version(appFriendlyName, fmt.Sprintf("%s (%s) %s", gitTag, gitRevision, branch), "$Format:%(describe)$", "$Format:%H$")

		intVersion.Print(maker)
		os.Exit(0)
	}

	// Load the environment variables
	getEnv()

	log.Infof("%s by %s, version %s (%s) %s", appFriendlyName, maker, gitTag, gitRevision, branch)

	// Create a new http client
	client := &http.Client{
		Timeout: 5 * time.Second,
	}

	// Playback client tolerates self-signed certificates (internal MediaMTX service)
	playbackClient := &http.Client{
		Timeout: recordingTimeout,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
	}

	// Tipp: Potentially use the chi router here if you want to work nicer than the build in http tooling
	// Start the application
	router := http.NewServeMux()
	if err := setupRoutes(router, client, playbackClient); err != nil {
		log.Fatalf("Setting up routes: %v", err)
	}

	server := &http.Server{
		Addr:              ":" + port,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
	}

	log.Info("Starting MediaMTX Path Viewer")
	log.Infof("Listening on port %s, via link: http://localhost:%s%s/", port, port, basePath)
	if err := server.ListenAndServe(); err != http.ErrServerClosed {
		// unexpected error. socket in use?
		log.Fatalf("ListenAndServe: %v", err)
	}
}

func setupRoutes(router *http.ServeMux, client *http.Client, playbackClient *http.Client) error {
	templates, err := template.ParseFS(res, "static/html_templates/*.html")
	if err != nil {
		return err
	}

	// MediaMTX opens every segment of a recording to get the details, which is slow on network storage
	slowClient := &http.Client{Transport: client.Transport, Timeout: recordingTimeout}

	// Version string for display
	versionStr := gitTag
	if versionStr == "" {
		versionStr = gitRevision
	}

	// Registers a full page, {$} makes sure that unknown URLs give a 404
	handlePage := func(path, templateName string) {
		router.HandleFunc("GET "+basePath+path+"{$}", func(w http.ResponseWriter, r *http.Request) {
			render(w, templates, templateName, HTMLdata{BaseURL: basePath, Version: versionStr})
		})
	}

	// Registers content that a page loads with HTMX, opening it directly redirects to that page.
	// The handler returns the data for the template.
	handlePartial := func(path, page, templateName string, getData func(r *http.Request) (any, error)) {
		router.HandleFunc("GET "+basePath+path, func(w http.ResponseWriter, r *http.Request) {
			log.Debugf("HTMX received: %s %s", r.URL.Path, r.Header.Get("HX-Request"))
			if r.Header.Get("HX-Request") != "true" {
				http.Redirect(w, r, basePath+page, http.StatusSeeOther)
				return
			}

			data, err := getData(r)
			switch {
			case err == nil:
				render(w, templates, templateName, data)
			case r.Context().Err() != nil:
				// the browser is gone
			case errors.Is(err, errNotFound):
				http.Error(w, "Not found on the MediaMTX server", http.StatusNotFound)
			default:
				log.Errorf("Error getting data from MediaMTX: %s", err)
				http.Error(w, "Error getting data from MediaMTX", http.StatusBadGateway)
			}
		})
	}

	handlePage("/", "index.html")
	handlePage("/recordings/", "recordings.html")
	handlePage("/monitoring/", "monitoring.html")

	// The stream list
	handlePartial("/connect-to-server/{$}", "/", "path_list.html", func(r *http.Request) (any, error) {
		paths, err := getMediamtxPaths(r.Context(), client)
		if err != nil {
			return nil, err
		}
		markRecordings(r.Context(), client, paths)
		return HTMLdata{BaseURL: basePath, ItemCount: len(paths), Groups: groupPaths(paths)}, nil
	})

	// Stream detail for modal view
	handlePartial("/stream-detail/{name...}", "/", "stream_detail.html", func(r *http.Request) (any, error) {
		path, err := getMediamtxPath(r.Context(), client, r.PathValue("name"))
		if err != nil {
			return nil, err
		}
		paths := []Path{path}
		markRecordings(r.Context(), client, paths)
		return PathDetailData{Path: paths[0], BaseURL: basePath, SourceURL: getSourceURL(r.Context(), client, path)}, nil
	})

	// Update the view count in the stream detail
	handlePartial("/viewCount/{name...}", "/", "view_count.html", func(r *http.Request) (any, error) {
		return getMediamtxPath(r.Context(), client, r.PathValue("name"))
	})

	// Recordings list
	handlePartial("/recordings-list/{$}", "/recordings/", "recordings_list.html", func(r *http.Request) (any, error) {
		recordings, err := getMediamtxRecordings(r.Context(), client)
		if err != nil {
			return nil, err
		}
		return RecordingsHTMLdata{BaseURL: basePath, ItemCount: len(recordings), Groups: groupRecordings(recordings)}, nil
	})

	// Recording detail for modal view
	handlePartial("/recording-detail/{name...}", "/recordings/", "recording_detail.html", func(r *http.Request) (any, error) {
		// Fetch playback segments if playback URL is configured
		var segments []PlaybackSegment
		var segmentsErr error
		var wg sync.WaitGroup
		wg.Go(func() {
			segments, segmentsErr = getPlaybackSegments(r.Context(), playbackClient, r.PathValue("name"))
		})
		recording, err := getMediamtxRecording(r.Context(), slowClient, r.PathValue("name"))
		wg.Wait()
		if err != nil {
			return nil, err
		}
		if segmentsErr != nil {
			// Continue without segments, still show metadata
			log.Errorf("Error getting playback segments: %s", segmentsErr)
		}
		return RecordingDetailData{Recording: recording, BaseURL: basePath, PlaybackURL: MEDIAMTX_PLAYBACK_URL, Segments: segments}, nil
	})

	// Monitoring data
	handlePartial("/monitoring-list/{$}", "/monitoring/", "monitoring_list.html", func(r *http.Request) (any, error) {
		return getMonitoringData(r.Context(), client)
	})

	// Serve the static CSS and JS files
	return serveStatic(router)
}

// getMonitoringData collects everything for the monitoring page. Only the path list
// is required, the rest stays empty if it is not available.
func getMonitoringData(ctx context.Context, client *http.Client) (MonitoringHTMLdata, error) {
	paths, err := getMediamtxPaths(ctx, client)
	if err != nil {
		return MonitoringHTMLdata{}, err
	}

	serverInfo, err := getMediamtxInfo(ctx, client)
	if err != nil {
		log.Errorf("Error getting server info: %s", err)
	}

	m := getMediamtxMonitoring(ctx, client)
	summaries := buildStreamSummaries(paths, m.WebRTC, m.RTSP, m.RTMP, m.HLSMuxers, m.SRT, m.HLSSessions, m.MoQ)

	// GeoIP lookup for viewer countries
	remoteIPs := collectRemoteIPs(m.WebRTC, m.RTSP, m.RTMP, m.SRT, m.HLSSessions, m.MoQ)
	geoMap := lookupGeoIP(ctx, client, remoteIPs)
	countries := applyGeoData(geoMap, m.WebRTC, m.RTSP, m.RTMP, m.SRT, m.HLSSessions, m.MoQ)

	// Calculate totals
	var totalViewers int
	var totalBytes uint64
	for _, s := range summaries {
		totalViewers += s.TotalViewers
		totalBytes += s.TotalBytes
	}

	return MonitoringHTMLdata{
		BaseURL:           basePath,
		ServerInfo:        serverInfo,
		TotalStreams:      len(paths),
		TotalViewers:      totalViewers,
		TotalBandwidthStr: formatBytes(totalBytes),
		StreamSummaries:   summaries,
		CountrySummaries:  countries,
		Monitoring:        m,
	}, nil
}

// render executes a template, and only sends it if that worked
func render(w http.ResponseWriter, templates *template.Template, name string, data any) {
	var buf bytes.Buffer
	if err := templates.ExecuteTemplate(&buf, name, data); err != nil {
		log.Errorf("Error rendering %s: %s", name, err)
		http.Error(w, "Error rendering page", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, err := buf.WriteTo(w)
	log.Should(err)
}

func getEnv() {
	// load .env file from given path
	// we keep it empty it will load .env from current directory
	err := godotenv.Load(".env")
	if err != nil {
		log.Warnf("Error loading .env file, %s, ignore this if ran in docker", err)
	}

	MEDIAMTX_API_URL := os.Getenv("MEDIAMTX_API_URL")
	MEDIAMTX_API_PORT := os.Getenv("MEDIAMTX_API_PORT")
	MEDIAMTX_USERNAME = os.Getenv("MEDIAMTX_USERNAME")
	MEDIAMTX_PASSWORD = os.Getenv("MEDIAMTX_PASSWORD")

	MEDIAMTX_WEBRTC_URL = os.Getenv("MEDIAMTX_WEBRTC_URL")
	MEDIAMTX_HLS_URL = os.Getenv("MEDIAMTX_HLS_URL")
	MEDIAMTX_RTMP_URL = os.Getenv("MEDIAMTX_RTMP_URL")
	MEDIAMTX_RTSP_URL = os.Getenv("MEDIAMTX_RTSP_URL")
	MEDIAMTX_MOQ_URL = os.Getenv("MEDIAMTX_MOQ_URL")
	MEDIAMTX_SRT_URL = os.Getenv("MEDIAMTX_SRT_URL")
	MEDIAMTX_PLAYBACK_URL = strings.TrimRight(os.Getenv("MEDIAMTX_PLAYBACK_URL"), "/")

	MEDIAMTX_SHOW_SOURCES = getEnvBool("MEDIAMTX_SHOW_SOURCES", false)
	MEDIAMTX_CENSOR_SOURCES = getEnvBool("MEDIAMTX_CENSOR_SOURCES", true)

	APP_PORT := os.Getenv("APP_PORT")
	if APP_PORT != "" {
		port = APP_PORT
	}

	APP_PATH := os.Getenv("APP_PATH")
	if APP_PATH != "" {
		basePath = APP_PATH
	}

	// Check if the basePath is set correctly
	if basePath != "" && !strings.HasPrefix(basePath, "/") {
		basePath = "/" + basePath
	}
	if basePath != "" && strings.HasSuffix(basePath, "/") {
		basePath = strings.TrimSuffix(basePath, "/")
	}

	// Check if the MediaMTX Host is defined
	if MEDIAMTX_API_URL == "" || MEDIAMTX_WEBRTC_URL == "" || MEDIAMTX_HLS_URL == "" {
		log.Fatalf("Missing required environment variables: MEDIAMTX_API_URL, MEDIAMTX_WEBRTC_URL, and MEDIAMTX_HLS_URL must all be set")
	}
	if MEDIAMTX_USERNAME == "" || MEDIAMTX_PASSWORD == "" {
		log.Infof("No MEDIAMTX_USERNAME or MEDIAMTX_PASSWORD defined, no authentication will be used")
	}
	if MEDIAMTX_PLAYBACK_URL != "" {
		log.Infof("Playback server configured at %s", MEDIAMTX_PLAYBACK_URL)
	}

	// Set the default port if not defined
	if MEDIAMTX_API_PORT == "" {
		MEDIAMTX_API_PORT = "9997"
	}

	mediamtxAPIBase, err = buildAPIBase(MEDIAMTX_API_URL, MEDIAMTX_API_PORT)
	if err != nil {
		log.Fatalf("Invalid MEDIAMTX_API_URL: %v", err)
	}
}

func getEnvBool(name string, defaultValue bool) bool {
	value := os.Getenv(name)
	if value == "" {
		return defaultValue
	}
	result, err := strconv.ParseBool(value)
	if err != nil {
		log.Fatalf("Invalid %s %q, use true or false", name, value)
	}
	return result
}
