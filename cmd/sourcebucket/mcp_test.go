package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMCPNamespaceNeverFallsThroughToSPA(t *testing.T) {
	apiCalls, uiCalls := 0, 0
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiCalls++
		w.Header().Set("Cache-Control", "private, no-store")
		w.WriteHeader(http.StatusUnauthorized)
	})
	ui := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uiCalls++
		_, _ = w.Write([]byte("SPA"))
	})
	handler := routeHandler(api, ui)
	for _, method := range []string{http.MethodPost, http.MethodGet, http.MethodDelete} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(method, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		request.Header.Set("Accept", "text/html")
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusUnauthorized || response.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("MCP did not reach API auth: %s %d %s", method, response.Code, response.Body.String())
		}
	}
	for _, target := range []string{"/MCP", "/mCp", "/mcp/", "/mcp/anything"} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, target, nil))
		if response.Code != http.StatusNotFound {
			t.Fatalf("MCP namespace escaped into SPA: %s %d %s", target, response.Code, response.Body.String())
		}
	}
	if apiCalls != 3 || uiCalls != 0 {
		t.Fatalf("wrong routing: API calls=%d UI calls=%d", apiCalls, uiCalls)
	}
}
