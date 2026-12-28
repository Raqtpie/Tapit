package protocol

import (
	"encoding/hex"
	"mime"
	"strings"

	"tapit/protocol/attachment"
)

const (
	// Base64 expansion and the envelope must still fit under MaxBytes.
	MaxChunkBytes  = 128 << 10
	MaxUploadBytes = 128 << 20
	MaxAttachments = attachment.MaxAttachments
)

func uploadTarget(sessionID, project string) bool {
	return project == "" && label(sessionID, 256) || sessionID == "" && label(project, 256)
}

// An upload must use the route that can submit the eventual message.
func (o Offer) acceptsUpload(project string) bool {
	operation := "message.send"
	if project != "" {
		operation = "session.start"
	}
	return o.Has("attachments", "chunks") && o.Has("controls", "agent.route") && o.Has("controls", operation)
}

type AttachmentBegin struct {
	SessionID    string `json:"session_id,omitempty"`
	Project      string `json:"project,omitempty"`
	AttachmentID string `json:"attachment_id"`
	Name         string `json:"name"`
	MediaType    string `json:"media_type"`
	Size         int64  `json:"size"`
	SHA256       string `json:"sha256"`
}

func (AttachmentBegin) Kind() string { return "attachment.begin" }
func (v AttachmentBegin) Valid() bool {
	if !uploadTarget(v.SessionID, v.Project) || !attachment.ID(v.AttachmentID) || !attachment.ValidName(v.Name) ||
		v.Size <= 0 || v.Size > MaxUploadBytes || len(v.SHA256) != 64 {
		return false
	}
	if _, err := hex.DecodeString(v.SHA256); err != nil {
		return false
	}
	t, params, err := mime.ParseMediaType(v.MediaType)
	return err == nil && len(params) == 0 && t == v.MediaType && len(t) <= 255 &&
		strings.Contains(t, "/") && !strings.Contains(t, "*")
}

type AttachmentChunk struct {
	SessionID    string `json:"session_id,omitempty"`
	Project      string `json:"project,omitempty"`
	AttachmentID string `json:"attachment_id"`
	Offset       int64  `json:"offset"`
	Data         []byte `json:"data"`
	Final        bool   `json:"final,omitempty"`
}

func (AttachmentChunk) Kind() string { return "attachment.chunk" }
func (v AttachmentChunk) Valid() bool {
	return uploadTarget(v.SessionID, v.Project) && attachment.ID(v.AttachmentID) &&
		v.Offset >= 0 && v.Offset <= MaxUploadBytes-int64(len(v.Data)) && len(v.Data) > 0 && len(v.Data) <= MaxChunkBytes
}

// Accepts verifies the next byte position before appending. The receiver
// still verifies SHA256 over all bytes before marking the attachment ready.
func (a AttachmentBegin) Accepts(v AttachmentChunk, next int64) bool {
	return a.Valid() && v.Valid() && a.SessionID == v.SessionID && a.Project == v.Project && a.AttachmentID == v.AttachmentID && v.Offset == next &&
		int64(len(v.Data)) <= a.Size-next && v.Final == (int64(len(v.Data)) == a.Size-next)
}

type AttachmentCancel struct {
	SessionID    string `json:"session_id,omitempty"`
	Project      string `json:"project,omitempty"`
	AttachmentID string `json:"attachment_id"`
}

func (AttachmentCancel) Kind() string { return "attachment.cancel" }
func (v AttachmentCancel) Valid() bool {
	return uploadTarget(v.SessionID, v.Project) && attachment.ID(v.AttachmentID)
}
