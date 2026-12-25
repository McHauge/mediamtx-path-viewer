package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

// staticFile is an embedded file, prepared once at startup
type staticFile struct {
	content []byte
	gzipped []byte // nil when compressing is not worth it
	etag    string
}

// loadStaticFiles reads the embedded files that may be served, by their path below static/
func loadStaticFiles() (map[string]staticFile, error) {
	files := map[string]staticFile{}

	for _, dir := range []string{"css", "js", "pictures"} {
		err := fs.WalkDir(res, "static/"+dir, func(name string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}

			content, err := res.ReadFile(name)
			if err != nil {
				return err
			}
			file := staticFile{content: content, etag: fmt.Sprintf("%x", sha256.Sum256(content))[:16]}

			if dir != "pictures" {
				var buf bytes.Buffer
				zw := gzip.NewWriter(&buf)
				if _, err := zw.Write(content); err != nil {
					return err
				}
				if err := zw.Close(); err != nil {
					return err
				}
				file.gzipped = buf.Bytes()
			}

			files[strings.TrimPrefix(name, "static/")] = file
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	return files, nil
}

// serveStatic serves the embedded CSS, JS and icon files. Browsers keep a copy
// and revalidate it with the ETag, so a new version is picked up right away.
func serveStatic(router *http.ServeMux) error {
	files, err := loadStaticFiles()
	if err != nil {
		return err
	}

	router.HandleFunc("GET "+basePath+"/static/{file...}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("file")
		file, ok := files[name]
		if !ok {
			http.NotFound(w, r)
			return
		}

		content, etag := file.content, file.etag
		if file.gzipped != nil {
			w.Header().Set("Vary", "Accept-Encoding")
			if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
				w.Header().Set("Content-Encoding", "gzip")
				content, etag = file.gzipped, file.etag+"-gz"
			}
		}

		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("ETag", `"`+etag+`"`)
		http.ServeContent(w, r, path.Base(name), time.Time{}, bytes.NewReader(content))
	})
	return nil
}
