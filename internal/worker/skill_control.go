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

// Only the local operator can enroll a populated directory. Remote setup
// creates a fresh child in a dedicated location, never scans an arbitrary path.
func (w *taskWorker) skillAction(c protocol.SkillCommand, cfg Config, home string) error {
	pause := w.path + ".skills-paused"
	switch c.Action {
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
	case "setup", "relocate":
		if c.Action == "relocate" && (cfg.SkillDirectory == "" || cfg.SkillDirectory != c.Previous) {
			return fmt.Errorf("同步目录已变化，请刷新后再试")
		}
		if c.Action == "setup" && cfg.SkillDirectory != "" {
			return fmt.Errorf("已设置目录，请在电脑上更改已有路径")
		}
		if !filepath.IsLocal(c.Folder) || !protocol.ValidSkillFolder(c.Folder) {
			return fmt.Errorf("请使用简单的文件夹名称")
		}
		base := filepath.Join(home, "AgentTetherSkills")
		if err := os.Mkdir(base, 0700); err != nil && !os.IsExist(err) {
			return err
		}
		if info, err := os.Lstat(base); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("同步根目录不可用")
		}
		root, err := canonicalDirectory(base)
		if err != nil {
			return err
		}
		dir := filepath.Join(root, c.Folder)
		// An old checkpoint would interpret an empty recreated folder as a deletion.
		if _, err := os.Lstat(skillStateDir(w.path, cfg, dir)); !os.IsNotExist(err) {
			return fmt.Errorf("该目录曾用于同步，请使用新的文件夹名称")
		}
		if cfg.SkillDirectory != "" && insideSkillDir(cfg.SkillDirectory, dir) {
			return fmt.Errorf("新目录不能位于原目录内")
		}
		if err := os.Mkdir(dir, 0700); os.IsExist(err) {
			return fmt.Errorf("该文件夹已存在，请换一个名称")
		} else if err != nil {
			return err
		}
		return ConfigureSkillDirectory(w.path, dir)
	default:
		return fmt.Errorf("无效操作")
	}
	return nil
}

func (w *taskWorker) runSkillSync() {
	var st protocol.SkillStatus
	var actionErr string
	for w.ctx.Err() == nil {
		cfg, err := w.loadConfig()
		loaded := err == nil
		home, homeErr := os.UserHomeDir()
		if err == nil {
			err = homeErr
		}
		if err == nil {
			st.BaseDir = filepath.Join(home, "AgentTetherSkills")
			st.Directory = cfg.SkillDirectory
			_, e := os.Stat(w.path + ".skills-paused")
			st.Paused = !os.IsNotExist(e)
			if st.Directory != "" && !st.Paused {
				err = w.syncSkillDirectory(w.ctx, cfg, home)
				dir := skillStateDir(w.path, cfg, st.Directory)
				if m, e := readSkillBaseline(filepath.Join(dir, "manifest.json")); e == nil {
					st.Revision = m.Revision
				}
				files, _ := os.ReadDir(filepath.Join(dir, "conflicts"))
				st.Conflicts = len(files)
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
			if e := w.skillAction(cmd, cfg, home); e != nil {
				actionErr = e.Error()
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
