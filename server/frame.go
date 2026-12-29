package server

import (
	"encoding/json"

	"github.com/panyam/chakra/host"
	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"github.com/panyam/chakra/server/internal/wire"
)

// eventToFrame projects a HostEvent onto its wire Frame. The frame's kind is
// the discriminator, and its payload is the event's own JSON from
// json.Marshal(HostEvent). The frame is a 1:1 projection of the A2
// wire-serializable event, never a per-kind proto schema. CONSTRAINTS.md A2
// forbids a translation layer, and the web wire projection must be a 1:1
// mapping.
//
// Every HostEvent kind survives JSON, and a host test has a sample of each
// (#5). If one ever fails to marshal, its frame gets a minimal {kind} payload,
// so one bad event never stalls the stream. The client still learns from the
// kind that the event happened.
func eventToFrame(ev host.HostEvent) *webv1.Frame {
	f := encodeEvent(ev)
	f.Payload = marshalOrMinimal(ev, ev.Kind)
	return f
}

// encodeEvent is a variable so that the tests can check every event they send.
var encodeEvent = wire.EventToProto

// marshalOrMinimal returns json.Marshal(v), or a minimal {kind, _note} document
// when v doesn't marshal. It never returns an error, so the stream and command
// responses degrade rather than fail.
func marshalOrMinimal(v any, kind host.HostEventKind) []byte {
	if b, err := json.Marshal(v); err == nil {
		return b
	}
	b, _ := json.Marshal(struct {
		Kind host.HostEventKind `json:"Kind"`
		Note string             `json:"_note"`
	}{Kind: kind, Note: "issue 994: non-serializable payload omitted"})
	return b
}
