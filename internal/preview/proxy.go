package preview

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const loopHeader = "X-Dex-Preview-Hop"

func newProxy(p *site, addr string, port int) *httputil.ReverseProxy {
	transport := &http.Transport{
		MaxIdleConnsPerHost: 8, MaxConnsPerHost: 32, IdleConnTimeout: 30 * time.Second, ResponseHeaderTimeout: 60 * time.Second,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			// Transport can continue dialing after the requesting client has gone.
			dial, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			stop := context.AfterFunc(p.ctx, cancel) //nolint:contextcheck // The preview can end before the request.
			defer stop()
			if !p.active() {
				return nil, errors.New("preview closed")
			}
			if p.remote != nil {
				return p.remote.DialPreview(dial, port)
			}
			return (&net.Dialer{}).DialContext(dial, "tcp4", addr)
		},
	}
	return &httputil.ReverseProxy{
		Transport: transport,
		ErrorLog:  log.New(io.Discard, "", 0),
		Rewrite: func(pr *httputil.ProxyRequest) {
			r := pr.Out
			r.URL.Scheme = "http"
			r.URL.Host = addr
			r.URL.User = nil
			r.URL.Opaque = ""
			r.Host = addr
			for name := range r.Header {
				if strings.HasPrefix(name, "X-Forwarded-") || strings.HasPrefix(name, "Proxy-") {
					r.Header.Del(name)
				}
			}
			for _, key := range []string{"Cookie", "Authorization", "Forwarded", "X-Real-IP", "Referer", "X-Original-URL", "X-Rewrite-URL"} {
				r.Header.Del(key)
			}
			r.Trailer = nil
			r.Header.Set(loopHeader, "1")
			if r.Header.Get("Origin") == p.URL {
				r.Header.Set("Origin", "http://"+addr)
			}
		},
		ModifyResponse: func(res *http.Response) error {
			for name := range res.Header {
				if strings.HasPrefix(name, "Access-Control-") {
					res.Header.Del(name)
				}
			}
			for _, key := range []string{"Set-Cookie", "Service-Worker-Allowed", "Clear-Site-Data", "Alt-Svc", "X-Accel-Redirect", "X-Accel-Expires", "Refresh", "Report-To", "NEL"} {
				res.Header.Del(key)
			}
			res.Trailer = nil
			protect(res.Header)
			res.Header.Add("Content-Security-Policy", "frame-ancestors 'none'")
			res.Header.Set("Referrer-Policy", "no-referrer")
			if loc, err := url.Parse(res.Header.Get("Location")); err == nil && loc.Scheme == "http" && loc.User == nil && (loc.Host == addr || loc.Host == "localhost:"+strconv.Itoa(port)) {
				target, _ := url.Parse(p.URL)
				loc.Scheme, loc.Host = target.Scheme, target.Host
				res.Header.Set("Location", loc.String())
			}
			return nil
		},
	}
}

func protect(h http.Header) {
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cache-Control", "no-store")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
}

func top(r *http.Request) bool {
	return r.Method == http.MethodGet && r.Header.Get("Sec-Fetch-Mode") == "navigate" && r.Header.Get("Sec-Fetch-Dest") == "document" && r.Header.Get("Upgrade") == ""
}

func cross(r *http.Request, origin string) bool {
	site := r.Header.Get("Sec-Fetch-Site")
	return site == "cross-site" || site == "same-site" || r.Header.Get("Origin") != "" && r.Header.Get("Origin") != origin
}

func (p *site) servePublic(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == callback {
		protect(w.Header())
		p.redeem(w, r)
		return
	}
	cookie, err := r.Cookie(cookieName)
	if err != nil || cookie.Value != p.cookie {
		protect(w.Header())
		if !top(r) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		path := r.URL.RequestURI()
		if !safePath(path) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Referrer-Policy", "no-referrer")
		http.Redirect(w, r, p.console+login+"?id="+p.ID+"&path="+url.QueryEscape(path), http.StatusSeeOther)
		return
	}
	p.serve(w, r)
}

func (p *site) serve(w http.ResponseWriter, r *http.Request) {
	upgrading := r.Header.Get("Upgrade") != ""
	needsOrigin := upgrading || r.Method != http.MethodGet && r.Method != http.MethodHead
	worker := r.Header.Get("Service-Worker") != "" || r.Header.Get("Sec-Fetch-Dest") == "serviceworker"
	if worker || r.Method == http.MethodConnect || (!top(r) && cross(r, p.URL)) ||
		needsOrigin && r.Header.Get("Origin") != p.URL || upgrading && !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	default:
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	// Canceling the upstream cannot unblock a write to a stalled client.
	// Interrupt this response, including both directions of an upgraded socket.
	done := make(chan struct{})
	stop := context.AfterFunc(p.ctx, func() { //nolint:contextcheck // The preview can end before the request.
		defer close(done)
		cancel()
		rc := http.NewResponseController(w)
		now := time.Now()
		_ = rc.SetWriteDeadline(now)
		_ = rc.SetReadDeadline(now)
	})
	defer func() {
		// Never access the writer after net/http can reuse the connection.
		if !stop() {
			<-done
		}
	}()
	p.proxy.ServeHTTP(w, r.WithContext(ctx))
}
