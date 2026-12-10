package runner

// Turn image attachments: before starting a turn that carries attachments, the
// runner fetches each image blob from control's blob store (Config.Blobs) and
// materializes read-only files in a turn-scoped folder outside the project
// copy (so git, checkpoints, diffs and apply never see them) and inside the
// turn's wall temp folder when walled (so Seatbelt/bwrap lets the agent read
// them). The folder is removed when the turn exits or fails to start.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/staysup/agentbus/blobs"
	"github.com/staysup/agentbus/harness"
	"github.com/staysup/agentbus/run"
)

const maxAttachmentFileBytes = 5 << 20

func (r *Runner) materializeAttachments(ctx context.Context, at *attempt, req run.Request) ([]harness.Attachment, func(), error) {
	atts := at.job.Spec.Attachments
	if len(atts) == 0 {
		return nil, func() {}, nil
	}
	if r.cfg.Blobs == nil {
		return nil, func() {}, errors.New("runner: no blob store for attachments")
	}
	sess := req.Session
	if sess == "" {
		sess = req.NewSession
	}
	var dir string
	var err error
	if req.Copy && req.Temp != "" && sess != "" {
		// Inside <Temp>/<session>, which run/ puts in Wall.Keep: readable inside
		// the wall, outside the project copy, and never seen by git or apply.
		parent := filepath.Join(req.Temp, sess)
		if err = os.MkdirAll(parent, 0o700); err != nil {
			return nil, func() {}, err
		}
		dir, err = os.MkdirTemp(parent, "attachments-"+at.job.Turn+"-")
	} else {
		dir, err = os.MkdirTemp("", "agentbus-att-"+at.job.Turn+"-")
	}
	if err != nil {
		return nil, func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }

	out := make([]harness.Attachment, 0, len(atts))
	for i, att := range atts {
		if !blobs.Valid(att.SHA256) {
			cleanup()
			return nil, func() {}, blobs.ErrBadHash
		}
		rc, err := r.cfg.Blobs.Open(ctx, att.SHA256)
		if err != nil {
			cleanup()
			return nil, func() {}, err
		}
		data, err := io.ReadAll(io.LimitReader(rc, maxAttachmentFileBytes+1))
		_ = rc.Close()
		if err != nil {
			cleanup()
			return nil, func() {}, err
		}
		if len(data) == 0 || len(data) > maxAttachmentFileBytes {
			cleanup()
			return nil, func() {}, errors.New("runner: attachment blob size out of bounds")
		}
		name := safeAttachmentFilename(att.Name, att.MediaType)
		p := filepath.Join(dir, fmt.Sprintf("%02d-%s", i+1, name))
		if err := os.WriteFile(p, data, 0o400); err != nil {
			cleanup()
			return nil, func() {}, err
		}
		out = append(out, harness.Attachment{
			Path:      p,
			MediaType: att.MediaType,
			Name:      att.Name,
		})
	}
	return out, cleanup, nil
}

// safeAttachmentFilename turns a display name into a plain ASCII filename with
// an extension matching mediaType, avoiding shell metacharacters or characters
// that harness permission rules reject (ruleSafe).
func safeAttachmentFilename(raw, mediaType string) string {
	ext := attachmentExt(mediaType)
	if i := strings.LastIndexAny(raw, `/\`); i >= 0 {
		raw = raw[i+1:]
	}
	// Strip existing extension so the verified mediaType always controls it.
	if dot := strings.LastIndexByte(raw, '.'); dot > 0 {
		raw = raw[:dot]
	}
	var b strings.Builder
	for i := 0; i < len(raw) && b.Len() < 48; i++ {
		c := raw[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	base := strings.Trim(b.String(), "_-")
	if base == "" {
		base = "image"
	}
	return base + ext
}

func attachmentExt(mediaType string) string {
	switch mediaType {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	default:
		return ".img"
	}
}
