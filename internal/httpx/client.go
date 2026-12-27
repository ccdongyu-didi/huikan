package httpx

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func NewClient() *http.Client {
	return &http.Client{
		Timeout: 12 * time.Second,
		Transport: &http.Transport{
			Proxy:             http.ProxyFromEnvironment,
			DialContext:       (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
			ForceAttemptHTTP2: true,
		},
	}
}

func WithSystemProxy(ctx context.Context, snapshotHTTP *http.Client) (*http.Client, func()) {
	if runtime.GOOS != "darwin" {
		return snapshotHTTP, func() {}
	}
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy"} {
		if os.Getenv(key) != "" {
			return snapshotHTTP, func() {}
		}
	}
	output, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--proxy").Output()
	if err != nil {
		return snapshotHTTP, func() {}
	}
	settings := make(map[string]string)
	for _, line := range strings.Split(string(output), "\n") {
		key, value, ok := strings.Cut(line, " : ")
		if ok {
			settings[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	host := settings["HTTPSProxy"]
	port, err := strconv.Atoi(settings["HTTPSPort"])
	if settings["HTTPSEnable"] != "1" || host == "" || err != nil || port < 1 || port > 65535 {
		return snapshotHTTP, func() {}
	}
	proxy := &url.URL{Scheme: "http", Host: net.JoinHostPort(host, strconv.Itoa(port))}
	transport := snapshotHTTP.Transport.(*http.Transport).Clone()
	transport.Proxy = http.ProxyURL(proxy)
	return &http.Client{Timeout: snapshotHTTP.Timeout, Transport: transport}, transport.CloseIdleConnections
}
