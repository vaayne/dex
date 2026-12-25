// Package preview serves temporary, authenticated HTTP origins for loopback services.
package preview

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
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
	bot     string
	console string
	cookie  string
	mu      sync.Mutex
	grants  map[string]grant
	ctx     context.Context
	cancel  context.CancelFunc
	remote  *outbound.Client
	proxy   *httputil.ReverseProxy
	slots   chan struct{}
}
type grant struct {
	path  string
	until time.Time
}

func New(ctx context.Context, port int) *Service {
	return &Service{ctx: ctx, port: port, live: make(map[string]*site)}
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
	p.proxy.Transport.(*http.Transport).CloseIdleConnections() //nolint:forcetypeassert // newProxy installs a private HTTP transport.
}

func (s *Service) Stop(bot, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.live[id]
	if p == nil || p.bot != bot {
		return errors.New("preview not found for this Bot")
	}
	s.remove(p)
	return nil
}

func (s *Service) Open(bot string, remote *outbound.Client, port, minutes int) (Link, error) {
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
		return Link{}, errors.New("upgrade dex-agent for HTTPS previews")
	}
	return s.open(bot, remote, port, time.Now().UTC().Add(time.Duration(minutes)*time.Minute))
}

func (s *Service) open(bot string, remote *outbound.Client, port int, expires time.Time) (Link, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.config.Domain == "" || s.ctx.Err() != nil {
		return Link{}, errors.New("previews are disabled")
	}
	if len(s.live) >= 16 {
		return Link{}, errors.New("stop an existing preview first")
	}
	id := uuid.NewV4().String()
	u, _ := url.Parse(s.config.Console)
	host := id + "." + s.config.Domain
	if u.Port() != "" {
		host = net.JoinHostPort(host, u.Port())
	}
	ctx, cancel := context.WithDeadline(s.ctx, expires)
	link := Link{ID: id, URL: "https://" + host, Expires: expires}
	p := &site{
		Link: link,
		bot:  bot, console: s.config.Console, cookie: rand.Text(), grants: make(map[string]grant),
		ctx: ctx, cancel: cancel, remote: remote, slots: make(chan struct{}, 32),
	}
	var offline <-chan struct{}
	if remote != nil {
		offline = remote.Done()
	}
	if !p.active() {
		cancel()
		return Link{}, errors.New("runner is offline")
	}
	p.proxy = newProxy(p, fmt.Sprintf("127.0.0.1:%d", port), port)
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
