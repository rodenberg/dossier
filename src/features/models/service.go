// Package models chooses the model each job of the app asks.
package models

import (
	"context"
	"regexp"
	"strings"

	"dossier/src/shared/failures"
	"dossier/src/shared/llm"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
)

var claudeModel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:\[\]-]{0,99}$`)

// Offer is what a provider at an address has.
type Offer struct {
	Models []llm.Model `json:"models"`
	// Problem tells why there are none.
	Problem string `json:"problem"`
}

// Choices are the models chosen for this dossier.
type Choices struct {
	Ask   llm.Choice `json:"ask"`
	Rules llm.Choice `json:"rules"`
}

// Service is bound to the frontend as Models.
type Service struct {
	holder *session.Holder
	device *preferences.DeviceStore
}

// NewService returns the models service.
func NewService(holder *session.Holder, device *preferences.DeviceStore) *Service {
	return &Service{holder: holder, device: device}
}

// Choices returns what is chosen.
func (service *Service) Choices() (Choices, error) {
	current, err := service.holder.Current()
	if err != nil {
		return Choices{}, err
	}
	store := service.device.For(current.WorkspaceID)
	choices := Choices{Ask: llm.Load(store, llm.RoleAsk), Rules: llm.Load(store, llm.RoleRules)}
	if choices.Rules.Provider == "" && choices.Rules.Model == "" {
		choices.Rules.Model = preferences.String(store, "intake.model", "")
	}
	return choices, nil
}

// List asks a provider for its models.
func (service *Service) List(ctx context.Context, provider string, address string) Offer {
	offer := Offer{Models: []llm.Model{}}
	choice := llm.Choice{Provider: provider, Address: strings.TrimSpace(address)}
	if err := choice.Validate(); err != nil {
		offer.Problem = err.Error()
		return offer
	}
	found, err := llm.Models(ctx, choice)
	switch {
	case err != nil:
		name := "Ollama"
		if provider == llm.Strata {
			name = "Strata"
		}
		offer.Problem = name + " is not answering. Start it and try again."
	case len(found) == 0:
		offer.Problem = "No local model is available."
	default:
		offer.Models = found
	}
	return offer
}

// Set keeps the choice of a job, "ask" or "rules".
func (service *Service) Set(role string, choice llm.Choice) error {
	current, err := service.holder.Current()
	if err != nil {
		return err
	}
	choice.Model, choice.Address = strings.TrimSpace(choice.Model), strings.TrimSpace(choice.Address)
	invalid := func(message string) error { return failures.New(failures.KindInvalidInput, message) }
	switch {
	case role != llm.RoleAsk && role != llm.RoleRules:
		return invalid("There is no such job.")
	case role == llm.RoleRules && choice.Provider == "", role == llm.RoleAsk && choice.Provider == llm.Claude:
		choice.Address = ""
		if choice.Model != "" && !claudeModel.MatchString(choice.Model) {
			return invalid("Enter a model name such as sonnet or haiku.")
		}
	default:
		if err := choice.Validate(); err != nil {
			return invalid(err.Error())
		}
	}
	return llm.Save(service.device.For(current.WorkspaceID), role, choice)
}
