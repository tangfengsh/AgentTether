package protocol

import (
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxAttachmentBytes = 10 << 20
	MaxReplyBytes      = 24 << 20
	MaxReplyFiles      = 6
)

type Attachment struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	Size      int    `json:"size"`
}

func AttachmentName(name string) string {
	name = strings.Trim(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || strings.ContainsRune(`/\:<>|"*?`, r) {
			return '_'
		}
		return r
	}, name), " .")
	if name == "" {
		return "attachment"
	}
	if len(name) > 160 {
		end := 160
		for !utf8.RuneStart(name[end]) {
			end--
		}
		name = strings.TrimRight(name[:end], " .")
	}
	return name
}

func (a Attachment) IsImage() bool {
	switch a.MediaType {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return true
	}
	return false
}

func AttachmentType(data []byte) string {
	content := http.DetectContentType(data)
	if (Attachment{MediaType: content}).IsImage() {
		return content
	}
	return "application/octet-stream"
}

func AttachmentProof(origin, device, method, uri, timestamp, digest string) []byte {
	return WorkerRequestProof("attachments", origin, device, method, uri, timestamp, digest)
}
