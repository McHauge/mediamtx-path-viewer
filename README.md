# mediamtx-path-viewer
A way to monitor active stream paths from a MediaMTX server using the API with/without Basic Auth

This is a simple app that parses the MediaMTX API and shows a list of the paths that are currently active.  
For the API this supports the use of basic auth, if no username or password is given, it assumes that no auth is needed.

By default the app will open a web interface on http://localhost:8080/  
But you can chose with the app settings what you want it to be.

By default the app will show the HLS feed for everything other than a paths that are specifically published as a WebRTC feed

Tested with MediaMTX v1.23.0, older versions should work with fewer details.

Categories start closed, and each browser remembers which ones you opened. Videos only play while their category is open and they are on screen, to save mobile data.

On-demand sources are not started by the list. Press play on a stream to make MediaMTX connect to it.

Unraid link for icon on docker page:
127.0.0.1/(app path)/static/pictures/icon.png

# Deployments
You can find docker builds ready for use here:  
https://hub.docker.com/r/mchauge/mediamtx-path-viewer

Or compiled builds here:  
https://github.com/McHauge/mediamtx-path-viewer/releases

# .env file params & docker variables:

## MediaMTX API
MEDIAMTX_API_URL=http://api.example.com  
MEDIAMTX_API_PORT=9997 (a port in MEDIAMTX_API_URL wins over this)  
MEDIAMTX_USERNAME=(if enabled in the MediaMTX config)  
MEDIAMTX_PASSWORD=  

## MediaMTX Base Stream Links Pr. Protocol
MEDIAMTX_WEBRTC_URL=https://wbrtc.example.com  
MEDIAMTX_HLS_URL=https://cdn.example.com  
MEDIAMTX_RTMP_URL=rtmp://cdn.example.com  
MEDIAMTX_RTSP_URL=rtspt://cdn.example.com  

## Optional
MEDIAMTX_MOQ_URL=https://moq.example.com  
MEDIAMTX_SRT_URL=srt://cdn.example.com:8890  
MEDIAMTX_PLAYBACK_URL=https://playback.example.com (to play recordings)  
MEDIAMTX_SHOW_SOURCES=true (everyone who can open the page can copy the URLs that MediaMTX pulls from, off by default)  
MEDIAMTX_CENSOR_SOURCES=true (replaces logins and query values in those URLs, on by default. It can't recognise secrets in the path, like stream keys)  

## App Settings
APP_PORT=8080  
APP_PATH=  
