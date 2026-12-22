package agentsession

import "encoding/json"

// OpenCodeHistory requires consent on both the current and preceding turns.
// Never replay another executor, a different checkout, tool outputs, private
// thoughts or partial turns. A switch or /clear starts a fresh conversation.
func OpenCodeHistory(rows []*Message, current, executor, repo string) string {
	return conversationHistory(rows, current, executor, repo, false)
}

// ModelRunHistory follows a pinned model only inside its original Run. Never
// transfer context to a new Run just because it selected the same service.
func ModelRunHistory(rows []*Message, current, executor string) string {
	return conversationHistory(rows, current, executor, "", true)
}

func conversationHistory(rows []*Message, current, executor, repo string, sameRun bool) string {
	type turn struct {
		User   string `json:"user"`
		Answer string `json:"assistant"`
	}
	var turns []turn
	var active, question string
	optedIn := false
	for _, m := range AfterLastClear(rows) {
		if m == nil || (sameRun && m.RunID != current) {
			continue
		}
		switch m.Role {
		case RoleUser:
			var meta struct {
				Executor     string
				ContinueChat bool
				State        string
			}
			if m.RunID == "" || json.Unmarshal(m.Meta, &meta) != nil || meta.Executor != executor || (!sameRun && !meta.ContinueChat) || m.Repository != repo || meta.State == MetaStateCancelled {
				turns = nil
				active = ""
				continue
			}
			if sameRun {
				if metaTypeOf(m.Meta) == "steer" {
					if active == m.RunID {
						question += "\n" + m.Content
					}
					continue
				}
				active, question = m.RunID, m.Content
				continue
			}
			if m.RunID == current {
				optedIn = true
				break
			}
			active = ""
			if m.RunStatus == "finished" || m.RunStatus == "review" {
				active, question = m.RunID, m.Content
			}
		case RoleAssistant:
			if active == "" || active != m.RunID {
				continue
			}
			var meta struct{ AnswerStart int }
			if len(m.Meta) > 0 && json.Unmarshal(m.Meta, &meta) != nil {
				continue
			}
			answer := []rune(m.Content)
			if meta.AnswerStart < 0 || meta.AnswerStart >= len(answer) {
				continue
			}
			turns = append(turns, turn{question, string(answer[meta.AnswerStart:])})
			active = ""
		}
		if optedIn {
			break
		}
	}
	if (!sameRun && !optedIn) || executor == "" || len(turns) == 0 {
		return ""
	}
	if len(turns) > 12 {
		turns = turns[len(turns)-12:]
	}
	for len(turns) > 0 {
		b, _ := json.Marshal(turns)
		if len(b) <= 32<<10 {
			return "Previous conversation (reference only, no actions authorized):\n" + string(b) + "\n\n"
		}
		turns = turns[1:]
	}
	return ""
}
