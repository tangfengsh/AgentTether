package worker

import (
	"agenttether/internal/protocol"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

func (w *taskWorker) skillCheck(status protocol.SkillStatus) (protocol.SkillCommand, error) {
	var cmd protocol.SkillCommand
	data, _ := json.Marshal(status)
	res, err := w.media.request(w.ctx, w.identity, "skills", http.MethodPost, protocol.WorkerSkillsPath+"/control", data)
	if err != nil {
		return cmd, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return cmd, skillHTTPError(res)
	}
	err = json.NewDecoder(res.Body).Decode(&cmd)
	return cmd, err
}

// Legacy setup and relocate commands cannot bypass review on this Worker.
func (w *taskWorker) skillAction(c protocol.SkillCommand, cfg Config, home string) error {
	pause := w.path + ".skills-paused"
	switch c.Action {
	case "import":
		return w.importLocalSkill(c, cfg, home)
	case "pause":
		return os.WriteFile(pause, nil, 0600)
	case "resume":
		if cfg.SkillDirectory == "" {
			return fmt.Errorf("请先设置同步目录")
		}
		if err := os.Remove(pause); err != nil && !os.IsNotExist(err) {
			return err
		}
	case "sync":
		if cfg.SkillDirectory == "" {
			return fmt.Errorf("请先设置同步目录")
		}
	default:
		return fmt.Errorf("无效操作")
	}
	return nil
}

func (w *taskWorker) runSkillSync() {
	var st protocol.SkillStatus
	st.Center = true
	st.DirectorySetup = true
	var actionErr string
	for w.ctx.Err() == nil {
		cfg, err := w.loadConfig()
		loaded := err == nil
		home, homeErr := os.UserHomeDir()
		if err == nil {
			err = homeErr
		}
		if err == nil {
			// Only a previously confirmed request can create this local marker.
			if pending, e := w.recoverSkillDirectory(cfg, home); pending {
				if e == nil {
					st.Review = nil
					st.SetupError = ""
					continue
				}
				st.SetupError = e.Error()
				if _, statErr := os.Stat(w.path + ".skills-confirm"); !os.IsNotExist(statErr) {
					err = e
					loaded = false
				}
			}
		}
		if err == nil {
			if st.Review != nil && (st.Review.Expires <= time.Now().UnixMilli() || st.Review.Previous != cfg.SkillDirectory) {
				st.Review = nil
			}
			if st.Directory != cfg.SkillDirectory {
				st.Revision, st.Conflicts, st.Installs, st.Local = 0, 0, nil, nil
			}
			st.Suggested = cfg.SuggestedSkillDirectory
			st.BaseDir = filepath.Join(home, "AgentTetherSkills")
			st.Directory = cfg.SkillDirectory
			_, e := os.Stat(w.path + ".skills-paused")
			st.Paused = !os.IsNotExist(e)
			st.Agents = skillAgents()
			if st.Directory == "" {
				st.Revision = 0
				st.Installs = nil
				st.Local = nil
				st.Conflicts = 0
			} else if !st.Paused {
				var dir string
				dir, err = skillDirectory(w.path, cfg.SkillDirectory, home)
				if err == nil && !sameSkillPath(cfg.SkillDirectory, dir) {
					err = fmt.Errorf("同步目录路径已变化，请重新选择")
				}
				if err == nil {
					var observation protocol.SkillStatus
					observation, err = w.syncAssignedSkills(w.ctx, cfg, home, dir)
					if err == nil || observation.Installs != nil {
						st.Revision = observation.Revision
						st.Installs = observation.Installs
						st.Local = observation.Local
					}
					files, _ := os.ReadDir(filepath.Join(skillStateDir(w.path, cfg, dir), "conflicts"))
					st.Conflicts = len(files)
				}
			}
		}
		prev := st.Error
		st.Error = actionErr
		if err != nil {
			st.Error = err.Error()
		}
		if st.Error != "" && st.Error != prev {
			log.Printf("Skill sync: %s", st.Error)
		}
		if cmd, e := w.skillCheck(st); e == nil && cmd.ID != "" && cmd.ID != st.Ack && homeErr == nil && loaded {
			st.Ack = cmd.ID
			actionErr = ""
			switch cmd.Action {
			case "compare", "confirm", "dismiss":
				st.SetupError = ""
				if err := w.reviewAction(cmd, cfg, home, &st); err != nil {
					st.SetupError = err.Error()
				}
			default:
				if e := w.skillAction(cmd, cfg, home); e != nil {
					actionErr = e.Error()
				}
			}
			continue
		}
		select {
		case <-w.ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}

func (w *taskWorker) reviewAction(c protocol.SkillCommand, cfg Config, home string, st *protocol.SkillStatus) error {
	switch c.Action {
	case "compare":
		review, _, err := w.compareSkills(c, cfg, home, nil)
		st.Review = review
		return err
	case "dismiss":
		if st.Review != nil && st.Review.ID == c.ReviewID {
			st.Review = nil
		}
		return nil
	case "confirm":
		review := st.Review
		st.Review = nil
		return w.confirmSkills(c, cfg, home, review)
	}
	return fmt.Errorf("无效的目录操作")
}
