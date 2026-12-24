package tickets

// Reading one ticket from Jira or Linear. Nothing is ever written to them.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// maximumDescription bounds the text copied into a _.md, in characters.
	maximumDescription   = 4000
	maximumResponseBytes = 4 << 20
)

// web never follows a redirect: it would take the request elsewhere.
var web = &http.Client{Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}}

func exchange(request *http.Request, into any) error {
	response, err := web.Do(request)
	if err != nil {
		return errors.New("the server could not be reached")
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden:
		return errors.New("the token or account was refused")
	case response.StatusCode == http.StatusNotFound:
		return errors.New("that ticket was not found")
	case response.StatusCode != http.StatusOK:
		return fmt.Errorf("the server answered %d", response.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(response.Body, maximumResponseBytes)).Decode(into)
}

func shortened(text string) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if letters := []rune(text); len(letters) > maximumDescription {
		return string(letters[:maximumDescription]) + "…"
	}
	return text
}

// jira reads one issue.
func jira(ctx context.Context, system System, token string, key string) (Details, error) {
	base := strings.TrimRight(system.BaseURL, "/")
	query := url.Values{"fields": {"summary,status,assignee,description,labels,updated"}}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet,
		base+"/rest/api/2/issue/"+url.PathEscape(key)+"?"+query.Encode(), nil)
	if err != nil {
		return Details{}, err
	}
	request.SetBasicAuth(system.Account, token)
	var issue struct {
		Key    string `json:"key"`
		Fields struct {
			Summary     string   `json:"summary"`
			Description any      `json:"description"`
			Labels      []string `json:"labels"`
			Updated     string   `json:"updated"`
			Status      *struct {
				Name string `json:"name"`
			} `json:"status"`
			Assignee *struct {
				DisplayName string `json:"displayName"`
			} `json:"assignee"`
		} `json:"fields"`
	}
	if err := exchange(request, &issue); err != nil {
		return Details{}, err
	}
	// Jira answers a moved issue under its new key; the project keeps naming
	// the one it has.
	details := Details{Key: key, Title: issue.Fields.Summary, Labels: strings.Join(issue.Fields.Labels, " "),
		Updated: issue.Fields.Updated, URL: base + "/browse/" + url.PathEscape(key)}
	description, _ := issue.Fields.Description.(string)
	details.Description = shortened(description)
	if issue.Fields.Status != nil {
		details.Status = issue.Fields.Status.Name
	}
	if issue.Fields.Assignee != nil {
		details.Assignee = issue.Fields.Assignee.DisplayName
	}
	if parsed, err := time.Parse("2006-01-02T15:04:05.000-0700", details.Updated); err == nil {
		details.Updated = parsed.UTC().Format(time.RFC3339)
	}
	return details, nil
}

const linearQuery = `query($id: String!) {
  issue(id: $id) { title url description updatedAt state { name } assignee { displayName } labels { nodes { name } } }
}`

// linear reads one issue.
func linear(ctx context.Context, address string, token string, key string) (Details, error) {
	body, err := json.Marshal(map[string]any{"query": linearQuery, "variables": map[string]any{"id": key}})
	if err != nil {
		return Details{}, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return Details{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", token)
	var answer struct {
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
		Data struct {
			Issue *struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Description string `json:"description"`
				UpdatedAt   string `json:"updatedAt"`
				State       *struct {
					Name string `json:"name"`
				} `json:"state"`
				Assignee *struct {
					DisplayName string `json:"displayName"`
				} `json:"assignee"`
				Labels struct {
					Nodes []struct {
						Name string `json:"name"`
					} `json:"nodes"`
				} `json:"labels"`
			} `json:"issue"`
		} `json:"data"`
	}
	if err := exchange(request, &answer); err != nil {
		return Details{}, err
	}
	if len(answer.Errors) > 0 {
		return Details{}, errors.New(strings.TrimRight(answer.Errors[0].Message, "."))
	}
	issue := answer.Data.Issue
	if issue == nil || !strings.HasPrefix(issue.URL, "https://") {
		return Details{}, errors.New("that ticket was not found")
	}
	details := Details{Key: key, Title: issue.Title, URL: issue.URL, Updated: issue.UpdatedAt, Description: shortened(issue.Description)}
	if issue.State != nil {
		details.Status = issue.State.Name
	}
	if issue.Assignee != nil {
		details.Assignee = issue.Assignee.DisplayName
	}
	names := []string{}
	for _, label := range issue.Labels.Nodes {
		names = append(names, label.Name)
	}
	details.Labels = strings.Join(names, " ")
	return details, nil
}
