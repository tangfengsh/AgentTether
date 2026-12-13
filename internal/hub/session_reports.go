package hub

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"strconv"
	"strings"

	"agenttether/internal/protocol"
)

const reportEventPage = 32

type sessionReport struct {
	Seq       int64                `json:"seq"`
	CreatedAt int64                `json:"createdAt"`
	Title     string               `json:"title,omitempty"`
	URL       string               `json:"url,omitempty"`
	Artifact  string               `json:"artifact,omitempty"`
	LocalFile string               `json:"localFile,omitempty"`
	File      *protocol.Attachment `json:"file,omitempty"`
}

type sessionReportPage struct {
	Items      []sessionReport `json:"items"`
	NextBefore int64           `json:"nextBefore,omitempty"`
}

func (s *Server) sessionReports(w http.ResponseWriter, r *http.Request) {
	session := r.PathValue("id")
	var before int64
	var err error
	if raw := r.URL.Query().Get("before"); raw != "" {
		before, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || before <= 0 {
			fail(w, http.StatusBadRequest, "invalid report cursor")
			return
		}
	}
	if !validSessionID(session) {
		fail(w, http.StatusNotFound, "session not found")
		return
	}
	ctx := r.Context()
	if _, err := s.localReportDevice(ctx, session); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			fail(w, http.StatusNotFound, "session not found")
		} else {
			internalError(w, err)
		}
		return
	}
	from := "observed_events WHERE session_id=?1"
	if task, managed := strings.CutPrefix(session, "t-"); managed {
		from, session = "task_events WHERE task_id=?1", task
	}
	const text = "lower(json_extract(body,'$.text'))"
	rows, err := s.sessionReader().QueryContext(ctx, "SELECT seq,body FROM "+from+` AND (?2=0 OR seq<?2) AND (
		(json_extract(body,'$.kind') IN ('output','progress') AND (
			instr(`+text+`,'http://localhost:') OR instr(`+text+`,'http://127.0.0.1:') OR
			instr(`+text+`,'http://0.0.0.0:') OR instr(`+text+`,'http://[::1]:') OR instr(`+text+`,?3) OR
			instr(`+text+`,'](') OR instr(`+text+`,'/') OR instr(`+text+`,char(92))
		)) OR EXISTS (SELECT 1 FROM json_each(body,'$.attachments') AS a
			WHERE lower(json_extract(a.value,'$.name')) GLOB '*.pdf' OR lower(json_extract(a.value,'$.name')) GLOB '*.htm' OR
			lower(json_extract(a.value,'$.name')) GLOB '*.html' OR lower(json_extract(a.value,'$.name')) GLOB '*.md' OR
			lower(json_extract(a.value,'$.name')) GLOB '*.markdown')
	) ORDER BY seq DESC LIMIT ?4`, session, before, "\ue200visualize\ue202", reportEventPage+1)
	if err != nil {
		internalError(w, err)
		return
	}
	defer rows.Close()
	page := sessionReportPage{Items: []sessionReport{}}
	seen := map[string]bool{}
	var cursor int64
	for count := 0; rows.Next(); count++ {
		if count == reportEventPage {
			page.NextBefore = cursor
			break
		}
		var raw []byte
		var event protocol.Event
		if err := rows.Scan(&cursor, &raw); err != nil {
			internalError(w, err)
			return
		}
		if err := json.Unmarshal(raw, &event); err != nil {
			internalError(w, err)
			return
		}
		for _, report := range reportsInEvent(cursor, event) {
			key := report.URL
			if report.Artifact != "" {
				key = report.Artifact
			} else if report.LocalFile != "" {
				key = report.LocalFile
			} else if report.File != nil {
				key = report.File.ID
			}
			if !seen[key] {
				page.Items = append(page.Items, report)
				seen[key] = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		internalError(w, err)
		return
	}
	write(w, http.StatusOK, page)
}

func reportsInEvent(seq int64, e protocol.Event) []sessionReport {
	var reports []sessionReport
	add := func(item sessionReport) {
		runes := []rune(strings.Join(strings.Fields(item.Title), " "))
		item.Title = string(runes[:min(len(runes), 160)])
		item.Seq, item.CreatedAt = seq, e.CreatedAt
		reports = append(reports, item)
	}
	if e.Kind == "output" || e.Kind == "progress" {
		for _, marker := range messageVisualization.FindAllStringSubmatch(e.Text, 8) {
			var v struct{ Path, Title string }
			if json.Unmarshal([]byte(marker[1]), &v) == nil {
				if _, err := protocol.ArtifactReportURL(v.Path); err == nil {
					if strings.TrimSpace(v.Title) == "" {
						v.Title = path.Base(strings.ReplaceAll(v.Path, `\`, "/"))
					}
					add(sessionReport{Title: v.Title, Artifact: v.Path})
				}
			}
		}
		for _, match := range messageReportURL.FindAllStringIndex(e.Text, 12) {
			raw := strings.TrimRight(e.Text[match[0]:match[1]], ".,;!?")
			if target, err := protocol.MessageReportURL(raw); err == nil {
				add(sessionReport{Title: reportLinkTitle(e.Text[:match[0]], raw), URL: target.String()})
			}
		}
		for _, file := range messageFiles(e.Text) {
			title := file.title
			if title == "" {
				title = path.Base(file.target.Path)
			}
			add(sessionReport{Title: title, LocalFile: file.raw})
		}
	}
	for _, file := range e.Attachments {
		switch strings.ToLower(path.Ext(file.Name)) {
		case ".pdf", ".html", ".htm", ".md", ".markdown":
			copy := file
			add(sessionReport{Title: copy.Name, File: &copy})
		}
	}
	return reports
}

func reportLinkTitle(prefix, fallback string) string {
	prefix = strings.TrimSuffix(prefix, "<")
	bracket, named := strings.CutSuffix(prefix, "](")
	if named {
		if start := strings.LastIndexByte(bracket, '['); start >= 0 {
			if title := strings.TrimSpace(bracket[start+1:]); title != "" && !strings.ContainsAny(title, "\r\n]") {
				return title
			}
		}
	}
	return fallback
}
