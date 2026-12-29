package server

import "github.com/panyam/chakra/server/internal/wire"

// encodeEvent returns the frame Watch and ListEvents send for an event. It is
// a variable so that the tests can check every event they send.
var encodeEvent = wire.EventToProto
