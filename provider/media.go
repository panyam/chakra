package provider

import (
	"strings"

	agent "github.com/panyam/chakra"
)

// dataURL is p as a data: URL, the form OpenAI's image_url and input_image
// take.
func dataURL(p agent.Part) string {
	mime := p.MimeType
	if mime == "" {
		mime = "application/octet-stream"
	}
	return "data:" + mime + ";base64," + p.Data
}

// audioFormat returns the input_audio format for a MIME type, wav or mp3,
// or "" when chat completions can't take it.
func audioFormat(mime string) string {
	switch strings.ToLower(mime) {
	case "audio/wav", "audio/x-wav", "audio/wave":
		return "wav"
	case "audio/mpeg", "audio/mp3":
		return "mp3"
	}
	return ""
}

// notedText returns text with a PartNote line for each dropped part.
func notedText(text string, dropped []agent.Part) string {
	for _, p := range dropped {
		why := "this connection takes no " + p.Type
		switch p.Type {
		case agent.PartImage:
			why = "this connection takes no images"
		case agent.PartAudio:
			why = "this connection takes no audio"
		}
		text = agent.WithPartNotes(text, []agent.Part{p}, why)
	}
	return text
}
