package worker

import (
	"context"
	"errors"
	"log"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"agenttether/internal/codex"
	"agenttether/internal/protocol"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type activeTask struct {
	id       string
	controls chan protocol.Control
	workflow bool
}

type taskWorker struct {
	tools                 workspaceTools
	ctx                   context.Context
	path                  string
	identity              Config
	active                *activeTask // owned by the connection loop across reconnects
	outbox                *outbox
	wake                  chan struct{}
	failures              chan string
	executions            sync.WaitGroup
	actingOnSession       atomic.Bool
	deletingSession       atomic.Bool
	replying              atomic.Bool
	decidingDesktop       atomic.Bool
	readingProjectFolders atomic.Bool
	projectFolders        atomic.Pointer[protocol.ProjectFolderPage]
	localReportReads      atomic.Int32
	localReportJobs       sync.Map
	readingSessionDiff    atomic.Bool
	claudeStops           atomic.Pointer[claudeStopReport]
	newClaudeQuestion     bool // owned by observeAgentTranscripts
	activeTextReplies     sync.Map
	media                 attachmentTransport
	claudeModels          atomic.Pointer[[]protocol.CodexModel]
	deferClaudeModels     bool // owned by the connection loop
	models                atomic.Pointer[[]protocol.CodexModel]
	localCodex            atomic.Pointer[codex.LocalAppServer]
	codexService          atomic.Pointer[codexServiceCheck]
	codexRuntime          atomic.Pointer[protocol.CodexRuntime]
	updater               *workerUpdater
	route                 workerAddress
	nextHub               string
	taskReport            string
	replyReceiptPoll      time.Time
}

func (w *taskWorker) serveConnection(ctx context.Context, conn *websocket.Conn, ready protocol.Message) error {
	w.deferClaudeModels = false
	connection, stop := context.WithCancel(ctx)
	defer stop()
	switchTo := make(chan string, 1)
	if ready.HubPair != nil {
		w.replyReceiptPoll = time.Time{}
		// Stop probing on reconnect and join outstanding probes before Run returns.
		w.executions.Go(func() { w.watchStandby(connection, ready, switchTo) })
	}
	connectedAt := time.Now()
	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()
	poll := time.NewTicker(300 * time.Millisecond)
	defer poll.Stop()
	if err := w.synchronize(ctx, conn, ready); err != nil {
		return err
	}
	w.recordServiceConnection(nil)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case node := <-switchTo:
			if w.replying.Load() || w.deletingSession.Load() || w.actingOnSession.Load() || w.decidingDesktop.Load() || w.localReportReads.Load() != 0 || w.readingSessionDiff.Load() {
				continue
			}
			if node == protocol.HomeHub && (w.active != nil || time.Since(connectedAt) < 20*time.Second) {
				continue
			}
			w.nextHub = node
			return errSwitchHub
		case failed := <-w.failures:
			if w.active != nil && w.active.id == failed {
				w.active = nil
				return errors.New("local task event could not be made durable")
			}
		case <-keepalive.C:
			projects, agents, err := w.presence(ctx)
			if err != nil {
				return err
			}
			if err := heartbeat(ctx, conn, projects, agents); err != nil {
				return err
			}
		case <-poll.C:
			if err := w.synchronize(ctx, conn, ready); err != nil {
				return err
			}
		case <-w.wake:
			if err := w.synchronize(ctx, conn, ready); err != nil {
				return err
			}
		}
	}
}

func (w *taskWorker) notify() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *taskWorker) synchronize(ctx context.Context, conn *websocket.Conn, ready protocol.Message) error {
	events, through, more, err := w.outbox.batch(ctx)
	if err != nil {
		return err
	}
	var activeID string
	if w.active != nil {
		activeID = w.active.id
	}
	request, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	deleting := w.deletingSession.Load()
	msg := protocol.Message{
		Type: "task_sync", Events: events, ActiveTaskID: activeID, ReplayDone: !more,
		ReplyInbox: ready.ReplyInbox, PollReply: !deleting && !w.replying.Load(), ReplyEfforts: true,
		PollProjectCreation: true, PollSessionAction: !deleting && !w.actingOnSession.Load(),
		PollProjectFolders: !w.readingProjectFolders.Load(), ProjectFolders: w.projectFolders.Load(),
		PollSessionDiff:     ready.SessionDiffs && !w.readingSessionDiff.Load(),
		PollDesktopDecision: !deleting && !w.decidingDesktop.Load(), SessionDeletes: ready.SessionDeletes,
		CodexService: w.codexServiceState(),
		CodexRuntime: w.codexRuntime.Load(),
	}
	msg.PollSessionDeletion = ready.SessionDeletes && msg.PollReply && msg.PollSessionAction && msg.PollDesktopDecision
	if ready.LocalReports {
		msg.LocalReportSlots = protocol.MaxLocalReportReads - int(w.localReportReads.Load())
	}
	paired := ready.HubPair != nil
	if paired || ready.WorkflowTasks {
		msg.TaskReceipts, err = w.outbox.pairTaskReceipts(request, replyOwner(w.identity), activeID, w.taskReport, events)
		if err != nil {
			return err
		}
	}
	if paired {
		for i, r := range msg.TaskReceipts {
			if ready.WorkflowTasks && r.State == "completed" && r.Dispatch.Workflow != nil && (r.Dispatch.Workflow.Role == protocol.WorkflowDevelop || r.Dispatch.Workflow.Seed && r.Dispatch.Workflow.OriginalBase != "") {
				msg.TaskReceipts[i].BundleAvailable = w.canRestoreWorkflowBundle(request, r.Dispatch)
			}
		}
		msg.PollReplyReceipts = !more && time.Since(w.replyReceiptPoll) >= 12*time.Second
	}
	var candidate *updateHandoff
	if ready.WorkerUpdates && w.updater != nil {
		candidate = w.updater.ready.Load()
		msg.DrainForUpdate = candidate != nil || w.updater.trialPending()
	}
	for _, e := range events {
		if !ready.ReplyInbox && protocol.ReplyDeliveryEvent(e.Kind) && e.Kind != "reply_result" {
			return errors.New("Hub version cannot acknowledge pending reply receipts")
		}
		if !ready.ReplyWriterWait && e.IsCodexWriterWait() {
			return errors.New("Hub version cannot acknowledge a queued Codex reply")
		}
		if !ready.SessionDeletes && e.Kind == protocol.SessionDeletionResult {
			return errors.New("Hub version cannot acknowledge pending session deletion")
		}
	}
	stopReport := w.claudeStops.Load()
	if stopReport != nil && time.Since(stopReport.checkedAt) < 12*time.Second {
		msg.ClaudeStops = &stopReport.targets
		questions, err := w.outbox.claudeQuestionTargets(request, w.identity, stopReport.questions)
		if err != nil {
			return err
		}
		msg.ClaudeQuestions = &questions
	}
	for _, e := range events {
		if e.NativeSessionID == "" && e.Kind != protocol.ProjectCreatedEvent {
			continue
		}
		cfg, err := w.loadConfig()
		if err != nil {
			return err
		}
		msg.RefreshProjects = true
		msg.Projects, err = w.advertisedProjects(request, cfg)
		if err != nil {
			return err
		}
		msg.Events = make([]protocol.Event, 0, len(events))
		for _, item := range events {
			if item.NativeSessionID == "" || protocol.ReplyDeliveryEvent(item.Kind) ||
				item.Kind == "session_action_result" || item.Kind == protocol.SessionDeletionResult || cfg.sharesObservation(item) {
				msg.Events = append(msg.Events, item)
			}
		}
		break
	}
	if len(msg.Events) == 0 {
		msg.CodexModels = w.models.Load()
		if ready.TeamWorkflows && !w.deferClaudeModels {
			msg.ClaudeModels = w.claudeModels.Load()
		}
	}
	if err := wsjson.Write(request, conn, msg); err != nil {
		return err
	}
	var reply protocol.Message
	if err := wsjson.Read(request, conn, &reply); err != nil {
		return err
	}
	if reply.Type != "task_sync_ack" {
		return errors.New("invalid task sync response")
	}
	if id := reply.RestoreWorkflowBundle; id != "" {
		// This response requests the artifact before acknowledging the event batch.
		// Keep the original completion in the outbox until the next normal ACK.
		for _, r := range msg.TaskReceipts {
			if r.BundleAvailable && r.Dispatch.TaskID == id && w.canRestoreWorkflowBundle(ctx, r.Dispatch) {
				var base, candidate string
				var content []byte
				if err := w.outbox.db.QueryRowContext(ctx, "SELECT base,candidate,content FROM workflow_bundle_cache WHERE owner=? AND task_id=?", replyOwner(w.identity), id).Scan(&base, &candidate, &content); err != nil {
					return err
				}
				if !protocol.ValidWorkflowCommit(base) || !protocol.ValidWorkflowCommit(candidate) {
					return errors.New("invalid saved workflow bundle")
				}
				// One attempt per sync lets the ordinary connection loop change routes.
				_, _, err := w.tryWorkflowBundle(ctx, http.MethodPost, workflowBundlePath(id)+"?base="+base+"&commit="+candidate, content)
				if err == nil {
					w.notify()
				}
				return err
			}
		}
		return errors.New("unexpected workflow bundle request")
	}
	if len(reply.ReadLocalReports) > msg.LocalReportSlots {
		return errors.New("too many requested report reads")
	}
	for _, job := range reply.ReadLocalReports {
		if !protocol.ValidID(job.ID) {
			return errors.New("invalid report read ID")
		}
		if _, running := w.localReportJobs.LoadOrStore(job.ID, struct{}{}); !running {
			w.localReportReads.Add(1)
			w.executions.Go(func() { w.readLocalReport(job) })
		}
	}
	if diff := reply.ReadSessionDiff; diff != nil && msg.PollSessionDiff && protocol.ValidID(diff.ID) && w.readingSessionDiff.CompareAndSwap(false, true) {
		media := w.media
		w.executions.Go(func() { w.readSessionDiff(media, *diff) })
	}
	if stopReport != nil {
		w.claudeStops.CompareAndSwap(stopReport, nil)
	}
	// Retain the latest report while the Hub negotiates workflow support.
	// Ordinary polls signal when we can send it, without retrying the payload.
	w.deferClaudeModels = reply.DeferClaudeModels
	if msg.ClaudeModels != nil && !w.deferClaudeModels {
		w.claudeModels.CompareAndSwap(msg.ClaudeModels, nil)
	}
	if msg.CodexModels != nil {
		w.models.CompareAndSwap(msg.CodexModels, nil)
	}
	if msg.ProjectFolders != nil {
		w.projectFolders.CompareAndSwap(msg.ProjectFolders, nil)
	}
	if err := w.outbox.acknowledge(ctx, through); err != nil {
		return err
	}
	if paired || ready.WorkflowTasks {
		w.taskReport = ""
	}
	if paired {
		if len(reply.RestoreReplyIDs) > 20 || (!msg.PollReplyReceipts && len(reply.RestoreReplyIDs) > 0) {
			return errors.New("invalid reply receipt request")
		}
		if err := w.outbox.restorePairReplies(ctx, replyOwner(w.identity), reply.RestoreReplyIDs); err != nil {
			return err
		}
		if msg.PollReplyReceipts && !msg.DrainForUpdate {
			w.replyReceiptPoll = time.Now()
		}
	}
	for _, e := range events {
		if e.TaskID == activeID && (e.Kind == "completed" || e.Kind == "failed" || e.Kind == "stopped") {
			w.active = nil
		}
	}
	if more {
		w.notify()
	}
	if reply.SessionDeletion != nil {
		if !msg.PollSessionDeletion || !w.deletingSession.CompareAndSwap(false, true) {
			return errors.New("Hub sent a session deletion while Worker was busy")
		}
		w.executions.Go(func() { w.executeSessionDeletion(*reply.SessionDeletion) })
	}
	if reply.DesktopDecision != nil && w.decidingDesktop.CompareAndSwap(false, true) {
		w.executions.Go(func() { w.applyDesktopDecision(*reply.DesktopDecision) })
	}
	if reply.SessionAction != nil && w.actingOnSession.CompareAndSwap(false, true) {
		w.executions.Go(func() { w.executeSessionAction(*reply.SessionAction) })
	}
	if reply.Reply != nil {
		if reply.Reply.ReasoningEffort == "" {
			reply.Reply.Model, reply.Reply.ReasoningEffort = protocol.SplitReplyModel(reply.Reply.Model)
		}
		if reply.Reply.Inbox {
			if !ready.ReplyInbox {
				return errors.New("Hub did not negotiate durable reply delivery")
			}
			if err := w.outbox.receiveReplyMode(ctx, replyOwner(w.identity), *reply.Reply, paired); err != nil {
				return err
			}
			w.notify()
		} else if !w.replying.CompareAndSwap(false, true) {
			return errors.New("Hub sent a reply while another is in progress")
		} else {
			w.executions.Go(func() { w.executeSessionReply(*reply.Reply, false) })
		}
	}
	if ready.ReplyInbox && !w.deletingSession.Load() && reply.SessionDeletion == nil {
		if err := w.startInboxReply(ctx, ready.ReplyWriterWait); err != nil {
			return err
		}
	}
	if reply.ProjectCreation != nil {
		w.createProject(*reply.ProjectCreation)
	}
	if folders := reply.ReadProjectFolders; folders != nil && w.readingProjectFolders.CompareAndSwap(false, true) {
		w.executions.Go(func() {
			result := w.readProjectFolders(*folders)
			w.projectFolders.Store(&result)
			w.readingProjectFolders.Store(false)
			w.notify()
		})
	}
	job := reply.Dispatch
	if job == nil {
		if msg.DrainForUpdate {
			if err := w.updater.confirmTrial(); err != nil {
				return err
			}
			return w.finishWorkerUpdate(request, candidate, more)
		}
		return nil
	}
	if !protocol.ValidID(job.TaskID) {
		return errors.New("invalid dispatched task ID")
	}
	if c := job.Control; c != nil {
		if w.active == nil || w.active.id != job.TaskID {
			return errors.New("control for inactive task")
		}
		if paired || w.active.workflow {
			if len(w.active.controls) == cap(w.active.controls) {
				return errors.New("too many pending task controls")
			}
			fresh, err := w.outbox.pairControl(ctx, replyOwner(w.identity), job.TaskID, c.ID)
			if err != nil || !fresh {
				return err
			}
		}
		select {
		case w.active.controls <- *c:
			return nil
		default:
			return errors.New("too many pending task controls")
		}
	}
	if w.active != nil {
		if w.active.id == job.TaskID && w.active.workflow && job.Workflow != nil {
			return nil
		}
		return errors.New("Hub dispatched while a task is active")
	}
	if job.Workflow != nil && (!ready.WorkflowTasks || !job.Workflow.Valid()) {
		return errors.New("invalid workflow dispatch")
	}
	if paired || job.Workflow != nil {
		staged, err := w.outbox.stagePairTask(ctx, replyOwner(w.identity), *job)
		if err != nil {
			return err
		}
		if !staged {
			w.taskReport = job.TaskID
			w.notify()
			return nil
		}
	}
	active := &activeTask{id: job.TaskID, controls: make(chan protocol.Control, 16), workflow: job.Workflow != nil}
	w.active = active
	w.executions.Go(func() { w.execute(*job, active.controls, paired) })
	return nil
}

func (w *taskWorker) execute(job protocol.Dispatch, controls <-chan protocol.Control, paired bool) {
	ctx, cancel := context.WithCancel(w.ctx)
	defer cancel()
	emit := func(e protocol.Event) {
		e.TaskID = job.TaskID
		if job.Shared != nil {
			e.SharedTurn = job.Shared.Turn
		}
		var err error
		if paired || job.Workflow != nil {
			err = w.outbox.appendPairTask(w.ctx, replyOwner(w.identity), e)
		} else {
			err = w.outbox.append(w.ctx, e)
		}
		if err != nil {
			if w.ctx.Err() == nil {
				log.Printf("persist managed task event: %v", err)
			}
			cancel()
			select {
			case w.failures <- job.TaskID:
			default:
			}
			return
		}
		w.notify()
	}
	emit(protocol.Event{Kind: "claimed"})
	if ctx.Err() != nil {
		return
	}
	cfg, err := Load(w.path)
	if err != nil || cfg.Hub != w.identity.Hub || cfg.DeviceID != w.identity.DeviceID {
		emit(protocol.Event{Kind: "failed", Text: "Worker configuration is unavailable or identity changed"})
		return
	}
	root, err := w.resolveManagedProject(ctx, cfg, job.ProjectID)
	if err != nil {
		emit(protocol.Event{Kind: "failed", Text: "执行电脑上的工作目录已不可用"})
		return
	}
	if job.Shared != nil || protocol.MemberTask(job.TaskID) {
		if job.Shared == nil {
			emit(protocol.Event{Kind: "failed", Text: "共享授权缺失"})
			return
		}
		w.executeShared(ctx, cfg, root, job, controls, emit)
		return
	}
	if job.Workflow != nil {
		w.runWorkflowTask(ctx, cfg, root, job, controls, emit)
		return
	}
	w.rememberReviewContext(ctx, job.TaskID, root)
	if job.Bot != nil {
		emit(w.executeBot(ctx, cfg, root, "", job, nil, nil, controls, emit))
		return
	}
	switch job.Agent {
	case "", protocol.AgentCodex:
		codex.Run(ctx, codex.Options{Binary: cfg.CodexBinary, Root: root, Task: job}, controls, emit)
	case protocol.AgentClaudeCode:
		kind, message := runClaudeTaskWithModel(ctx, claudeBinary(), root, job.Prompt, job.Model, controls, emit, nil)
		emit(protocol.Event{Kind: kind, Text: message})
	default:
		emit(protocol.Event{Kind: "failed", Text: "本机 Worker 无法启动所选 Agent"})
	}
}

func availableDispatchAgents(cfg Config) []string {
	agents := make([]string, 0, 2)
	if _, err := codex.BinaryPath(cfg.CodexBinary); err == nil {
		agents = append(agents, protocol.AgentCodex)
	}
	if claudeBinary() != "" {
		agents = append(agents, protocol.AgentClaudeCode)
	}
	return agents
}
