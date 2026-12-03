package middleware

import (
	"bufio"
	"compress/gzip"
	"io"
	"net/http"
	"strings"

	"github.com/mgfan1/go-metrics/internal/compress"
	"github.com/mgfan1/go-metrics/internal/pool"
)

var gzipReaders = pool.New(func() *gzipReader { return &gzipReader{buf: bufio.NewReader(nil)} })

type gzipReader struct {
	buf *bufio.Reader
	zr  gzip.Reader
}

func (g *gzipReader) open(r io.Reader) error {
	g.buf.Reset(r)
	return g.zr.Reset(g.buf)
}

func (g *gzipReader) Reset() {
	g.buf.Reset(nil)
}

type gzipWriter struct {
	http.ResponseWriter
	zw      *gzip.Writer
	decided bool
}

func (g *gzipWriter) WriteHeader(status int) {
	if !g.decided {
		g.decided = true
		if compressible(g.Header().Get("Content-Type")) {
			g.Header().Del("Content-Length")
			g.Header().Set("Content-Encoding", "gzip")
			g.zw = compress.GetWriter(g.ResponseWriter)
		}
	}
	g.ResponseWriter.WriteHeader(status)
}

func (g *gzipWriter) Write(b []byte) (int, error) {
	if !g.decided {
		g.WriteHeader(http.StatusOK)
	}
	if g.zw != nil {
		return g.zw.Write(b)
	}
	return g.ResponseWriter.Write(b)
}

func (g *gzipWriter) Close() error {
	if g.zw == nil {
		return nil
	}

	err := g.zw.Close()
	compress.PutWriter(g.zw)
	g.zw = nil

	return err
}

func compressible(contentType string) bool {
	return strings.Contains(contentType, "application/json") ||
		strings.Contains(contentType, "text/html")
}

// Gzip распаковывает тела запросов в gzip, не больше MaxBodySize после распаковки, и сжимает ответы JSON и HTML для клиентов, которые принимают gzip.
func Gzip(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.Header.Get("Content-Encoding"), "gzip") {
			gr := gzipReaders.Get()
			defer gzipReaders.Put(gr)

			if err := gr.open(r.Body); err != nil {
				BadBody(w, err, "не удалось распаковать тело запроса")
				return
			}
			// сжатое тело уже ограничено LimitBody, но распакованное может оказаться в сотни раз больше
			r.Body = http.MaxBytesReader(w, &gr.zr, MaxBodySize)
		}

		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			next.ServeHTTP(w, r)
			return
		}

		w.Header().Set("Vary", "Accept-Encoding")

		gw := &gzipWriter{ResponseWriter: w}
		defer func() { _ = gw.Close() }()

		next.ServeHTTP(gw, r)
	})
}
