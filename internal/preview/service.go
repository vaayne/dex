// Package preview serves temporary HTTP origins for loopback services.
package preview

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/runner/outbound"
)

type Config struct {
	Domain  string
	Console string
}

var domainName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

func ParseConfig(domain, origin string) (Config, error) {
	if domain == "." {
		return Config{}, errors.New("invalid preview domain")
	}
	domain = strings.ToLower(strings.TrimSuffix(domain, "."))
	origin = strings.ToLower(origin)
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || origin != "https://"+u.Host || !domainName.MatchString(u.Hostname()) || strings.HasSuffix(u.Host, ":") || len(u.Hostname()) > 253 {
		return Config{}, errors.New("open the Dex console on its HTTPS domain to configure previews")
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return Config{}, errors.New("invalid HTTPS port")
		}
	}
	if domain == "" {
		return Config{}, nil
	}
	if !domainName.MatchString(domain) || len(domain) > 216 || strings.HasSuffix("."+domain, "."+u.Hostname()) || strings.HasSuffix("."+u.Hostname(), "."+domain) {
		return Config{}, errors.New("enter a separate preview domain without a scheme, wildcard, path or port")
	}
	return Config{Domain: domain, Console: origin}, nil
}

type Service struct {
	ctx    context.Context
	port   int
	local  bool
	mu     sync.Mutex
	config Config
	live   map[string]*site
}
type Link struct {
	ID      string    `json:"id"`
	URL     string    `json:"url"`
	Expires time.Time `json:"expiresAt"`
}
type site struct {
	Link
	bot      string
	user     string
	console  string
	check    func(context.Context) bool
	cookie   string
	mu       sync.Mutex
	grants   map[string]grant
	ctx      context.Context
	cancel   context.CancelFunc
	remote   *outbound.Client
	proxy    *httputil.ReverseProxy
	listener net.Listener
	server   *http.Server
	slots    chan struct{}
}
type grant struct {
	path  string
	until time.Time
}

func New(ctx context.Context, addr netip.AddrPort, auth bool) *Service {
	local := !auth && addr.Port() != 0 && addr.Addr().IsLoopback()
	return &Service{ctx: ctx, port: int(addr.Port()), local: local, live: make(map[string]*site)}
}

func (s *Service) Enabled() bool {
	return s.local || s.Config().Domain != ""
}

func (s *Service) Config() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.config
}

func (s *Service) Configure(cfg Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cfg == s.config {
		return
	}
	for _, p := range s.live {
		s.remove(p)
	}
	s.config = cfg
}

func (s *Service) remove(p *site) {
	delete(s.live, p.ID)
	p.cancel()
	if p.server != nil {
		_ = p.server.Close()
		// Serve may not yet have registered the listener.
		_ = p.listener.Close()
	}
	p.proxy.Transport.(*http.Transport).CloseIdleConnections() //nolint:forcetypeassert // newProxy installs a private HTTP transport.
}

func (s *Service) Stop(bot, id string) error {
	return s.StopFor("", bot, id)
}

func (s *Service) StopFor(user, bot, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.live[id]
	if p == nil || p.bot != bot || p.user != user {
		return errors.New("preview not found for this Bot")
	}
	s.remove(p)
	return nil
}

func (s *Service) Open(bot string, remote *outbound.Client, port, minutes int) (Link, error) {
	return s.OpenFor("", bot, remote, port, minutes, nil)
}

func (s *Service) OpenFor(user, bot string, remote *outbound.Client, port, minutes int, check func(context.Context) bool) (Link, error) {
	if port < 1 || port > 65535 {
		return Link{}, errors.New("port must be between 1 and 65535")
	}
	if remote == nil && (s.port == 0 || s.port == port) {
		return Link{}, errors.New("cannot expose the Dex listener")
	}
	if minutes != 30 && minutes != 60 {
		return Link{}, errors.New("duration must be 30 or 60 minutes")
	}
	if remote != nil && !remote.Info().HasCapability(outbound.CapPreview) {
		return Link{}, errors.New("upgrade dex-agent for previews")
	}
	return s.openFor(user, bot, remote, port, time.Now().UTC().Add(time.Duration(minutes)*time.Minute), check)
}

func (s *Service) open(bot string, remote *outbound.Client, port int, expires time.Time) (Link, error) {
	return s.openFor("", bot, remote, port, expires, nil)
}

func (s *Service) openFor(user, bot string, remote *outbound.Client, port int, expires time.Time, check func(context.Context) bool) (Link, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if (!s.local && s.config.Domain == "") || s.ctx.Err() != nil {
		return Link{}, errors.New("previews are disabled")
	}
	if len(s.live) >= 16 {
		return Link{}, errors.New("stop an existing preview first")
	}
	id := uuid.NewV4().String()
	ctx, cancel := context.WithDeadline(s.ctx, expires)
	link := Link{ID: id, Expires: expires}
	p := &site{
		Link:  link,
		bot:   bot,
		user:  user,
		check: check,
		ctx:   ctx, cancel: cancel, remote: remote, slots: make(chan struct{}, 32),
	}
	var offline <-chan struct{}
	if remote != nil {
		offline = remote.Done()
	}
	if !p.active() {
		cancel()
		return Link{}, errors.New("runner is offline")
	}
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	p.proxy = newProxy(p, addr, port)
	if s.config.Domain != "" {
		u, _ := url.Parse(s.config.Console)
		host := id + "." + s.config.Domain
		if u.Port() != "" {
			host = net.JoinHostPort(host, u.Port())
		}
		p.URL = "https://" + host
		p.console = s.config.Console
		p.cookie = rand.Text()
		p.grants = make(map[string]grant)
	} else {
		if err := s.listen(p, addr); err != nil {
			cancel()
			return Link{}, err
		}
	}
	s.live[id] = p
	go func() {
		select {
		case <-ctx.Done():
		case <-offline:
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.live[id] == p {
			s.remove(p)
		}
	}()
	return p.Link, nil
}

func (s *Service) listen(p *site, source string) error {
	if p.remote == nil {
		for _, other := range s.live {
			if other.URL == "http://"+source {
				return errors.New("cannot expose a preview listener")
			}
		}
	}
	ln, err := new(net.ListenConfig).Listen(p.ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen for preview: %w", err)
	}
	host := ln.Addr().String()
	if p.remote == nil && host == source {
		_ = ln.Close()
		return errors.New("cannot expose the preview itself")
	}
	p.URL = "http://" + host
	p.listener = ln
	p.server = &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return p.ctx },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Host != host || !p.allowed(r.Context()) || r.Header.Values(loopHeader) != nil {
				http.NotFound(w, r)
				return
			}
			p.serve(w, r)
		}),
	}
	go func() {
		defer p.cancel()
		_ = p.server.Serve(ln)
	}()
	return nil
}

func (p *site) allowed(ctx context.Context) bool {
	return p.active() && (p.check == nil || p.check(ctx))
}

func (p *site) active() bool {
	if p == nil || p.ctx.Err() != nil || !time.Now().Before(p.Expires) {
		return false
	}
	if p.remote != nil {
		select {
		case <-p.remote.Done():
			return false
		default:
		}
	}
	return true
}
