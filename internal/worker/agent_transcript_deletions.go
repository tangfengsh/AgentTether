package worker

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"agenttether/internal/protocol"
)

func deleteAgentTranscript(ctx context.Context, cfg Config, job protocol.SessionDeletion) error {
	var sourcePath string
	for _, source := range agentTranscriptSources() {
		if source.agent == job.Agent {
			sourcePath = source.path
			break
		}
	}
	root, err := os.OpenRoot(sourcePath)
	if err != nil {
		return errors.New("找不到本机 Agent 会话目录")
	}
	defer root.Close()
	var name, session, cwd string
	var original os.FileInfo
	err = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() && strings.Contains(path, "/") {
			return fs.SkipDir
		}
		if !entry.Type().IsRegular() || filepath.Ext(path) != ".jsonl" || !strings.Contains(path, "/") {
			return nil
		}
		id := strings.TrimSuffix(entry.Name(), ".jsonl")
		if !protocol.ValidID(id) || agentTranscriptID(job.Agent, id) != job.ThreadID {
			return nil
		}
		if name != "" {
			return errors.New("本机找到多个同 ID 会话，无法确认删除范围")
		}
		name, session = filepath.FromSlash(path), id
		original, cwd, err = inspectAgentTranscript(ctx, root, name, id, job.Agent)
		return err
	})
	if err != nil || name == "" {
		return errors.New("无法确认本机 Agent 会话文件或其存储格式")
	}
	if projectForCWD(cfg, cwd) != job.ProjectID {
		return errors.New("会话已离开本机共享范围")
	}
	if job.Agent == protocol.AgentClaudeCode {
		binary := claudeBinary()
		if binary == "" {
			return errors.New("本机缺少 Claude Code CLI，无法确认这条会话已关闭")
		}
		// Running the listing from the config's parent also supports deleted workspaces.
		active, err := claudeSessionActive(ctx, binary, filepath.Dir(root.Name()), session)
		if err != nil {
			return err
		}
		if active {
			return errors.New("请先关闭本机正在打开的 Claude Code 会话")
		}
	} else if err := requireClosedAgent(ctx, "WorkBuddy", "workbuddy"); err != nil {
		return err
	}

	current, err := root.Lstat(name)
	if err != nil || !os.SameFile(original, current) || !current.Mode().IsRegular() ||
		current.Size() != original.Size() || !current.ModTime().Equal(original.ModTime()) || ctx.Err() != nil {
		return errors.New("本机会话刚刚发生变化，请刷新后再确认")
	}
	if err := root.Remove(name); err != nil {
		return errors.New("本机会话文件仍在使用或无法删除")
	}
	// Claude Code keeps this transcript's tool results and subagents alongside it.
	if job.Agent == protocol.AgentClaudeCode {
		if err := root.RemoveAll(strings.TrimSuffix(name, ".jsonl")); err != nil {
			return errUnconfirmedDeletion
		}
	}
	return nil
}

func inspectAgentTranscript(ctx context.Context, root *os.Root, name, id, agent string) (os.FileInfo, string, error) {
	file, err := root.Open(name)
	if err != nil {
		return nil, "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, "", err
	}
	if !info.Mode().IsRegular() {
		return nil, "", errors.New("session transcript is not a regular file")
	}
	reader := bufio.NewReaderSize(file, 64<<10)
	var cwd string
	var found bool
	for {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		line, _, err := rolloutLine(reader)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, "", err
		}
		var record transcriptRecord
		if json.Unmarshal(line, &record) != nil || record.IsMeta || record.IsSidechain || (record.SessionID != "" && record.SessionID != id) {
			continue
		}
		if filepath.IsAbs(record.CWD) {
			cwd = record.CWD
		}
		if !found {
			found = len(transcriptEvents(agent, record)) != 0
		}
	}
	if !found {
		return nil, "", errors.New("empty or unrecognized transcript")
	}
	return info, cwd, nil
}

func requireClosedAgent(ctx context.Context, displayName string, processes ...string) error {
	names, err := localProcessNames(ctx)
	if err != nil {
		return errors.New("无法确认本机 " + displayName + " 已退出")
	}
	for _, name := range names {
		name = strings.TrimSuffix(strings.ToLower(filepath.Base(strings.TrimSpace(name))), ".exe")
		for _, process := range processes {
			if name == process || strings.HasPrefix(name, process+" helper") {
				return errors.New("请先退出执行电脑上的 " + displayName + "，再删除会话")
			}
		}
	}
	return nil
}

func localProcessNames(ctx context.Context) ([]string, error) {
	if runtime.GOOS != "windows" {
		output, err := exec.CommandContext(ctx, "/bin/ps", "-A", "-o", "comm=").Output()
		return strings.Split(string(output), "\n"), err
	}
	output, err := exec.CommandContext(ctx, "tasklist.exe", "/FO", "CSV", "/NH").Output()
	if err != nil {
		return nil, err
	}
	reader := csv.NewReader(strings.NewReader(string(output)))
	reader.FieldsPerRecord = 5
	rows, err := reader.ReadAll()
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row[0])
	}
	return names, nil
}
