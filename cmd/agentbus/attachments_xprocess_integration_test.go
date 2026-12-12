//go:build integration

package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/harness"
)

func xprocPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 0x11, G: 0x77, B: 0xdd, A: 0xff})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Cross-process end-to-end test: real agentbus server + separate agentbus
// runner process. Verifies image upload -> turn with attachment (both
// image-only Claude via stream-json stdin and text+image Codex via -i file) ->
// remote runner pulls blob over HTTP and materializes it outside the project
// copy -> recorded metadata in turn.started and GET /api/v0/turns/{id} ->
// attachment remains downloadable after workspace close.
func TestXProcTurnImageAttachments(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outFile := filepath.Join(t.TempDir(), "report.json")

	x := startServer(t)
	x.setAgentEnv(
		"ABTEST_FAKE_OUT="+outFile,
		"ABTEST_FAKE_READ_STDIN=1",
		"ABTEST_FAKE_READ_FLAG=-i",
	)
	x.addRunner("far", folder)
	fs := x.folders()
	if len(fs) == 0 {
		t.Fatal("runner reported no folder")
	}

	pngBytes := xprocPNG(t)

	// 1. Upload PNG image to control.
	req, err := http.NewRequest(http.MethodPost, x.base+"/api/v0/attachments?name=bug.png", bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+x.tok)
	req.Header.Set("Content-Type", "image/png")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rawAtt, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/v0/attachments = %d %s", resp.StatusCode, string(rawAtt))
	}
	var att event.Attachment
	if err := json.Unmarshal(rawAtt, &att); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(att.ID, "att_") || att.MediaType != "image/png" || att.Name != "bug.png" {
		t.Fatalf("unexpected attachment metadata: %+v", att)
	}

	// 2. Image-only Copy turn on Claude: separate runner fetches blob over HTTP
	//    and hands base64 image + ImageOnlyPrompt over stream-json stdin.
	code, st := x.startTurnX(map[string]any{
		"agent":       "claude",
		"folder_ref":  fs[0].Ref,
		"machine":     fs[0].Machine,
		"mode":        "copy",
		"attachments": []string{att.ID},
	})
	if code/100 != 2 || st.Turn == "" {
		t.Fatalf("start claude image-only turn: %d %+v", code, st)
	}
	waitFor(t, "claude image-only turn completes", func() bool {
		return turnState(t, x, st.Turn) == "completed"
	})

	repBytes, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read claude fake report: %v", err)
	}
	var claudeRep fakeReport
	if err := json.Unmarshal(repBytes, &claudeRep); err != nil {
		t.Fatal(err)
	}
	wantB64 := base64.StdEncoding.EncodeToString(pngBytes)
	if !strings.Contains(claudeRep.Stdin, wantB64) || !strings.Contains(claudeRep.Stdin, harness.ImageOnlyPrompt) {
		t.Fatalf("claude stdin missing base64 PNG or fallback prompt: %q", claudeRep.Stdin)
	}

	// Verify GET /api/v0/turns/{id} carries attachment metadata and empty prompt.
	code, turnRaw := x.get("/api/v0/turns/" + st.Turn)
	if code != http.StatusOK {
		t.Fatalf("GET turn = %d %s", code, string(turnRaw))
	}
	var one struct {
		Turn struct {
			Prompt      string             `json:"prompt"`
			Attachments []event.Attachment `json:"attachments"`
		} `json:"turn"`
	}
	if err := json.Unmarshal(turnRaw, &one); err != nil {
		t.Fatal(err)
	}
	if one.Turn.Prompt != "" {
		t.Errorf("image-only turn recorded prompt = %q, want empty", one.Turn.Prompt)
	}
	if len(one.Turn.Attachments) != 1 || one.Turn.Attachments[0].ID != att.ID {
		t.Fatalf("GET turn attachments = %+v, want [%s]", one.Turn.Attachments, att.ID)
	}

	// 3. Text+image Copy turn on Codex: separate runner materializes the image
	//    file outside the project copy and passes -i <path> to codex.
	_ = os.Remove(outFile)
	code, st2 := x.startTurnX(map[string]any{
		"agent":       "codex",
		"folder_ref":  fs[0].Ref,
		"machine":     fs[0].Machine,
		"mode":        "copy",
		"prompt":      "check layout",
		"attachments": []string{att.ID},
	})
	if code/100 != 2 || st2.Turn == "" {
		t.Fatalf("start codex image turn: %d %+v", code, st2)
	}
	waitFor(t, "codex image turn completes", func() bool {
		return turnState(t, x, st2.Turn) == "completed"
	})

	repBytes2, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatalf("read codex fake report: %v", err)
	}
	var codexRep fakeReport
	if err := json.Unmarshal(repBytes2, &codexRep); err != nil {
		t.Fatal(err)
	}
	if len(codexRep.FlagFiles) != 1 {
		t.Fatalf("codex did not receive readable -i file: args=%q flagFiles=%d", codexRep.Args, len(codexRep.FlagFiles))
	}
	for p, data := range codexRep.FlagFiles {
		if !bytes.Equal(data, pngBytes) {
			t.Fatalf("materialized file %q bytes differ from uploaded PNG", p)
		}
		if strings.HasPrefix(p, codexRep.Cwd+string(os.PathSeparator)) {
			t.Errorf("materialized attachment %q was placed inside project copy %q", p, codexRep.Cwd)
		}
		// Materialized turn folder is cleaned up after work unwinds its defers.
		waitFor(t, "materialized attachment removed after turn exit", func() bool {
			_, err := os.Stat(p)
			return os.IsNotExist(err)
		})
	}

	// 4. Close the workspace copy and confirm the recorded attachment is still
	//    downloadable from control with safe headers.
	code, sessRaw := x.get("/api/v0/sessions/" + st.Session)
	if code != http.StatusOK {
		t.Fatalf("GET session = %d %s", code, string(sessRaw))
	}
	var sv struct {
		Session struct {
			Workspace string `json:"workspace"`
		} `json:"session"`
	}
	if err := json.Unmarshal(sessRaw, &sv); err != nil {
		t.Fatal(err)
	}
	if sv.Session.Workspace != "" {
		x.post("/api/v0/workspaces/"+sv.Session.Workspace+"/close", map[string]any{})
	}

	dlReq, _ := http.NewRequest(http.MethodGet, x.base+"/api/v0/attachments/"+att.ID, nil)
	dlReq.Header.Set("Authorization", "Bearer "+x.tok)
	dlResp, err := http.DefaultClient.Do(dlReq)
	if err != nil {
		t.Fatal(err)
	}
	dlBytes, _ := io.ReadAll(dlResp.Body)
	dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v0/attachments/%s = %d", att.ID, dlResp.StatusCode)
	}
	if !bytes.Equal(dlBytes, pngBytes) {
		t.Fatalf("downloaded attachment bytes differ: got %d want %d", len(dlBytes), len(pngBytes))
	}
	if ct := dlResp.Header.Get("Content-Type"); ct != "image/png" {
		t.Errorf("Content-Type = %q, want image/png", ct)
	}
	if nosniff := dlResp.Header.Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", nosniff)
	}
	if csp := dlResp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") {
		t.Errorf("Content-Security-Policy = %q, want sandbox", csp)
	}
}
