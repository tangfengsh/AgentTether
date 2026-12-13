package worker

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"agenttether/internal/protocol"
)

func questionText(message string) string {
	message = strings.TrimSpace(message)
	if strings.HasPrefix(message, "# Files mentioned by the user:") {
		if _, request, ok := strings.Cut(message, "\n## My request:\n"); ok {
			message = request
		}
	}
	if body, ok := strings.CutPrefix(message, "<send_user_message_question_reply>"); ok {
		body, closed := strings.CutSuffix(body, "</send_user_message_question_reply>")
		if closed {
			var answers []struct{ Answer string }
			if json.Unmarshal([]byte(body), &answers) == nil {
				parts := make([]string, 0, len(answers))
				for _, answer := range answers {
					if strings.TrimSpace(answer.Answer) != "" {
						parts = append(parts, answer.Answer)
					}
				}
				message = strings.Join(parts, "\n")
			}
		}
	}
	if strings.HasPrefix(message, "<environment_context>") && strings.HasSuffix(message, "</environment_context>") {
		return ""
	}
	return safeText(strings.TrimSpace(message))
}

func (w *taskWorker) syncRolloutImages(cfg Config, home string, event protocol.Event, record rolloutRecord) ([]protocol.Attachment, error) {
	payload := record.Payload
	var inputs []rolloutInput
	basename := "图片"
	scope := filepath.Join(home, "attachments")
	switch {
	case event.Kind == "user_message" && payload.Type == "user_message":
		for _, u := range payload.Images {
			inputs = append(inputs, rolloutInput{Type: "image", ImageURL: u})
		}
	case event.Kind == "user_message":
		inputs = payload.Item.Content
	case event.Kind == "output" && payload.Type == "item_completed":
		inputs = []rolloutInput{{Type: "generated", ImageURL: payload.Item.Result, Path: payload.Item.SavedPath}}
		basename = "Codex 生成的图片"
		scope = filepath.Join(home, "generated_images", event.NativeSessionID)
	default:
		return nil, nil
	}
	var files []protocol.Attachment
	total := 0
	for _, input := range inputs {
		var data []byte
		switch input.Type {
		case "image", "input_image":
			data = decodeRolloutImage(input.ImageURL, false)
		case "local_image", "localImage", "generated":
			data = scopedRolloutImage(input.Path, scope)
			if len(data) == 0 {
				if project, ok := cfg.workspace(event.ProjectID); ok {
					if root, err := project.resolveRoot(); err == nil {
						data = scopedRolloutImage(input.Path, root)
					}
				}
			}
			if len(data) == 0 && input.Type == "generated" {
				data = decodeRolloutImage(input.ImageURL, true)
			}
		}
		ext := ""
		switch protocol.AttachmentType(data) {
		case "image/png":
			ext = ".png"
		case "image/jpeg":
			ext = ".jpg"
		case "image/webp":
			ext = ".webp"
		case "image/gif":
			ext = ".gif"
		}
		if ext == "" || total+len(data) > protocol.MaxReplyBytes {
			continue
		}
		name := fmt.Sprintf("%s %d%s", basename, len(files)+1, ext)
		a, err := w.uploadRolloutImage(w.ctx, event.NativeSessionID, event.ProjectID, name, data)
		if err != nil {
			return nil, err
		}
		total += len(data)
		files = append(files, a)
		if len(files) == protocol.MaxReplyFiles {
			break
		}
	}
	return files, nil
}

func decodeRolloutImage(value string, allowRaw bool) []byte {
	if info, raw, ok := strings.Cut(value, ","); ok {
		if !strings.HasPrefix(info, "data:image/") || !strings.HasSuffix(info, ";base64") {
			return nil
		}
		value = raw
	} else if !allowRaw {
		return nil
	}
	if len(value) == 0 || len(value) > base64.StdEncoding.EncodedLen(protocol.MaxAttachmentBytes) {
		return nil
	}
	data, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(data) > protocol.MaxAttachmentBytes {
		return nil
	}
	return data
}

func scopedRolloutImage(path, scope string) []byte {
	if !filepath.IsAbs(path) {
		return nil
	}
	rel, err := filepath.Rel(scope, path)
	if err != nil || !filepath.IsLocal(rel) {
		return nil
	}
	root, err := os.OpenRoot(scope)
	if err != nil {
		return nil
	}
	defer root.Close()
	info, err := root.Stat(rel)
	if err != nil || !info.Mode().IsRegular() || info.Size() > protocol.MaxAttachmentBytes {
		return nil
	}
	file, err := root.Open(rel)
	if err != nil {
		return nil
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, protocol.MaxAttachmentBytes+1))
	if err != nil || len(data) > protocol.MaxAttachmentBytes {
		return nil
	}
	return data
}
