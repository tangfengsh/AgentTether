package worker

import (
	"agenttether/internal/protocol"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

type skillReviewRejected struct{ error }

// A receipt contains no file data. Save it before submitting, so losing the
// HTTP response cannot install new assignments in the old directory.
type skillConfirmation struct {
	Owner, ID, Directory, Previous string
	Sources                        map[string]string
}

func (w *taskWorker) commitSkillDirectory(cfg Config, home string, c protocol.SkillCommand, changes []protocol.SkillChange, sources map[string]string) error {
	pending := skillConfirmation{Owner: replyOwner(cfg), ID: c.ID, Directory: c.Folder, Previous: c.Previous, Sources: sources}
	if err := writeLocalUpdate(w.path+".skills-confirm", pending); err != nil {
		return err
	}
	upload := protocol.SkillUpload{Space: protocol.SharedSkillCatalog, Revision: c.Base, ConfirmID: c.ID, Changes: changes}
	return w.finishSkillDirectory(cfg, home, pending, upload)
}

func (w *taskWorker) recoverSkillDirectory(cfg Config, home string) (bool, error) {
	data, err := os.ReadFile(w.path + ".skills-confirm")
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	var pending skillConfirmation
	if json.Unmarshal(data, &pending) != nil || !protocol.ValidDeviceID(pending.ID) || pending.Owner != replyOwner(cfg) {
		return true, errors.New("Skill 目录确认记录与当前 Worker 不符")
	}
	upload := protocol.SkillUpload{Space: protocol.SharedSkillCatalog, ConfirmID: pending.ID, CheckReceipt: true}
	return true, w.finishSkillDirectory(cfg, home, pending, upload)
}

func (w *taskWorker) finishSkillDirectory(cfg Config, home string, pending skillConfirmation, upload protocol.SkillUpload) error {
	journal := w.path + ".skills-confirm"
	if _, err := w.requestSkillManifest(w.ctx, &upload, protocol.SkillManifest{}); err != nil {
		var rejected *skillReviewRejected
		if errors.As(err, &rejected) {
			return errors.Join(err, os.Remove(journal))
		}
		return err
	}
	if err := w.activateSkillDirectory(cfg, home, pending); err != nil {
		return err
	}
	return os.Remove(journal)
}

func (w *taskWorker) activateSkillDirectory(cfg Config, home string, pending skillConfirmation) error {
	// Reload after the network round trip to preserve unrelated settings.
	latest, err := Load(w.path)
	if err != nil {
		return err
	}
	if replyOwner(latest) != replyOwner(cfg) || replyOwner(latest) != pending.Owner {
		return errors.New("Worker 身份已变化，未切换目录")
	}
	if latest.SkillGeneration == pending.ID && latest.SkillDirectory == pending.Directory {
		return nil
	}
	if latest.SkillDirectory != pending.Previous {
		return errors.New("当前 Skill 目录已变化，未切换目录")
	}
	dir, exists, err := reviewSkillPath(w.path, home, pending.Directory)
	if err != nil || !sameSkillPath(dir, pending.Directory) {
		return errors.New("已确认的目录路径已变化，保留原设置")
	}
	if !exists {
		if err = os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	root, err := skillDirectory(w.path, dir, home)
	if err != nil || !sameSkillPath(root, dir) {
		return errors.New("无法安全打开已确认的 Skill 目录")
	}
	next := latest
	next.SuggestedSkillDirectory = ""
	if !sameSkillPath(dir, latest.SkillDirectory) || latest.SkillDirectory == "" {
		next.SkillGeneration = pending.ID
		next.SkillDirectory = dir
		if latest.SkillDirectory != "" {
			dest := skillStateDir(w.path, next, dir)
			if err := carrySkillView(w.path, home, latest, dest); err != nil {
				return err
			}
		}
	}
	if len(pending.Sources) > 0 {
		state := skillStateDir(w.path, next, dir)
		base, err := readSkillBaseline(filepath.Join(state, "manifest.json"))
		if err != nil {
			return err
		}
		layout, err := readSkillLayout(state, base)
		if err != nil {
			return err
		}
		if layout.Originals == nil {
			layout.Originals = map[string]string{}
		}
		for name, sum := range pending.Sources {
			if !protocol.ValidSkillName(name) || !protocol.ValidDeviceID(sum) {
				return errors.New("本机对比记录无效")
			}
			if kind := layout.Locations[name]; kind == "" || kind == "private" {
				layout.Locations[name] = "private"
				layout.Originals[name] = sum
			}
		}
		if err := layout.save(state); err != nil {
			return err
		}
	}
	return Save(w.path, next)
}
