package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zcag/atc/internal/push"
)

var cgnat = mustCIDR("100.64.0.0/10")

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

type Proxies struct {
	nets       []*net.IPNet
	containers []string
	mu         sync.Mutex
	ips        map[string]bool
	gateways   map[string]bool
	at         time.Time
}

func ParseProxies(list string) *Proxies {
	p := &Proxies{}
	for _, s := range strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ' ' }) {
		if name, ok := strings.CutPrefix(s, "docker:"); ok {
			p.containers = append(p.containers, name)
		} else if _, n, err := net.ParseCIDR(s); err == nil {
			p.nets = append(p.nets, n)
		}
	}
	return p
}

func (p *Proxies) Trusts(ip net.IP) bool {
	if p == nil {
		return false
	}
	for _, n := range p.nets {
		if n.Contains(ip) {
			return true
		}
	}
	if len(p.containers) == 0 {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ips[ip.String()] && time.Since(p.at) < time.Minute {
		return true
	}
	p.inspect()
	return p.ips[ip.String()]
}

// Hides is whether a forwarded address is the gateway of a proxy container's own network: the proxy saw the
// connection come from the bridge, so something on the way (a NAT rule, a userland port forward) replaced the
// device's address, and atc can't tell who is asking.
func (p *Proxies) Hides(ip net.IP) bool {
	if p == nil || len(p.containers) == 0 {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.inspect()
	return p.gateways[ip.String()]
}

func (p *Proxies) inspect() {
	if time.Since(p.at) < 5*time.Second {
		return
	}
	p.ips, p.gateways, p.at = map[string]bool{}, map[string]bool{}, time.Now()
	for _, c := range p.containers {
		out, _ := exec.Command("docker", "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}/{{.Gateway}} {{end}}", c).Output()
		for _, pair := range strings.Fields(string(out)) {
			addr, gw, _ := strings.Cut(pair, "/")
			p.ips[addr] = true
			if gw != "" {
				p.gateways[gw] = true
			}
		}
	}
}

type tailnet struct {
	bin   string
	mu    sync.Mutex
	self  string
	known map[string]tailnetEntry
}

type tailnetEntry struct {
	ok   bool
	name string
	at   time.Time
}

func (t *tailnet) run(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, t.bin, args...).Output()
}

func (t *tailnet) whois(ctx context.Context, ip string) (user, name string, err error) {
	out, err := t.run(ctx, "whois", "--json", ip)
	if err != nil {
		return "", "", err
	}
	var w struct {
		UserProfile struct{ ID json.Number }
		Node        struct{ Name string }
	}
	if err := json.Unmarshal(out, &w); err != nil {
		return "", "", err
	}
	name, _, _ = strings.Cut(w.Node.Name, ".")
	return w.UserProfile.ID.String(), name, nil
}

func (t *tailnet) name(ctx context.Context, ip string) string {
	t.mine(ctx, ip)
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.known[ip].name
}

func (t *tailnet) mine(ctx context.Context, ip string) bool {
	t.mu.Lock()
	if e, ok := t.known[ip]; ok && time.Since(e.at) < 5*time.Minute {
		t.mu.Unlock()
		return e.ok
	}
	self := t.self
	t.mu.Unlock()
	if self == "" {
		out, err := t.run(ctx, "status", "--json")
		if err != nil {
			log.Printf("tailnet: status: %v", err)
			return false
		}
		var st struct{ Self struct{ UserID json.Number } }
		json.Unmarshal(out, &st)
		if self = st.Self.UserID.String(); self == "" {
			return false
		}
	}
	user, name, err := t.whois(ctx, ip)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.self = self
	if err != nil {
		log.Printf("tailnet: whois %s: %v", ip, err)
		return false
	}
	ok := user == self
	if t.known == nil {
		t.known = map[string]tailnetEntry{}
	}
	t.known[ip] = tailnetEntry{ok, name, time.Now()}
	return ok
}

// hidden is the last time a request reached atc through the proxy with the proxy's own gateway as its address.
type hidden struct {
	mu       sync.Mutex
	ip       string
	at, told time.Time
}

const hiddenFor = 10 * time.Minute

func (s *Server) noteHidden(ip net.IP) {
	s.hidden.mu.Lock()
	s.hidden.ip, s.hidden.at = ip.String(), time.Now()
	tell := time.Since(s.hidden.told) > time.Hour
	if tell {
		s.hidden.told = time.Now()
	}
	s.hidden.mu.Unlock()
	if !tell {
		return
	}
	text := hiddenText(ip.String())
	log.Printf("auth: %s", text)
	if s.Push != nil {
		go s.pushAll([]push.Message{{Title: "atc", Body: text, Tag: "atc/proxy-hides", URL: "/#/settings"}}, true)
	}
}

// hiddenNow is, for Settings and atc doctor, the address and time of the last such request, while recent.
func (s *Server) hiddenNow() string {
	s.hidden.mu.Lock()
	defer s.hidden.mu.Unlock()
	if s.hidden.ip == "" || time.Since(s.hidden.at) > hiddenFor {
		return ""
	}
	return fmt.Sprintf("%s at %s", s.hidden.ip, s.hidden.at.Format("15:04"))
}

func hiddenText(ip string) string {
	return fmt.Sprintf("Your devices are asked for a token: the proxy in front of atc sees them as %s, its own network's gateway, "+
		"so atc can't tell they are on your tailnet. Something between them and the proxy rewrites their address; on Linux, "+
		"often Tailscale's subnet SNAT (sudo tailscale set --snat-subnet-routes=false). Connections opened before the fix keep "+
		"the old address until they close, so restart the app or reload the page.", ip)
}

func (s *Server) clientIP(r *http.Request) net.IP {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	if ip == nil {
		return nil
	}
	if s.TrustedProxies.Trusts(ip) {
		hops := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
		if fwd := net.ParseIP(strings.TrimSpace(hops[len(hops)-1])); fwd != nil {
			return fwd
		}
	}
	return ip
}

// namedForUs is whether a request's Host could be this server's own name. A browser sends the attacker's name when a
// page rebinds it through DNS to this machine, and trust by address would otherwise let that page in.
func (s *Server) namedForUs(r *http.Request) bool {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	if net.ParseIP(host) != nil || !strings.Contains(host, ".") || strings.HasSuffix(host, ".ts.net") {
		return true
	}
	if u, err := url.Parse(s.PublicURL); err == nil && strings.EqualFold(u.Hostname(), host) {
		return true
	}
	return slices.ContainsFunc(strings.Fields(os.Getenv("ATC_ALLOWED_HOSTS")), func(a string) bool { return strings.EqualFold(a, host) })
}

// fromAnotherSite is a browser saying another site's page sent this. An address proves the device, not which page on it
// is asking, and a cookie is SameSite=Strict for the same reason.
func fromAnotherSite(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "cross-site", "same-site":
		return true
	}
	if o := r.Header.Get("Origin"); o != "" {
		u, err := url.Parse(o)
		return err != nil || u.Host != r.Host
	}
	return false
}

func (s *Server) fromMyTailnet(r *http.Request) bool {
	if s.tailnet == nil || !s.namedForUs(r) || fromAnotherSite(r) {
		return false
	}
	ip := s.clientIP(r)
	return ip != nil && cgnat.Contains(ip) && s.tailnet.mine(r.Context(), ip.String())
}

func (s *Server) nameViewer(r *http.Request) {
	q := r.URL.Query()
	if q.Get("named") != "" {
		return
	}
	q.Set("device", s.deviceName(r, q.Get("device")))
	q.Set("named", "1")
	r.URL.RawQuery = q.Encode()
}

func (s *Server) deviceName(r *http.Request, device string) string {
	if ip := s.clientIP(r); s.tailnet != nil && ip != nil && cgnat.Contains(ip) {
		if machine := s.tailnet.name(r.Context(), ip.String()); machine != "" {
			return strings.TrimSuffix(machine+", "+device, ", ")
		}
	}
	return device
}
