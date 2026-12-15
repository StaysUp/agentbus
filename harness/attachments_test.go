package harness

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestHarnessAttachmentsDelivery(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "01-shot.png")
	imgBytes := []byte("fake-png-bytes")
	if err := os.WriteFile(imgPath, imgBytes, 0o400); err != nil {
		t.Fatal(err)
	}
	att := Attachment{Path: imgPath, MediaType: "image/png", Name: "shot.png"}

	t.Run("claude uses stream-json and base64 stdin only with attachments", func(t *testing.T) {
		h, _ := Get("claude")
		if !h.Info().Images {
			t.Fatal("claude Info.Images = false, want true")
		}
		// Text-only keeps --output-format json and nil stdin.
		textArgs := h.Args(Turn{Prompt: "hello"})
		if !slices.Contains(textArgs, "json") || slices.Contains(textArgs, "stream-json") {
			t.Fatalf("text-only args = %q", textArgs)
		}
		if _, ok, err := StdinPrompt(h, Turn{Prompt: "hello"}); err != nil || ok {
			t.Fatalf("text-only StdinPrompt = %v, %v; want false, nil", ok, err)
		}

		// With attachment: stream-json args, no trailing -- prompt, base64 image on stdin.
		turn := Turn{Prompt: "describe", Attachments: []Attachment{att}}
		args := h.Args(turn)
		if !slices.Contains(args, "--input-format") || !slices.Contains(args, "stream-json") || !slices.Contains(args, "--verbose") {
			t.Fatalf("attachment args missing stream-json flags: %q", args)
		}
		if slices.Contains(args, "--") || slices.Contains(args, "describe") {
			t.Fatalf("attachment args should omit -- prompt: %q", args)
		}
		in, ok, err := StdinPrompt(h, turn)
		if err != nil || !ok {
			t.Fatalf("StdinPrompt = %v, %v; want ok", ok, err)
		}
		var msg struct {
			Type    string `json:"type"`
			Message struct {
				Role    string `json:"role"`
				Content []struct {
					Type   string `json:"type"`
					Text   string `json:"text"`
					Source struct {
						Type      string `json:"type"`
						MediaType string `json:"media_type"`
						Data      string `json:"data"`
					} `json:"source"`
				} `json:"content"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(in)), &msg); err != nil {
			t.Fatalf("unmarshal stdin json: %v (%q)", err, in)
		}
		if msg.Type != "user" || msg.Message.Role != "user" || len(msg.Message.Content) != 2 {
			t.Fatalf("unexpected stdin payload: %+v", msg)
		}
		if msg.Message.Content[0].Type != "image" || msg.Message.Content[0].Source.MediaType != "image/png" ||
			msg.Message.Content[0].Source.Data != base64.StdEncoding.EncodeToString(imgBytes) {
			t.Fatalf("unexpected image block: %+v", msg.Message.Content[0])
		}
		if msg.Message.Content[1].Type != "text" || msg.Message.Content[1].Text != "describe" {
			t.Fatalf("unexpected text block: %+v", msg.Message.Content[1])
		}
		// CombineSettings still merges --settings when --input-format is present.
		combined := CombineSettings(h, append([]string{"--settings", `{"env":{"A":"1"}}`}, h.Args(Turn{InWall: true, Attachments: []Attachment{att}})...))
		if slices.Contains(combined, `{"sandbox":{"enabled":false}}`) {
			t.Fatalf("CombineSettings did not merge --settings with stream-json args: %q", combined)
		}
	})

	t.Run("codex passes -i before -- on new and resumed turns", func(t *testing.T) {
		h, _ := Get("codex")
		if !h.Info().Images {
			t.Fatal("codex Info.Images = false, want true")
		}
		for _, resume := range []string{"", "tid-1"} {
			args := h.Args(Turn{Prompt: "check", ResumeID: resume, Attachments: []Attachment{att}})
			sep := slices.Index(args, "--")
			imgIdx := slices.Index(args, "-i")
			if imgIdx < 0 || imgIdx+1 >= len(args) || args[imgIdx+1] != imgPath || imgIdx >= sep {
				t.Fatalf("codex (resume=%q) args = %q, want -i %q before --", resume, args, imgPath)
			}
		}
	})

	t.Run("opencode passes -f and enables image modality in TurnEnv", func(t *testing.T) {
		h, _ := Get("opencode")
		if !h.Info().Images {
			t.Fatal("opencode Info.Images = false, want true")
		}
		args := h.Args(Turn{Prompt: "look", Attachments: []Attachment{att}})
		idx := slices.Index(args, "-f")
		if idx < 0 || idx+1 >= len(args) || args[idx+1] != imgPath {
			t.Fatalf("opencode args = %q, want -f %q", args, imgPath)
		}
		wireEnv, _ := h.WireOpenRouter(OpenRouterWire{Base: "http://127.0.0.1:8787/openrouter", KeyEnv: "OR_KEY", Model: "m/vision"})
		turnEnv := TurnEnv(h, Turn{Prompt: "look", Attachments: []Attachment{att}}, wireEnv)
		raw := envValue(turnEnv, opencodeConfigEnv)
		if !strings.Contains(raw, `"attachment":true`) || !strings.Contains(raw, `"image"`) {
			t.Fatalf("opencode TurnEnv missing image capability: %s", raw)
		}
		// Text-only keeps TurnEnv without attachment/modalities bloat.
		textEnv := TurnEnv(h, Turn{Prompt: "look"}, wireEnv)
		if strings.Contains(envValue(textEnv, opencodeConfigEnv), `"attachment":true`) {
			t.Fatalf("text-only opencode TurnEnv should not set attachment: %s", envValue(textEnv, opencodeConfigEnv))
		}
	})

	t.Run("agy adds --add-dir, read_file permission, and prompt note", func(t *testing.T) {
		h, _ := Get("agy")
		if !h.Info().Images {
			t.Fatal("agy Info.Images = false, want true")
		}
		args := h.Args(Turn{Prompt: "inspect", Attachments: []Attachment{att}})
		addIdx := slices.Index(args, "--add-dir")
		if addIdx < 0 || addIdx+1 >= len(args) || args[addIdx+1] != dir {
			t.Fatalf("agy args missing --add-dir %q: %q", dir, args)
		}
		settingsIdx := slices.Index(args, "--settings")
		if settingsIdx < 0 || !strings.Contains(args[settingsIdx+1], "read_file("+dir+")") {
			t.Fatalf("agy settings missing read_file(%s): %q", dir, args)
		}
		last := args[len(args)-1]
		if !strings.HasPrefix(last, "--print=inspect\n\nAttached image(s)") || !strings.Contains(last, imgPath) {
			t.Fatalf("agy --print arg = %q", last)
		}
	})

	t.Run("shell refuses attachments", func(t *testing.T) {
		h, _ := Get("shell")
		if h.Info().Images {
			t.Fatal("shell Info.Images = true, want false")
		}
		if why := h.Refuse(Turn{Prompt: "ls", Attachments: []Attachment{att}}); why == "" {
			t.Fatal("shell.Refuse returned empty string for attachment")
		}
	})
}
