package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"slices"
)

// The exercise uses phone audio: 8000 samples a second, one µ-law byte each.
// OpenAI's realtime API takes it as it is, and a call fits in a repo.
const (
	bytesPerSecond = 8000
	chunkMs        = 50
	chunkBytes     = bytesPerSecond * chunkMs / 1000
	quiet          = 0xFF
	ulawFormat     = 7
)

// readWAV returns the samples of a µ-law phone recording.
func readWAV(b []byte) ([]byte, error) {
	if len(b) < 12 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, fmt.Errorf("not a WAV file")
	}
	ok := false
	for b = b[12:]; len(b) >= 8; {
		id, n := string(b[:4]), int(binary.LittleEndian.Uint32(b[4:]))
		if b = b[8:]; n > len(b) {
			return nil, fmt.Errorf("the %q part is cut short", id)
		}
		switch id {
		case "fmt ":
			if n < 16 {
				return nil, fmt.Errorf("the format part is cut short")
			}
			format, channels, rate := binary.LittleEndian.Uint16(b), binary.LittleEndian.Uint16(b[2:]), binary.LittleEndian.Uint32(b[4:])
			if format != ulawFormat || channels != 1 || rate != bytesPerSecond {
				return nil, fmt.Errorf("want mono µ-law at %d Hz, got format %d, %d channels, %d Hz", bytesPerSecond, format, channels, rate)
			}
			ok = true
		case "data":
			if !ok {
				return nil, fmt.Errorf("the audio comes before its format")
			}
			return b[:n], nil
		}
		b = b[min(n+n%2, len(b)):]
	}
	return nil, fmt.Errorf("no audio")
}

// writeWAV is readWAV backwards.
func writeWAV(samples []byte) []byte {
	var b bytes.Buffer
	put := func(vs ...any) {
		for _, v := range vs {
			_ = binary.Write(&b, binary.LittleEndian, v) // a Buffer never fails
		}
	}
	pad := len(samples) % 2
	put([]byte("RIFF"), uint32(4+8+18+8+len(samples)+pad), []byte("WAVEfmt "), uint32(18),
		uint16(ulawFormat), uint16(1), uint32(bytesPerSecond), uint32(bytesPerSecond), uint16(1), uint16(8), uint16(0),
		[]byte("data"), uint32(len(samples)), samples, make([]byte, pad))
	return b.Bytes()
}

// maxPause is the longest pause a recording keeps. It is well under
// endOfSpeech, so the agent never answers half a sentence.
const maxPause = bytesPerSecond / 2

// shortenPauses cuts every pause in phone audio to maxPause.
func shortenPauses(samples []byte) []byte {
	const step = bytesPerSecond / 50
	var out []byte
	pause := 0
	for chunk := range slices.Chunk(samples, step) {
		loud := slices.ContainsFunc(chunk, func(b byte) bool { return ^b&0x7F > 0x20 })
		if pause += len(chunk); loud {
			pause = 0
		}
		if pause <= maxPause {
			out = append(out, chunk...)
		}
	}
	return out
}

// phone turns 24 kHz PCM16, which text-to-speech returns, into phone audio.
func phone(pcm []byte) []byte {
	out := make([]byte, 0, len(pcm)/6)
	for ; len(pcm) >= 6; pcm = pcm[6:] {
		sum := 0
		for i := 0; i < 6; i += 2 {
			sum += int(int16(binary.LittleEndian.Uint16(pcm[i:])))
		}
		out = append(out, ulaw(sum/3))
	}
	return out
}

// ulaw encodes one sample, as G.711 does.
func ulaw(s int) byte {
	sign := 0
	if s < 0 {
		sign, s = 0x80, -s
	}
	s = min(s, 32635) + 132
	exp := int(math.Log2(float64(s))) - 7
	return ^byte(sign | exp<<4 | (s>>(exp+3))&0xF)
}
