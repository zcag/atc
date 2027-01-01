package root

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

// Load reads the service's settings from dir/config.json.
func Load(dir, state, socket string) (c Config, err error) {
	b, err := readOwn(filepath.Join(dir, "config.json"))
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, err
	}
	c.Dir, c.State, c.Socket = dir, state, socket
	if c.Name == "" || c.UID == 0 || c.Listen == "" || c.Origin == "" || c.RPID == "" {
		return c, errors.New("config.json needs name, uid (not root's), listen, origin and rpid")
	}
	if c.Tailscale {
		c.Cert, c.Key = filepath.Join(state, "run", "cert.pem"), filepath.Join(state, "run", "key.pem")
	}
	return c, nil
}

func Serve(c Config) error {
	s, err := New(c)
	if err != nil {
		return err
	}
	l, err := s.ListenLocal()
	if err != nil {
		return err
	}
	go s.Tick(5 * time.Second)
	go func() {
		for {
			log.Printf("the approval page: %v", s.serveWeb())
			time.Sleep(10 * time.Second)
		}
	}()
	log.Printf("atc-root on %s for uid %d, page at %s", c.Name, c.UID, c.Origin)
	return s.ServeLocal(l)
}

func (s *Service) serveWeb() error {
	srv := &http.Server{Addr: s.c.Listen, Handler: s.Web(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
	if s.c.Cert == "" {
		if u, err := url.Parse(s.c.Origin); err != nil || u.Scheme != "http" || u.Hostname() != "localhost" {
			return errors.New("an https origin needs cert and key, or tailscale")
		}
		return srv.ListenAndServe()
	}
	k := &keeper{c: s.c}
	if _, err := k.get(nil); err != nil {
		return err
	}
	srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: k.get}
	return srv.ListenAndServeTLS("", "")
}

// keeper reads the certificate again once an hour, asking Tailscale to renew it first.
type keeper struct {
	c    Config
	mu   sync.Mutex
	cert *tls.Certificate
	at   time.Time
}

func (k *keeper) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.cert != nil && time.Since(k.at) < time.Hour {
		return k.cert, nil
	}
	err := k.load()
	if err != nil {
		if k.cert == nil {
			return nil, err
		}
		log.Printf("certificate: %v; keeping the one in use", err)
	}
	k.at = time.Now()
	return k.cert, nil
}

func (k *keeper) load() error {
	if k.c.Tailscale {
		u, err := url.Parse(k.c.Origin)
		if err != nil {
			return err
		}
		prog, err := k.c.lookup("tailscale")
		if err != nil {
			return err
		}
		if b, err := exec.Command(prog, "cert", "--cert-file", k.c.Cert, "--key-file", k.c.Key, u.Hostname()).CombinedOutput(); err != nil {
			return fmt.Errorf("tailscale cert: %w: %s", err, b)
		}
		os.Chmod(k.c.Key, 0o600)
	}
	c, err := tls.LoadX509KeyPair(k.c.Cert, k.c.Key)
	if err != nil {
		return err
	}
	k.cert = &c
	return nil
}
