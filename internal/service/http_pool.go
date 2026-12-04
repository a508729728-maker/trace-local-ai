package service

import (
	"crypto/tls"
	"net"
	"net/http"
	"sync"
	"time"
)

const (
	defaultMaxIdleConns        = 100
	defaultMaxIdleConnsPerHost = 10
	defaultIdleConnTimeout     = 90 * time.Second
	defaultDialTimeout         = 10 * time.Second
	defaultTLSHandshakeTimeout = 10 * time.Second
)

var (
	httpPoolOnce      sync.Once
	httpPoolClient    *http.Client
	httpPoolTransport *http.Transport
)

// GetHTTPPoolClient 返回全局 HTTP 连接池客户端（单例）
// 开启 HTTP/2，复用连接，减少握手开销
func GetHTTPPoolClient() *http.Client {
	httpPoolOnce.Do(func() {
		httpPoolTransport = &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   defaultDialTimeout,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			MaxIdleConns:          defaultMaxIdleConns,
			MaxIdleConnsPerHost:   defaultMaxIdleConnsPerHost,
			IdleConnTimeout:       defaultIdleConnTimeout,
			TLSHandshakeTimeout:   defaultTLSHandshakeTimeout,
			ExpectContinueTimeout: 1 * time.Second,
			ForceAttemptHTTP2:     true,
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS12,
			},
		}

		httpPoolClient = &http.Client{
			Transport: httpPoolTransport,
			Timeout:   120 * time.Second,
		}
	})
	return httpPoolClient
}
