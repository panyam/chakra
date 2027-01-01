package chakratest

import (
	"io"
	"strings"
	"testing"

	agent "github.com/panyam/chakra"
)

func TestStubRealtimeHearsARecordedCaller(t *testing.T) {
	quiet, talk := []byte{255, 255}, []byte{1, 2}
	for _, wordsLast := range []bool{false, true} {
		s := &StubRealtime{Heard: []string{"hi"}, Replies: []StubReply{{Text: "hello there"}}, WordsLast: wordsLast, SilentChunks: 2}
		c, err := s.Open(t.Context(), agent.RealtimeConfig{})
		if err != nil {
			t.Fatal(err)
		}
		// A short pause doesn't end the message. The second message is past
		// the script, so the server ends the session.
		for _, a := range [][]byte{quiet, quiet, quiet, talk, quiet, talk, quiet, quiet, quiet, talk, quiet, quiet} {
			c.AppendAudio(a)
		}
		var got []string
		for {
			ev, err := c.Recv()
			if err == io.EOF {
				break
			}
			got = append(got, strings.TrimSpace(string(ev.Kind)+" "+ev.Text))
			if ev.Kind == agent.RealtimeReplyAudio && len(ev.Audio) != 11*8000/15 {
				t.Errorf("%d bytes of audio", len(ev.Audio))
			}
		}
		reply := "reply-started,reply-text hello there,reply-audio,reply-done"
		want := "speech-started,speech-stopped,heard hi," + reply + ",speech-started,speech-stopped,heard"
		if wordsLast {
			want = "speech-started,speech-stopped," + reply + ",heard hi,speech-started,speech-stopped,heard"
		}
		if g := strings.Join(got, ","); g != want {
			t.Errorf("wordsLast %v:\n got %s\nwant %s", wordsLast, g, want)
		}
	}
}
