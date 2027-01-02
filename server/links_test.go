package server

import (
	"context"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/store"
)

func TestGetSessionLinks(t *testing.T) {
	lan := []string{"http://192.168.1.5:8090", "http://100.64.0.9:8090/", "https://devbox.example.com"}
	const page = "/chat/sessions/default"
	for _, c := range []struct {
		name, origin string
		have         []string
		want         []string // "N " is the network and "P " is public
	}{
		{"every address, in order", "http://localhost:8090", lan,
			[]string{"N http://192.168.1.5:8090", "N http://100.64.0.9:8090", "P https://devbox.example.com"}},
		{"the caller's own is not repeated", "https://DEVBOX.example.com/", lan,
			[]string{"N http://192.168.1.5:8090", "N http://100.64.0.9:8090", "P https://devbox.example.com"}},
		{"a name only the caller knows", "http://mymac.local:8090", lan[:1],
			[]string{"N http://192.168.1.5:8090", "N http://mymac.local:8090"}},
		{"a public address", "http://8.8.4.4:8090", nil, []string{"P http://8.8.4.4:8090"}},
		{"IPv6", "http://[fd00::7]:8090", nil, []string{"N http://[fd00::7]:8090"}},
		{"only this machine", "http://127.0.0.1:8090", nil, nil},
		{"only this machine, IPv6", "http://[::1]:8090", nil, nil},
		{"not a web address", "javascript:alert(1)", []string{"ftp://x"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			client := sourceServer(t, store.NewInMemoryRunStore(), WithLinks(Links{Addresses: func() []string { return c.have }}))
			made, err := client.CreateSession(context.Background(), connect.NewRequest(&webv1.CreateSessionRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			id := made.Msg.GetSessionId()
			resp, err := client.GetSessionLinks(context.Background(), connect.NewRequest(&webv1.GetSessionLinksRequest{SessionId: id, Origin: c.origin}))
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, l := range resp.Msg.GetLinks() {
				reach := map[webv1.LinkReach]string{webv1.LinkReach_LINK_REACH_NETWORK: "N ", webv1.LinkReach_LINK_REACH_PUBLIC: "P "}[l.GetReach()]
				base, ok := strings.CutSuffix(l.GetUrl(), strings.Replace(page, "default", id, 1))
				if !ok {
					t.Errorf("%s isn't the session's page", l.GetUrl())
				}
				got = append(got, reach+base)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("links = %q, want %q", got, c.want)
			}
		})
	}
}

// Chat's pages show the sessions of a product that has none.
func TestGetSessionLinksOfAProductWithoutPages(t *testing.T) {
	var built [][]string
	p := sourced(store.NewInMemoryRunStore(), &built)
	p.Path = ""
	client := sourceServer(t, store.NewInMemoryRunStore(), WithProduct(p),
		WithLinks(Links{Addresses: func() []string { return []string{"http://10.0.0.2:1"} }}))
	made, err := client.CreateSession(context.Background(), connect.NewRequest(&webv1.CreateSessionRequest{Product: p.Name}))
	if err != nil {
		t.Fatal(err)
	}
	id := made.Msg.GetSessionId()
	resp, err := client.GetSessionLinks(context.Background(), connect.NewRequest(&webv1.GetSessionLinksRequest{SessionId: id}))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := resp.Msg.GetLinks()[0].GetUrl(), "http://10.0.0.2:1/chat/sessions/"+id; got != want {
		t.Errorf("link = %s, want %s", got, want)
	}
}

func TestGetSessionLinksOpensTheProductsPage(t *testing.T) {
	var built [][]string
	client := sourceServer(t, store.NewInMemoryRunStore(), WithProduct(sourced(store.NewInMemoryRunStore(), &built)),
		WithLinks(Links{Addresses: func() []string { return []string{"http://10.0.0.2:1"} }, TokenRequired: true}))
	ctx := context.Background()
	products, err := client.ListProducts(ctx, connect.NewRequest(&webv1.ListProductsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	p := products.Msg.GetProducts()[1]
	made, err := client.CreateSession(ctx, connect.NewRequest(&webv1.CreateSessionRequest{Product: p.GetName()}))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.GetSessionLinks(ctx, connect.NewRequest(&webv1.GetSessionLinksRequest{SessionId: made.Msg.GetSessionId()}))
	if err != nil {
		t.Fatal(err)
	}
	list, err := client.ListSessions(ctx, connect.NewRequest(&webv1.ListSessionsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	want := "http://10.0.0.2:1" + list.Msg.GetSessions()[0].GetPath()
	if l := resp.Msg.GetLinks(); len(l) != 1 || l[0].GetUrl() != want || !resp.Msg.GetTokenRequired() {
		t.Errorf("links = %v, want %s and a token", resp.Msg, want)
	}

	_, err = client.GetSessionLinks(ctx, connect.NewRequest(&webv1.GetSessionLinksRequest{SessionId: "nope"}))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("an unknown session: %v, want NotFound", err)
	}
}
