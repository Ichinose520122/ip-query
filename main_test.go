package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestReadToken(t *testing.T) {
	for _, input := range []string{"", " ", "\n\t"} {
		t.Setenv("IPINFO_TOKEN", input)
		if _, err := readToken(); err == nil {
			t.Fatal("empty token must fail")
		}
	}
	t.Setenv("IPINFO_TOKEN", " test-token \n")
	token, err := readToken()
	if err != nil || token != "test-token" {
		t.Fatalf("environment token was not loaded correctly: %v", err)
	}
}

func TestQueryUsesConfiguredTokenAndPreservesHistory(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("token") != "test-token" || r.URL.Path != "/8.8.8.8/json" {
			t.Error("upstream request did not use the configured token and query")
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"ip":"8.8.8.8","country":"US","city":"Test","org":"Example"}`)
	}))
	defer upstream.Close()
	router := newRouter("test-token", upstream.Client(), upstream.URL)
	for _, path := range []string{"/api/ip?query=8.8.8.8", "/api/ip?query=8.8.8.8", "/api/history"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s failed: %d", path, w.Code)
		}
		if strings.Contains(w.Body.String(), "test-token") {
			t.Fatal("token exposed to browser")
		}
		if path == "/api/history" {
			var records []map[string]interface{}
			if err := json.Unmarshal(w.Body.Bytes(), &records); err != nil || len(records) != 1 || records[0]["ip"] != "8.8.8.8" {
				t.Fatal("history did not preserve its de-duplication behavior")
			}
		}
	}
}

func TestCurrentIPFromGateway(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/1.1.1.1/json" {
			t.Errorf("unexpected query path: %s", r.URL.Path)
		}
		io.WriteString(w, `{"ip":"1.1.1.1"}`)
	}))
	defer upstream.Close()
	router := newRouter("test-token", upstream.Client(), upstream.URL)
	req := httptest.NewRequest(http.MethodGet, "/api/ip", nil)
	req.Header.Set("X-Forwarded-For", "1.1.1.1")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("current IP lookup failed: %d", w.Code)
	}
}

func TestUpstreamErrorsDoNotExposeToken(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
	}{
		{"unauthorized", 401, `{"token":"test-token"}`},
		{"rate limit", 429, `{"error":"quota"}`},
		{"invalid JSON", 200, "not-json"},
		{"missing IP", 200, `{}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(test.status)
				io.WriteString(w, test.body)
			}))
			defer upstream.Close()
			router := newRouter("test-token", upstream.Client(), upstream.URL)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/ip?query=8.8.8.8", nil))
			if w.Code != http.StatusBadGateway || strings.TrimSpace(w.Body.String()) != `{"error":true}` {
				t.Fatalf("unexpected public error response: %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestUpstreamTimeoutIsSanitized(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer upstream.Close()
	s := &service{token: "test-token", baseURL: upstream.URL, client: &http.Client{Timeout: 30 * time.Millisecond}}
	_, err := s.fetchIP(context.Background(), "8.8.8.8")
	if err == nil || strings.Contains(err.Error(), "test-token") || strings.Contains(err.Error(), upstream.URL) {
		t.Fatalf("timeout was not safely handled: %v", err)
	}
}

func TestFrontendAndHealthDoNotCallUpstream(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("static assets and health must not call IPinfo")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer upstream.Close()
	router := newRouter("test-token", upstream.Client(), upstream.URL)
	for _, test := range []struct{ path, contains string }{
		{"/", "<!DOCTYPE html>"}, {"/index.html", "<!DOCTYPE html>"},
		{"/style.css", ".container"}, {"/health", `"ok":true`},
		{"/favicon.ico", "\x00\x00\x01\x00"}, {"/favicon.svg", "<svg"},
		{"/favicon-96x96.png", "\x89PNG\r\n"}, {"/apple-touch-icon.png", "\x89PNG\r\n"},
		{"/site.webmanifest", "/web-app-manifest-192x192.png"},
		{"/web-app-manifest-192x192.png", "\x89PNG\r\n"}, {"/web-app-manifest-512x512.png", "\x89PNG\r\n"},
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, test.path, nil))
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), test.contains) {
			t.Fatalf("%s failed: %d", test.path, w.Code)
		}
	}
	for _, path := range []string{"/main.go", "/.env", "/Firework.html", "/public/", "/api/missing"} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("unexpected public file: %s", path)
		}
	}
	files, err := frontend.ReadDir("public")
	if err != nil || len(files) != 9 {
		t.Fatal("frontend must contain the page, stylesheet, and seven icon/manifest assets")
	}
}
