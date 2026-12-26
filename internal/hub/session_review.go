package hub

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"agenttether/internal/protocol"
)

type pendingSessionDiff struct {
	read   protocol.SessionDiffRead
	leased time.Time
	result chan protocol.SessionDiff
}

const sessionDiffWait = 25 * time.Second

func (s *Server) reviewTarget(ctx context.Context, session string) (string, protocol.SessionDiffRead, error) {
	read := protocol.SessionDiffRead{ID: "diff-" + protocol.Token()}
	var device string
	if task, managed := strings.CutPrefix(session, "t-"); managed {
		read.TaskID = task
		// Old Workers reject the combined scope instead of falling back to
		// the original project for a task with no recorded review context.
		if protocol.MemberTask(task) {
			read.ThreadID = protocol.SharedReviewScope
		}
		err := s.reader().QueryRowContext(ctx, `SELECT d.id,t.project_id FROM tasks t
			JOIN devices d ON d.id=t.device_id AND d.revoked=0 WHERE t.id=?`, task).Scan(&device, &read.ProjectID)
		return device, read, err
	}
	err := s.reader().QueryRowContext(ctx, `SELECT d.id,s.project_id,s.native_id,`+observedAgent+` FROM observed_sessions s
		JOIN devices d ON d.id=s.device_id AND d.revoked=0 WHERE s.id=?`, session).
		Scan(&device, &read.ProjectID, &read.ThreadID, &read.Agent)
	return device, read, err
}

func (s *Server) sessionDiff(w http.ResponseWriter, r *http.Request) {
	s.readSessionDiff(w, r, nil)
}

func (s *Server) readSessionDiff(w http.ResponseWriter, r *http.Request, stillAllowed func() bool) {
	s.requestReview(w, r, nil, stillAllowed)
}

func (s *Server) sessionTool(w http.ResponseWriter, r *http.Request) {
	var input protocol.WorkspaceRequest
	if !readRequest(w, r, &input) {
		return
	}
	if !input.Valid() {
		fail(w, 400, "invalid workspace request")
		return
	}
	s.requestReview(w, r, &input, nil)
}

func (s *Server) requestReview(w http.ResponseWriter, r *http.Request, tool *protocol.WorkspaceRequest, stillAllowed func() bool) {
	session := r.PathValue("id")
	if !validSessionID(session) {
		fail(w, http.StatusNotFound, "session not found")
		return
	}
	device, read, err := s.reviewTarget(r.Context(), session)
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusNotFound, "session not found")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	if tool != nil {
		if protocol.MemberTask(read.TaskID) {
			fail(w, 403, "workspace_denied")
			return
		}
		login := sha256.Sum256([]byte("workspace\x00" + currentApp(r).ID))
		read.Login = protocol.Encode(login[:])
		read.Tool = tool
	}
	pending := s.queueSessionDiff(w, device, read)
	if pending == nil {
		return
	}
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(sessionDiffWait + 5*time.Second))
	defer func() {
		s.mu.Lock()
		if s.sessionDiffReads[device] == pending {
			delete(s.sessionDiffReads, device)
		}
		s.mu.Unlock()
	}()
	s.requestWorkerTakeover(device)
	timer := time.NewTimer(sessionDiffWait)
	defer timer.Stop()
	select {
	case diff := <-pending.result:
		if stillAllowed != nil && !stillAllowed() {
			denyMember(w, r)
			return
		}
		if diff.Error != "" {
			fail(w, http.StatusConflict, diff.Error)
			return
		}
		if tool != nil {
			if diff.Result == nil {
				fail(w, http.StatusConflict, "review_diff_update")
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			write(w, http.StatusOK, diff.Result)
			return
		}
		diff.Result = nil
		write(w, http.StatusOK, diff)
	case <-timer.C:
		fail(w, http.StatusGatewayTimeout, "review_diff_timeout")
	case <-r.Context().Done():
	}
}

func (s *Server) queueSessionDiff(w http.ResponseWriter, device string, read protocol.SessionDiffRead) *pendingSessionDiff {
	s.mu.Lock()
	defer s.mu.Unlock()
	online := s.online[device] != nil
	switch {
	case online && !s.workerSessionDiffs[device]:
		fail(w, http.StatusConflict, "review_diff_update")
	case !online && !s.workerOnStandby(device):
		reason := "review_diff_offline"
		if s.workerOnlineOnPeer(device) {
			reason = "review_diff_peer"
		}
		fail(w, http.StatusServiceUnavailable, reason)
	case s.sessionDiffReads[device] != nil || len(s.sessionDiffReads) >= 16:
		fail(w, http.StatusTooManyRequests, "review_diff_busy")
	default:
		job := &pendingSessionDiff{read: read, result: make(chan protocol.SessionDiff, 1)}
		s.sessionDiffReads[device] = job
		return job
	}
	return nil
}

// The connection already holds the Hub mutex. A short lease allows recovery
// if a Worker loses its connection before uploading the read-only result.
func (s *Server) takeSessionDiff(device string) *protocol.SessionDiffRead {
	job := s.sessionDiffReads[device]
	now := time.Now()
	if job == nil || now.Before(job.leased) {
		return nil
	}
	job.leased = now.Add(12 * time.Second)
	// Never re-offer an interactive operation after a lost acknowledgement.
	if job.read.Tool != nil {
		job.leased = now.Add(sessionDiffWait + time.Second)
	}
	return &job.read
}

func (s *Server) receiveSessionDiff(w http.ResponseWriter, r *http.Request) {
	device, digest, ok := s.signedWorker(w, r, protocol.SessionDiffProof)
	if !ok {
		return
	}
	s.mu.Lock()
	job := s.sessionDiffReads[device]
	matches := job != nil && job.read.ID == r.PathValue("read") && !job.leased.IsZero()
	s.mu.Unlock()
	if !matches {
		fail(w, http.StatusNotFound, "diff request is no longer active")
		return
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(10 * time.Second))
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, protocol.MaxDiffResponse))
	var diff protocol.SessionDiff
	sum := sha256.Sum256(body)
	if err != nil || protocol.Encode(sum[:]) != digest || json.Unmarshal(body, &diff) != nil ||
		len(diff.Patch) > protocol.MaxDiffPatch || len(diff.Base) > 64 || len(diff.Untracked) > protocol.MaxDiffUntracked || len(diff.Error) > 64 {
		fail(w, http.StatusBadRequest, "invalid diff result")
		return
	}
	s.mu.Lock()
	if s.sessionDiffReads[device] == job {
		delete(s.sessionDiffReads, device)
		job.result <- diff
	}
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}
