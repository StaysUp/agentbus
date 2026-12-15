package api

// Image attachments for turns: POST /api/v0/attachments stores validated image
// bytes in control's blob store (Config.Blobs) and records metadata in
// Config.Store. GET /api/v0/attachments/{id} streams the stored image back
// with strict content-type and sandbox headers, serving only blobs registered
// as attachments (never arbitrary workspace snapshot blobs).

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/staysup/agentbus/blobs"
	"github.com/staysup/agentbus/event"
	"github.com/staysup/agentbus/queue"
	"github.com/staysup/agentbus/run"
)

const (
	// MaxAttachmentBytes bounds one uploaded image: 5 MiB raw. Individual
	// harnesses may enforce a tighter per-image limit (harness.Info.MaxImageBytes,
	// such as Claude's 3.75 MiB raw / 5 MiB base64 cap).
	MaxAttachmentBytes = 5 << 20
	// MaxTurnAttachmentBytes is the default total raw byte cap across all
	// attachments on one turn when a harness sets no tighter MaxTurnImageBytes.
	MaxTurnAttachmentBytes = 20 << 20
	// MaxAttachmentDimension bounds image width and height in pixels (matching
	// Anthropic's 8000 px per-side limit and guarding against pixel bombs).
	MaxAttachmentDimension = 8000
	// MaxTurnAttachments bounds how many images one turn may attach.
	MaxTurnAttachments = 8
	// AttachmentTimeout bounds how long an image upload body may take.
	AttachmentTimeout = 60 * time.Second
)

var attachmentMediaTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

var attachmentRoutes = []route{
	{method: "POST", path: "/api/v0/attachments", op: "uploadAttachment", action: run.ActRun,
		at:        atNothing,
		tag:       "Turns",
		summary:   "Upload an image attachment",
		doc:       "Store an image to attach to a turn. Send the raw image bytes as the request body (PNG, JPEG, GIF or WebP, up to 5 MiB and 8000x8000 pixels; individual harnesses may enforce a tighter per-image limit such as 3.75 MiB raw for Claude's 5 MiB base64 cap). The image format is detected from the bytes themselves, not the Content-Type header. Pass the returned id in POST /api/v0/turns attachments.",
		query:     []param{{name: "name", doc: "Optional display filename, such as screenshot.png. Control characters and directory segments are stripped."}},
		bodyTypes: attachmentMediaTypes,
		replies: []reply{
			ok(http.StatusCreated, event.Attachment{}, "The stored attachment metadata, including its id for POST /api/v0/turns."),
			badRequest,
			fail(http.StatusNotFound, "This service keeps no attachments."),
			fail(http.StatusRequestEntityTooLarge, "The image is larger than 5 MiB."),
			fail(http.StatusUnsupportedMediaType, "Unsupported image type: send PNG, JPEG, GIF or WebP."),
			storeFailed,
		},
		serve: plain((*API).uploadAttachment)},
	{method: "GET", path: "/api/v0/attachments/{id}", op: "getAttachment", action: run.ActRead,
		at:      atBody,
		idDoc:   "An attachment id (att_ and 16 hex digits), from POST /api/v0/attachments or a turn's attachments. Another shape gets 404.",
		tag:     "Turns",
		summary: "Download an image attachment",
		doc:     "Stream the raw bytes of a stored image attachment, with Content-Type set to its verified media type, X-Content-Type-Options: nosniff and Content-Security-Policy: default-src 'none'; sandbox. Only registered attachments are served, never workspace blobs. No body is read.",
		replies: []reply{
			{status: http.StatusOK, doc: "The image bytes.", binaryTypes: attachmentMediaTypes},
			badRequest,
			fail(http.StatusNotFound, "No such attachment."),
			storeFailed,
		},
		serve: (*API).getAttachment},
}

func newAttachmentID() string { return "att_" + randomHex(8) }

// POST /api/v0/attachments
func (a *API) uploadAttachment(w http.ResponseWriter, r *http.Request) {
	// A key revoked after the door let it in stores nothing.
	if a.revoked(r) {
		writeError(w, http.StatusUnauthorized, "a valid bearer token is required")
		return
	}
	if a.cfg.Blobs == nil {
		writeError(w, http.StatusNotFound, "this service keeps no attachments")
		return
	}
	data, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "image is larger than 5 MiB")
			return
		}
		writeError(w, http.StatusBadRequest, "the request body could not be read")
		return
	}
	if len(data) == 0 {
		writeError(w, http.StatusBadRequest, "an image body is required")
		return
	}
	if len(data) > MaxAttachmentBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "image is larger than 5 MiB")
		return
	}
	mediaType, ext, width, height, ok := detectImageType(data)
	if !ok {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported image type: send PNG, JPEG, GIF or WebP")
		return
	}
	if width <= 0 || height <= 0 || width > MaxAttachmentDimension || height > MaxAttachmentDimension {
		writeError(w, http.StatusBadRequest, "image dimensions must be at most 8000x8000 pixels")
		return
	}
	hash, err := a.cfg.Blobs.PutBytes(data)
	if err != nil {
		a.internal(w)
		return
	}
	att := event.Attachment{
		ID:        newAttachmentID(),
		SHA256:    hash,
		MediaType: mediaType,
		Name:      sanitizeAttachmentName(r.URL.Query().Get("name"), ext),
		Size:      int64(len(data)),
	}
	session := ""
	if c := callerOf(r); c.Turn != "" {
		session = c.Session
	}
	if err := a.cfg.Store.SaveAttachment(att, session, a.cfg.Now()); err != nil {
		a.internal(w)
		return
	}
	writeJSON(w, http.StatusCreated, att)
}

// GET /api/v0/attachments/{id}
func (a *API) getAttachment(w http.ResponseWriter, r *http.Request, id string) {
	if !noBody(w, r) {
		return
	}
	if a.cfg.Blobs == nil || !strings.HasPrefix(id, "att_") {
		writeError(w, http.StatusNotFound, "no such attachment")
		return
	}
	att, ok, err := a.cfg.Store.Attachment(id)
	if err != nil {
		a.internal(w)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "no such attachment")
		return
	}
	if c := callerOf(r); !c.everywhere(run.ActRead) {
		allowed, err := a.attachmentReadable(c, id)
		if err != nil {
			a.internal(w)
			return
		}
		if !allowed {
			writeError(w, http.StatusNotFound, "no such attachment")
			return
		}
	}
	rc, err := a.cfg.Blobs.Open(r.Context(), att.SHA256)
	if err != nil {
		if errors.Is(err, blobs.ErrNotFound) {
			writeError(w, http.StatusNotFound, "no such attachment")
			return
		}
		a.internal(w)
		return
	}
	defer rc.Close()

	h := w.Header()
	h.Set("Content-Type", att.MediaType)
	h.Set("Content-Length", strconv.FormatInt(att.Size, 10))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	h.Set("Content-Disposition", `inline; filename="`+dispositionFilename(att.Name)+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
}

// attachmentReadable reports whether c's reach holds at least one session
// associated with attachment id (in the event store's binding table or on any
// turn job queued for that session).
func (a *API) attachmentReadable(c *caller, id string) (bool, error) {
	sessions, err := a.cfg.Store.AttachmentSessions(id)
	if err != nil {
		return false, err
	}
	for _, sess := range sessions {
		in, err := c.reaches(run.InSession(sess))
		if err != nil {
			return false, err
		}
		if in {
			return true, nil
		}
	}
	if a.cfg.Queue != nil {
		qsessions, err := a.cfg.Queue.AttachmentSessions(queue.DefaultTeam, id)
		if err != nil {
			return false, err
		}
		for _, sess := range qsessions {
			in, err := c.reaches(run.InSession(sess))
			if err != nil {
				return false, err
			}
			if in {
				return true, nil
			}
		}
	}
	return false, nil
}

// detectImageType verifies data's magic bytes and image header without trusting
// any request header or filename. Only PNG, JPEG, GIF and WebP are accepted.
func detectImageType(data []byte) (mediaType, ext string, width, height int, ok bool) {
	switch {
	case bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}):
		if cfg, err := png.DecodeConfig(bytes.NewReader(data)); err == nil {
			return "image/png", ".png", cfg.Width, cfg.Height, true
		}
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		if cfg, err := jpeg.DecodeConfig(bytes.NewReader(data)); err == nil {
			return "image/jpeg", ".jpg", cfg.Width, cfg.Height, true
		}
	case bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a")):
		if cfg, err := gif.DecodeConfig(bytes.NewReader(data)); err == nil {
			return "image/gif", ".gif", cfg.Width, cfg.Height, true
		}
	default:
		if w, h, valid := validWebP(data); valid {
			return "image/webp", ".webp", w, h, true
		}
	}
	return "", "", 0, 0, false
}

// validWebP validates a WebP RIFF container and its image bitstream header
// (RFC 9649): simple lossy (VP8 ), simple lossless (VP8L), or extended (VP8X)
// containing at least one valid image chunk (VP8 , VP8L, or animated ANMF).
func validWebP(data []byte) (width, height int, ok bool) {
	if len(data) < 20 || !bytes.Equal(data[0:4], []byte("RIFF")) || !bytes.Equal(data[8:12], []byte("WEBP")) {
		return 0, 0, false
	}
	riffSize := uint64(binary.LittleEndian.Uint32(data[4:8]))
	if riffSize < 12 || 8+riffSize > uint64(len(data)) {
		return 0, 0, false
	}
	end := int(8 + riffSize)
	fourCC := string(data[12:16])
	chunkSize := uint64(binary.LittleEndian.Uint32(data[16:20]))
	if 20+chunkSize > uint64(end) {
		return 0, 0, false
	}
	payload := data[20 : 20+int(chunkSize)]
	switch fourCC {
	case "VP8 ":
		return parseVP8Dimensions(payload)
	case "VP8L":
		return parseVP8LDimensions(payload)
	case "VP8X":
		if chunkSize != 10 {
			return 0, 0, false
		}
		// RFC 9649 §2.7: flags (4 bytes) with reserved bits zero, followed by
		// 24-bit canvas width-1 and 24-bit canvas height-1.
		if payload[0]&0xc1 != 0 || payload[1] != 0 || payload[2] != 0 || payload[3] != 0 {
			return 0, 0, false
		}
		w := (int(payload[4]) | int(payload[5])<<8 | int(payload[6])<<16) + 1
		h := (int(payload[7]) | int(payload[8])<<8 | int(payload[9])<<16) + 1
		animated := payload[0]&0x02 != 0
		hasImage := false
		for off := 20 + int(chunkSize); off < end; {
			if off+8 > end {
				return 0, 0, false
			}
			cc := string(data[off : off+4])
			sz := uint64(binary.LittleEndian.Uint32(data[off+4 : off+8]))
			dataStart := off + 8
			if uint64(dataStart)+sz > uint64(end) {
				return 0, 0, false
			}
			p := data[dataStart : dataStart+int(sz)]
			switch cc {
			case "VP8 ":
				iw, ih, valid := parseVP8Dimensions(p)
				if animated || !valid || iw != w || ih != h {
					return 0, 0, false
				}
				hasImage = true
			case "VP8L":
				iw, ih, valid := parseVP8LDimensions(p)
				if animated || !valid || iw != w || ih != h {
					return 0, 0, false
				}
				hasImage = true
			case "ANMF":
				if !animated || !validANMFChunk(p, w, h) {
					return 0, 0, false
				}
				hasImage = true
			}
			step := int(sz)
			if step%2 == 1 {
				step++
			}
			off = dataStart + step
		}
		if !hasImage {
			return 0, 0, false
		}
		return w, h, true
	default:
		return 0, 0, false
	}
}

func parseVP8Dimensions(p []byte) (int, int, bool) {
	// RFC 6386 §9.1: 3-byte frame tag (bit 0 == 0 for keyframe),
	// 3-byte start code 0x9d 0x01 0x2a, and non-zero 14-bit width/height.
	if len(p) < 10 || p[0]&1 != 0 {
		return 0, 0, false
	}
	if p[3] != 0x9d || p[4] != 0x01 || p[5] != 0x2a {
		return 0, 0, false
	}
	w := int(binary.LittleEndian.Uint16(p[6:8]) & 0x3fff)
	h := int(binary.LittleEndian.Uint16(p[8:10]) & 0x3fff)
	if w <= 0 || h <= 0 {
		return 0, 0, false
	}
	return w, h, true
}

func parseVP8LDimensions(p []byte) (int, int, bool) {
	// RFC 9649 §4.1: signature byte 0x2f, 14-bit width-1, 14-bit height-1,
	// 1-bit alpha_is_used, and 3-bit version == 0.
	if len(p) < 5 || p[0] != 0x2f || (p[4]>>5) != 0 {
		return 0, 0, false
	}
	bits := binary.LittleEndian.Uint32(p[1:5])
	w := int(bits&0x3fff) + 1
	h := int((bits>>14)&0x3fff) + 1
	return w, h, true
}

func validANMFChunk(p []byte, canvasW, canvasH int) bool {
	// RFC 9649 §2.7.2: 16-byte frame header (x/2, y/2, width-1, height-1,
	// duration, flags) followed by frame sub-chunks whose bitstream dimensions
	// match the frame rectangle inside the VP8X canvas.
	if len(p) < 16+8 {
		return false
	}
	frameX := 2 * (int(p[0]) | int(p[1])<<8 | int(p[2])<<16)
	frameY := 2 * (int(p[3]) | int(p[4])<<8 | int(p[5])<<16)
	frameW := (int(p[6]) | int(p[7])<<8 | int(p[8])<<16) + 1
	frameH := (int(p[9]) | int(p[10])<<8 | int(p[11])<<16) + 1
	if frameX+frameW > canvasW || frameY+frameH > canvasH {
		return false
	}
	for off := 16; off < len(p); {
		if off+8 > len(p) {
			return false
		}
		cc := string(p[off : off+4])
		sz := uint64(binary.LittleEndian.Uint32(p[off+4 : off+8]))
		dataStart := off + 8
		if uint64(dataStart)+sz > uint64(len(p)) {
			return false
		}
		sub := p[dataStart : dataStart+int(sz)]
		switch cc {
		case "VP8 ":
			bw, bh, ok := parseVP8Dimensions(sub)
			return ok && bw == frameW && bh == frameH
		case "VP8L":
			bw, bh, ok := parseVP8LDimensions(sub)
			return ok && bw == frameW && bh == frameH
		}
		step := int(sz)
		if step%2 == 1 {
			step++
		}
		off = dataStart + step
	}
	return false
}

// sanitizeAttachmentName strips directory separators, control characters and
// quotes from raw, returning a safe display filename capped at 120 bytes.
func sanitizeAttachmentName(raw, ext string) string {
	// Keep only the last path component for both POSIX and Windows separators.
	if i := strings.LastIndexAny(raw, `/\`); i >= 0 {
		raw = raw[i+1:]
	}
	var b strings.Builder
	for _, r := range raw {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\\' || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		if b.Len()+len(string(r)) > 120 {
			break
		}
		b.WriteRune(r)
	}
	name := strings.TrimSpace(b.String())
	name = strings.TrimLeft(name, ".")
	if name == "" {
		return "image" + ext
	}
	return name
}

// dispositionFilename produces a printable ASCII quoted-string filename for
// Content-Disposition without quotes, backslashes or semicolons.
func dispositionFilename(name string) string {
	var b strings.Builder
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c >= 0x20 && c <= 0x7e && c != '"' && c != '\\' && c != ';' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return "image"
	}
	return out
}
