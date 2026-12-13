package worker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"agenttether/internal/protocol"
)

type traeDeletion struct {
	path string
	info os.FileInfo
}

func deleteTraeSession(ctx context.Context, cfg Config, job protocol.SessionDeletion) error {
	if projectForCWD(cfg, "") != job.ProjectID {
		return errors.New("本机已停止共享 TRAE 会话")
	}
	if err := requireClosedAgent(ctx, "TRAE", "trae", "trae cn", "trae-cn"); err != nil {
		return err
	}
	paths, err := traeDBPaths()
	if err != nil {
		return errors.New("无法读取本机 TRAE 会话目录")
	}
	return deleteTraeDBSession(ctx, paths, job.ThreadID)
}

func deleteTraeDBSession(ctx context.Context, paths []string, threadID string) error {
	var targets []traeDeletion
	for _, path := range paths {
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("无法确认 TRAE 存储文件")
		}
		// Find every recognized copy before changing any database.
		found, err := updateTraeStore(ctx, path, threadID, false)
		if err != nil {
			return errors.New("无法读取 TRAE 会话或识别其存储格式")
		}
		if found {
			targets = append(targets, traeDeletion{path, info})
		}
	}
	if len(targets) == 0 {
		return errors.New("找不到本机 TRAE 原会话")
	}
	for i, target := range targets {
		info, err := os.Lstat(target.path)
		if err == nil && info.Mode().IsRegular() && os.SameFile(target.info, info) {
			var changed bool
			changed, err = updateTraeStore(ctx, target.path, threadID, true)
			if changed && err == nil {
				continue
			}
		}
		if i != 0 || errors.Is(err, errUnconfirmedDeletion) {
			return errUnconfirmedDeletion
		}
		return errors.New("本机 TRAE 存储已变化或无法写入，请重新确认")
	}
	return nil
}

func updateTraeStore(ctx context.Context, path, threadID string, apply bool) (bool, error) {
	mode := "ro"
	if apply {
		mode = "rw"
	}
	db, err := openTraeDB(path, mode)
	if err != nil {
		return false, err
	}
	defer db.Close()
	var payload []byte
	err = db.QueryRowContext(ctx, traePayloadQuery, traeTranscriptKey).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var storage map[string]json.RawMessage
	if err := json.Unmarshal(payload, &storage); err != nil {
		return false, err
	}
	var key string
	for p := range storage {
		if strings.EqualFold(p, "list") {
			if key != "" {
				return false, errors.New("ambiguous TRAE session list")
			}
			key = p
		}
	}
	if key == "" {
		return false, errors.New("unrecognized TRAE session list")
	}
	var list []json.RawMessage
	if err := json.Unmarshal(storage[key], &list); err != nil {
		return false, err
	}
	remaining := make([]json.RawMessage, 0, len(list))
	for _, raw := range list {
		var item struct{ SessionID string }
		if err := json.Unmarshal(raw, &item); err != nil {
			return false, err
		}
		if item.SessionID == "" || agentTranscriptID(protocol.AgentTrae, item.SessionID) != threadID {
			remaining = append(remaining, raw)
		}
	}
	if len(remaining) == len(list) || !apply {
		return len(remaining) != len(list), nil
	}
	storage[key], err = json.Marshal(remaining)
	if err != nil {
		return false, err
	}
	data, err := json.Marshal(storage)
	if err != nil {
		return false, err
	}
	result, err := db.ExecContext(ctx, `UPDATE ItemTable SET value=
		CASE WHEN typeof(value)='blob' THEN CAST(?1 AS BLOB) ELSE ?1 END
		WHERE key=?2 AND CAST(value AS BLOB)=?3`, string(data), traeTranscriptKey, payload)
	if err != nil {
		return false, errUnconfirmedDeletion
	}
	n, err := result.RowsAffected()
	return n == 1, err
}
