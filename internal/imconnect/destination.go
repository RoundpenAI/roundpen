package imconnect

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/RoundpenAI/roundpen/internal/assistant"
	"github.com/chenhg5/cc-connect/core"
)

// Destination pins a previously used conversation. Session keys and channel
// credentials stay on the NAS. A rebind must never route to the latest chat.
type Destination struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	platform core.Platform
	key      string
}

func targets(a *assistant.Assistant, e *Engine) []Destination {
	if e == nil || e.sessions == "" {
		return nil
	}
	sm := core.NewSessionManager(e.sessions)
	keys, active := sm.SessionKeyMap()
	var out []Destination
	for _, p := range e.platforms {
		kind := p.Name()
		name := map[string]string{"feishu": "飞书", "lark": "Lark", "weixin": "微信", "wecom": "企业微信"}[kind]
		ch := a.ImChannels[kind]
		if name == "" || !ch.Enabled {
			continue
		}
		if _, ok := p.(core.ReplyContextReconstructor); !ok {
			continue
		}
		for sid, key := range keys {
			if !active[sid] || !strings.HasPrefix(key, kind+":") {
				continue
			}
			parts := strings.Split(key, ":")
			if len(parts) != 3 || parts[1] == "" || parts[2] == "" || kind == "weixin" && parts[1] != "dm" {
				continue
			}
			if !core.AllowList(ch.AllowFrom, parts[2]) {
				continue
			}
			sess := sm.FindByID(sid)
			if sess == nil {
				continue
			}
			// Including the channel identity makes a disconnected/replaced bot fail closed.
			id := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{a.ID, kind, ch.AppID, ch.BotID, ch.AccountID, ch.Token, key}, "\x00"))))
			peer := parts[1]
			if kind == "weixin" {
				peer = strings.Split(parts[2], "@")[0]
			}
			short := []rune(peer)
			if len(short) > 6 {
				short = short[len(short)-6:]
			}
			label := fmt.Sprintf("%s · %s · …%s · %s UTC+8", name, a.Name, string(short), sess.UpdatedAt.In(time.FixedZone("CST", 28800)).Format("01-02 15:04"))
			out = append(out, Destination{ID: id, Label: label, platform: p, key: key})
		}
	}
	return out
}

func (s *Supervisor) Destinations(ctx context.Context, user string) ([]Destination, error) {
	if s == nil {
		return nil, nil
	}
	list, err := s.deps.Assistants.ListByUser(ctx, user)
	if err != nil {
		return nil, err
	}
	var out []Destination
	for _, a := range list {
		if a.UserID != user || a.Status != assistant.StatusActive || !a.ImChannels.HasEnabledChannel() {
			continue
		}
		s.mu.Lock()
		e := s.engines[a.ID]
		s.mu.Unlock()
		out = append(out, targets(a, e)...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out, nil
}

func (s *Supervisor) NotifyDestination(ctx context.Context, user, id, text string) error {
	dests, err := s.Destinations(ctx, user)
	if err != nil {
		return err
	}
	return sendDestination(ctx, dests, id, text)
}

func sendDestination(ctx context.Context, dests []Destination, id, text string) error {
	for _, d := range dests {
		if d.ID != id || id == "" {
			continue
		}
		reply, err := d.platform.(core.ReplyContextReconstructor).ReconstructReplyCtx(d.key)
		if err != nil {
			return err
		}
		return d.platform.Send(ctx, reply, text)
	}
	return fmt.Errorf("imconnect: destination no longer available")
}
