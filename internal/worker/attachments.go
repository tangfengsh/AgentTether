package worker

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

type attachmentTransport struct {
	client *http.Client
	key    ed25519.PrivateKey
}

func (w *taskWorker) requestAttachment(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	return w.media.request(ctx, w.identity, "attachments", method, path, body)
}

func (t attachmentTransport) request(ctx context.Context, identity Config, scope, method, path string, body []byte) (*http.Response, error) {
	if len(t.key) != ed25519.PrivateKeySize || t.client == nil {
		return nil, errors.New("worker transport unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, method, identity.Hub+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	digest := ""
	if method == http.MethodPost {
		sum := sha256.Sum256(body)
		digest = protocol.Encode(sum[:])
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("X-AgentTether-SHA256", digest)
	}
	req.Header.Set("X-AgentTether-Device", identity.DeviceID)
	req.Header.Set("X-AgentTether-Time", stamp)
	req.Header.Set("X-AgentTether-Signature", protocol.Encode(ed25519.Sign(t.key,
		protocol.WorkerRequestProof(scope, identity.Hub, identity.DeviceID, method, req.URL.RequestURI(), stamp, digest))))
	return t.client.Do(req)
}

func (w *taskWorker) uploadRolloutImage(ctx context.Context, thread, project, name string, data []byte) (protocol.Attachment, error) {
	var result protocol.Attachment
	query := url.Values{"project": {project}, "name": {name}}
	res, err := w.requestAttachment(ctx, http.MethodPost, "/v1/workers/sessions/"+thread+"/attachments?"+query.Encode(), data)
	if err != nil {
		return result, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		return result, fmt.Errorf("image sync returned HTTP %d", res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 2<<10)).Decode(&result); err != nil {
		return result, err
	}
	if !protocol.ValidID(result.ID) || result.Size != len(data) || !result.IsImage() {
		return result, errors.New("invalid image sync receipt")
	}
	return result, nil
}

func (w *taskWorker) stageReplyFiles(ctx context.Context, reply protocol.SessionReply) (images []string, text string, err error) {
	text = reply.Text
	if len(reply.Attachments) == 0 {
		return nil, text, nil
	}
	base := filepath.Join(filepath.Dir(w.path), "reply-attachments")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return nil, "", err
	}
	base, err = filepath.Abs(base)
	if err != nil {
		return nil, "", err
	}
	dir, err := os.OpenRoot(base)
	if err != nil {
		return nil, "", err
	}
	defer dir.Close()
	folder := "reply-" + reply.ID
	if err := dir.Mkdir(folder, 0o700); err != nil {
		return nil, "", err
	}
	var files []string
	for _, a := range reply.Attachments {
		name := filepath.Join(folder, a.ID+"-"+protocol.AttachmentName(a.Name))
		if err := w.downloadReplyFile(ctx, reply.ID, a, dir, name); err != nil {
			_ = dir.RemoveAll(folder)
			return nil, "", err
		}
		path := filepath.Join(base, name)
		if a.IsImage() {
			images = append(images, path)
		} else {
			files = append(files, path)
		}
	}
	if len(files) > 0 {
		var appendix strings.Builder
		if text != "" {
			appendix.WriteString("\n\n")
		}
		appendix.WriteString("随本条消息上传的附件（本机文件路径）：")
		for _, path := range files {
			fmt.Fprintf(&appendix, "\n- %q", path)
		}
		text += appendix.String()
	}
	return images, text, nil
}

func (w *taskWorker) downloadReplyFile(ctx context.Context, replyID string, a protocol.Attachment, root *os.Root, path string) error {
	for delay := 250 * time.Millisecond; ; delay = min(delay*2, 2*time.Second) {
		data, retry, err := w.fetchReplyFile(ctx, replyID, a)
		if err == nil {
			file, err := root.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
			if err != nil {
				return err
			}
			_, err = file.Write(data)
			return errors.Join(err, file.Close())
		}
		if !retry {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

func (w *taskWorker) fetchReplyFile(ctx context.Context, replyID string, a protocol.Attachment) ([]byte, bool, error) {
	res, err := w.requestAttachment(ctx, http.MethodGet, "/v1/workers/replies/"+replyID+"/attachments/"+a.ID, nil)
	if err != nil {
		return nil, true, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		retry := res.StatusCode == http.StatusRequestTimeout || res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500
		return nil, retry, fmt.Errorf("attachment download returned HTTP %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, int64(a.Size)+1))
	if err != nil {
		return nil, true, err
	}
	if len(data) != a.Size || protocol.AttachmentType(data) != a.MediaType {
		return nil, false, errors.New("invalid downloaded attachment")
	}
	return data, false, nil
}
