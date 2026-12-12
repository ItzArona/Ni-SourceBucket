package server

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	protocol "ni-sourcebucket/internal/mcp"
)

func TestMCPTCPRejectedSplitBodiesReturnCompleteResponses(t *testing.T) {
	for _, tc := range []struct {
		name     string
		disabled bool
		method   string
		path     string
		headers  string
		status   int
	}{
		{"disabled", true, "POST", "/mcp", "", 404},
		{"missing", false, "POST", "/mcp", "", 401},
		{"invalid", false, "POST", "/mcp", "Apikey: invalid\r\n", 401},
		{"duplicate", false, "POST", "/mcp", "Apikey: api-secret\r\nApikey: api-secret\r\n", 401},
		{"comma", false, "POST", "/mcp", "Apikey: api-secret,api-secret\r\n", 401},
		{"origin", false, "POST", "/mcp", "Apikey: api-secret\r\nOrigin: https://evil.example\r\n", 403},
		{"uri", false, "POST", "/mcp?ignored=" + strings.Repeat("x", 4100), "Apikey: api-secret\r\n", 414},
		{"method", false, "GET", "/mcp", "Apikey: api-secret\r\n", 405},
		{"protocol", false, "POST", "/mcp", "Apikey: api-secret\r\nMCP-Protocol-Version: unsupported\r\n", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := testServer()
			runtime := server.cfg.Runtime()
			runtime.MCPEnabled = !tc.disabled
			server.cfg.ApplyRuntime(runtime)
			live := httptest.NewServer(server)
			defer live.Close()
			for _, closeConnection := range []bool{false, true} {
				for i := 0; i < 20; i++ {
					conn, err := net.DialTimeout("tcp", live.Listener.Addr().String(), time.Second)
					if err != nil {
						t.Fatal(err)
					}
					_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
					connection := "keep-alive"
					if closeConnection {
						connection = "close"
					}
					_, err = fmt.Fprintf(conn, "%s %s HTTP/1.1\r\nHost: localhost\r\nConnection: %s\r\nContent-Type: application/json\r\nAccept: application/json, text/event-stream\r\nContent-Length: %d\r\n%s\r\n", tc.method, tc.path, connection, len(mcpInitialize), tc.headers)
					if err == nil {
						// Separate TCP writes deliberately let early rejection race
						// the upload, as with the production Windows reset.
						time.Sleep(3 * time.Millisecond)
						_, err = io.WriteString(conn, mcpInitialize)
					}
					if err != nil {
						conn.Close()
						t.Fatalf("close=%t attempt=%d write: %v", closeConnection, i, err)
					}
					response, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: tc.method})
					if err != nil {
						conn.Close()
						t.Fatalf("close=%t attempt=%d response: %v", closeConnection, i, err)
					}
					body, err := io.ReadAll(response.Body)
					response.Body.Close()
					conn.Close()
					if err != nil || response.StatusCode != tc.status || len(body) == 0 {
						t.Fatalf("close=%t attempt=%d status=%d body=%q err=%v", closeConnection, i, response.StatusCode, body, err)
					}
					if response.Header.Get("Cache-Control") != "private, no-store" || response.Header.Get("CDN-Cache-Control") != "no-store" {
						t.Fatalf("response cache policy: %v", response.Header)
					}
				}
			}
		})
	}
}

func TestMCPTCPSuccessKeepsPrivateCachePolicy(t *testing.T) {
	server := testServer()
	runtime := server.cfg.Runtime()
	runtime.MCPEnabled = true
	server.cfg.ApplyRuntime(runtime)
	live := httptest.NewServer(server)
	defer live.Close()
	for _, body := range []string{mcpInitialize, mcpList, mcpCall(t, "workshop_capabilities", map[string]any{})} {
		request, _ := http.NewRequest(http.MethodPost, live.URL+"/mcp", strings.NewReader(body))
		request.Close = true
		request.Header.Set("Apikey", "api-secret")
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		response, err := live.Client().Do(request)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.StatusCode != http.StatusOK || len(data) == 0 || response.Header.Get("Cache-Control") != "private, no-store" || response.Header.Get("CDN-Cache-Control") != "no-store" {
			t.Fatalf("status=%d headers=%v body=%q err=%v", response.StatusCode, response.Header, data, err)
		}
	}
}

func TestMCPRejectedBodyDrainIsBoundedAndCancelled(t *testing.T) {
	server := testServer()
	server.cfg.MaxUploadBytes = 1
	limit := protocol.JSONLimit(1)
	body := strings.NewReader(strings.Repeat("x", int(limit*2)))
	request := httptest.NewRequest(http.MethodPost, "/mcp", body)
	response := httptest.NewRecorder()
	server.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound || int64(body.Len()) != limit-1 || response.Header().Get("Connection") != "close" {
		t.Fatalf("unbounded drain: status=%d remaining=%d limit=%d", response.Code, body.Len(), limit)
	}
	body = strings.NewReader("must not be read")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	request = httptest.NewRequest(http.MethodPost, "/mcp", body).WithContext(ctx)
	response = httptest.NewRecorder()
	server.ServeHTTP(response, request)
	if body.Len() != len("must not be read") {
		t.Fatal("drain ignored cancellation")
	}
}

func TestMCPRejectedSlowBodyDrainHasDeadline(t *testing.T) {
	server := testServer()
	runtime := server.cfg.Runtime()
	runtime.MCPEnabled = true
	server.cfg.ApplyRuntime(runtime)
	live := httptest.NewServer(server)
	defer live.Close()
	conn, err := net.DialTimeout("tcp", live.Listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(mcpDrainTimeout + 2*time.Second))
	start := time.Now()
	_, err = io.WriteString(conn, "POST /mcp HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\nContent-Length: 100\r\n\r\nx")
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodPost})
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if _, err := io.ReadAll(response.Body); err != nil || response.StatusCode != http.StatusUnauthorized || time.Since(start) > mcpDrainTimeout+time.Second {
		t.Fatalf("slow body was not bounded: status=%d elapsed=%s err=%v", response.StatusCode, time.Since(start), err)
	}
}

func TestMCPHTTPWriterPreservesFlushAndUnwrap(t *testing.T) {
	response := httptest.NewRecorder()
	writer := &mcpHTTPWriter{ResponseWriter: response, body: &mcpHTTPBody{done: true}}
	writer.Header().Set("Cache-Control", "public")
	writer.Header().Set("CDN-Cache-Control", "public")
	if err := http.NewResponseController(writer).Flush(); err != nil {
		t.Fatal(err)
	}
	if !response.Flushed || writer.Unwrap() != response || response.Result().Header.Get("Cache-Control") != "private, no-store" || response.Result().Header.Get("CDN-Cache-Control") != "no-store" {
		t.Fatalf("flush lost privacy or interface: %+v", response)
	}
}
