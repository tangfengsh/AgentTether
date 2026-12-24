package hub

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

const attachmentSchema = `
CREATE TABLE IF NOT EXISTS session_attachments (
	id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL,
	project_id TEXT NOT NULL,
	issuer_id TEXT NOT NULL DEFAULT '',
	reply_id TEXT REFERENCES session_replies(id),
	ordinal INTEGER NOT NULL DEFAULT 0,
	name TEXT NOT NULL,
	media_type TEXT NOT NULL,
	body BLOB NOT NULL,
	created_at INTEGER NOT NULL,
	published INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS session_attachment_replies ON session_attachments(reply_id,ordinal);
CREATE INDEX IF NOT EXISTS session_attachment_drafts ON session_attachments(issuer_id,created_at) WHERE published=0;
`

const draftAge = 24 * time.Hour

func (s *Server) takeAttachmentSlot(w http.ResponseWriter) bool {
	select {
	case s.attachmentSlots <- struct{}{}:
		return true
	default:
		fail(w, http.StatusServiceUnavailable, "附件上传繁忙，请稍后重试")
		return false
	}
}

func readAttachmentUpload(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	if r.ContentLength > protocol.MaxAttachmentBytes {
		fail(w, http.StatusRequestEntityTooLarge, "单个附件最多 10 MB")
		return nil, false
	}
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(2 * time.Minute))
	_ = controller.SetWriteDeadline(time.Now().Add(2*time.Minute + 10*time.Second))
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, protocol.MaxAttachmentBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		fail(w, http.StatusRequestEntityTooLarge, "单个附件最多 10 MB")
		return nil, false
	}
	if err != nil || len(body) == 0 {
		fail(w, http.StatusBadRequest, "附件为空或读取失败")
		return nil, false
	}
	return body, true
}

func (s *Server) uploadAppAttachment(w http.ResponseWriter, r *http.Request) {
	session := r.PathValue("id")
	if !validSessionID(session) || !strings.HasPrefix(session, "s-") {
		fail(w, http.StatusNotFound, "本机会话不存在")
		return
	}
	ctx := r.Context()
	var project string
	var granted bool
	err := s.db.QueryRowContext(ctx, "SELECT s.project_id,"+codexReplyGranted+" FROM observed_sessions s WHERE s.id=?", session).
		Scan(&project, &granted)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		fail(w, http.StatusNotFound, "本机会话不存在")
		return
	case err != nil:
		internalError(w, err)
		return
	case !granted:
		fail(w, http.StatusForbidden, "本机会话未开启远程回复")
		return
	}
	if !s.takeAttachmentSlot(w) {
		return
	}
	defer func() { <-s.attachmentSlots }()
	body, ok := readAttachmentUpload(w, r)
	if !ok {
		return
	}
	id := "a-" + protocol.Token()
	a := protocol.Attachment{ID: id, Name: protocol.AttachmentName(r.URL.Query().Get("name")),
		MediaType: protocol.AttachmentType(body), Size: len(body)}
	now := time.Now()
	issuer := currentApp(r).ID
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		internalError(w, err)
		return
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM session_attachments WHERE published=0 AND issuer_id<>'' AND created_at<=?`, now.Add(-draftAge).UnixMilli()); err != nil {
		internalError(w, err)
		return
	}
	var count, bytes int
	err = tx.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(length(body)),0) FROM session_attachments
		WHERE issuer_id=? AND published=0`, issuer).Scan(&count, &bytes)
	if err != nil {
		internalError(w, err)
		return
	}
	if count >= 60 || bytes+len(body) > 5*protocol.MaxReplyBytes {
		fail(w, http.StatusTooManyRequests, "未发送的附件过多")
		return
	}
	insert := `INSERT INTO session_attachments(id,session_id,project_id,issuer_id,name,media_type,body,created_at)
		SELECT ?,s.id,s.project_id,?,?,?,?,? FROM observed_sessions s LEFT JOIN app_sessions a ON a.id=?
		WHERE s.id=? AND s.project_id=? AND ` + activeLocalIssuer("?7", "a") + ` AND ` + codexReplyGranted
	result, err := tx.ExecContext(ctx, insert, a.ID, issuer, a.Name, a.MediaType, body, now.UnixMilli(),
		issuer, session, project, now.UnixMilli())
	if err != nil {
		internalError(w, err)
		return
	}
	if n, _ := result.RowsAffected(); n != 1 {
		fail(w, http.StatusForbidden, "会话授权已变更")
		return
	}
	if err := tx.Commit(); err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusCreated, a)
}

func (s *Server) appAttachment(w http.ResponseWriter, r *http.Request) {
	var a protocol.Attachment
	var data []byte
	err := s.db.QueryRowContext(r.Context(), `SELECT a.name,a.media_type,a.body FROM session_attachments a
		JOIN observed_sessions s ON s.id=a.session_id
		WHERE a.id=? AND a.session_id=? AND (a.published=1 OR (a.issuer_id=? AND a.created_at>?))`,
		r.PathValue("attachment"), r.PathValue("id"), currentApp(r).ID, time.Now().Add(-draftAge).UnixMilli()).Scan(&a.Name, &a.MediaType, &data)
	serveAttachment(w, a, data, err, r.URL.Query().Get("download") == "1")
}

func serveAttachment(w http.ResponseWriter, a protocol.Attachment, data []byte, err error, download bool) {
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusNotFound, "附件不存在")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	mode := "attachment"
	if a.IsImage() && !download {
		mode = "inline"
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
	w.Header().Set("Content-Type", a.MediaType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(mode, map[string]string{"filename": a.Name}))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	_, _ = w.Write(data)
}

func (s *Server) attachmentWorker(w http.ResponseWriter, r *http.Request) (device, digest string, ok bool) {
	return s.signedWorker(w, r, "attachments")
}

func (s *Server) signedWorker(w http.ResponseWriter, r *http.Request, scope string) (device, digest string, ok bool) {
	device = r.Header.Get("X-AgentTether-Device")
	stamp := r.Header.Get("X-AgentTether-Time")
	digest = r.Header.Get("X-AgentTether-SHA256")
	sig, sigErr := protocol.Decode(r.Header.Get("X-AgentTether-Signature"))
	epoch, timeErr := strconv.ParseInt(stamp, 10, 64)
	now := time.Now().Unix()
	if !protocol.ValidDeviceID(device) || sigErr != nil || len(sig) != ed25519.SignatureSize || timeErr != nil ||
		epoch < now-60 || epoch > now+60 ||
		(r.Method == "POST" && !validSecret(digest)) || (r.Method != "POST" && digest != "") {
		fail(w, http.StatusUnauthorized, "invalid worker proof")
		return "", "", false
	}
	var key []byte
	err := s.db.QueryRowContext(r.Context(), "SELECT public_key FROM devices WHERE id=? AND revoked=0", device).Scan(&key)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		internalError(w, err)
		return "", "", false
	}
	if len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, protocol.WorkerRequestProof(scope, s.workerIdentity(), device, r.Method, r.URL.RequestURI(), stamp, digest), sig) {
		fail(w, http.StatusUnauthorized, "invalid worker proof")
		return "", "", false
	}
	return device, digest, true
}

func (s *Server) uploadObservedAttachment(w http.ResponseWriter, r *http.Request) {
	device, digest, ok := s.attachmentWorker(w, r)
	if !ok {
		return
	}
	query := r.URL.Query()
	thread, project := r.PathValue("thread"), query.Get("project")
	if !protocol.ValidID(thread) || !protocol.ValidObservationScope(project) {
		fail(w, http.StatusBadRequest, "invalid attachment scope")
		return
	}
	if !s.takeAttachmentSlot(w) {
		return
	}
	defer func() { <-s.attachmentSlots }()
	body, ok := readAttachmentUpload(w, r)
	if !ok {
		return
	}
	sum := sha256.Sum256(body)
	mediaType := protocol.AttachmentType(body)
	if protocol.Encode(sum[:]) != digest || !(protocol.Attachment{MediaType: mediaType}).IsImage() {
		fail(w, http.StatusBadRequest, "invalid observed image")
		return
	}
	session := protocol.SessionID(device, "manual", thread)
	name := protocol.AttachmentName(query.Get("name"))
	key := sha256.Sum256([]byte(session + "\x00" + project + "\x00" + name + "\x00" + digest))
	a := protocol.Attachment{ID: "n-" + protocol.Encode(key[:]), Name: name, MediaType: mediaType, Size: len(body)}
	ctx := r.Context()
	result, err := s.db.ExecContext(ctx, `INSERT INTO session_attachments(id,session_id,project_id,name,media_type,body,created_at)
		SELECT ?,?,?,?,?,?,? FROM devices d,json_each(d.projects) p WHERE d.id=? AND d.revoked=0 AND json_extract(p.value,'$.id')=?
		AND NOT EXISTS(SELECT 1 FROM session_deletions WHERE session_id=? AND state='deleted')
		ON CONFLICT(id) DO NOTHING`, a.ID, session, project, name, mediaType, body, time.Now().UnixMilli(), device, project, session)
	if err != nil {
		internalError(w, err)
		return
	}
	if n, _ := result.RowsAffected(); n == 0 {
		var existing bool
		err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM session_attachments a JOIN devices d ON d.id=?,json_each(d.projects) p
			WHERE a.id=? AND d.revoked=0 AND a.project_id=json_extract(p.value,'$.id'))
			OR EXISTS(SELECT 1 FROM session_deletions WHERE session_id=? AND state='deleted')`, device, a.ID, session).Scan(&existing)
		if err != nil {
			internalError(w, err)
			return
		}
		if !existing {
			fail(w, http.StatusForbidden, "project not authorized")
			return
		}
	}
	write(w, http.StatusCreated, a)
}

func (s *Server) workerReplyAttachment(w http.ResponseWriter, r *http.Request) {
	device, _, ok := s.attachmentWorker(w, r)
	if !ok {
		return
	}
	var a protocol.Attachment
	var data []byte
	now := time.Now().UnixMilli()
	err := s.db.QueryRowContext(r.Context(), `SELECT f.name,f.media_type,f.body FROM session_attachments f
		JOIN session_replies r ON r.id=f.reply_id JOIN observed_sessions s ON s.id=r.session_id
		LEFT JOIN app_sessions a ON a.id=r.issuer_id
		WHERE f.id=? AND r.id=? AND s.device_id=? AND s.project_id=f.project_id AND r.state IN ('sending','received')
		AND r.expires_at>? AND `+activeLocalIssuer("r.issuer_id", "a")+` AND `+codexReplyGranted,
		r.PathValue("attachment"), r.PathValue("reply"), device, now, now).Scan(&a.Name, &a.MediaType, &data)
	serveAttachment(w, a, data, err, true)
}

var errInvalidAttachments = errors.New("附件已过期、超过 24 MB，或不属于这条回复")

func bindReplyAttachments(ctx context.Context, tx *sql.Tx, reply, session, project, issuer string, ids []string, now time.Time) ([]protocol.Attachment, error) {
	var files []protocol.Attachment
	total := 0
	for i, id := range ids {
		a := protocol.Attachment{ID: id}
		err := tx.QueryRowContext(ctx, `UPDATE session_attachments SET published=1,reply_id=?,ordinal=?
			WHERE id=? AND session_id=? AND project_id=? AND issuer_id=? AND published=0 AND created_at>?
			RETURNING name,media_type,length(body)`, reply, i, id, session, project, issuer, now.Add(-draftAge).UnixMilli()).
			Scan(&a.Name, &a.MediaType, &a.Size)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errInvalidAttachments
		}
		if err != nil {
			return nil, err
		}
		total += a.Size
		if total > protocol.MaxReplyBytes {
			return nil, errInvalidAttachments
		}
		files = append(files, a)
	}
	return files, nil
}

func replyAttachments(ctx context.Context, tx *sql.Tx, id string) ([]protocol.Attachment, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id,name,media_type,length(body) FROM session_attachments WHERE reply_id=? ORDER BY ordinal`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var files []protocol.Attachment
	for rows.Next() {
		var a protocol.Attachment
		if err := rows.Scan(&a.ID, &a.Name, &a.MediaType, &a.Size); err != nil {
			return nil, err
		}
		files = append(files, a)
	}
	return files, rows.Err()
}

func publishObservedAttachments(ctx context.Context, tx *sql.Tx, session string, e *protocol.Event) error {
	if len(e.Attachments) > protocol.MaxReplyFiles {
		return errors.New("too many observed attachments")
	}
	verified := e.Attachments[:0]
	for _, file := range e.Attachments {
		a := protocol.Attachment{ID: file.ID}
		err := tx.QueryRowContext(ctx, `UPDATE session_attachments SET published=1
			WHERE id=? AND session_id=? AND project_id=? AND issuer_id=''
			RETURNING name,media_type,length(body)`, a.ID, session, e.ProjectID).Scan(&a.Name, &a.MediaType, &a.Size)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		verified = append(verified, a)
	}
	e.Attachments = verified
	return nil
}
