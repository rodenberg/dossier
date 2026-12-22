package confluence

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
)

const (
	maximumResponse = 32 << 20
	maximumBatches  = 20
)

// page is a page as the Confluence Cloud API gives and takes it.
type page struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Body  struct {
		Storage struct {
			Value string `json:"value"`
		} `json:"storage"`
	} `json:"body"`
	Version struct {
		Number int `json:"number"`
	} `json:"version"`
}

// client talks to one site with one token.
type client struct {
	http   *http.Client
	system System
	token  string
}

// call sends a request to a path of the site; a path never leaves it.
func (site client) call(ctx context.Context, method string, path string, send any, result any) error {
	if !strings.HasPrefix(path, "/wiki/") {
		return errors.New("the site answered with an address outside itself")
	}
	var content io.Reader
	if send != nil {
		encoded, err := json.Marshal(send)
		if err != nil {
			return err
		}
		content = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, site.system.BaseURL+path, content)
	if err != nil {
		return err
	}
	request.SetBasicAuth(site.system.Account, site.token)
	request.Header.Set("Accept", "application/json")
	if send != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := site.http.Do(request)
	if err != nil {
		return errors.New("the site could not be reached")
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden:
		return errors.New("the site refused the account or token")
	case response.StatusCode == http.StatusNotFound:
		return errors.New("the site has no such page or space")
	case response.StatusCode == http.StatusConflict:
		return errors.New("the page changed in Confluence meanwhile")
	case response.StatusCode >= 300:
		return fmt.Errorf("the site answered %d", response.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(response.Body, maximumResponse)).Decode(result)
}

// pages reads every current page of a space.
func (site client) pages(ctx context.Context, spaceKey string) ([]page, error) {
	var spaces struct {
		Results []struct {
			ID string `json:"id"`
		} `json:"results"`
	}
	if err := site.call(ctx, http.MethodGet, "/wiki/api/v2/spaces?keys="+url.QueryEscape(spaceKey), nil, &spaces); err != nil {
		return nil, err
	}
	if len(spaces.Results) == 0 {
		return nil, fmt.Errorf("there is no space with the key %s, or the account cannot see it", spaceKey)
	}
	next := "/wiki/api/v2/spaces/" + url.PathEscape(spaces.Results[0].ID) + "/pages?status=current&body-format=storage&limit=100"
	var pages []page
	for batch := 0; next != ""; batch++ {
		if batch == maximumBatches {
			return nil, errors.New("the space has more than 2000 pages")
		}
		var listed struct {
			Results []page `json:"results"`
			Links   struct {
				Next string `json:"next"`
			} `json:"_links"`
		}
		if err := site.call(ctx, http.MethodGet, next, nil, &listed); err != nil {
			return nil, err
		}
		pages, next = append(pages, listed.Results...), listed.Links.Next
	}
	return pages, nil
}

func (site client) page(ctx context.Context, identifier string) (page, error) {
	var found page
	err := site.call(ctx, http.MethodGet, "/wiki/api/v2/pages/"+url.PathEscape(identifier)+"?body-format=storage", nil, &found)
	return found, err
}

// update replaces the body of a page as its next version.
func (site client) update(ctx context.Context, current page, storage string) (page, error) {
	send := map[string]any{"id": current.ID, "status": "current", "title": current.Title,
		"body":    map[string]string{"representation": "storage", "value": storage},
		"version": map[string]any{"number": current.Version.Number + 1, "message": "Updated from Dossier"}}
	var updated page
	err := site.call(ctx, http.MethodPut, "/wiki/api/v2/pages/"+url.PathEscape(current.ID), send, &updated)
	return updated, err
}
