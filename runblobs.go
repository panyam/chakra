package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"slices"

	"github.com/panyam/mcpkit/core"
)

// RunBlobs moves the media of one run between its messages and events and its
// blobs. Pack puts each image, audio clip and embedded file in Store and
// leaves BlobData in its place. Unpack puts the bytes back. store.WithBlobs
// and OffloadingSource use it.
//
// Every method returns a copy and leaves its argument alone. Data that isn't
// plain base64 stays inline, since unpacking it would change it. When a blob
// is missing, Unpack leaves a line of text in the item's place.
type RunBlobs struct {
	Store BlobStore
	RunID string
}

// PackResult moves the media of res into blobs. A nil res stays nil.
func (r RunBlobs) PackResult(ctx context.Context, res *core.ToolResult) (*core.ToolResult, error) {
	return swapResult(res, r.out(ctx))
}

// UnpackResult puts back what PackResult moved.
func (r RunBlobs) UnpackResult(ctx context.Context, res *core.ToolResult) (*core.ToolResult, error) {
	return swapResult(res, r.in(ctx))
}

// PackMessages moves the messages' parts into blobs.
func (r RunBlobs) PackMessages(ctx context.Context, msgs []Message) ([]Message, error) {
	return swapMessages(msgs, r.out(ctx))
}

// UnpackMessages puts back what PackMessages moved.
func (r RunBlobs) UnpackMessages(ctx context.Context, msgs []Message) ([]Message, error) {
	return swapMessages(msgs, r.in(ctx))
}

// PackEvents moves the media of the events' tool results and turn messages
// into blobs.
func (r RunBlobs) PackEvents(ctx context.Context, events []Event) ([]Event, error) {
	return swapEvents(events, r.out(ctx))
}

// UnpackEvents puts back what PackEvents moved.
func (r RunBlobs) UnpackEvents(ctx context.Context, events []Event) ([]Event, error) {
	return swapEvents(events, r.in(ctx))
}

// swap changes one media item's data. It returns the new data, or a note to
// show in the item's place.
type swap func(mime, data string) (newData, note string, err error)

// out moves base64 data into a blob of the run. Data that isn't plain base64
// is left as it is, since reading it back would change it.
func (r RunBlobs) out(ctx context.Context) swap {
	return func(_, data string) (string, string, error) {
		raw, err := base64.StdEncoding.DecodeString(data)
		if err != nil || base64.StdEncoding.EncodeToString(raw) != data {
			return data, "", nil
		}
		resp, err := r.Store.PutBlob(ctx, PutBlobRequest{RunID: r.RunID, Body: bytes.NewReader(raw)})
		if err != nil {
			return "", "", err
		}
		return BlobData(resp.Hash, resp.Size), "", nil
	}
}

// in reads a blob back as base64.
func (r RunBlobs) in(ctx context.Context) swap {
	return func(mime, data string) (string, string, error) {
		hash, _, ok := ParseBlobData(data)
		if !ok {
			return data, "", nil
		}
		resp, err := r.Store.GetBlob(ctx, GetBlobRequest{RunID: r.RunID, Hash: hash})
		if err != nil {
			return "", "", err
		}
		if !resp.Found {
			return "", fmt.Sprintf("[%s: its stored file is missing]", mime), nil
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			return "", "", err
		}
		return base64.StdEncoding.EncodeToString(raw), "", nil
	}
}

func kindOf(mime, typ string) string {
	if mime == "" {
		return typ
	}
	return mime
}

// swapMessages applies f to each part. It copies what it changes, since a
// caller goes on using the messages it saved.
func swapMessages(msgs []Message, f swap) ([]Message, error) {
	msgs = slices.Clone(msgs)
	for i, m := range msgs {
		if len(m.Parts) == 0 {
			continue
		}
		parts := make([]Part, 0, len(m.Parts))
		for _, p := range m.Parts {
			data, note, err := f(kindOf(p.MimeType, p.Type), p.Data)
			if err != nil {
				return nil, err
			}
			if note != "" {
				if msgs[i].Text != "" {
					msgs[i].Text += "\n"
				}
				msgs[i].Text += note
				continue
			}
			p.Data = data
			parts = append(parts, p)
		}
		if len(parts) == 0 {
			parts = nil
		}
		msgs[i].Parts = parts
	}
	return msgs, nil
}

func hasMedia(res *core.ToolResult) bool {
	return res != nil && slices.ContainsFunc(res.Content, func(c core.Content) bool {
		return c.Data != "" || c.Resource != nil && c.Resource.Blob != ""
	})
}

func swapResult(res *core.ToolResult, f swap) (*core.ToolResult, error) {
	if !hasMedia(res) {
		return res, nil
	}
	out := *res
	out.Content = slices.Clone(res.Content)
	for i, c := range out.Content {
		if c.Data != "" {
			data, note, err := f(kindOf(c.MimeType, c.Type), c.Data)
			if err != nil {
				return nil, err
			}
			if note != "" {
				out.Content[i] = core.Content{Type: "text", Text: note}
				continue
			}
			out.Content[i].Data = data
		}
		if c.Resource != nil && c.Resource.Blob != "" {
			r := *c.Resource
			data, note, err := f(kindOf(r.MimeType, "file"), r.Blob)
			if err != nil {
				return nil, err
			}
			r.Blob = data
			if note != "" {
				r.Text = note
			}
			out.Content[i].Resource = &r
		}
	}
	return &out, nil
}

func swapEvents(events []Event, f swap) ([]Event, error) {
	events = slices.Clone(events)
	for i, e := range events {
		res, err := swapResult(e.ToolResult, f)
		if err != nil {
			return nil, err
		}
		events[i].ToolResult = res
		if e.Result != nil && len(e.Result.Messages) > 0 {
			turn := *e.Result
			if turn.Messages, err = swapMessages(turn.Messages, f); err != nil {
				return nil, err
			}
			events[i].Result = &turn
		}
	}
	return events, nil
}
