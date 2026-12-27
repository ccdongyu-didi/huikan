package identity

import (
	"errors"
	"net"
	"net/url"
	"strings"
	"unicode/utf8"
)

func ValidPassword(s string) bool {
	n := utf8.RuneCountInString(s)
	return n >= 8 && n <= 64 && strings.TrimSpace(s) != ""
}

func ParseOrigin(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || raw != u.Scheme+"://"+u.Host ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()))) {
		return nil, errors.New("APP_ORIGIN 需要公网 HTTPS 或本机 HTTP 来源，不含路径")
	}
	return u, nil
}
