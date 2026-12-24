// opencode-go-proxy: local HTTP reverse proxy that sends requests to
// https://opencode.ai through Clash's mixed port from a dedicated source-port
// range, so a Clash "SRC-PORT" rule can force those requests onto an overseas
// proxy node without affecting any other opencode.ai traffic.
//
// Companion tool for OpenCode Go's Muse Ember 1.1 (Meta region restriction).
// See docs/opencode-muse-ember-proxy.md for setup on both machines.
// Zero third-party dependencies. Streams SSE + WebSocket upgrade responses.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"
)

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func main() {
	listen := flag.String("listen", "127.0.0.1:18082", "local HTTP listen address")
	clash := flag.String("clash", "127.0.0.1:7897", "Clash mixed-port address")
	portStart := flag.Int("port-start", 18083, "first TCP source port for Clash connections")
	portCount := flag.Int("port-count", 16, "number of consecutive source ports")
	flag.Parse()

	target, _ := url.Parse("https://opencode.ai")

	dialClash := func(ctx context.Context) (net.Conn, error) {
		var lastErr error
		for i := 0; i < *portCount; i++ {
			d := net.Dialer{
				Timeout:   5 * time.Second,
				LocalAddr: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: *portStart + i},
			}
			c, err := d.DialContext(ctx, "tcp", *clash)
			if err == nil {
				return c, nil
			}
			lastErr = err
		}
		return nil, fmt.Errorf("dial clash %s from ports %d-%d: %w", *clash, *portStart, *portStart+*portCount-1, lastErr)
	}

	transport := &http.Transport{
		Proxy:                 nil, // dial Clash directly, never consult env proxies
		MaxIdleConns:          16,
		IdleConnTimeout:       60 * time.Second,
		ResponseHeaderTimeout: 5 * time.Minute,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			var lastErr error
			for attempt := 0; attempt < 3; attempt++ {
				c, err := dialClash(ctx)
				if err != nil {
					lastErr = err
					continue
				}
				// Ask Clash to open a tunnel to the real destination from our source-port range.
				req := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", addr, addr)
				if _, err := c.Write([]byte(req)); err != nil {
					c.Close()
					lastErr = err
					continue
				}
				br := bufio.NewReader(c)
				resp, err := http.ReadResponse(br, &http.Request{Method: "CONNECT"})
				if err != nil {
					c.Close()
					lastErr = fmt.Errorf("clash CONNECT %s: %w", addr, err)
					continue
				}
				resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					c.Close()
					lastErr = fmt.Errorf("clash CONNECT %s: %s", addr, resp.Status)
					continue
				}
				return &bufferedConn{Conn: c, r: br}, nil
			}
			return nil, lastErr
		},
	}

	rp := &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.Host = target.Host
			auth := pr.Out.Header.Get("Authorization")
			if len(auth) > 16 {
				auth = auth[:16] + "...(len=" + fmt.Sprint(len(auth)) + ")"
			}
			log.Printf("%s %s auth=%q session=%v", pr.Out.Method, pr.Out.URL.Path,
				auth, pr.Out.Header.Get("x-opencode-session") != "")
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Printf("proxy error: %s %s -> %v", r.Method, r.URL.Path, err)
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprintf(w, "go-proxy error: %v\n", err)
		},
	}

	log.Printf("go-proxy listening on %s -> %s via Clash %s (src-ports=%d-%d)",
		*listen, target.Host, *clash, *portStart, *portStart+*portCount-1)
	srv := &http.Server{
		Addr:              *listen,
		Handler:           rp,
		ReadHeaderTimeout: 30 * time.Second,
	}
	log.Fatal(srv.ListenAndServe())
}
