package server

import (
	"context"
	"net/netip"
	"net/url"
	"strings"

	"connectrpc.com/connect"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
)

// Links tells GetSessionLinks how other devices reach this server.
type Links struct {
	// Addresses returns the server's base URLs, such as
	// "http://192.168.1.5:8090", the most likely to work first. It leaves out
	// localhost, which on another device is that device. It runs on each
	// request, because a laptop changes networks. Nil means there are none.
	Addresses func() []string
	// TokenRequired says that the API needs GuardOptions.Token.
	TokenRequired bool
}

// WithLinks lets clients show links, and QR codes, that open a session on
// another device. Without it a client gets only the address that it uses
// itself.
func WithLinks(l Links) Option {
	return func(s *HostService) { s.links = l }
}

// GetSessionLinks returns the session's page at each of the server's
// addresses, then at the caller's own when that isn't one of them.
func (s *HostService) GetSessionLinks(ctx context.Context, req *connect.Request[webv1.GetSessionLinksRequest]) (*connect.Response[webv1.GetSessionLinksResponse], error) {
	id := req.Msg.GetSessionId()
	if _, err := s.appFor(ctx, id); err != nil {
		return nil, err
	}
	if id == "" {
		id = DefaultSessionID
	}
	page := s.SessionPath(id)
	if page == "" { // chat's pages show it
		page = strings.TrimSuffix(ChatPath, "/") + "/sessions/" + url.PathEscape(id)
	}
	var bases []string
	if s.links.Addresses != nil {
		bases = s.links.Addresses()
	}
	resp := &webv1.GetSessionLinksResponse{TokenRequired: s.links.TokenRequired}
	seen := map[string]bool{}
	add := func(base string, reach webv1.LinkReach) {
		if base != "" && !seen[base] {
			seen[base] = true
			resp.Links = append(resp.Links, &webv1.SessionLink{Url: base + page, Reach: reach})
		}
	}
	for _, b := range bases {
		base, host := baseURL(b)
		add(base, reachOf(host))
	}
	if base, host := baseURL(req.Msg.GetOrigin()); !onlyHere(host) {
		add(base, reachOf(host))
	}
	return connect.NewResponse(resp), nil
}

// baseURL reduces an address to its scheme and host, and returns the host
// name. Both are empty for anything that isn't an http or https URL.
func baseURL(s string) (base, host string) {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "", ""
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), strings.ToLower(u.Hostname())
}

// onlyHere reports whether host works only on the machine that uses it.
func onlyHere(host string) bool {
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && (ip.Unmap().IsLoopback() || ip.IsUnspecified())
}

// sharedNAT is the range that carriers and VPNs such as Tailscale hand out. It
// isn't reachable from the internet.
var sharedNAT = netip.MustParsePrefix("100.64.0.0/10")

func reachOf(host string) webv1.LinkReach {
	ip, err := netip.ParseAddr(host)
	if err != nil {
		if !strings.Contains(host, ".") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".localhost") {
			return webv1.LinkReach_LINK_REACH_NETWORK
		}
		return webv1.LinkReach_LINK_REACH_PUBLIC
	}
	ip = ip.Unmap()
	if ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || sharedNAT.Contains(ip) {
		return webv1.LinkReach_LINK_REACH_NETWORK
	}
	return webv1.LinkReach_LINK_REACH_PUBLIC
}
