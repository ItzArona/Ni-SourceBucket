package server

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func restTCPDial(t *testing.T, live *httptest.Server) (net.Conn, *bufio.Reader) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", live.Listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(restDrainTimeout + 3*time.Second))
	return conn, bufio.NewReader(conn)
}

func restTCPResponse(t *testing.T, reader *bufio.Reader, status int, message string) *http.Response {
	t.Helper()
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodPost})
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil || response.StatusCode != status || string(body) != `{"error":"`+message+`"}`+"\n" {
		t.Fatalf("status=%d body=%q err=%v", response.StatusCode, body, err)
	}
	if response.Header.Get("Content-Type") != "application/json; charset=utf-8" ||
		response.Header.Get("Cache-Control") != "private, no-store" ||
		response.Header.Get("CDN-Cache-Control") != "no-store" {
		t.Fatalf("rejection changed JSON/cache policy: %v", response.Header)
	}
	return response
}

func restTCPReuse(t *testing.T, conn net.Conn, reader *bufio.Reader) {
	t.Helper()
	_, err := io.WriteString(conn, "GET /healthz HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n")
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatalf("drained connection could not be reused: %v", err)
	}
	body, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK || string(body) != "{\"data\":{\"ok\":true}}\n" {
		t.Fatalf("reused response: status=%d body=%q err=%v", response.StatusCode, body, err)
	}
}

func TestRESTTCPRejectedSplitBodiesReturnCompleteResponses(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, headers, message string
		status                               int
	}{
		{"login-origin", "POST", "/api/v1/auth/login", "Origin: https://evil.example\r\n", "invalid origin", 403},
		{"bootstrap-origin", "POST", "/api/v1/bootstrap", "Origin: https://evil.example\r\n", "invalid origin", 403},
		{"bootstrap-alias-origin", "POST", "/bootstrap", "Origin: https://evil.example\r\n", "invalid origin", 403},
		{"missing-csrf", "POST", "/api/v1/projects", "Cookie: nsb_session=session-secret\r\nOrigin: https://bucket.example\r\n", "CSRF validation failed", 403},
		{"foreign-csrf-origin", "POST", "/api/v1/projects", "Cookie: nsb_session=session-secret\r\nOrigin: https://evil.example\r\nX-CSRF-Token: csrf-secret\r\n", "CSRF validation failed", 403},
		{"settings-csrf", "PUT", "/api/v1/settings/runtime", "Cookie: nsb_session=session-secret\r\nOrigin: https://bucket.example\r\n", "CSRF validation failed", 403},
		{"missing-auth", "POST", "/api/v1/projects", "", "authentication required", 401},
		{"invalid-auth", "POST", "/api/v1/projects", "X-API-Key: invalid\r\n", "invalid credentials", 401},
		{"malformed-auth", "POST", "/api/v1/projects", "Authorization: not-bearer\r\n", "invalid credentials", 401},
		{"login-rate", "POST", "/api/v1/auth/login", "Origin: https://bucket.example\r\n", "rate limit exceeded", 429},
		{"method", "POST", "/healthz", "", "method not allowed", 405},
		{"uri", "POST", "/healthz?ignored=" + strings.Repeat("x", 4100), "", "request URI too long", 414},
		{"mime", "POST", "/api/v1/auth/login", "Content-Type: text/plain\r\n", "application/json required", 415},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := testServer()
			server.loginLimits = newLoginLimiter(100, time.Hour, 10)
			if tc.status == http.StatusTooManyRequests {
				server.loginLimits = newLoginLimiter(1, time.Hour, 10)
				server.loginLimits.take("127.0.0.1")
			}
			live := httptest.NewServer(server)
			defer live.Close()
			body := strings.Repeat("x", 164)
			for _, closeConnection := range []bool{false, true} {
				for i := 0; i < 20; i++ {
					conn, reader := restTCPDial(t, live)
					connection := "keep-alive"
					if closeConnection {
						connection = "close"
					}
					_, err := fmt.Fprintf(conn, "%s %s HTTP/1.1\r\nHost: localhost\r\nConnection: %s\r\nContent-Length: %d\r\n%s\r\n", tc.method, tc.path, connection, len(body), tc.headers)
					if err == nil {
						time.Sleep(3 * time.Millisecond)
						_, err = io.WriteString(conn, body)
					}
					if err != nil {
						t.Fatalf("close=%t attempt=%d write: %v", closeConnection, i, err)
					}
					response := restTCPResponse(t, reader, tc.status, tc.message)
					if tc.status == http.StatusTooManyRequests && response.Header.Get("Retry-After") == "" {
						t.Fatal("lost Retry-After")
					}
					if !closeConnection {
						if response.Close {
							t.Fatal("small drained body unnecessarily closed connection")
						}
						restTCPReuse(t, conn, reader)
					}
					_ = conn.Close()
				}
			}
		})
	}
}

func TestRESTTCPRejectedBodyLimitsAndExpect(t *testing.T) {
	for _, tc := range []struct {
		name, headers, body string
		close, slow         bool
	}{
		{"exact-limit", fmt.Sprintf("Content-Length: %d\r\n", restDrainLimit), strings.Repeat("x", int(restDrainLimit)), false, false},
		{"chunked", "Transfer-Encoding: chunked\r\n", "3\r\nabc\r\n0\r\n\r\n", false, false},
		{"chunked-exact-limit", "Transfer-Encoding: chunked\r\n", fmt.Sprintf("%x\r\n%s\r\n0\r\n\r\n", restDrainLimit, strings.Repeat("x", int(restDrainLimit))), false, false},
		{"known-large-no-body", fmt.Sprintf("Content-Length: %d\r\n", restDrainLimit+1), "", true, false},
		{"unknown-large", "Transfer-Encoding: chunked\r\n", fmt.Sprintf("%x\r\n%s", restDrainLimit+2, strings.Repeat("x", int(restDrainLimit+1))), true, false},
		{"expect", "Expect: 100-continue\r\nContent-Length: 164\r\n", "", true, false},
		{"slow", "Content-Length: 164\r\n", "x", true, true},
		{"slow-chunked", "Transfer-Encoding: chunked\r\n", "a\r\nx", true, true},
		{"malformed-chunked", "Transfer-Encoding: chunked\r\n", "not-a-chunk\r\n", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			live := httptest.NewServer(testServer())
			defer live.Close()
			conn, reader := restTCPDial(t, live)
			start := time.Now()
			_, err := fmt.Fprintf(conn, "POST /api/v1/auth/login HTTP/1.1\r\nHost: localhost\r\nOrigin: https://evil.example\r\n%s\r\n%s", tc.headers, tc.body)
			if err != nil {
				t.Fatal(err)
			}
			// The first response must be final, never an induced 100 Continue.
			response := restTCPResponse(t, reader, http.StatusForbidden, "invalid origin")
			elapsed := time.Since(start)
			if response.Close != tc.close || elapsed > restDrainTimeout+time.Second {
				t.Fatalf("close=%t want=%t elapsed=%s", response.Close, tc.close, elapsed)
			}
			if !tc.slow && elapsed > time.Second {
				t.Fatalf("unexpected wait on rejected body: %s", elapsed)
			}
			if !tc.close {
				restTCPReuse(t, conn, reader)
			}
		})
	}
}

func TestRESTTCPRejectedBodyContextAndPreviousReadError(t *testing.T) {
	for _, mode := range []string{"cancelled", "cancel-during-read", "deadline", "previous-read-error"} {
		t.Run(mode, func(t *testing.T) {
			done := make(chan struct{})
			live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(done)
				if mode != "previous-read-error" {
					var cancel context.CancelFunc
					if mode == "deadline" {
						ctx, stop := context.WithTimeout(r.Context(), 50*time.Millisecond)
						r, cancel = r.WithContext(ctx), stop
					} else {
						ctx, stop := context.WithCancel(r.Context())
						r, cancel = r.WithContext(ctx), stop
						if mode == "cancelled" {
							cancel()
						} else {
							time.AfterFunc(50*time.Millisecond, cancel)
						}
					}
					defer cancel()
				}
				writer := newRESTHTTPWriter(w, r)
				defer writer.finish()
				if mode == "previous-read-error" {
					_ = http.NewResponseController(w).SetReadDeadline(time.Now())
					_, _ = r.Body.Read(make([]byte, 1))
				}
				writer.Header().Set("Cache-Control", "private, no-store")
				writer.Header().Set("CDN-Cache-Control", "no-store")
				fail(writer, http.StatusForbidden, "original rejection")
			}))
			defer live.Close()
			conn, reader := restTCPDial(t, live)
			start := time.Now()
			_, err := io.WriteString(conn, "POST / HTTP/1.1\r\nHost: localhost\r\nContent-Length: 164\r\n\r\n")
			if err != nil {
				t.Fatal(err)
			}
			response := restTCPResponse(t, reader, http.StatusForbidden, "original rejection")
			if !response.Close || time.Since(start) > time.Second {
				t.Fatalf("context/read failure failed to close promptly: close=%t elapsed=%s", response.Close, time.Since(start))
			}
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("handler did not finish")
			}
		})
	}
}

// This wrapper deliberately exposes Hijack/Flush but not deadline support.
type restNoDeadlineWriter struct{ http.ResponseWriter }

func (w restNoDeadlineWriter) Flush() { w.ResponseWriter.(http.Flusher).Flush() }
func (w restNoDeadlineWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.ResponseWriter.(http.Hijacker).Hijack()
}

func TestRESTTCPRejectedBodyWithoutDeadlineDoesNotAutoDrain(t *testing.T) {
	closed := make(chan struct{})
	server := testServer()
	live := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		server.ServeHTTP(restNoDeadlineWriter{w}, r)
	}))
	live.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateHijacked {
			close(closed)
		}
	}
	live.Start()
	defer live.Close()
	conn, reader := restTCPDial(t, live)
	start := time.Now()
	_, err := io.WriteString(conn, "POST /api/v1/auth/login HTTP/1.1\r\nHost: localhost\r\nOrigin: https://evil.example\r\nTransfer-Encoding: chunked\r\n\r\n")
	if err != nil {
		t.Fatal(err)
	}
	response := restTCPResponse(t, reader, http.StatusForbidden, "invalid origin")
	if !response.Close || time.Since(start) > time.Second {
		t.Fatalf("unsupported deadline waited for body: close=%t elapsed=%s", response.Close, time.Since(start))
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("net/http may still automatically drain original body")
	}
}

type restDeadlineRecorder struct {
	*httptest.ResponseRecorder
	deadlines []time.Time
}

func (w *restDeadlineRecorder) SetReadDeadline(deadline time.Time) error {
	w.deadlines = append(w.deadlines, deadline)
	return nil
}

func TestRESTRejectedBodyActualReadCapAndNoDeadline(t *testing.T) {
	for _, length := range []int64{-1, 1, restDrainLimit * 2} {
		t.Run(fmt.Sprint(length), func(t *testing.T) {
			input := strings.NewReader(strings.Repeat("x", int(restDrainLimit*2)))
			r := httptest.NewRequest("POST", "/api/v1/auth/login", input)
			r.ContentLength = length
			r.Header.Set("Origin", "https://evil.example")
			w := &restDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
			testServer().ServeHTTP(w, r)
			read := restDrainLimit*2 - int64(input.Len())
			want := restDrainLimit + 1
			if length > restDrainLimit {
				want = 0
			}
			if w.Code != http.StatusForbidden || read != want || w.Header().Get("Connection") != "close" {
				t.Fatalf("status=%d read=%d want=%d headers=%v", w.Code, read, want, w.Header())
			}
			if len(w.deadlines) == 0 || w.deadlines[len(w.deadlines)-1].IsZero() {
				t.Fatal("non-EOF read deadline was cleared")
			}
		})
	}
	input := strings.NewReader("must not read without a deadline")
	r := httptest.NewRequest("POST", "/api/v1/auth/login", input)
	r.Header.Set("Origin", "https://evil.example")
	w := httptest.NewRecorder()
	testServer().ServeHTTP(w, r)
	if input.Len() != len("must not read without a deadline") || w.Code != http.StatusForbidden || w.Header().Get("Connection") != "close" {
		t.Fatalf("unsupported deadline consumed body: remaining=%d status=%d", input.Len(), w.Code)
	}
}

func TestRESTHTTPWriterPreservesSuccessAndInterfaces(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusCreated, http.StatusNoContent, http.StatusNotModified} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			input := strings.NewReader(strings.Repeat("x", int(restDrainLimit*3)))
			r := httptest.NewRequest("POST", "/upload", input)
			response := &restDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
			writer := newRESTHTTPWriter(response, r)
			writer.WriteHeader(status)
			writer.finish()
			if int64(input.Len()) != restDrainLimit*3 || len(response.deadlines) != 0 {
				t.Fatal("successful response read body or changed deadline")
			}
			if n, err := io.Copy(io.Discard, r.Body); err != nil || n != restDrainLimit*3 {
				t.Fatalf("success body gained rejection cap: n=%d err=%v", n, err)
			}
		})
	}
	response := httptest.NewRecorder()
	writer := newRESTHTTPWriter(response, httptest.NewRequest("GET", "/", nil))
	if writer.Unwrap() != response {
		t.Fatal("lost ResponseController Unwrap")
	}
	writer.WriteHeader(http.StatusEarlyHints)
	if writer.committed {
		t.Fatal("informational response committed final status")
	}
	if err := http.NewResponseController(writer).Flush(); err != nil || !response.Flushed || !writer.committed {
		t.Fatalf("lost FlushError support: err=%v", err)
	}
	var flusher http.Flusher = writer
	flusher.Flush()
	if !errors.Is(http.NewResponseController(writer).SetReadDeadline(time.Now()), http.ErrNotSupported) {
		t.Fatal("ResponseController did not unwrap to unsupported recorder")
	}
}
