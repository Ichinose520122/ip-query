package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

//go:embed public/index.html public/style.css
//go:embed public/favicon.ico public/favicon.svg public/favicon-96x96.png public/apple-touch-icon.png
//go:embed public/site.webmanifest public/web-app-manifest-192x192.png public/web-app-manifest-512x512.png
var frontend embed.FS

const historyLimit = 10

type service struct {
	token   string
	baseURL string
	client  *http.Client
	mu      sync.Mutex
	history []map[string]interface{}
}

func readToken() (string, error) {
	token := strings.TrimSpace(os.Getenv("IPINFO_TOKEN"))
	if token == "" {
		return "", errors.New("IPINFO_TOKEN must be set")
	}
	return token, nil
}

func getClientIP(c *gin.Context) string {
	if forwarded := c.GetHeader("X-Forwarded-For"); forwarded != "" {
		return strings.TrimSpace(strings.Split(forwarded, ",")[0])
	}
	return c.ClientIP()
}

func (s *service) fetchIP(ctx context.Context, ip string) (map[string]interface{}, error) {
	endpoint := s.baseURL + "/json"
	if ip != "" {
		endpoint = s.baseURL + "/" + url.PathEscape(ip) + "/json"
	}
	endpoint += "?" + url.Values{"token": {s.token}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("could not create IPinfo request")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		// HTTP errors can include the request URL, which contains the token.
		return nil, errors.New("IPinfo request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("IPinfo returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(body) > 1<<20 {
		return nil, errors.New("could not read IPinfo response")
	}
	var data map[string]interface{}
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, errors.New("invalid IPinfo response")
	}
	ipValue, ok := data["ip"].(string)
	if !ok || ipValue == "" {
		return nil, errors.New("IPinfo response is missing an IP address")
	}
	return data, nil
}

func (s *service) remember(data map[string]interface{}) {
	ip := data["ip"].(string)
	if strings.HasPrefix(ip, "127.") || strings.HasPrefix(ip, "10.") ||
		strings.HasPrefix(ip, "172.") || strings.HasPrefix(ip, "192.168.") {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, item := range s.history {
		if item["ip"] == ip {
			s.history = append(s.history[:i], s.history[i+1:]...)
			break
		}
	}
	record := map[string]interface{}{
		"ip": ip, "country": data["country"], "region": data["region"],
		"city": data["city"], "org": data["org"],
	}
	s.history = append([]map[string]interface{}{record}, s.history...)
	if len(s.history) > historyLimit {
		s.history = s.history[:historyLimit]
	}
}

func newRouter(token string, client *http.Client, baseURL string) *gin.Engine {
	s := &service{token: token, client: client, baseURL: baseURL}
	r := gin.Default()
	// Only the gateway should reach this service. The gateway replaces X-Forwarded-For.
	_ = r.SetTrustedProxies(nil)
	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})
	for route, asset := range map[string]string{
		"/": "public/index.html", "/index.html": "public/index.html", "/style.css": "public/style.css",
		"/favicon.ico": "public/favicon.ico", "/favicon.svg": "public/favicon.svg",
		"/favicon-96x96.png": "public/favicon-96x96.png", "/apple-touch-icon.png": "public/apple-touch-icon.png",
		"/site.webmanifest":             "public/site.webmanifest",
		"/web-app-manifest-192x192.png": "public/web-app-manifest-192x192.png",
		"/web-app-manifest-512x512.png": "public/web-app-manifest-512x512.png",
	} {
		content, err := frontend.ReadFile(asset)
		if err != nil {
			panic(err)
		}
		contentType := "text/html; charset=utf-8"
		switch {
		case strings.HasSuffix(asset, ".css"):
			contentType = "text/css; charset=utf-8"
		case strings.HasSuffix(asset, ".png"):
			contentType = "image/png"
		case strings.HasSuffix(asset, ".ico"):
			contentType = "image/x-icon"
		case strings.HasSuffix(asset, ".svg"):
			contentType = "image/svg+xml"
		case strings.HasSuffix(asset, ".webmanifest"):
			contentType = "application/manifest+json"
		}
		r.GET(route, func(c *gin.Context) {
			c.Header("Cache-Control", "no-cache")
			c.Data(http.StatusOK, contentType, content)
		})
	}
	r.GET("/api/ip", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		queryIP := c.Query("query")
		if queryIP == "" {
			queryIP = getClientIP(c)
		}
		data, err := s.fetchIP(c.Request.Context(), queryIP)
		if err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": true})
			return
		}
		s.remember(data)
		c.JSON(http.StatusOK, data)
	})
	r.GET("/api/history", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		s.mu.Lock()
		defer s.mu.Unlock()
		c.JSON(http.StatusOK, s.history)
	})
	return r
}

func main() {
	token, err := readToken()
	if err != nil {
		log.Fatal(err)
	}
	client := &http.Client{
		Timeout: 10 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	server := &http.Server{
		Addr: ":3000", Handler: newRouter(token, client, "https://ipinfo.io"),
		ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second,
	}
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
