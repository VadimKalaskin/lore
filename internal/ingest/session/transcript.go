// Package session condenses Claude Code session transcripts (JSONL) for
// extraction and runs the extract_session job. The
// transcript itself is never stored: only a source(uri, hash) and drafts.
package session

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// Message is one kept transcript message.
type Message struct {
	Role string // user | assistant
	Text string
}

// Condensed is the significant part of a transcript.
type Condensed struct {
	Messages []Message
	// Turns counts genuine user prompts (not tool results or meta lines).
	Turns int
}

// Limits of the condensed text sent to the extractor.
const (
	maxMessageRunes = 4000
	maxTotalRunes   = 100_000
)

type line struct {
	Type        string          `json:"type"`
	IsMeta      bool            `json:"isMeta"`
	IsSidechain bool            `json:"isSidechain"`
	Message     json.RawMessage `json:"message"`
}

type message struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type block struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// Condense keeps user prompts and the final assistant answer of every turn
// (the last text the assistant wrote before the next user prompt). Tool
// calls, tool results, thinking, sidechains (subagents) and meta lines are
// dropped.
func Condense(transcript []byte) (Condensed, error) {
	var c Condensed
	var pending string // last assistant text of the current turn
	flush := func() {
		if pending != "" {
			c.Messages = append(c.Messages, Message{Role: "assistant", Text: pending})
			pending = ""
		}
	}
	sc := bufio.NewScanner(bytes.NewReader(transcript))
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		var l line
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil || l.IsSidechain || l.IsMeta || len(l.Message) == 0 {
			continue
		}
		var m message
		if err := json.Unmarshal(l.Message, &m); err != nil {
			continue
		}
		text, toolResult := contentText(m.Content)
		switch {
		case l.Type == "user" && m.Role == "user":
			if toolResult || !isPrompt(text) {
				continue
			}
			flush()
			c.Turns++
			c.Messages = append(c.Messages, Message{Role: "user", Text: text})
		case l.Type == "assistant" && m.Role == "assistant":
			if strings.TrimSpace(text) != "" {
				pending = text
			}
		}
	}
	if err := sc.Err(); err != nil {
		return c, fmt.Errorf("read transcript: %w", err)
	}
	flush()
	return c, nil
}

// contentText returns the text of a message content (a string or a list of
// blocks) and whether it carries a tool result.
func contentText(raw json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s), false
	}
	var blocks []block
	if json.Unmarshal(raw, &blocks) != nil {
		return "", false
	}
	var parts []string
	tool := false
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if t := strings.TrimSpace(b.Text); t != "" {
				parts = append(parts, t)
			}
		case "tool_result":
			tool = true
		}
	}
	return strings.Join(parts, "\n"), tool
}

// isPrompt filters out command echoes, local command output and hook
// reminders that Claude Code records as user messages.
func isPrompt(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" {
		return false
	}
	for _, p := range []string{"<command-name>", "<command-message>", "<local-command-", "<system-reminder>", "<bash-stdout>", "<bash-stderr>", "Caveat:"} {
		if strings.HasPrefix(t, p) {
			return false
		}
	}
	return true
}

// Text renders the condensed transcript for the extractor, truncating long
// messages and, if needed, dropping the oldest ones so that the end of the
// session (where decisions usually settle) is kept.
func (c Condensed) Text() string {
	parts := make([]string, 0, len(c.Messages))
	for _, m := range c.Messages {
		t := m.Text
		if r := []rune(t); len(r) > maxMessageRunes {
			t = string(r[:maxMessageRunes]) + " […]"
		}
		parts = append(parts, "### "+m.Role+"\n"+t)
	}
	total := 0
	start := len(parts)
	for start > 0 {
		n := len([]rune(parts[start-1])) + 2
		if total+n > maxTotalRunes {
			break
		}
		total += n
		start--
	}
	return strings.Join(parts[start:], "\n\n")
}
