package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/staysup/agentbus/blobs"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
	"github.com/staysup/agentbus/store"
)

func testPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 0x22, G: 0x88, B: 0xee, A: 0xff})
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if err := enc.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func testJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 0xdd, G: 0x44, B: 0x11, A: 0xff})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func testGIF(t *testing.T) []byte {
	t.Helper()
	img := image.NewPaletted(image.Rect(0, 0, 2, 2), color.Palette{color.Black, color.White})
	var buf bytes.Buffer
	if err := gif.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// minimal valid lossless WebP header + 1x1 VP8L payload.
var testWebP = []byte{
	'R', 'I', 'F', 'F', 0x1a, 0x00, 0x00, 0x00,
	'W', 'E', 'B', 'P',
	'V', 'P', '8', 'L', 0x0e, 0x00, 0x00, 0x00,
	0x2f, 0x00, 0x00, 0x00, 0x00, 0x07, 0x10, 0x11, 0x11, 0x88, 0x88, 0xfe, 0x07, 0x00,
}

func attachmentEnv(t *testing.T, grants map[string]run.Grant) (*env, *blobs.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	bs, err := blobs.Open(filepath.Join(t.TempDir(), "blobs"))
	if err != nil {
		st.Close()
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(nil)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	cfg := Config{Store: st, Blobs: bs, Keys: keysOf(token), Port: port, BaseURL: "http://127.0.0.1:" + port}
	if grants != nil {
		cfg.RunnerTokens = fakeTurns(st, grants)
	}
	a, err := New(cfg)
	if err != nil {
		st.Close()
		t.Fatal(err)
	}
	srv.Config.Handler = a
	srv.Start()
	t.Cleanup(func() { srv.Close(); st.Close() })
	return &env{srv: srv, api: a, store: st, port: port}, bs
}

func TestAttachmentsUploadAndDownload(t *testing.T) {
	e, bs := attachmentEnv(t, nil)

	cases := []struct {
		label     string
		body      []byte
		sendCT    string
		queryName string
		wantType  string
		wantName  string
	}{
		{"png", testPNG(t), "application/octet-stream", "../dir/screen shot.png", "image/png", "screen shot.png"},
		{"jpeg", testJPEG(t), "text/plain", `photo"bad.jpg`, "image/jpeg", "photobad.jpg"},
		{"gif", testGIF(t), "image/gif", "", "image/gif", "image.gif"},
		{"webp", testWebP, "image/webp", ".../\u202eclip.webp", "image/webp", "clip.webp"},
	}

	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			url := e.srv.URL + "/api/v0/attachments"
			if tc.queryName != "" {
				req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(tc.body))
				q := req.URL.Query()
				q.Set("name", tc.queryName)
				req.URL.RawQuery = q.Encode()
				req.Header.Set("Authorization", "Bearer "+token)
				req.Header.Set("Content-Type", tc.sendCT)
				resp, raw := do(t, req)
				if resp.StatusCode != http.StatusCreated {
					t.Fatalf("upload status = %d %s", resp.StatusCode, raw)
				}
				verifyAttachment(t, e, raw, tc.body, tc.wantType, tc.wantName)
				return
			}
			req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", tc.sendCT)
			resp, raw := do(t, req)
			if resp.StatusCode != http.StatusCreated {
				t.Fatalf("upload status = %d %s", resp.StatusCode, raw)
			}
			verifyAttachment(t, e, raw, tc.body, tc.wantType, tc.wantName)
		})
	}

	// Non-attachment blobs already in blobs.Store must never be downloadable via
	// GET /api/v0/attachments/{id}.
	secretHash, err := bs.PutBytes([]byte("workspace secret file"))
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/api/v0/attachments/"+secretHash, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if resp, _ := do(t, req); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET non-attachment blob hash = %d, want 404", resp.StatusCode)
	}
}

func verifyAttachment(t *testing.T, e *env, raw string, wantBody []byte, wantType, wantName string) {
	t.Helper()
	var att event.Attachment
	if err := json.Unmarshal([]byte(raw), &att); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !strings.HasPrefix(att.ID, "att_") {
		t.Errorf("id = %q, want att_ prefix", att.ID)
	}
	if att.MediaType != wantType {
		t.Errorf("media_type = %q, want %q", att.MediaType, wantType)
	}
	if att.Name != wantName {
		t.Errorf("name = %q, want %q", att.Name, wantName)
	}
	if att.Size != int64(len(wantBody)) {
		t.Errorf("size = %d, want %d", att.Size, len(wantBody))
	}
	if !blobs.Valid(att.SHA256) {
		t.Errorf("sha256 = %q, not valid blob hash", att.SHA256)
	}

	req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/api/v0/attachments/"+att.ID, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET attachment status = %d %s", resp.StatusCode, string(got))
	}
	if !bytes.Equal(got, wantBody) {
		t.Fatalf("downloaded bytes differ: got %d bytes, want %d", len(got), len(wantBody))
	}
	if ct := resp.Header.Get("Content-Type"); ct != wantType {
		t.Errorf("Content-Type = %q, want %q", ct, wantType)
	}
	if nosniff := resp.Header.Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", nosniff)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "sandbox") {
		t.Errorf("Content-Security-Policy = %q, want sandbox", csp)
	}
}

func TestAttachmentsRejectBadTypesAndOversize(t *testing.T) {
	e, _ := attachmentEnv(t, nil)

	// Empty body -> 400.
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/v0/attachments", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if resp, _ := do(t, req); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("empty upload status = %d, want 400", resp.StatusCode)
	}

	// Spoofed SVG / HTML / truncated WebP with Content-Type: image/png -> 415.
	for _, payload := range []string{
		`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`,
		`<html><body>hi</body></html>`,
		"plain text",
		"\x89PNG\r\n\x1a\nnot-a-valid-png",
		"RIFF\x08\x00\x00\x00WEBPVP8X",
		"RIFF\x16\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00",
		"RIFF\x16\x00\x00\x00WEBPVP8 \x0a\x00\x00\x00\x00\x00\x00\x00\x00\x00\x01\x00\x01\x00",
		"RIFF\x11\x00\x00\x00WEBPVP8L\x05\x00\x00\x00\x00\x00\x00\x00\x00",
		// 1x1 VP8X canvas wrapping an inconsistent 8001x1 VP8L bitstream.
		"RIFF\x2c\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00VP8L\x0e\x00\x00\x00\x2f\x40\x1f\x00\x00\x07\x10\x11\x11\x88\x88\xfe\x07\x00",
		// 1x1 animated VP8X canvas wrapping a 2x1 ANMF frame out of canvas bounds.
		"RIFF\x3c\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x02\x00\x00\x00\x00\x00\x00\x00\x00\x00ANMF\x1e\x00\x00\x00\x00\x00\x00\x00\x00\x00\x01\x00\x00\x00\x00\x00\x01\x00\x00\x00VP8L\x06\x00\x00\x00\x2f\x01\x00\x00\x00\x00",
	} {
		req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/v0/attachments", strings.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "image/png")
		if resp, out := do(t, req); resp.StatusCode != http.StatusUnsupportedMediaType {
			t.Errorf("payload %q status = %d (%s), want 415", payload[:min(12, len(payload))], resp.StatusCode, out)
		}
	}

	// Valid VP8 (lossy), VP8X+VP8L (extended), and VP8X+ANMF (animated) WebP inputs succeed.
	validWebPs := map[string][]byte{
		"vp8-lossy": {
			'R', 'I', 'F', 'F', 0x16, 0x00, 0x00, 0x00,
			'W', 'E', 'B', 'P',
			'V', 'P', '8', ' ', 0x0a, 0x00, 0x00, 0x00,
			0x10, 0x00, 0x00, 0x9d, 0x01, 0x2a, 0x01, 0x00, 0x01, 0x00,
		},
		"vp8x-vp8l": {
			'R', 'I', 'F', 'F', 0x2c, 0x00, 0x00, 0x00,
			'W', 'E', 'B', 'P',
			'V', 'P', '8', 'X', 0x0a, 0x00, 0x00, 0x00,
			0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
			'V', 'P', '8', 'L', 0x0e, 0x00, 0x00, 0x00,
			0x2f, 0x00, 0x00, 0x00, 0x00, 0x07, 0x10, 0x11, 0x11, 0x88, 0x88, 0xfe, 0x07, 0x00,
		},
		"vp8x-animated": {
			'R', 'I', 'F', 'F', 0x3c, 0x00, 0x00, 0x00,
			'W', 'E', 'B', 'P',
			'V', 'P', '8', 'X', 0x0a, 0x00, 0x00, 0x00,
			0x02, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
			'A', 'N', 'M', 'F', 0x1e, 0x00, 0x00, 0x00,
			0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00,
			'V', 'P', '8', 'L', 0x06, 0x00, 0x00, 0x00,
			0x2f, 0x00, 0x00, 0x00, 0x00, 0x00,
		},
	}
	for name, body := range validWebPs {
		req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/v0/attachments?name="+name+".webp", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		if resp, out := do(t, req); resp.StatusCode != http.StatusCreated {
			t.Errorf("valid webp %s status = %d (%s), want 201", name, resp.StatusCode, out)
		}
	}

	// Image exceeding 8000x8000 pixels -> 400 (consistent 8001x1 VP8X+VP8L).
	tooWideWebP := []byte{
		'R', 'I', 'F', 'F', 0x2c, 0x00, 0x00, 0x00,
		'W', 'E', 'B', 'P',
		'V', 'P', '8', 'X', 0x0a, 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00, 0x40, 0x1f, 0x00, 0x00, 0x00, 0x00, // width-1 = 0x1f40 = 8000 -> width = 8001
		'V', 'P', '8', 'L', 0x0e, 0x00, 0x00, 0x00,
		0x2f, 0x40, 0x1f, 0x00, 0x00, 0x07, 0x10, 0x11, 0x11, 0x88, 0x88, 0xfe, 0x07, 0x00,
	}
	req, _ = http.NewRequest(http.MethodPost, e.srv.URL+"/api/v0/attachments?name=wide.webp", bytes.NewReader(tooWideWebP))
	req.Header.Set("Authorization", "Bearer "+token)
	if resp, out := do(t, req); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("oversize dimension webp status = %d (%s), want 400", resp.StatusCode, out)
	}

	// Oversize (> 5 MiB) -> 413.
	big := make([]byte, MaxAttachmentBytes+1)
	copy(big, testPNG(t))
	req, _ = http.NewRequest(http.MethodPost, e.srv.URL+"/api/v0/attachments", bytes.NewReader(big))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "image/png")
	if resp, out := do(t, req); resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("oversize upload status = %d (%s), want 413", resp.StatusCode, out)
	}

	// Service without Blobs (e.g. a runner's own API) -> 404.
	noBlobs := newEnv(t)
	req, _ = http.NewRequest(http.MethodPost, noBlobs.srv.URL+"/api/v0/attachments", bytes.NewReader(testPNG(t)))
	req.Header.Set("Authorization", "Bearer "+token)
	if resp, _ := do(t, req); resp.StatusCode != http.StatusNotFound {
		t.Errorf("upload without Blobs status = %d, want 404", resp.StatusCode)
	}
}

func TestAttachmentsTurnTokenAuthority(t *testing.T) {
	grants := map[string]run.Grant{
		"abr_s1": {Session: "s1", Turn: "t1", Root: "s1"},
		"abr_s2": {Session: "s2", Turn: "t2", Root: "s2"},
	}
	e, _ := attachmentEnv(t, grants)
	pngBytes := testPNG(t)

	// Owner uploads an image and binds it to s1 only.
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/v0/attachments?name=a.png", bytes.NewReader(pngBytes))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, raw := do(t, req)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("owner upload = %d %s", resp.StatusCode, raw)
	}
	var att event.Attachment
	if err := json.Unmarshal([]byte(raw), &att); err != nil {
		t.Fatal(err)
	}
	if err := e.store.BindAttachments([]string{att.ID}, "s1"); err != nil {
		t.Fatal(err)
	}

	// s1 turn token can read it; s2 turn token gets 404.
	if code, _ := callAs(t, e, "abr_s1", http.MethodGet, "/api/v0/attachments/"+att.ID, ""); code != http.StatusOK {
		t.Errorf("s1 GET attachment = %d, want 200", code)
	}
	if code, _ := callAs(t, e, "abr_s2", http.MethodGet, "/api/v0/attachments/"+att.ID, ""); code != http.StatusNotFound {
		t.Errorf("s2 GET attachment = %d, want 404", code)
	}

	// s2 turn token uploads its own image: s2 can read it, s1 gets 404, owner can read it.
	req, _ = http.NewRequest(http.MethodPost, e.srv.URL+"/api/v0/attachments?name=b.png", bytes.NewReader(pngBytes))
	req.Header.Set("Authorization", "Bearer abr_s2")
	resp, raw = do(t, req)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("s2 upload = %d %s", resp.StatusCode, raw)
	}
	var att2 event.Attachment
	if err := json.Unmarshal([]byte(raw), &att2); err != nil {
		t.Fatal(err)
	}
	if code, _ := callAs(t, e, "abr_s2", http.MethodGet, "/api/v0/attachments/"+att2.ID, ""); code != http.StatusOK {
		t.Errorf("s2 GET own attachment = %d, want 200", code)
	}
	if code, _ := callAs(t, e, "abr_s1", http.MethodGet, "/api/v0/attachments/"+att2.ID, ""); code != http.StatusNotFound {
		t.Errorf("s1 GET s2 attachment = %d, want 404", code)
	}
	if code, _ := callAs(t, e, token, http.MethodGet, "/api/v0/attachments/"+att2.ID, ""); code != http.StatusOK {
		t.Errorf("owner GET s2 attachment = %d, want 200", code)
	}
}

func TestCallAPIImageAttachmentReturnsImageContent(t *testing.T) {
	grants := map[string]run.Grant{
		"abr_s1": {Session: "s1", Turn: "t1", Root: "s1"},
		"abr_s2": {Session: "s2", Turn: "t2", Root: "s2"},
	}
	e, _ := attachmentEnv(t, grants)

	// Build a valid PNG larger than maxCallReply (64 KiB) so truncation would
	// trigger if binary responses went through callReplyCut.
	img := image.NewRGBA(image.Rect(0, 0, 256, 256))
	for y := 0; y < 256; y++ {
		for x := 0; x < 256; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8((x*37 + y*17) & 0xff),
				G: uint8((x*13 ^ y*53) & 0xff),
				B: uint8((x*29 + y*41) & 0xff),
				A: 0xff,
			})
		}
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if err := enc.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	bigPNG := buf.Bytes()
	if len(bigPNG) <= maxCallReply {
		t.Fatalf("test PNG is only %d bytes, need > %d", len(bigPNG), maxCallReply)
	}

	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/v0/attachments?name=large.png", bytes.NewReader(bigPNG))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, raw := do(t, req)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload = %d %s", resp.StatusCode, raw)
	}
	var att event.Attachment
	if err := json.Unmarshal([]byte(raw), &att); err != nil {
		t.Fatal(err)
	}
	if err := e.store.BindAttachments([]string{att.ID}, "s1"); err != nil {
		t.Fatal(err)
	}

	// s1 turn token reads attachment via call_api: must receive intact base64 image block.
	v := callAPI(t, e, "abr_s1", http.MethodGet, "/api/v0/attachments/"+att.ID, "")
	if dig(v, "result", "isError") == true {
		t.Fatalf("call_api returned error: %v", v)
	}
	blocks, _ := dig(v, "result", "content").([]any)
	if len(blocks) != 1 {
		t.Fatalf("content len = %d, want 1 (%v)", len(blocks), v)
	}
	blk, _ := blocks[0].(map[string]any)
	if blk["type"] != "image" || blk["mimeType"] != "image/png" {
		t.Fatalf("unexpected image content block: type=%v mimeType=%v", blk["type"], blk["mimeType"])
	}
	if _, hasText := blk["text"]; hasText {
		t.Fatalf("image block should not include text field: %v", blk)
	}
	b64, _ := blk["data"].(string)
	got, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatalf("decode base64 image data: %v", err)
	}
	if !bytes.Equal(got, bigPNG) {
		t.Fatalf("decoded image bytes differ: got %d want %d", len(got), len(bigPNG))
	}

	// Passing from > 0 on an image response is rejected rather than slicing binary bytes.
	_, vFrom := rpc(t, e, "abr_s1", `{"jsonrpc":"2.0","id":22,"method":"tools/call","params":{"name":"call_api","arguments":{"method":"GET","path":"/api/v0/attachments/`+att.ID+`","from":10}}}`)
	if dig(vFrom, "result", "isError") != true {
		t.Fatalf("call_api with from>0 on image should error: %v", vFrom)
	}

	// Unrelated s2 turn token still gets 404 through call_api.
	v2 := callAPI(t, e, "abr_s2", http.MethodGet, "/api/v0/attachments/"+att.ID, "")
	if status := callStatus(t, v2); status != http.StatusNotFound {
		t.Fatalf("s2 call_api GET attachment status = %d, want 404 (%v)", status, v2)
	}
}

func TestTurnWithAttachmentsValidationAndView(t *testing.T) {
	e, _ := attachmentEnv(t, nil)
	seedReach(t, e.store)
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	e.api.cfg.Queue = q
	e.api.cfg.Keys = keysIn(q, token)

	// Upload one image.
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/v0/attachments?name=bug.png", bytes.NewReader(testPNG(t)))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, raw := do(t, req)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload status = %d %s", resp.StatusCode, raw)
	}
	var att event.Attachment
	if err := json.Unmarshal([]byte(raw), &att); err != nil {
		t.Fatal(err)
	}

	// Empty prompt without attachments is refused (400).
	if code, _ := callAs(t, e, token, http.MethodPost, "/api/v0/turns", `{"session":"s_mine","agent":"claude","prompt":""}`); code != http.StatusBadRequest {
		t.Errorf("empty prompt no attachments = %d, want 400", code)
	}
	// Unknown attachment id is refused (400).
	if code, _ := callAs(t, e, token, http.MethodPost, "/api/v0/turns", `{"session":"s_mine","agent":"claude","prompt":"hi","attachments":["att_0000000000000000"]}`); code != http.StatusBadRequest {
		t.Errorf("unknown attachment = %d, want 400", code)
	}
	// Too many attachments (>8) is refused (400).
	if code, _ := callAs(t, e, token, http.MethodPost, "/api/v0/turns",
		`{"session":"s_mine","agent":"claude","attachments":["att_1","att_2","att_3","att_4","att_5","att_6","att_7","att_8","att_9"]}`); code != http.StatusBadRequest {
		t.Errorf(">8 attachments = %d, want 400", code)
	}
	// Shell harness refuses attachments upfront (400).
	if code, out := callAs(t, e, token, http.MethodPost, "/api/v0/turns",
		`{"session":"s_mine","agent":"shell","prompt":"ls","attachments":["`+att.ID+`"]}`); code != http.StatusBadRequest || !strings.Contains(out, "image") {
		t.Errorf("shell with attachment = %d %s, want 400 mentioning image", code, out)
	}

	// Image-only turn succeeds (202) and appears in GET /api/v0/turns/{id} with attachments.
	code, out := callAs(t, e, token, http.MethodPost, "/api/v0/turns",
		`{"session":"s_mine","agent":"claude","attachments":["`+att.ID+`"]}`)
	if code != http.StatusAccepted {
		t.Fatalf("image-only turn = %d %s, want 202", code, out)
	}
	var st Started
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		t.Fatal(err)
	}
	code, turnBody := callAs(t, e, token, http.MethodGet, "/api/v0/turns/"+st.Turn+"?session=s_mine", "")
	if code != http.StatusOK {
		t.Fatalf("GET turn = %d %s", code, turnBody)
	}
	var one OneTurn
	if err := json.Unmarshal([]byte(turnBody), &one); err != nil {
		t.Fatal(err)
	}
	if len(one.Turn.Attachments) != 1 || one.Turn.Attachments[0].ID != att.ID {
		t.Fatalf("queued turn attachments = %+v, want [%s]", one.Turn.Attachments, att.ID)
	}
	if one.Turn.Prompt != "" {
		t.Errorf("image-only queued turn prompt = %q, want empty", one.Turn.Prompt)
	}

	// Sending a second turn with an image while the first turn is still active
	// must NOT downgrade to a text-only steer note (steer == not_supported).
	code, out2 := callAs(t, e, token, http.MethodPost, "/api/v0/turns",
		`{"session":"s_mine","agent":"claude","prompt":"also look","attachments":["`+att.ID+`"]}`)
	if code != http.StatusAccepted {
		t.Fatalf("second turn with image = %d %s, want 202", code, out2)
	}
	var st2 Started
	if err := json.Unmarshal([]byte(out2), &st2); err != nil {
		t.Fatal(err)
	}
	if st2.Steer != queue.SteerNotSupported {
		t.Errorf("busy session image turn steer = %q, want %q", st2.Steer, queue.SteerNotSupported)
	}
}

func TestKeyedImageTurnRetryAfterSavedAgentRemoved(t *testing.T) {
	e, _ := attachmentEnv(t, nil)
	seedReach(t, e.store)
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	e.api.cfg.Queue = q
	e.api.cfg.Keys = keysIn(q, token)
	withAgents(t, e)

	custom := saveAgent(t, e, http.MethodPost, "/api/v0/agents", `{"name":"Vision","harness":"claude","access":"subscription","mode":"direct"}`)

	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/v0/attachments?name=shot.png", bytes.NewReader(testPNG(t)))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, raw := do(t, req)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload status = %d %s", resp.StatusCode, raw)
	}
	var att event.Attachment
	if err := json.Unmarshal([]byte(raw), &att); err != nil {
		t.Fatal(err)
	}

	turnBody := `{"session":"s_mine","agent":"` + string(custom.ID) + `","prompt":"check","attachments":["` + att.ID + `"],"idempotency_key":"img-retry-1"}`
	code, out1 := callAs(t, e, token, http.MethodPost, "/api/v0/turns", turnBody)
	if code != http.StatusAccepted {
		t.Fatalf("initial image turn = %d %s, want 202", code, out1)
	}
	var st1 Started
	if err := json.Unmarshal([]byte(out1), &st1); err != nil {
		t.Fatal(err)
	}

	// Remove the saved agent, then retry with the identical idempotency key.
	delCode, delOut := callAs(t, e, token, http.MethodDelete, "/api/v0/agents/"+string(custom.ID), "")
	if delCode/100 != 2 {
		t.Fatalf("DELETE saved agent = %d %s", delCode, delOut)
	}
	code2, out2 := callAs(t, e, token, http.MethodPost, "/api/v0/turns", turnBody)
	if code2 != http.StatusAccepted {
		t.Fatalf("keyed retry after agent removal = %d %s, want 202", code2, out2)
	}
	var st2 Started
	if err := json.Unmarshal([]byte(out2), &st2); err != nil {
		t.Fatal(err)
	}
	if !st2.Existing || st2.Turn != st1.Turn {
		t.Fatalf("retry returned %+v, want existing=true turn=%s", st2, st1.Turn)
	}

	// A conflicting retry with the same key still gets 409, not 400.
	conflictBody := `{"session":"s_mine","agent":"` + string(custom.ID) + `","prompt":"other","attachments":["` + att.ID + `"],"idempotency_key":"img-retry-1"}`
	if cCode, cOut := callAs(t, e, token, http.MethodPost, "/api/v0/turns", conflictBody); cCode != http.StatusConflict {
		t.Fatalf("conflicting retry = %d %s, want 409", cCode, cOut)
	}

	// Changing a saved agent from Codex to Claude (tighter per-image limit) must
	// still preserve identical keyed retries of an accepted 4 MiB turn and return
	// 409 on conflicting retries.
	coder := saveAgent(t, e, http.MethodPost, "/api/v0/agents", `{"name":"Coder","harness":"codex","access":"subscription","mode":"direct"}`)
	bigReq, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/v0/attachments?name=big.png", bytes.NewReader(makeSizedPNG(t, 4<<20)))
	bigReq.Header.Set("Authorization", "Bearer "+token)
	bigResp, bigRaw := do(t, bigReq)
	if bigResp.StatusCode != http.StatusCreated {
		t.Fatalf("upload 4 MiB = %d %s", bigResp.StatusCode, bigRaw)
	}
	var bigAtt event.Attachment
	if err := json.Unmarshal([]byte(bigRaw), &bigAtt); err != nil {
		t.Fatal(err)
	}
	codexTurn := `{"session":"s_other","agent":"` + string(coder.ID) + `","prompt":"check","attachments":["` + bigAtt.ID + `"],"idempotency_key":"img-limit-retry-1"}`
	code3, out3 := callAs(t, e, token, http.MethodPost, "/api/v0/turns", codexTurn)
	if code3 != http.StatusAccepted {
		t.Fatalf("initial codex 4 MiB turn = %d %s, want 202", code3, out3)
	}
	var st3 Started
	if err := json.Unmarshal([]byte(out3), &st3); err != nil {
		t.Fatal(err)
	}
	patchCode, patchOut := callAs(t, e, token, http.MethodPut, "/api/v0/agents/"+string(coder.ID), `{"name":"Coder","harness":"claude","access":"subscription"}`)
	if patchCode/100 != 2 {
		t.Fatalf("PUT saved agent to claude = %d %s", patchCode, patchOut)
	}
	retryCode, retryOut := callAs(t, e, token, http.MethodPost, "/api/v0/turns", codexTurn)
	if retryCode != http.StatusAccepted {
		t.Fatalf("keyed retry after switching agent to claude = %d %s, want 202", retryCode, retryOut)
	}
	var stRetry Started
	if err := json.Unmarshal([]byte(retryOut), &stRetry); err != nil {
		t.Fatal(err)
	}
	if !stRetry.Existing || stRetry.Turn != st3.Turn {
		t.Fatalf("retry after harness switch = %+v, want existing=true turn=%s", stRetry, st3.Turn)
	}
	conflict3 := `{"session":"s_other","agent":"` + string(coder.ID) + `","prompt":"changed","attachments":["` + bigAtt.ID + `"],"idempotency_key":"img-limit-retry-1"}`
	if c3, c3Out := callAs(t, e, token, http.MethodPost, "/api/v0/turns", conflict3); c3 != http.StatusConflict {
		t.Fatalf("conflicting retry after harness switch = %d %s, want 409", c3, c3Out)
	}
}

func TestQueuedTurnAttachmentAccessAtomicAndIndexed(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	bs, err := blobs.Open(filepath.Join(dir, "blobs"))
	if err != nil {
		st.Close()
		t.Fatal(err)
	}
	q, err := queue.Open(filepath.Join(dir, "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		st.Close()
		t.Fatal(err)
	}
	grants := map[string]run.Grant{
		"abr_mine":  {Session: "s_mine", Turn: "t_mine", Root: "s_mine"},
		"abr_other": {Session: "s_other", Turn: "t_other", Root: "s_other"},
	}
	srv := httptest.NewUnstartedServer(nil)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	a, err := New(Config{
		Store:        st,
		Blobs:        bs,
		Queue:        q,
		Keys:         keysIn(q, token),
		RunnerTokens: fakeTurns(st, grants),
		Port:         port,
		BaseURL:      "http://127.0.0.1:" + port,
	})
	if err != nil {
		st.Close()
		q.Close()
		t.Fatal(err)
	}
	srv.Config.Handler = a
	srv.Start()
	t.Cleanup(func() { srv.Close(); q.Close(); st.Close() })
	e := &env{srv: srv, api: a, store: st, port: port}
	seedReach(t, st)

	// Upload an attachment as the owner (not yet bound to any session).
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v0/attachments?name=queued.png", bytes.NewReader(testPNG(t)))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, raw := do(t, req)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload = %d %s", resp.StatusCode, raw)
	}
	var att event.Attachment
	if err := json.Unmarshal([]byte(raw), &att); err != nil {
		t.Fatal(err)
	}

	// Queue a turn with the attachment: job_attachments is written atomically
	// in the queue transaction without a separate store.BindAttachments write.
	turnBody := `{"session":"s_mine","agent":"claude","prompt":"look","attachments":["` + att.ID + `"],"idempotency_key":"bind-atomic-1"}`
	if code, out := callAs(t, e, token, http.MethodPost, "/api/v0/turns", turnBody); code != http.StatusAccepted {
		t.Fatalf("POST /turns = %d %s, want 202", code, out)
	}

	// Cancel the queued turn before start (so turn.started never runs).
	list, err := q.List(queue.DefaultTeam, queue.Filter{Session: "s_mine", Kind: queue.KindTurn}, 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("queued jobs = %d, err = %v", len(list), err)
	}
	if _, err := q.Cancel(queue.DefaultTeam, list[0].ID); err != nil {
		t.Fatal(err)
	}

	// A restricted reader of s_mine can read the image via indexed job_attachments,
	// while an unrelated session's token still receives 404.
	if code, _ := callAs(t, e, "abr_mine", http.MethodGet, "/api/v0/attachments/"+att.ID, ""); code != http.StatusOK {
		t.Errorf("s_mine GET attachment after canceled turn = %d, want 200", code)
	}
	if code, _ := callAs(t, e, "abr_other", http.MethodGet, "/api/v0/attachments/"+att.ID, ""); code != http.StatusNotFound {
		t.Errorf("s_other GET attachment = %d, want 404", code)
	}

	// Mentioning the attachment ID in another session's prompt text must NOT grant access.
	if _, _, err := q.CreateTurnLinked(queue.DefaultTeam, "", queue.Spec{
		Harness: "claude",
		Session: "s_other",
		Prompt:  "try to read " + att.ID,
	}, queue.Links{}, queue.Limits{}, nil); err != nil {
		t.Fatal(err)
	}
	if code, _ := callAs(t, e, "abr_other", http.MethodGet, "/api/v0/attachments/"+att.ID, ""); code != http.StatusNotFound {
		t.Errorf("s_other GET attachment after mentioning id in prompt = %d, want 404", code)
	}
}

func TestPerHarnessImageSizeLimitsAndDuplicates(t *testing.T) {
	grants := map[string]run.Grant{
		"abr_claude": {Session: "s_mine", Turn: "t_c", Root: "s_mine", Harness: "claude"},
		"abr_codex":  {Session: "s_mine", Turn: "t_x", Root: "s_mine", Harness: "codex"},
	}
	e, _ := attachmentEnv(t, grants)
	seedReach(t, e.store)
	q, err := queue.Open(filepath.Join(t.TempDir(), "jobs.db"), nil, "own_0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { q.Close() })
	e.api.cfg.Queue = q
	e.api.cfg.Keys = keysIn(q, token)

	// Build a valid PNG between Claude's 3.75 MiB raw cap (3,932,160 B) and the
	// 5 MiB upload cap (~4.0 MiB raw): accepted on upload and for Codex, refused
	// for Claude turns and Claude call_api reads.
	overClaude := makeSizedPNG(t, 4<<20)
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/v0/attachments?name=four.png", bytes.NewReader(overClaude))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, raw := do(t, req)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload 4 MiB PNG = %d %s, want 201", resp.StatusCode, raw)
	}
	var bigAtt event.Attachment
	if err := json.Unmarshal([]byte(raw), &bigAtt); err != nil {
		t.Fatal(err)
	}

	// Claude refuses the 4 MiB image (> 3,932,160 B raw -> > 5 MiB base64).
	if code, out := callAs(t, e, token, http.MethodPost, "/api/v0/turns",
		`{"session":"s_mine","agent":"claude","prompt":"look","attachments":["`+bigAtt.ID+`"]}`); code != http.StatusBadRequest || !strings.Contains(out, "per-image") {
		t.Fatalf("claude 4 MiB image turn = %d %s, want 400 per-image limit", code, out)
	}

	// Codex accepts the 4 MiB image.
	if code, out := callAs(t, e, token, http.MethodPost, "/api/v0/turns",
		`{"session":"s_mine","agent":"codex","prompt":"look","attachments":["`+bigAtt.ID+`"]}`); code != http.StatusAccepted {
		t.Fatalf("codex 4 MiB image turn = %d %s, want 202", code, out)
	}

	// call_api refuses returning the 4 MiB image to a Claude turn token, while
	// returning it intact to a Codex turn token.
	vClaude := callAPI(t, e, "abr_claude", http.MethodGet, "/api/v0/attachments/"+bigAtt.ID, "")
	if dig(vClaude, "result", "isError") != true || !strings.Contains(resultText(vClaude), "per-image") {
		t.Fatalf("claude call_api on 4 MiB image = %v, want per-image error", vClaude)
	}
	vCodex := callAPI(t, e, "abr_codex", http.MethodGet, "/api/v0/attachments/"+bigAtt.ID, "")
	if dig(vCodex, "result", "isError") == true {
		t.Fatalf("codex call_api on 4 MiB image = %v, want image block", vCodex)
	}

	// Five distinct 3.5 MiB images = 17.5 MiB total: each fits Claude's per-image
	// cap, but together they exceed Claude's 15 MiB per-turn total cap.
	underClaude := makeSizedPNG(t, 3500*1024)
	ids := make([]string, 5)
	for i := range ids {
		r, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/v0/attachments?name=part.png", bytes.NewReader(underClaude))
		r.Header.Set("Authorization", "Bearer "+token)
		rp, rw := do(t, r)
		if rp.StatusCode != http.StatusCreated {
			t.Fatalf("upload part %d = %d %s", i, rp.StatusCode, rw)
		}
		var a event.Attachment
		if err := json.Unmarshal([]byte(rw), &a); err != nil {
			t.Fatal(err)
		}
		ids[i] = a.ID
	}

	// Duplicate attachment IDs are refused with 400 (s_other is a fresh session).
	if code, out := callAs(t, e, token, http.MethodPost, "/api/v0/turns",
		`{"session":"s_other","agent":"claude","prompt":"dup","attachments":["`+ids[0]+`","`+ids[0]+`"]}`); code != http.StatusBadRequest || !strings.Contains(out, "at most once") {
		t.Fatalf("duplicate attachment ids = %d %s, want 400", code, out)
	}

	// Per-turn total > 15 MiB on Claude is refused with 400.
	idJSON, _ := json.Marshal(ids)
	if code, out := callAs(t, e, token, http.MethodPost, "/api/v0/turns",
		`{"session":"s_other","agent":"claude","prompt":"many","attachments":`+string(idJSON)+`}`); code != http.StatusBadRequest || !strings.Contains(out, "per-turn") {
		t.Fatalf("claude >15 MiB total turn = %d %s, want 400 per-turn limit", code, out)
	}
}

func makeSizedPNG(t *testing.T, targetBytes int) []byte {
	t.Helper()
	// Uncompressed RGBA PNG is ~4 bytes per pixel + small header/chunk overhead.
	side := 1
	for side*side*4 < targetBytes {
		side += 32
	}
	img := image.NewRGBA(image.Rect(0, 0, side, side))
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if err := enc.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
