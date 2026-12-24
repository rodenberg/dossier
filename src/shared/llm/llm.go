// Package llm talks to the model servers that run on this Mac, Ollama and
// Strata, and keeps which model each job of the app asks. Only loopback
// addresses are accepted: what is sent never leaves the machine.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"

	"dossier/src/shared/preferences"
)

// The providers.
const (
	Ollama = "ollama"
	Strata = "strata"
	// Claude is the claude command. It is not a server of this Mac: it is
	// only used where a person chose it, and Validate refuses it here.
	Claude = "claude"
)

// The jobs a model is chosen for.
const (
	RoleAsk   = "ask"
	RoleRules = "rules"
)

const (
	contextTokens        = 32768
	maximumResponseBytes = 4 << 20
)

// Choice is the model a job asks.
type Choice struct {
	// Provider is ollama or strata. For rules, empty means the claude command.
	Provider string `json:"provider"`
	Model    string `json:"model"`
	// Address is where the provider listens, empty for its usual place.
	Address string `json:"address"`
}

// Model is a model a provider offers.
type Model struct {
	Name  string `json:"name"`
	Label string `json:"label"`
}

// Message is one turn of a conversation.
type Message struct {
	Role      string
	Content   string
	ToolCalls []ToolCall
	// Reasoning is what a Strata model thought on the way, given back to it
	// while it uses tools.
	Reasoning string
	// ToolName and ToolCallID say which call a "tool" message answers.
	ToolName   string
	ToolCallID string
}

// ToolCall is a model asking for a tool.
type ToolCall struct {
	ID        string
	Name      string
	Arguments map[string]any
}

// DefaultAddress is where a provider usually listens.
func DefaultAddress(provider string) string {
	if provider == Strata {
		return "http://127.0.0.1:47831"
	}
	return "http://127.0.0.1:11434"
}

// Address is where the choice is asked.
func (choice Choice) address() string {
	if choice.Address != "" {
		return strings.TrimRight(choice.Address, "/")
	}
	return DefaultAddress(choice.Provider)
}

// Validate checks a provider and its address.
func (choice Choice) Validate() error {
	if choice.Provider != Ollama && choice.Provider != Strata {
		return errors.New("choose Ollama or Strata")
	}
	parsed, err := url.Parse(choice.address())
	if err != nil || parsed.Scheme != "http" && parsed.Scheme != "https" || parsed.User != nil {
		return errors.New("enter an address such as " + DefaultAddress(choice.Provider))
	}
	host := parsed.Hostname()
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("the address must be on this Mac, such as " + DefaultAddress(choice.Provider))
	}
	return nil
}

func key(role string) string { return "model." + role }

// Load reads the choice of a job from the preferences of a dossier.
func Load(store preferences.Store, role string) Choice {
	var choice Choice
	preferences.JSON(store, key(role), &choice)
	if role == RoleAsk && choice.Provider == "" {
		// The first version kept only the name of an Ollama model.
		choice = Choice{Provider: Ollama, Model: preferences.String(store, "ask.model", "")}
	}
	return choice
}

// Save keeps the choice of a job.
func Save(store preferences.Store, role string, choice Choice) error {
	return preferences.SetJSON(store, key(role), choice)
}

// client never follows a proxy of the environment or a redirect: either
// could take notes off this Mac.
var client = &http.Client{
	Transport:     &http.Transport{Proxy: nil},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func request(ctx context.Context, choice Choice, path string, body any, into any) error {
	if err := choice.Validate(); err != nil {
		return err
	}
	method, content := http.MethodGet, []byte(nil)
	if body != nil {
		method = http.MethodPost
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		content = encoded
	}
	outgoing, err := http.NewRequestWithContext(ctx, method, choice.address()+path, bytes.NewReader(content))
	if err != nil {
		return err
	}
	outgoing.Header.Set("Content-Type", "application/json")
	response, err := client.Do(outgoing)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	reply, err := io.ReadAll(io.LimitReader(response.Body, maximumResponseBytes))
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		if response.StatusCode == http.StatusUnauthorized {
			return errors.New("the server wants an API key, which Dossier does not send")
		}
		return fmt.Errorf("the server answered %d", response.StatusCode)
	}
	return json.Unmarshal(reply, into)
}

// Models lists the models of a provider that run here. Ollama's are limited
// to those that can use tools; its cloud models are left out.
func Models(ctx context.Context, choice Choice) ([]Model, error) {
	models := []Model{}
	if choice.Provider == Strata {
		var listed struct {
			Data []struct {
				ID   string `json:"id"`
				Meta struct {
					Label string `json:"label"`
				} `json:"meta"`
			} `json:"data"`
		}
		if err := request(ctx, choice, "/v1/models", nil, &listed); err != nil {
			return nil, err
		}
		for _, entry := range listed.Data {
			label := entry.Meta.Label
			if label == "" {
				label = entry.ID
			}
			models = append(models, Model{Name: entry.ID, Label: label})
		}
	} else {
		var listed struct {
			Models []struct {
				Name       string `json:"name"`
				RemoteHost string `json:"remote_host"`
			} `json:"models"`
		}
		if err := request(ctx, choice, "/api/tags", nil, &listed); err != nil {
			return nil, err
		}
		for _, entry := range listed.Models {
			if entry.RemoteHost != "" || strings.HasSuffix(entry.Name, "cloud") {
				continue
			}
			var shown struct {
				Capabilities []string `json:"capabilities"`
				RemoteHost   string   `json:"remote_host"`
			}
			if err := request(ctx, choice, "/api/show", map[string]any{"model": entry.Name}, &shown); err != nil {
				continue
			}
			if shown.RemoteHost == "" && slices.Contains(shown.Capabilities, "tools") {
				models = append(models, Model{Name: entry.Name, Label: entry.Name})
			}
		}
	}
	sort.Slice(models, func(first, second int) bool { return models[first].Name < models[second].Name })
	return models, nil
}

// Offers reports whether the list holds a model.
func Offers(models []Model, name string) bool {
	return slices.ContainsFunc(models, func(model Model) bool { return model.Name == name })
}

type wireCall struct {
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function struct {
		Name string `json:"name"`
		// Arguments is an object for Ollama and a JSON text for Strata.
		Arguments json.RawMessage `json:"arguments"`
	} `json:"function"`
}

type wireMessage struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	Reasoning  string     `json:"reasoning_content,omitempty"`
	ToolName   string     `json:"tool_name,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolCalls  []wireCall `json:"tool_calls,omitempty"`
}

func toWire(provider string, messages []Message) []wireMessage {
	wire := make([]wireMessage, 0, len(messages))
	for _, message := range messages {
		sent := wireMessage{Role: message.Role, Content: message.Content}
		if provider == Strata {
			sent.ToolCallID, sent.Reasoning = message.ToolCallID, message.Reasoning
		} else {
			sent.ToolName = message.ToolName
		}
		for _, call := range message.ToolCalls {
			var written wireCall
			written.Function.Name = call.Name
			arguments, _ := json.Marshal(call.Arguments)
			if provider == Strata {
				written.ID, written.Type = call.ID, "function"
				arguments, _ = json.Marshal(string(arguments))
			}
			written.Function.Arguments = arguments
			sent.ToolCalls = append(sent.ToolCalls, written)
		}
		wire = append(wire, sent)
	}
	return wire
}

func fromWire(received wireMessage) Message {
	message := Message{Role: "assistant", Content: received.Content, Reasoning: received.Reasoning}
	for _, call := range received.ToolCalls {
		raw := []byte(call.Function.Arguments)
		var text string
		if json.Unmarshal(raw, &text) == nil {
			raw = []byte(text)
		}
		arguments := map[string]any{}
		_ = json.Unmarshal(raw, &arguments)
		message.ToolCalls = append(message.ToolCalls, ToolCall{ID: call.ID, Name: call.Function.Name, Arguments: arguments})
	}
	return message
}

// Chat sends a conversation and returns the reply. tools may be nil.
func Chat(ctx context.Context, choice Choice, messages []Message, tools []any) (Message, error) {
	body := map[string]any{"model": choice.Model, "messages": toWire(choice.Provider, messages), "stream": false}
	if tools != nil {
		body["tools"] = tools
	}
	if choice.Provider == Strata {
		var reply struct {
			Choices []struct {
				Message wireMessage `json:"message"`
			} `json:"choices"`
		}
		if err := request(ctx, choice, "/v1/chat/completions", body, &reply); err != nil {
			return Message{}, err
		}
		if len(reply.Choices) == 0 {
			return Message{}, errors.New("the server sent no answer")
		}
		return fromWire(reply.Choices[0].Message), nil
	}
	body["options"] = map[string]any{"num_ctx": contextTokens}
	var reply struct {
		Message wireMessage `json:"message"`
	}
	if err := request(ctx, choice, "/api/chat", body, &reply); err != nil {
		return Message{}, err
	}
	return fromWire(reply.Message), nil
}
