package ask

// The models offered to ask: those of this Mac, and Claude once it is set up
// under Settings, Models.

import (
	"context"
	"strings"

	"dossier/src/shared/claude"
	"dossier/src/shared/failures"
	"dossier/src/shared/llm"
	"dossier/src/shared/preferences"
)

const (
	// claudePrefix marks a model of the list that the claude command runs.
	claudePrefix = "claude-command:"
	// localKey keeps the local provider while Claude is chosen.
	localKey     = "model.ask.local"
	claudeAbsent = "The claude command is not installed. Install Claude Code, sign in, and try again."
)

func claudeModel(name string) llm.Model {
	label := "Claude " + name
	if name == "" {
		label = "Claude"
	}
	return llm.Model{Name: claudePrefix + name, Label: label + " (leaves this Mac)"}
}

// localChoice is the provider of this Mac that is listed.
func localChoice(store preferences.Store, choice llm.Choice) llm.Choice {
	if choice.Provider != llm.Claude {
		return choice
	}
	local := llm.Choice{Provider: llm.Ollama}
	preferences.JSON(store, localKey, &local)
	return local
}

// Setup lists the models that can be asked and the one chosen.
func (service *Service) Setup(ctx context.Context) (Setup, error) {
	current, err := service.holder.Current()
	if err != nil {
		return Setup{}, err
	}
	store := service.device.For(current.WorkspaceID)
	choice := llm.Load(store, llm.RoleAsk)
	local := localChoice(store, choice)
	setup := Setup{Provider: choice.Provider, Models: []llm.Model{}}
	models, err := llm.Models(ctx, local)
	switch {
	case err != nil:
		setup.Problem = providerName(local.Provider) + " is not answering. Start it and try again."
	case len(models) == 0:
		setup.Problem = "No local model that can be asked is available in " + providerName(local.Provider) + "."
	default:
		setup.Models = models
	}
	// Claude is offered once it was named for a job, never chosen unasked.
	rules := llm.Load(store, llm.RoleRules)
	switch {
	case choice.Provider == llm.Claude:
		offered := claudeModel(choice.Model)
		setup.Models, setup.Model, setup.Problem = append(setup.Models, offered), offered.Name, ""
		if _, err := service.findClaude(); err != nil {
			setup.Problem = claudeAbsent
		}
	default:
		if llm.Offers(setup.Models, choice.Model) {
			setup.Model = choice.Model
		}
		if rules.Provider == "" && rules.Model != "" {
			setup.Models = append(setup.Models, claudeModel(rules.Model))
		}
	}
	return setup, nil
}

// SetModel chooses the model that is asked in this dossier.
func (service *Service) SetModel(ctx context.Context, name string) error {
	current, err := service.holder.Current()
	if err != nil {
		return err
	}
	store := service.device.For(current.WorkspaceID)
	choice := llm.Load(store, llm.RoleAsk)
	if model, found := strings.CutPrefix(name, claudePrefix); found {
		rules := llm.Load(store, llm.RoleRules)
		named := choice.Provider == llm.Claude && choice.Model == model || rules.Provider == "" && rules.Model == model && model != ""
		if !named {
			return failures.New(failures.KindUnavailable, "That model is not available.")
		}
		if choice.Provider != llm.Claude {
			if err := preferences.SetJSON(store, localKey, choice); err != nil {
				return err
			}
		}
		return llm.Save(store, llm.RoleAsk, llm.Choice{Provider: llm.Claude, Model: model})
	}
	choice = localChoice(store, choice)
	models, err := llm.Models(ctx, choice)
	if err != nil || !llm.Offers(models, name) {
		return failures.New(failures.KindUnavailable, "That model is not available.")
	}
	choice.Model = name
	return llm.Save(store, llm.RoleAsk, choice)
}

// chat is how the chosen model is asked, after checking that it can be.
type chat func(ctx context.Context, messages []llm.Message, tools []any) (llm.Message, error)

func (service *Service) chatWith(ctx context.Context, choice llm.Choice) (chat, error) {
	if choice.Provider == llm.Claude {
		program, err := service.findClaude()
		if err != nil {
			return nil, failures.New(failures.KindUnavailable, claudeAbsent)
		}
		return func(ctx context.Context, messages []llm.Message, tools []any) (llm.Message, error) {
			return claude.Chat(ctx, program, choice.Model, messages, tools)
		}, nil
	}
	if choice.Model == "" {
		return nil, failures.New(failures.KindConflict, "Choose a model and write a question.")
	}
	// Checked on every question: a model can be replaced by a cloud one.
	if models, err := llm.Models(ctx, choice); err != nil || !llm.Offers(models, choice.Model) {
		return nil, failures.New(failures.KindUnavailable, "The chosen model is not available in "+providerName(choice.Provider)+".")
	}
	return func(ctx context.Context, messages []llm.Message, tools []any) (llm.Message, error) {
		return llm.Chat(ctx, choice, messages, tools)
	}, nil
}
