package agent

import (
	"slices"
	"strings"
	"time"
	"unicode"
)

// heardText is the part of text that was heard after the first heard of
// length. It ends at the end of a word.
//
// No server says when each word is spoken, so this is an estimate from each
// letter's share of the time. Digits and punctuation take longer to say: "21"
// is two words, and a comma is a pause. Six letters each fits best. On a real
// call the cut was within one word of Whisper's timings in 9 of 10 places.
func heardText(text string, heard, length time.Duration) string {
	if heard >= length {
		return text
	}
	total := 0
	for _, r := range text {
		total += spokenLetters(r)
	}
	limit := float64(total) * float64(heard) / float64(length)
	runes, said, end := []rune(text), 0, 0
	for i, r := range runes {
		if said += spokenLetters(r); float64(said) > limit {
			break
		}
		if i+1 == len(runes) || unicode.IsSpace(runes[i+1]) || spacelessScript(r) {
			end = i + 1
		}
	}
	return strings.TrimRightFunc(string(runes[:end]), unicode.IsSpace)
}

func spokenLetters(r rune) int {
	if unicode.IsDigit(r) || unicode.IsPunct(r) {
		return 6
	}
	return 1
}

// spacelessScript is true for scripts that put no spaces between words.
func spacelessScript(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Thai, unicode.Lao, unicode.Khmer, unicode.Myanmar)
}

// spokenReply is a reply until we know how much of it was heard.
type spokenReply struct {
	id string
	// msg is its message in the record, once the reply is complete.
	msg   *Message
	items []*spokenItem
	// cut means somebody cut it off. What comes after that isn't heard.
	cut bool
}

// spokenItem is one message of a reply. Most replies have one.
type spokenItem struct {
	id   string
	text strings.Builder
	// audio means the model sent sound for it, and played that the Speaker
	// got some. told means the model knows how much was heard.
	audio, played, told bool
}

func (p *spokenReply) item(id string) *spokenItem {
	if i := slices.IndexFunc(p.items, func(it *spokenItem) bool { return it.id == id }); i >= 0 {
		return p.items[i]
	}
	it := &spokenItem{id: id}
	p.items = append(p.items, it)
	return it
}

// audible is true once the Speaker got some of the reply.
func (p *spokenReply) audible() bool {
	return slices.ContainsFunc(p.items, func(it *spokenItem) bool { return it.played })
}

func (p *spokenReply) text() string {
	var b strings.Builder
	for _, it := range p.items {
		b.WriteString(it.text.String())
	}
	return b.String()
}

// settleSpeech decides what was heard of each reply since the last time.
// stopped is what the Speaker dropped. A cut reply keeps the words up to the
// cut, in the record and in the model's own memory of the call.
func (s *realtimeSession) settleSpeech(stopped []Interruption) {
	for _, p := range s.unsettled {
		for _, it := range p.items {
			at := slices.IndexFunc(stopped, func(c Interruption) bool { return c.ItemID == it.id })
			if !p.cut && at < 0 && it.played {
				continue
			}
			var heard, length time.Duration
			if !p.cut && at >= 0 {
				heard, length = stopped[at].Heard, stopped[at].Length
			}
			p.cut = true
			kept := ""
			if length > 0 {
				kept = heardText(it.text.String(), heard, length)
			}
			it.text.Reset()
			it.text.WriteString(kept)
			s.tell(it, heard)
		}
		if p.msg == nil {
			// The rest of it is never heard.
			p.cut = true
		} else if p.cut {
			s.keepHeard(p)
		}
	}
	s.unsettled = nil
}

// tell lets the model know how much of an item was heard.
func (s *realtimeSession) tell(it *spokenItem, heard time.Duration) {
	if it.audio && !it.told {
		it.told = true
		s.sent(s.conn.Truncate(it.id, heard))
	}
}

// keepHeard rewrites the message of a cut reply. Without a word heard or a
// tool call, there is nothing to keep.
func (s *realtimeSession) keepHeard(p *spokenReply) {
	p.msg.Text, p.msg.Interrupted = strings.TrimSpace(p.text()), true
	if p.msg.Text != "" || len(p.msg.ToolCalls) > 0 {
		return
	}
	drop := func(m *Message) bool { return m == p.msg }
	s.messages = slices.DeleteFunc(s.messages, drop)
	s.turn.messages = slices.DeleteFunc(s.turn.messages, drop)
}
