package root

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

//go:embed atc-root.service
var unit []byte

//go:embed rules.json
var starterRules []byte

const (
	binPath  = "/usr/lib/atc-root/atc-root"
	linkPath = "/usr/local/bin/atc-root"
	unitPath = "/etc/systemd/system/atc-root.service"
)

// Setup is what an install is told; what it leaves out comes from Tailscale and the user who ran sudo.
type Setup struct {
	User, Listen, Origin, RPID, Rules, ATC string
	// Passkeys is another machine's passkeys.json, for the same domain: who approves there approves here too.
	Passkeys string
}

func installable() error {
	if os.Geteuid() != 0 {
		return errors.New("run it with sudo")
	}
	if runtime.GOOS != "linux" {
		return errors.New("the installer knows systemd only, so Linux only")
	}
	return nil
}

// Install puts the running binary in place as a service. It keeps the settings, rules and passkeys already there.
// sudo and PAM are not touched.
func Install(s Setup, dir, state, socket string) error {
	if err := installable(); err != nil {
		return err
	}
	conf := filepath.Join(dir, "config.json")
	if _, err := os.Stat(conf); errors.Is(err, fs.ErrNotExist) {
		c, err := s.config()
		if err != nil {
			return err
		}
		b, _ := json.MarshalIndent(c, "", "  ")
		if err := place(conf, append(b, '\n'), 0o600); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	rules := filepath.Join(dir, "rules.json")
	if _, err := os.Stat(rules); errors.Is(err, fs.ErrNotExist) || s.Rules != "" {
		b := starterRules
		if s.Rules != "" {
			if b, err = os.ReadFile(s.Rules); err != nil {
				return err
			}
		}
		if err := place(rules, b, 0o644); err != nil {
			return err
		}
	}
	if _, err := readRules(rules); err != nil {
		return err
	}
	if _, err := Load(dir, state, socket); err != nil {
		return err
	}
	if s.Passkeys != "" {
		if err := copyPasskeys(s.Passkeys, filepath.Join(dir, "passkeys.json")); err != nil {
			return err
		}
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self != binPath {
		b, err := os.ReadFile(self)
		if err != nil {
			return err
		}
		if err := place(binPath, b, 0o755); err != nil {
			return err
		}
	}
	if err := link(); err != nil {
		return err
	}
	if err := place(unitPath, unit, 0o644); err != nil {
		return err
	}
	if err := systemctl([]string{"daemon-reload"}, []string{"enable", "--now", "atc-root"}); err != nil {
		return err
	}
	// An update may itself run as an approved request, whose answer the restart would cut off.
	b, err := exec.Command("systemd-run", "--quiet", "--collect", "--on-active=3", "--timer-property=AccuracySec=100ms", "systemctl", "restart", "atc-root").CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemd-run: %w: %s", err, b)
	}
	return nil
}

func copyPasskeys(from, to string) error {
	if _, err := os.Stat(to); !errors.Is(err, fs.ErrNotExist) {
		return errors.Join(err, fmt.Errorf("%s is there already; --passkeys is for a first install", to))
	}
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	var o owner
	if err := json.Unmarshal(b, &o); err != nil || len(o.ID) == 0 || len(o.Creds) == 0 {
		return fmt.Errorf("%s holds no passkeys", from)
	}
	return place(to, b, 0o600)
}

func (s Setup) config() (c Config, err error) {
	name := s.User
	if name == "" {
		name = os.Getenv("SUDO_USER")
	}
	if name == "" {
		return c, errors.New("who may ask? --user NAME")
	}
	u, err := user.Lookup(name)
	if err != nil {
		return c, err
	}
	uid, err := strconv.ParseUint(u.Uid, 10, 32)
	if err != nil {
		return c, err
	}
	host, err := os.Hostname()
	if err != nil {
		return c, err
	}
	host, _, _ = strings.Cut(host, ".")
	c = Config{Name: host, UID: uint32(uid), Listen: s.Listen, Origin: s.Origin, RPID: s.RPID}
	if c.Origin == "" {
		b, err := exec.Command("tailscale", "status", "--json").Output()
		if err != nil {
			return c, fmt.Errorf("without --origin the page's address comes from Tailscale: %w", err)
		}
		var t struct {
			Self           struct{ DNSName string }
			MagicDNSSuffix string
			CertDomains    []string
		}
		if err := json.Unmarshal(b, &t); err != nil {
			return c, err
		}
		if len(t.CertDomains) == 0 {
			return c, errors.New("turn on HTTPS certificates for your tailnet first (Tailscale's admin console, DNS)")
		}
		c.Origin, c.Tailscale = "https://"+strings.TrimSuffix(t.Self.DNSName, ".")+":943", true
		if c.RPID == "" {
			c.RPID = t.MagicDNSSuffix
		}
	}
	if c.Listen == "" {
		c.Listen = ":943"
	}
	if s.ATC != "" {
		c.Notify.URL = strings.TrimRight(s.ATC, "/") + "/api/root"
		if b, err := os.ReadFile(filepath.Join(u.HomeDir, ".config/atc/token")); err == nil {
			c.Notify.Token = strings.TrimSpace(string(b))
		}
	}
	return c, nil
}

// Uninstall takes the service away; with purge its settings, passkeys and log too.
func Uninstall(purge bool, dir, state, socket string) error {
	if err := installable(); err != nil {
		return err
	}
	err := systemctl([]string{"disable", "--now", "atc-root"})
	if to, _ := os.Readlink(linkPath); to == binPath {
		err = errors.Join(err, os.Remove(linkPath))
	}
	for _, p := range []string{unitPath, filepath.Dir(binPath), socket} {
		err = errors.Join(err, os.RemoveAll(p))
	}
	if purge {
		err = errors.Join(err, os.RemoveAll(dir), os.RemoveAll(state))
	}
	return errors.Join(err, systemctl([]string{"daemon-reload"}))
}

func link() error {
	if to, err := os.Readlink(linkPath); err == nil && to == binPath {
		return nil
	}
	if _, err := os.Lstat(linkPath); err == nil {
		return fmt.Errorf("%s is something else; move it away first", linkPath)
	}
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
		return err
	}
	return os.Symlink(binPath, linkPath)
}

func place(path string, b []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".atc-root-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err := errors.Join(err, f.Chmod(mode), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func systemctl(calls ...[]string) error {
	for _, a := range calls {
		if b, err := exec.Command("systemctl", a...).CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl %s: %w: %s", strings.Join(a, " "), err, b)
		}
	}
	return nil
}
