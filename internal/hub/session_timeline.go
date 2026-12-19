package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"agenttether/internal/protocol"
)

const (
	timelinePageSize  = 50
	timelinePageBytes = 192 << 10
	observedEventTime = "COALESCE(json_extract(body,'$.createdAt'),0)"
)

type timelineCursor struct {
	CreatedAt int64 `json:"createdAt"`
	Seq       int64 `json:"seq"`
}

type timelinePage struct {
	LatestModel *protocol.Event  `json:"latestModel,omitempty"`
	Events      []protocol.Event `json:"events"`
	Before      *timelineCursor  `json:"before,omitempty"`
	Through     int64            `json:"through"`
	ByTime      bool             `json:"byTime,omitempty"`
}

func (s *Server) sessionTimeline(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validSessionID(id) {
		fail(w, http.StatusNotFound, "session not found")
		return
	}
	var before *timelineCursor
	if raw := r.URL.Query().Get("before"); raw != "" {
		timeText, seqText, ok := strings.Cut(raw, ".")
		at, timeErr := strconv.ParseInt(timeText, 10, 64)
		seq, seqErr := strconv.ParseInt(seqText, 10, 64)
		if !ok || timeErr != nil || seqErr != nil || at < 0 || seq <= 0 {
			fail(w, http.StatusBadRequest, "invalid timeline cursor")
			return
		}
		before = &timelineCursor{CreatedAt: at, Seq: seq}
	}
	page, err := s.readTimelinePage(r.Context(), id, before)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		fail(w, http.StatusNotFound, "session not found")
	case err != nil:
		internalError(w, err)
	case len(page.Events) > 0:
		writeSessionPage(w, r, page)
	default:
		write(w, http.StatusOK, page)
	}
}

func (s *Server) readTimelinePage(ctx context.Context, sessionID string, before *timelineCursor) (timelinePage, error) {
	page := timelinePage{Events: []protocol.Event{}}
	reference := sessionID
	existsQuery := "SELECT 1 FROM observed_sessions WHERE id=?"
	sequenceQuery := "SELECT COALESCE(MAX(seq),0) FROM observed_events WHERE session_id=?"
	pageQuery := "SELECT seq,body," + observedEventTime + " FROM observed_events WHERE session_id=?"
	order := observedEventTime + " DESC,seq DESC"
	task, managed := strings.CutPrefix(sessionID, "t-")
	if managed {
		reference = task
		existsQuery = "SELECT 1 FROM tasks WHERE id=?"
		sequenceQuery = "SELECT COALESCE(MAX(seq),0) FROM task_events WHERE task_id=?"
		page.ByTime = s.cluster != nil
		if page.ByTime {
			pageQuery = "SELECT seq,body," + observedEventTime + " FROM task_events WHERE task_id=?"
		} else {
			pageQuery = "SELECT seq,body,0 FROM task_events WHERE task_id=?"
			order = "seq DESC"
		}
		pageQuery += " AND NOT " + dispatchOriginEvent
	}
	args := []any{reference}
	if before != nil {
		if managed && !page.ByTime {
			pageQuery += " AND seq<?"
			args = append(args, before.Seq)
		} else {
			pageQuery += " AND (" + observedEventTime + ",seq)<(?,?)"
			args = append(args, before.CreatedAt, before.Seq)
		}
	}
	pageQuery += " ORDER BY " + order + " LIMIT ?"
	args = append(args, timelinePageSize+1)

	conn, finish, err := s.readConn(ctx, s.timelineReader(), "timeline")
	if err != nil {
		return page, err
	}
	defer finish()
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return page, err
	}
	defer tx.Rollback()
	var exists int
	if err = tx.QueryRowContext(ctx, existsQuery, reference).Scan(&exists); err != nil {
		return page, err
	}
	// Keep the initial page and the live sequence watermark in the same snapshot.
	// The highest sequence can belong to an older event that was replayed late.
	if before == nil {
		if err = tx.QueryRowContext(ctx, sequenceQuery, reference).Scan(&page.Through); err != nil {
			return page, err
		}
	}
	rows, err := tx.QueryContext(ctx, pageQuery, args...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	var oldest timelineCursor
	var bytes int
	for rows.Next() {
		var cursor timelineCursor
		var body string
		if err = rows.Scan(&cursor.Seq, &body, &cursor.CreatedAt); err != nil {
			return page, err
		}
		if len(page.Events) == timelinePageSize || (len(page.Events) > 0 && bytes+len(body) > timelinePageBytes) {
			page.Before = &oldest
			break
		}
		var event protocol.Event
		if err = json.Unmarshal([]byte(body), &event); err != nil {
			return page, err
		}
		event.Seq = cursor.Seq
		page.Events = append(page.Events, event)
		oldest = cursor
		bytes += len(body)
	}
	slices.Reverse(page.Events)
	if err = rows.Close(); err != nil {
		return page, err
	}
	if err = rows.Err(); err != nil {
		return page, err
	}
	// Long turns can push the model outside the first page. Keep it separate from message pagination.
	if !managed && before == nil && page.Before != nil {
		var body string
		err = tx.QueryRowContext(ctx, "SELECT body FROM observed_events WHERE session_id=? AND json_extract(body,'$.kind')='turn_model' ORDER BY "+order+" LIMIT 1", reference).Scan(&body)
		if err == nil {
			if err = json.Unmarshal([]byte(body), &page.LatestModel); err != nil {
				return page, err
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return page, err
		}
	}
	return page, nil
}
