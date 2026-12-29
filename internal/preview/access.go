package preview

import (
	"crypto/rand"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	login      = "/_dex/preview"
	callback   = "/_dex/authorize"
	cookieName = "__Host-dex-preview"
)

// Handler runs before the console mux, including its path redirects and public files.
func (s *Service) Handler(console http.Handler, authorized func(*http.Request) bool) http.Handler {
	var verify func(*http.Request, string) bool
	if authorized != nil {
		verify = func(r *http.Request, _ string) bool { return authorized(r) }
	}
	return s.AccountHandler(console, verify)
}

func (s *Service) AccountHandler(console http.Handler, authorized func(*http.Request, string) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg := s.Config()
		if r.Header.Values(loopHeader) != nil {
			w.WriteHeader(http.StatusLoopDetected)
			return
		}
		if cfg.Domain == "" && !s.local {
			console.ServeHTTP(w, r)
			return
		}
		host := strings.ToLower(r.Host)
		origin := "https://" + host
		if cfg.Domain == "" {
			origin = "http://" + host
		} else if origin != cfg.Console {
			name, _, err := net.SplitHostPort(host)
			if err != nil {
				name = host
			}
			if name != "localhost" && name != "127.0.0.1" && name != "::1" {
				id, _, _ := strings.Cut(host, ".")
				p := s.lookup(id)
				if !p.allowed(r.Context()) || p.URL != origin {
					http.NotFound(w, r)
					return
				}
				p.servePublic(w, r)
				return
			}
		}
		if cfg.Domain != "" && r.URL.Path == login {
			if origin != cfg.Console {
				http.NotFound(w, r)
				return
			}
			s.authorize(w, r, authorized)
			return
		}
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		}
		if !top(r) && cross(r, origin) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		console.ServeHTTP(w, r)
	})
}

func (s *Service) lookup(id string) *site {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.live[id]
}

func safePath(path string) bool {
	value, _, _ := strings.Cut(path, "?")
	for range 4 {
		if !strings.HasPrefix(value, "/") || strings.HasPrefix(value, "//") || strings.ContainsAny(value, "\\\r\n\t") {
			return false
		}
		if !strings.Contains(value, "%") {
			_, err := url.ParseRequestURI(path)
			return err == nil
		}
		unescaped, err := url.PathUnescape(value)
		if err != nil {
			return false
		}
		value = unescaped
	}
	return false
}

// Run the login check on the console origin so a Strict session cookie works
// after a cross-site navigation. The one-time code travels only in POST bodies.
const authorizePage = `<!doctype html><meta charset=utf-8><title>Dex preview</title>
<p id="status">Opening preview…</p>
<div id="signin" hidden><a href="/" target="_blank" rel="noopener">Sign in to Dex</a>, then <button onclick="location.reload()">retry</button>.</div>
<script>
async function openPreview(){
 const response=await fetch(location.pathname+location.search,{method:"POST"});
 if(response.status===401){
 document.querySelector("#status").hidden=true;
 document.querySelector("#signin").hidden=false;
 return;
 }
 if(!response.ok){document.querySelector("#status").textContent="Preview unavailable.";return}
 const form=document.createElement("form"), input=document.createElement("input");
 form.method="POST"; form.action=response.headers.get("Dex-Callback");
 input.type="hidden"; input.name="code"; input.value=await response.text();
 form.append(input); document.body.append(form); form.submit();
}
openPreview()
</script>`

func (s *Service) authorize(w http.ResponseWriter, r *http.Request, authorized func(*http.Request, string) bool) {
	protect(w.Header())
	w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
	w.Header().Set("Referrer-Policy", "strict-origin")
	p := s.lookup(r.URL.Query().Get("id"))
	path := r.URL.Query().Get("path")
	if !p.allowed(r.Context()) || !safePath(path) {
		http.NotFound(w, r)
		return
	}
	if top(r) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(authorizePage))
		return
	}
	if r.Method != http.MethodPost || r.Header.Get("Origin") != p.console || cross(r, p.console) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if authorized == nil || !authorized(r, p.user) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	p.mu.Lock()
	now := time.Now()
	for code, g := range p.grants {
		if !now.Before(g.until) {
			delete(p.grants, code)
		}
	}
	if len(p.grants) >= 64 {
		p.mu.Unlock()
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	code := rand.Text()
	until := now.Add(time.Minute)
	if until.After(p.Expires) {
		until = p.Expires
	}
	p.grants[code] = grant{path, until}
	p.mu.Unlock()
	w.Header().Set("Dex-Callback", p.URL+callback)
	w.Header().Set("Content-Type", "text/plain")
	_, _ = w.Write([]byte(code))
}

func (p *site) redeem(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.Method != http.MethodPost || r.Header.Get("Origin") != p.console {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	code := r.PostFormValue("code")
	p.mu.Lock()
	g, ok := p.grants[code]
	delete(p.grants, code)
	p.mu.Unlock()
	if !ok || !time.Now().Before(g.until) || !p.active() {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: p.cookie, Secure: true, HttpOnly: true, Path: "/", SameSite: http.SameSiteLaxMode, Expires: p.Expires})
	w.Header().Set("Location", g.path)
	w.WriteHeader(http.StatusSeeOther)
}
