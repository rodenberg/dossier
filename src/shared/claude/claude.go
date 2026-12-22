// Package claude asks the claude command of Claude Code. What it is given
// leaves this Mac. The command runs with every tool, server and setting
// switched off: it only reads text and answers with text, so a tool it wants
// is one the app runs for it.
package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"dossier/src/shared/llm"
)

const (
	maximumOutput = 4 << 20
	maximumError  = 500
)

// Folders are where programs are looked for. An application started from the
// Finder has a minimal PATH, and a relative entry is never used.
func Folders() []string {
	folders := []string{}
	for _, folder := range filepath.SplitList(os.Getenv("PATH")) {
		if filepath.IsAbs(folder) {
			folders = append(folders, folder)
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		folders = append(folders, filepath.Join(home, ".local", "bin"), filepath.Join(home, ".claude", "local"))
	}
	return append(folders, "/opt/homebrew/bin", "/usr/local/bin")
}

// Find returns the path of a program.
func Find(name string) (string, error) {
	for _, folder := range Folders() {
		candidate := filepath.Join(folder, name)
		if information, err := os.Stat(candidate); err == nil && information.Mode().IsRegular() && information.Mode()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", os.ErrNotExist
}

const system = `You are the agent of a notes application. The input holds your instructions, then the conversation so far.
Reply with your next turn only.`

const protocol = `

You have no tools of your own. To use one of the tools below, reply with only this, once or several times:
<tool_call>{"name":"tool name","arguments":{}}</tool_call>
The results follow in the next input. Otherwise reply with your answer in plain text.
Tools:
`

var toolCall = regexp.MustCompile(`(?s)<tool_call>\s*(\{.*?\})\s*</tool_call>`)

// Prompt writes a conversation as the text the command reads.
func Prompt(messages []llm.Message, tools []any) (string, error) {
	var written strings.Builder
	for index, message := range messages {
		if index == 0 && message.Role == "system" {
			written.WriteString("# Instructions\n" + message.Content)
			if tools != nil {
				listed, err := json.Marshal(tools)
				if err != nil {
					return "", err
				}
				written.WriteString(protocol + string(listed))
			}
			written.WriteString("\n\n# Conversation\n")
			continue
		}
		heading := message.Role
		if message.Role == "tool" {
			heading = "result of " + message.ToolName
		}
		written.WriteString("\n## " + heading + "\n" + message.Content + "\n")
		for _, call := range message.ToolCalls {
			encoded, err := json.Marshal(map[string]any{"name": call.Name, "arguments": call.Arguments})
			if err != nil {
				return "", err
			}
			written.WriteString("<tool_call>" + string(encoded) + "</tool_call>\n")
		}
	}
	return written.String(), nil
}

// Reply reads the tool calls out of an answer.
func Reply(text string, tools []any) llm.Message {
	message := llm.Message{Role: "assistant", Content: strings.TrimSpace(text)}
	if tools == nil {
		return message
	}
	for _, match := range toolCall.FindAllStringSubmatch(text, -1) {
		var call struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if json.Unmarshal([]byte(match[1]), &call) == nil && call.Name != "" {
			message.ToolCalls = append(message.ToolCalls, llm.ToolCall{Name: call.Name, Arguments: call.Arguments})
		}
	}
	if len(message.ToolCalls) > 0 {
		message.Content = strings.TrimSpace(toolCall.ReplaceAllString(text, ""))
	}
	return message
}

type limited struct{ bytes.Buffer }

func (buffer *limited) Write(content []byte) (int, error) {
	if room := maximumOutput - buffer.Len(); room > 0 {
		buffer.Buffer.Write(content[:min(room, len(content))])
	}
	return len(content), nil
}

// Chat sends a conversation to the command and returns the reply.
func Chat(ctx context.Context, program string, model string, messages []llm.Message, tools []any) (llm.Message, error) {
	prompt, err := Prompt(messages, tools)
	if err != nil {
		return llm.Message{}, err
	}
	// An empty folder: the command reads no project of its own.
	folder, err := os.MkdirTemp("", "dossier-agent-")
	if err != nil {
		return llm.Message{}, err
	}
	defer os.RemoveAll(folder)
	arguments := []string{"-p", "--system-prompt", system, "--tools", "", "--strict-mcp-config", "--setting-sources", "",
		"--disable-slash-commands", "--no-session-persistence"}
	if model != "" {
		arguments = append(arguments, "--model", model)
	}
	command := exec.CommandContext(ctx, program, arguments...)
	command.Dir = folder
	command.Env = append(os.Environ(), "PATH="+strings.Join(Folders(), string(os.PathListSeparator)))
	command.Stdin = strings.NewReader(prompt)
	var output, problems limited
	command.Stdout, command.Stderr = &output, &problems
	command.WaitDelay = 5 * time.Second
	if err := command.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return llm.Message{}, errors.New("it took too long")
		}
		// The command writes some failures, such as not being signed in, to
		// standard output.
		detail := strings.TrimSpace(problems.String() + "\n" + output.String())
		if len(detail) > maximumError {
			detail = strings.ToValidUTF8(detail[:maximumError], "")
		}
		return llm.Message{}, fmt.Errorf("the claude command failed: %s", detail)
	}
	return Reply(output.String(), tools), nil
}
