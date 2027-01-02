package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
)

// record makes the clips that are missing with OpenAI's text-to-speech. It
// needs OPENAI_API_KEY. The clips are checked in, so a run never does this.
func record(tasks []Task) error {
	for _, t := range tasks {
		for i, l := range t.Lines {
			path := clipPath(t.ID, i)
			if _, err := os.Stat(path); err == nil {
				continue
			}
			pcm, err := speak(cmp.Or(t.Voice, "coral"), l.Text)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(path, writeWAV(shortenPauses(phone(pcm))), 0o644); err != nil {
				return err
			}
			fmt.Println("recorded", path)
		}
	}
	return nil
}

func speak(voice, text string) ([]byte, error) {
	body, err := json.Marshal(map[string]string{
		"model": "gpt-4o-mini-tts", "voice": voice, "input": text, "response_format": "pcm",
		"instructions": "A customer on the phone. Speak at a normal pace. Say every sentence exactly as written, to the very end. Read digits and spelled letters one at a time.",
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, "https://api.openai.com/v1/audio/speech", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+os.Getenv("OPENAI_API_KEY"))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %.300s", resp.StatusCode, out)
	}
	return out, nil
}
