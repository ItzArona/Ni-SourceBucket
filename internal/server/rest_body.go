package server

import (
	"context"
	"io"
	"net/http"
	"time"
)

const restDrainLimit = int64(64 << 10)
const restDrainTimeout = 2 * time.Second

// Successful requests retain their endpoint-specific limits and streaming reads.
// Only a rejection may consume a small, bounded remainder before committing.
type restHTTPBody struct {
	mcpHTTPBody
	read int64
}

func (b *restHTTPBody) Read(p []byte) (int, error) {
	n, err := b.mcpHTTPBody.Read(p)
	b.read += int64(n)
	return n, err
}

type restHTTPWriter struct {
	http.ResponseWriter
	request     *http.Request
	body        *restHTTPBody
	committed   bool
	hijackClose bool
}

func newRESTHTTPWriter(w http.ResponseWriter, r *http.Request) *restHTTPWriter {
	writer := &restHTTPWriter{ResponseWriter: w, request: r}
	if r.Body != nil && r.Body != http.NoBody {
		writer.body = &restHTTPBody{mcpHTTPBody: mcpHTTPBody{ReadCloser: r.Body, ctx: r.Context()}}
		r.Body = writer.body
	}
	return writer
}

func (w *restHTTPWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *restHTTPWriter) rejectBody() {
	b := w.body
	if b == nil {
		return
	}
	controller := http.NewResponseController(w.ResponseWriter)
	closeBody := func() {
		w.Header().Set("Connection", "close")
		// Connection: close alone does not prevent net/http's original
		// request body from draining again in finishRequest/Body.Close.
		if err := controller.SetReadDeadline(time.Now()); err != nil && w.request.ProtoMajor == 1 {
			w.hijackClose = true
			// EOF framing lets finish send the complete rejection before hijacking.
			w.Header().Set("Transfer-Encoding", "identity")
		}
	}
	if b.ctx.Err() != nil || (b.done && b.err != io.EOF) {
		closeBody()
		return
	}
	if b.done {
		return
	}
	if w.request.Header.Get("Expect") != "" ||
		(w.request.ContentLength > 0 && w.request.ContentLength-b.read > restDrainLimit) {
		closeBody()
		return
	}
	deadline := time.Now().Add(restDrainTimeout)
	if end, ok := b.ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	if err := controller.SetReadDeadline(deadline); err != nil {
		closeBody()
		return
	}
	cancelled := make(chan struct{})
	stop := context.AfterFunc(b.ctx, func() {
		_ = controller.SetReadDeadline(time.Now())
		close(cancelled)
	})
	// Use the current body so endpoint MaxBytesReader failures remain authoritative.
	// Limit actual reads even when Content-Length is absent or misleading.
	n, err := io.Copy(io.Discard, io.LimitReader(w.request.Body, restDrainLimit+1))
	if !stop() {
		<-cancelled
	}
	if err == nil && n <= restDrainLimit && b.done && b.err == io.EOF && b.ctx.Err() == nil {
		if err := controller.SetReadDeadline(time.Time{}); err == nil {
			return
		}
	}
	closeBody()
}

func (w *restHTTPWriter) WriteHeader(status int) {
	if w.committed {
		return
	}
	if status >= 200 {
		if status >= 400 {
			w.rejectBody()
		}
		w.committed = true
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *restHTTPWriter) Write(p []byte) (int, error) {
	if !w.committed {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}

func (w *restHTTPWriter) FlushError() error {
	if !w.committed {
		w.WriteHeader(http.StatusOK)
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *restHTTPWriter) Flush() { _ = w.FlushError() }

func (w *restHTTPWriter) finish() {
	if !w.hijackClose {
		return
	}
	// A network writer that hides deadline support must expose Hijack instead.
	// Never call Body.Close here: it may itself wait for an unread chunked body.
	controller := http.NewResponseController(w.ResponseWriter)
	_ = controller.Flush()
	if conn, _, err := controller.Hijack(); err == nil {
		_ = conn.Close()
	}
}
