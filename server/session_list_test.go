package server

import (
	"testing"

	webv1 "github.com/panyam/chakra/server/gen/go/chakra/web/v1"
	"google.golang.org/protobuf/proto"
)

// ListSessions was ListRuns until v0.10.1. ListRunsResponse still has the
// old reply's fields, so it stands for a client from then.
func TestAnOldListSessionsClientReadsAnEmptyReply(t *testing.T) {
	b, err := proto.Marshal(&webv1.ListSessionsResponse{Sessions: []*webv1.Session{{SessionId: "a", Title: "Trip"}}})
	if err != nil {
		t.Fatal(err)
	}
	var old webv1.ListRunsResponse
	if err := proto.Unmarshal(b, &old); err != nil {
		t.Fatal(err)
	}
	if len(old.GetRuns()) != 0 || old.GetHasMore() || old.GetActiveRunId() != "" {
		t.Errorf("an old client reads %v, want nothing", &old)
	}
}
