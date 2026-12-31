package main

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strings"
)

// publicURLs is --public-url. Each one is an address that a tunnel or a proxy
// forwards to this server.
type publicURLs []string

func (p *publicURLs) String() string { return strings.Join(*p, ",") }

func (p *publicURLs) Set(v string) error {
	u, err := url.Parse(v)
	if err != nil {
		return err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return errors.New("needs an address such as https://devbox.example.com")
	}
	if strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("can't have a path, because agentweb's pages start at /")
	}
	*p = append(*p, u.Scheme+"://"+u.Host)
	return nil
}

// fromEnv reads AGENTWEB_PUBLIC_URL, a comma-separated list, when no flag was
// given.
func (p *publicURLs) fromEnv() error {
	if len(*p) > 0 {
		return nil
	}
	for v := range strings.SplitSeq(os.Getenv("AGENTWEB_PUBLIC_URL"), ",") {
		if v = strings.TrimSpace(v); v == "" {
			continue
		}
		if err := p.Set(v); err != nil {
			return fmt.Errorf("AGENTWEB_PUBLIC_URL=%q: %w", v, err)
		}
	}
	return nil
}

// iface is one of the machine's network interfaces.
type iface struct {
	name  string
	addrs []net.Addr
}

func interfaces() []iface {
	all, _ := net.Interfaces()
	var out []iface
	for _, i := range all {
		if addrs, err := i.Addrs(); err == nil && i.Flags&net.FlagUp != 0 {
			out = append(out, iface{i.Name, addrs})
		}
	}
	return out
}

// mainIP is this machine's address on the network it uses by default. A UDP
// dial picks the address and sends nothing. It is nil without a network.
func mainIP() net.IP {
	c, err := net.Dial("udp4", "192.0.2.1:9") // an address for documentation
	if err != nil {
		return nil
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).IP
}

// linkAddresses lists where another device can reach a server that listens on
// addr and port: main's address, the machine's others, then the public ones.
// It leaves out localhost and the networks that hold only this machine's
// containers.
func linkAddresses(addr string, port int, ifaces []iface, main net.IP, public []string) []string {
	var addrs []net.Addr
	for _, i := range ifaces {
		if !slices.ContainsFunc([]string{"docker", "br-", "veth", "virbr"}, func(p string) bool { return strings.HasPrefix(i.name, p) }) {
			addrs = append(addrs, i.addrs...)
		}
	}
	slices.SortStableFunc(addrs, func(a, b net.Addr) int {
		return isIP(b, main) - isIP(a, main)
	})
	var out []string
	if !isLoopback(addr) {
		for _, u := range serveURLs(addr, port, addrs) {
			if !strings.HasPrefix(u, "http://localhost:") {
				out = append(out, u)
			}
		}
	}
	return append(out, public...)
}

func isIP(a net.Addr, ip net.IP) int {
	if n, ok := a.(*net.IPNet); ok && ip != nil && n.IP.Equal(ip) {
		return 1
	}
	return 0
}
