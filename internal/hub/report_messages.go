package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"agenttether/internal/protocol"
)

var (
	messageReportURL     = regexp.MustCompile(`(?i)\bhttp://(?:localhost|\[[a-f0-9:]+\]|(?:[0-9]{1,3}\.){3}[0-9]{1,3}):[0-9]+[^\s<>\[\]()（）。，、；！？"'\x60]*`)
	messageVisualization = regexp.MustCompile("\ue200visualize\ue202([^\ue201\r\n]+)\ue201")
)

const fileReferencePrefix = `(?:file://(?:localhost)?/|[A-Za-z]:[/\\]|/|\.{1,2}[/\\])`

var (
	messageFileLink  = regexp.MustCompile(`\[([^\]\r\n]+)\]\((?:<([^<>\r\n]+)>|([^()\r\n]+))\)`)
	messageBareFile  = regexp.MustCompile(`(?i)(?:^|[\s(<"'（【：，；])((?:` + fileReferencePrefix + `)[^\s<>\[\]()（）。，、；！？"'\x60]*\.[A-Za-z0-9]{1,16}(?::[0-9]+(?::[0-9]+)?|#[^\s<>\[\]()（）。，、；！？"'\x60]+)?)`)
	messageCodeFile  = regexp.MustCompile(`(?i)\x60(` + fileReferencePrefix + `[^\r\n\x60]+)\x60`)
	messageAngleFile = regexp.MustCompile(`(?i)<(` + fileReferencePrefix + `[^<>\r\n]+)>`)
)

type messageFileReference struct {
	raw, title string
	target     *url.URL
}

func messageFiles(text string) []messageFileReference {
	var files []messageFileReference
	seen := map[string]bool{}
	add := func(raw, title string) {
		raw = strings.TrimSpace(raw)
		target, err := protocol.SessionFileReportURL(raw, nil)
		if err != nil || seen[target.RequestURI()] {
			return
		}
		seen[target.RequestURI()] = true
		files = append(files, messageFileReference{raw: raw, title: title, target: target})
	}
	for _, match := range messageFileLink.FindAllStringSubmatch(text, -1) {
		add(match[2]+match[3], match[1])
	}
	for _, match := range messageCodeFile.FindAllStringSubmatch(text, -1) {
		add(match[1], "")
	}
	for _, match := range messageAngleFile.FindAllStringSubmatch(text, -1) {
		add(match[1], "")
	}
	for _, match := range messageBareFile.FindAllStringSubmatch(text, -1) {
		add(match[1], "")
	}
	return files
}

func (s *Server) reportFromMessage(ctx context.Context, session string, seq int64, source protocol.LocalReportRead) (bool, error) {
	query := `SELECT body FROM observed_events WHERE session_id=? AND seq=?`
	if task, managed := strings.CutPrefix(session, "t-"); managed {
		session = task
		query = `SELECT body FROM task_events WHERE task_id=? AND seq=?`
	}
	var body []byte
	err := s.reader().QueryRowContext(ctx, query, session, seq).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var event protocol.Event
	if err := json.Unmarshal(body, &event); err != nil {
		return false, err
	}
	if event.Kind != "output" && event.Kind != "progress" {
		return false, nil
	}
	if source.FileScope != nil {
		requested, err := source.Resource(source.URL)
		if err != nil {
			return false, nil
		}
		for _, ref := range messageFiles(event.Text) {
			if ref.target.RequestURI() == requested.RequestURI() {
				return true, nil
			}
		}
		return false, nil
	}
	if source.Artifact != "" {
		for _, match := range messageVisualization.FindAllStringSubmatch(event.Text, -1) {
			var marker struct{ Path string }
			if json.Unmarshal([]byte(match[1]), &marker) == nil && marker.Path == source.Artifact {
				return true, nil
			}
		}
		return false, nil
	}
	for _, raw := range messageReportURL.FindAllString(event.Text, -1) {
		target, err := protocol.MessageReportURL(strings.TrimRight(raw, ".,;!?"))
		if err == nil && target.String() == source.URL {
			return true, nil
		}
	}
	return false, nil
}
