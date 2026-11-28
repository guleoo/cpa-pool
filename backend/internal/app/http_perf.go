package app

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	slashpath "path"
	"strconv"
	"strings"
	"sync"
	"time"
)

const minGzipBytes = 512

var gzipWriterPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return w
	},
}

func clientAcceptsGzip(r *http.Request) bool {
	if r == nil || r.Method == http.MethodHead {
		return false
	}
	return strings.Contains(strings.ToLower(r.Header.Get("Accept-Encoding")), "gzip")
}

func withCompression(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !clientAcceptsGzip(r) {
			next.ServeHTTP(w, r)
			return
		}
		gw := &gzipResponseWriter{ResponseWriter: w}
		defer gw.Close()
		next.ServeHTTP(gw, r)
	})
}

type gzipResponseWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
	decided     bool
	compress    bool
	gz          *gzip.Writer
	buf         bytes.Buffer
}

func (w *gzipResponseWriter) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.status = status
	w.wroteHeader = true
	if status == http.StatusNoContent || status == http.StatusNotModified || (status >= 100 && status < 200) {
		w.decided = true
		w.compress = false
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w *gzipResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if w.decided {
		if w.compress {
			return w.gz.Write(p)
		}
		return w.ResponseWriter.Write(p)
	}
	w.buf.Write(p)
	if w.buf.Len() < minGzipBytes {
		return len(p), nil
	}
	if err := w.flushDecision(false); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (w *gzipResponseWriter) Flush() {
	if !w.decided {
		_ = w.flushDecision(true)
	}
	if w.compress && w.gz != nil {
		_ = w.gz.Flush()
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *gzipResponseWriter) Close() {
	if !w.wroteHeader {
		return
	}
	if !w.decided {
		_ = w.flushDecision(true)
	}
	if w.compress && w.gz != nil {
		_ = w.gz.Close()
		w.gz.Reset(io.Discard)
		gzipWriterPool.Put(w.gz)
		w.gz = nil
	}
}

func (w *gzipResponseWriter) flushDecision(eof bool) error {
	w.decided = true
	header := w.ResponseWriter.Header()
	shouldCompress := w.status != http.StatusNoContent &&
		w.status != http.StatusNotModified &&
		header.Get("Content-Encoding") == "" &&
		(!eof || w.buf.Len() >= minGzipBytes) &&
		isCompressibleContentType(header.Get("Content-Type"))

	if shouldCompress {
		w.compress = true
		header.Del("Content-Length")
		header.Set("Content-Encoding", "gzip")
		appendVary(header, "Accept-Encoding")
		w.ResponseWriter.WriteHeader(w.status)
		gz := gzipWriterPool.Get().(*gzip.Writer)
		gz.Reset(w.ResponseWriter)
		w.gz = gz
		if w.buf.Len() > 0 {
			_, err := gz.Write(w.buf.Bytes())
			w.buf.Reset()
			return err
		}
		return nil
	}

	w.compress = false
	if header.Get("Content-Encoding") == "" && isCompressibleContentType(header.Get("Content-Type")) {
		appendVary(header, "Accept-Encoding")
	}
	w.ResponseWriter.WriteHeader(w.status)
	if w.buf.Len() > 0 {
		_, err := w.ResponseWriter.Write(w.buf.Bytes())
		w.buf.Reset()
		return err
	}
	return nil
}

func isCompressibleContentType(contentType string) bool {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if ct == "" {
		return false
	}
	if idx := strings.IndexByte(ct, ';'); idx >= 0 {
		ct = strings.TrimSpace(ct[:idx])
	}
	switch {
	case strings.HasPrefix(ct, "text/"),
		ct == "application/json",
		ct == "application/javascript",
		ct == "application/xml",
		ct == "image/svg+xml":
		return true
	default:
		return false
	}
}

func appendVary(header http.Header, token string) {
	for _, existing := range header.Values("Vary") {
		for _, part := range strings.Split(existing, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return
			}
		}
	}
	header.Add("Vary", token)
}

func setStaticCacheHeaders(w http.ResponseWriter, r *http.Request, relPath string) {
	clean := strings.TrimPrefix(relPath, "/")
	switch {
	case strings.HasPrefix(clean, "assets/"):
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	case clean == "index.html":
		w.Header().Set("Cache-Control", "no-cache")
	case (clean == "logo.svg" || clean == "logo.png") && r.URL.RawQuery != "":
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	default:
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
}

func contentTypeForPath(name string) string {
	ext := strings.ToLower(slashpath.Ext(name))
	if ct := mime.TypeByExtension(ext); ct != "" {
		return ct
	}
	switch ext {
	case ".js", ".mjs":
		return "application/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".html":
		return "text/html; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".json":
		return "application/json; charset=utf-8"
	case ".png":
		return "image/png"
	default:
		return ""
	}
}

var staticETagCache sync.Map // key -> etag string

func computeContentETag(data []byte) string {
	sum := sha256.Sum256(data)
	return `"` + hex.EncodeToString(sum[:12]) + `"`
}

func etagMatches(ifNoneMatch, etag string) bool {
	if strings.TrimSpace(ifNoneMatch) == "" || etag == "" {
		return false
	}
	cleanTarget := strings.TrimPrefix(strings.TrimSpace(etag), "W/")
	for _, candidate := range strings.Split(ifNoneMatch, ",") {
		c := strings.TrimSpace(candidate)
		if c == "*" {
			return true
		}
		if strings.TrimPrefix(c, "W/") == cleanTarget {
			return true
		}
	}
	return false
}

func serveExternalStaticFile(w http.ResponseWriter, r *http.Request, fullPath, relPath string) {
	setStaticCacheHeaders(w, r, relPath)
	if relPath == "index.html" {
		if info, err := os.Stat(fullPath); err == nil {
			key := "ext:" + fullPath + ":" + strconv.FormatInt(info.Size(), 10) + ":" + strconv.FormatInt(info.ModTime().UnixNano(), 10)
			etag := ""
			if cached, ok := staticETagCache.Load(key); ok {
				etag = cached.(string)
			} else if raw, err := os.ReadFile(fullPath); err == nil {
				etag = computeContentETag(raw)
				staticETagCache.Store(key, etag)
			}
			if etag != "" {
				w.Header().Set("ETag", etag)
				if etagMatches(r.Header.Get("If-None-Match"), etag) {
					w.WriteHeader(http.StatusNotModified)
					return
				}
			}
		}
	}
	if clientAcceptsGzip(r) {
		gzPath := fullPath + ".gz"
		if info, err := os.Stat(gzPath); err == nil && !info.IsDir() {
			if ct := contentTypeForPath(relPath); ct != "" {
				w.Header().Set("Content-Type", ct)
			}
			w.Header().Set("Content-Encoding", "gzip")
			appendVary(w.Header(), "Accept-Encoding")
			http.ServeFile(w, r, gzPath)
			return
		}
	}
	http.ServeFile(w, r, fullPath)
}

func serveEmbeddedStaticFile(w http.ResponseWriter, r *http.Request, filesystem fs.FS, name string) error {
	setStaticCacheHeaders(w, r, name)
	if name == "index.html" {
		if raw, err := fs.ReadFile(filesystem, name); err == nil {
			etag := computeContentETag(raw)
			w.Header().Set("ETag", etag)
			if etagMatches(r.Header.Get("If-None-Match"), etag) {
				w.WriteHeader(http.StatusNotModified)
				return nil
			}
		}
	}

	target := name
	if clientAcceptsGzip(r) {
		gzName := name + ".gz"
		if info, err := fs.Stat(filesystem, gzName); err == nil && !info.IsDir() {
			if ct := contentTypeForPath(name); ct != "" {
				w.Header().Set("Content-Type", ct)
			}
			w.Header().Set("Content-Encoding", "gzip")
			appendVary(w.Header(), "Accept-Encoding")
			target = gzName
		}
	}

	file, err := filesystem.Open(target)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if seeker, ok := file.(io.ReadSeeker); ok {
		http.ServeContent(w, r, slashpath.Base(name), info.ModTime(), seeker)
		return nil
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return err
	}
	http.ServeContent(w, r, slashpath.Base(name), info.ModTime(), bytes.NewReader(data))
	return nil
}

// checkUsageETag computes a fast O(1) weak ETag for polling endpoints (dashboard/records).
// Returns true if 304 Not Modified was written and the handler should return early.
func (a *App) checkUsageETag(ctx context.Context, w http.ResponseWriter, r *http.Request, kind string, user *AuthUser, scope usageAccessScope, realtime bool) bool {
	var maxID int64
	_ = a.readConn().QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM usage_records`).Scan(&maxID)
	now := time.Now().In(appTimeLocation)
	day := now.Format("2006-01-02")
	var minuteBucket int64
	if realtime {
		minuteBucket = now.Unix() / 60
	}
	raw := fmt.Sprintf("%s|%d|%t|%s|%d|%d|%s|%d", kind, user.ID, scope.IsAdmin, r.URL.RawQuery, a.usageRev.Load(), maxID, day, minuteBucket)
	sum := sha256.Sum256([]byte(raw))
	etag := `W/"` + hex.EncodeToString(sum[:12]) + `"`
	w.Header().Set("Cache-Control", "no-cache")
	appendVary(w.Header(), "Cookie")
	appendVary(w.Header(), "Accept-Encoding")
	w.Header().Set("ETag", etag)
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return true
	}
	return false
}
