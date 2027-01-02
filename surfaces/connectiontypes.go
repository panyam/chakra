package surfaces

import (
	"errors"
	"io"
	"net/http"
	"net/url"

	sdk "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	agent "github.com/panyam/chakra"
	"github.com/panyam/chakra/host"
	"github.com/panyam/chakra/provider"
	"github.com/panyam/chakra/provider/anthropic"
)

// ConnectionTypes is how chakra's binaries build connections (#274). It
// builds "anthropic" through Anthropic's SDK (provider/anthropic), which
// asks for prompt caching on every request, and leaves every other Type to
// the host. Pass it with host.WithConnectionTypes, or call its Build where
// code would call host.DefaultProviderBuilder.
func ConnectionTypes() host.ConnectionTypes {
	return host.ConnectionTypes{"anthropic": AnthropicSDKProvider}
}

// AnthropicSDKProvider builds an "anthropic" connection on the SDK. The key
// and base URL arrive resolved. An empty key leaves the SDK to find one
// itself, from ANTHROPIC_API_KEY or an `ant auth login` profile.
// MaxTokens caps each reply, and ReasoningEffort goes out as
// output_config.effort. IdleTimeoutSec limits how long a reply may be silent.
func AnthropicSDKProvider(conn host.ConnectionConfig) (agent.Provider, error) {
	opts := []option.RequestOption{
		option.WithHTTPClient(provider.IdleTimeoutClient(nil, conn.IdleTimeout())),
		option.WithMiddleware(silenceInBody),
	}
	if conn.APIKey != "" {
		opts = append(opts, option.WithAPIKey(conn.APIKey))
	}
	if conn.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(conn.BaseURL))
	}
	client := sdk.NewClient(opts...)
	return anthropic.New(&client, anthropic.Config{Model: conn.Model, MaxTokens: conn.MaxTokens, Effort: conn.ReasoningEffort})
}

// silenceInBody reports a server that sent no headers as a reply whose body
// fails (#796). The SDK resends a request that got no response, twice, and
// waits out the limit each time. It doesn't resend once a stream has begun, and
// then the Runner's own retry is the only one.
func silenceInBody(req *http.Request, next option.MiddlewareNext) (*http.Response, error) {
	resp, err := next(req)
	if !errors.Is(err, agent.ErrReplySilent) {
		return resp, err
	}
	var uerr *url.Error
	if errors.As(err, &uerr) {
		err = uerr.Err
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(errReader{err}),
		Request:    req,
	}, nil
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }
