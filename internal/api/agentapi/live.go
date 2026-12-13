package agentapi

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	acpclient "github.com/RoundpenAI/roundpen/internal/acp/client"
	"github.com/RoundpenAI/roundpen/internal/acp/manager"
	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"github.com/RoundpenAI/roundpen/internal/assistticket"
	acp "github.com/coder/acp-go-sdk"
)

// A turn and its approval belong to the runtime, not to a browser tab.
// All tabs observe the same pending decision. Reconnecting never replays a tool.
type liveSession struct {
	once      sync.Once
	mu        sync.Mutex
	watchers  map[uint64]func(any)
	next      uint64
	pending   *wsOut
	turn      context.Context
	cancel    context.CancelFunc
	approvals sync.WaitGroup
	start     func(context.Context, string, bool) error
	tickets   *assistticket.Store
}

func (l *liveSession) subscribe(write func(any)) func() {
	l.mu.Lock()
	l.next++
	id := l.next
	l.watchers[id] = write
	if l.pending != nil {
		write(*l.pending)
	} else if l.turn != nil {
		write(wsOut{Type: "running"})
	}
	l.mu.Unlock()
	return func() { l.mu.Lock(); delete(l.watchers, id); l.mu.Unlock() }
}

func (l *liveSession) publish(v wsOut) {
	l.mu.Lock()
	if v.Type == "permission_request" {
		l.pending = &v
	}
	if v.Type == "permission_resolved" && l.pending != nil && l.pending.TicketID == v.TicketID {
		l.pending = nil
	}
	sinks := make([]func(any), 0, len(l.watchers))
	for _, f := range l.watchers {
		sinks = append(sinks, f)
	}
	l.mu.Unlock()
	for _, f := range sinks {
		f(v)
	}
}

func (l *liveSession) cancelTurn() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cancel != nil {
		l.cancel()
	}
}

func (l *liveSession) decide(ctx context.Context, id, opt string) error {
	l.mu.Lock()
	current := l.pending
	l.mu.Unlock()
	if current == nil || current.TicketID != id || opt == "" {
		return assistticket.ErrOption
	}
	t, err := l.tickets.Get(ctx, id)
	if err != nil {
		return err
	}
	decision := assistticket.ResAllowOnce
	if opt == "allow_tool" || opt == "allow_all" {
		decision = assistticket.ResAllowSession
	} else if strings.HasPrefix(opt, "reject") {
		decision = assistticket.ResReject
	}
	_, err = l.tickets.Decide(ctx, t, decision, opt, nil)
	return err
}

func (h *Handler) stream(rt *manager.Runtime, sess *agentsession.Session) *liveSession {
	v, _ := h.streams.LoadOrStore(rt, &liveSession{tickets: h.Tickets, watchers: make(map[uint64]func(any))})
	live := v.(*liveSession)
	live.once.Do(func() {
		h.bind(live, rt, sess)
		context.AfterFunc(rt.Context(), func() { h.streams.Delete(rt) })
	})
	return live
}

func (h *Handler) bind(live *liveSession, rt *manager.Runtime, sess *agentsession.Session) {
	write := live.publish
	var turnMu sync.Mutex
	var replyBuf strings.Builder
	var thoughtBuf strings.Builder
	var thoughtStart time.Time

	logFailure := func(action string, err error) {
		if err != nil {
			slog.Error(action, "session", sess.ID, "err", err)
		}
	}
	persist := func(role, content string, meta any) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := h.Store.AddMessage(ctx, sess.ID, role, content, meta)
		logFailure("persist session message", err)
	}
	flushThought := func() {
		turnMu.Lock()
		text := strings.TrimSpace(thoughtBuf.String())
		thoughtBuf.Reset()
		var dur int64
		if !thoughtStart.IsZero() {
			dur = time.Since(thoughtStart).Milliseconds()
			thoughtStart = time.Time{}
		}
		turnMu.Unlock()
		if text == "" {
			return
		}
		persist(agentsession.RoleThought, text, map[string]any{
			"type":       "thought",
			"durationMs": dur,
		})
	}
	rt.SetEventHandler(func(ev acpclient.Event) {
		write(wsOut{Type: "event", Event: ev})
		switch ev.Type {
		case "agent_message":
			if ev.Text == "" {
				return
			}
			flushThought()
			turnMu.Lock()
			replyBuf.WriteString(ev.Text)
			turnMu.Unlock()
		case "agent_thought":
			if ev.Text == "" {
				return
			}
			turnMu.Lock()
			if thoughtBuf.Len() == 0 {
				thoughtStart = time.Now()
			}
			thoughtBuf.WriteString(ev.Text)
			turnMu.Unlock()
		case "tool_call", "tool_call_update":
			flushThought()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err := h.Store.UpsertToolMessage(ctx, sess.ID, agentsession.ToolMeta{
				Type:   "tool_call",
				ToolID: ev.ToolID,
				Title:  ev.Title,
				Status: ev.Status,
				Kind:   ev.Kind,
				Input:  ev.Input,
				Output: ev.Output,
			})
			logFailure("persist tool message", err)
		case "plan":
			flushThought()
			text := strings.TrimSpace(ev.Text)
			if text == "" {
				text = "plan"
			}
			persist(agentsession.RoleEvent, text, map[string]string{"type": "plan"})
		case "permission":
			flushThought()
			title := strings.TrimSpace(ev.Title)
			if title == "" {
				title = "tool"
			}
			outcome := ev.Status
			if outcome == "" {
				outcome = "auto"
			}
			persist(agentsession.RolePermission, title+" · "+ev.Text, agentsession.PermissionMeta{
				Type:     "permission",
				Title:    title,
				OptionID: ev.Text,
				Outcome:  outcome,
				ToolID:   ev.ToolID,
			})
		}
	})

	rt.SetPermissionHandler(func(req acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
		flushThought()
		live.mu.Lock()
		ctx := live.turn
		if ctx == nil || ctx.Err() != nil || h.Tickets == nil || sess.AssistantID == "" {
			live.mu.Unlock()
			return acp.RequestPermissionResponse{}, errors.New("no active approval context")
		}
		live.approvals.Add(1)
		live.mu.Unlock()
		defer live.approvals.Done()
		title := "tool"
		if req.ToolCall.Title != nil {
			title = *req.ToolCall.Title
		}
		toolID := string(req.ToolCall.ToolCallId)
		t, err := h.Tickets.Create(ctx, sess.UserID, assistticket.CreateInput{
			AssistantID: sess.AssistantID, SessionID: sess.ID, Kind: assistticket.KindPermission,
			Title: "需要确认：" + title, Reason: "工具权限请求", ContextSummary: title,
			AskHuman: "请选择允许一次、本会话记住，或拒绝",
			Payload:  map[string]any{"toolId": toolID, "options": req.Options, "toolTitle": title, "input": req.ToolCall.RawInput},
		})
		if err != nil {
			return acp.RequestPermissionResponse{}, err
		}
		meta := agentsession.PermissionMeta{Type: "permission", RequestID: t.ID, Title: title, Outcome: "requested", Options: req.Options, ToolID: toolID}
		persist(agentsession.RolePermission, title, meta)
		write(wsOut{Type: "permission_request", RequestID: t.ID, TicketID: t.ID, Title: title, Options: req.Options, Event: req.ToolCall.RawInput})
		opt, err := waitDecision(ctx, h.Tickets, t.ID)
		if err != nil {
			cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			logFailure("cancel interrupted approval", h.Tickets.CancelPermission(cleanup, t.ID))
			meta.Outcome = "cancelled"
		} else {
			meta.Outcome, meta.OptionID = "selected", opt
		}
		persist(agentsession.RolePermission, title+" · "+meta.Outcome+" "+opt, meta)
		write(wsOut{Type: "permission_resolved", RequestID: t.ID, TicketID: t.ID, Title: title, Message: opt})
		if err != nil {
			return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Cancelled: &acp.RequestPermissionOutcomeCancelled{}}}, nil
		}
		return acp.RequestPermissionResponse{Outcome: acp.RequestPermissionOutcome{Selected: &acp.RequestPermissionOutcomeSelected{OptionId: acp.PermissionOptionId(opt)}}}, nil
	})

	live.start = func(source context.Context, t string, auto bool) error {
		live.mu.Lock()
		if live.cancel != nil || rt.Context().Err() != nil {
			live.mu.Unlock()
			return errors.New("session busy or closed")
		}
		ctx, cancel := context.WithTimeout(rt.Context(), 10*time.Minute)
		live.turn, live.cancel = ctx, cancel
		rt.SetAutoApprove(auto)
		live.mu.Unlock()
		// Disconnecting the submitting tab revokes Auto without cancelling
		// the task. Another tab may still resolve outstanding requests.
		stop := context.AfterFunc(source, func() {
			live.mu.Lock()
			defer live.mu.Unlock()
			if live.turn == ctx {
				rt.SetAutoApprove(false)
			}
		})
		finish := func() {
			stop()
			cancel()
			live.mu.Lock()
			live.turn = nil
			rt.SetAutoApprove(false)
			live.mu.Unlock()
			// A cancelled RPC can return while its approval still needs to
			// close its database ticket. Finish that before admitting a new turn.
			live.approvals.Wait()
			live.mu.Lock()
			live.cancel = nil
			live.mu.Unlock()
		}
		if _, err := h.Assistants.ExecutionAssistant(ctx, sess.UserID, sess.AssistantID); err != nil {
			finish()
			return err
		}
		if _, err := h.Store.AddMessage(ctx, sess.ID, agentsession.RoleUser, t, map[string]string{"type": "user"}); err != nil {
			finish()
			return err
		}
		turnMu.Lock()
		replyBuf.Reset()
		thoughtBuf.Reset()
		turnMu.Unlock()
		go func() {
			stop, err := h.ACP.Prompt(ctx, sess.ID, t)
			if err != nil {
				flushThought()
				persist(agentsession.RoleEvent, err.Error(), map[string]string{"type": "error"})
				finish()
				write(wsOut{Type: "error", Message: err.Error()})
				return
			}
			flushThought()
			turnMu.Lock()
			reply := strings.TrimSpace(replyBuf.String())
			turnMu.Unlock()
			if reply == "" {
				reply = "(no response)"
			}
			persist(agentsession.RoleAssistant, reply, map[string]string{
				"type":       "assistant",
				"stopReason": string(stop),
			})
			finish()
			write(wsOut{Type: "done", StopReason: string(stop)})
		}()
		return nil
	}
}

// PostgreSQL is the single decision source for both REST and legacy WS clients.
func waitDecision(ctx context.Context, store *assistticket.Store, id string) (string, error) {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-tick.C:
			t, err := store.Get(ctx, id)
			if err != nil {
				return "", err
			}
			switch t.Status {
			case assistticket.StatusPending:
				continue
			case assistticket.StatusResolved, assistticket.StatusRejected:
				if t.ResolutionNote != "" && ctx.Err() == nil {
					return t.ResolutionNote, nil
				}
			}
			return "", errors.New("approval cancelled")
		}
	}
}
